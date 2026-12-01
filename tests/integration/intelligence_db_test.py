"""Интеграционные тесты Intelligence Service против реального PostgreSQL.

Запуск (инфраструктура поднята, миграции применены):

```powershell
$env:INTELLIGENCE_IT = "1"
$env:INTELLIGENCE_IT_DATABASE_URL = "postgresql://ocenka_intelligence:PASSWORD@127.0.0.1:5432/ocenka_intelligence"
python -m app.cli migrate        # из services/intelligence, либо alembic upgrade head
pytest tests/integration/intelligence_db_test.py -m integration
```

Без ``INTELLIGENCE_IT=1`` и доступной БД тесты пропускаются (не «проходят»).
Моки инфраструктуры не используются — проверяется реальный PostgreSQL,
включая RLS и русский полнотекстовый поиск.
"""

from __future__ import annotations

import asyncio
import os
import sys
import uuid
from datetime import date
from pathlib import Path

import pytest

SERVICE_ROOT = Path(__file__).resolve().parents[2] / "services" / "intelligence"
if str(SERVICE_ROOT) not in sys.path:
    sys.path.insert(0, str(SERVICE_ROOT))

IT_URL = os.environ.get("INTELLIGENCE_IT_DATABASE_URL") or (
    os.environ.get("DATABASE_URL") if os.environ.get("INTELLIGENCE_IT") == "1" else None
)

pytestmark = pytest.mark.integration


def _database_available() -> bool:
    if os.environ.get("INTELLIGENCE_IT") != "1" or not IT_URL:
        return False
    try:
        import psycopg
    except ImportError:
        return False
    try:
        with psycopg.connect(IT_URL, connect_timeout=2) as connection:
            with connection.cursor() as cursor:
                cursor.execute("SELECT to_regclass('public.knowledge_documents') IS NOT NULL")
                if not cursor.fetchone()[0]:
                    return False
        return True
    except Exception:  # noqa: BLE001 - недоступная БД = пропуск
        return False


requires_db = pytest.mark.skipif(
    not _database_available(),
    reason=(
        "integration: PostgreSQL недоступен или схема не применена "
        "(нужны INTELLIGENCE_IT=1, INTELLIGENCE_IT_DATABASE_URL и alembic upgrade head)"
    ),
)

if IT_URL:
    os.environ["DATABASE_URL"] = IT_URL

from app.config import Settings, reset_settings_cache  # noqa: E402
from sqlalchemy import text as sql_text  # noqa: E402
from app.db import repository as repo  # noqa: E402
from app.db.session import raw_session, system_session, tenant_session  # noqa: E402
from app.knowledge import service as knowledge  # noqa: E402
from app.knowledge.retrieval import RetrievalFilters  # noqa: E402


def _settings() -> Settings:
    reset_settings_cache()
    return Settings(
        env="test",
        internal_service_token="integration-token-0123456789",
        database_url=IT_URL or "",
    )


def _run(coro):
    return asyncio.run(coro)


async def _create_document(
    tenant_id: uuid.UUID,
    *,
    title: str,
    text: str,
    scope: str = "tenant",
    status: str = "published",
    approval: str = "approved",
    effective_from: date | None = None,
) -> dict:
    settings = _settings()
    async with tenant_session(tenant_id, settings) as session:
        return await knowledge.create_document(
            session,
            tenant_id=tenant_id,
            actor_id=None,
            payload={
                "title": title,
                "kind": "normative",
                "scope": scope,
                "jurisdiction": "RU",
                "status": status,
                "approval_status": approval,
                "text": text,
                "effective_from": effective_from.isoformat() if effective_from else None,
            },
            can_write_system=True,
            storage=None,
            settings=settings,
        )


async def _cleanup(tenant_id: uuid.UUID) -> None:
    settings = _settings()
    async with tenant_session(tenant_id, settings) as session:
        await session.execute(
            sql_text(
                "DELETE FROM knowledge_documents WHERE tenant_id = :tenant"
            ),
            {"tenant": str(tenant_id)},
        )
        await session.execute(
            sql_text("DELETE FROM outbox WHERE tenant_id = :tenant"),
            {"tenant": str(tenant_id)},
        )


# ---------------------------------------------------------------------- схема
@requires_db
def test_schema_and_baseline_model_are_present() -> None:
    async def scenario() -> None:
        settings = _settings()
        async with raw_session(settings) as session:
            for table in (
                "knowledge_documents",
                "knowledge_versions",
                "knowledge_chunks",
                "knowledge_rules",
                "extraction_runs",
                "generation_runs",
                "validation_runs",
                "model_versions",
                "outbox",
                "inbox",
            ):
                exists = await session.scalar(
                    sql_text(f"SELECT to_regclass('public.{table}') IS NOT NULL")
                )
                assert exists, table
            baseline = await session.scalar(
                sql_text(
                    "SELECT count(*) FROM model_versions WHERE code = 'baseline-ranking'"
                )
            )
            assert baseline == 1
            tsv = await session.scalar(
                sql_text(
                    "SELECT count(*) FROM information_schema.columns "
                    "WHERE table_name = 'knowledge_chunks' AND column_name = 'content_tsv'"
                )
            )
            assert tsv == 1

    _run(scenario())


# --------------------------------------------------------------- tenant/RLS
@requires_db
def test_tenant_isolation_and_system_scope() -> None:
    tenant_a = uuid.uuid4()
    tenant_b = uuid.uuid4()

    async def scenario() -> None:
        await _create_document(tenant_a, title="Документ A", text="Методика оценки для арендатора A")
        await _create_document(tenant_b, title="Документ B", text="Методика оценки для арендатора B")
        await _create_document(
            tenant_a,
            title="Общий документ",
            text="Федеральный стандарт оценки (синтетический)",
            scope="system",
        )

        settings = _settings()
        async with tenant_session(tenant_a, settings) as session:
            result = await knowledge.list_documents(
                session, tenant_id=tenant_a, limit=100, offset=0
            )
        titles = {item["title"] for item in result["items"]}
        assert "Документ A" in titles
        assert "Общий документ" in titles
        assert "Документ B" not in titles

        filters = RetrievalFilters(tenant_id=tenant_a, jurisdiction="RU")
        async with tenant_session(tenant_a, settings) as session:
            retrieval = await knowledge.retrieve(
                session,
                tenant_id=tenant_a,
                query="методика оценки",
                filters=filters,
                settings=settings,
            )
        titles = {hit["title"] for hit in retrieval["hits"]}
        assert "Документ A" in titles
        assert "Документ B" not in titles

        # RLS: прямой запрос под контекстом A не видит строки B
        async with tenant_session(tenant_a, settings) as session:
            count = await session.scalar(
                sql_text(
                    "SELECT count(*) FROM knowledge_documents WHERE tenant_id = :tenant"
                ),
                {"tenant": str(tenant_b)},
            )
        assert count == 0

        # системный scope виден только через собственный контекст
        async with system_session(settings) as session:
            system_count = await session.scalar(
                sql_text(
                    "SELECT count(*) FROM knowledge_documents WHERE scope = 'system'"
                )
            )
        assert system_count >= 1

        await _cleanup(tenant_a)
        await _cleanup(tenant_b)

    _run(scenario())


# ------------------------------------------------------------------ период
@requires_db
def test_retrieval_filters_by_effective_period() -> None:
    tenant = uuid.uuid4()

    async def scenario() -> None:
        await _create_document(
            tenant,
            title="Редакция 2025",
            text="Порядок определения рыночной стоимости",
            effective_from=date(2025, 1, 1),
        )
        settings = _settings()
        filters_before = RetrievalFilters(
            tenant_id=tenant, valuation_date=date(2024, 6, 1), jurisdiction="RU"
        )
        async with tenant_session(tenant, settings) as session:
            before = await knowledge.retrieve(
                session,
                tenant_id=tenant,
                query="рыночной стоимости",
                filters=filters_before,
                settings=settings,
            )
        assert before["hits"] == []
        assert before["insufficient_evidence"] is True
        assert before["reason"] == "no_results"

        filters_after = RetrievalFilters(
            tenant_id=tenant, valuation_date=date(2026, 3, 1), jurisdiction="RU"
        )
        async with tenant_session(tenant, settings) as session:
            after = await knowledge.retrieve(
                session,
                tenant_id=tenant,
                query="рыночной стоимости",
                filters=filters_after,
                settings=settings,
            )
        assert after["hits"], after
        assert after["lexical_only"] is True
        assert after["hits"][0]["page_from"] is None  # plain text: страниц нет
        assert after["hits"][0]["score"] > 0

        await _cleanup(tenant)

    _run(scenario())


# -------------------------------------------------------- утверждение версии
@requires_db
def test_pending_version_is_invisible_until_approved() -> None:
    tenant = uuid.uuid4()

    async def scenario() -> None:
        document = await _create_document(
            tenant,
            title="Черновик методики",
            text="Методика расчёта стоимости (черновик)",
            status="draft",
            approval="pending",
        )
        settings = _settings()
        filters = RetrievalFilters(tenant_id=tenant, jurisdiction="RU")
        async with tenant_session(tenant, settings) as session:
            before = await knowledge.retrieve(
                session,
                tenant_id=tenant,
                query="методика расчёта",
                filters=filters,
                settings=settings,
            )
        assert before["hits"] == []
        assert before["insufficient_evidence"] is True

        async with tenant_session(tenant, settings) as session:
            await knowledge.approve_version(
                session,
                tenant_id=tenant,
                actor_id=None,
                document_id=uuid.UUID(document["id"]),
                version_number=1,
                can_write_system=True,
                approve=True,
            )
        async with tenant_session(tenant, settings) as session:
            after = await knowledge.retrieve(
                session,
                tenant_id=tenant,
                query="методика расчёта",
                filters=filters,
                settings=settings,
            )
        assert after["hits"], after

        await _cleanup(tenant)

    _run(scenario())


# ------------------------------------------------------------ inbox / outbox
@requires_db
def test_inbox_deduplication_and_outbox_relay_state() -> None:
    tenant = uuid.uuid4()
    message_id = uuid.uuid4()

    async def scenario() -> None:
        settings = _settings()
        async with raw_session(settings) as session:
            first = await repo.register_inbox(
                session, message_id=message_id, consumer="intelligence"
            )
            second = await repo.register_inbox(
                session, message_id=message_id, consumer="intelligence"
            )
        assert first is True
        assert second is False

        from app.contracts import build_envelope

        envelope = build_envelope(
            "job.progress.v1",
            {"job_id": str(uuid.uuid4()), "percent": 10},
            tenant_id=tenant,
        )
        async with tenant_session(tenant, settings) as session:
            await repo.enqueue_outbox(
                session,
                envelope=envelope,
                exchange="ocenka.events",
                routing_key="job.progress.v1",
            )
        async with raw_session(settings) as session:
            batch = await repo.claim_outbox_batch(session, 10, max_attempts=20)
            claimed = [row for row in batch if row.message_id == uuid.UUID(envelope["message_id"])]
            assert claimed, "outbox row was not claimed"
            await repo.mark_outbox_published(session, claimed[0].message_id)
        async with raw_session(settings) as session:
            published = await session.scalar(
                sql_text(
                    "SELECT published_at IS NOT NULL FROM outbox WHERE message_id = :mid"
                ),
                {"mid": envelope["message_id"]},
            )
        assert published is True

        async with raw_session(settings) as session:
            await session.execute(
                sql_text("DELETE FROM inbox WHERE message_id = :mid"),
                {"mid": str(message_id)},
            )
        await _cleanup(tenant)

    _run(scenario())


# ------------------------------------------------------------------- правила
@requires_db
def test_rules_are_loaded_with_period_and_approval_flag() -> None:
    tenant = uuid.uuid4()

    async def scenario() -> None:
        settings = _settings()
        async with tenant_session(tenant, settings) as session:
            await knowledge.create_rule(
                session,
                tenant_id=tenant,
                actor_id=None,
                payload={
                    "code": "max_value",
                    "title": "Контроль предела",
                    "severity": "warning",
                    "scope": "tenant",
                    "approval_status": "approved",
                    "condition": {"type": "number_max", "calc_key": "value", "max": "1000"},
                    "effective_from": "2025-01-01",
                },
                can_write_system=False,
            )
        async with tenant_session(tenant, settings) as session:
            rules, warnings = await knowledge.load_applicable_rules(
                session, tenant_id=tenant, valuation_date=date(2026, 3, 1), settings=settings
            )
        codes = {rule["code"] for rule in rules}
        assert "max_value" in codes
        approved = [rule for rule in rules if rule["code"] == "max_value"][0]
        assert approved["approved"] is True

        async with tenant_session(tenant, settings) as session:
            await session.execute(
                sql_text("DELETE FROM knowledge_rules WHERE tenant_id = :tenant"),
                {"tenant": str(tenant)},
            )
        await _cleanup(tenant)

    _run(scenario())
