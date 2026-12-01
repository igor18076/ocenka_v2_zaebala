"""Интеграционный тест Report Service: реальные PostgreSQL и S3 (MinIO).

Моки инфраструктуры здесь не используются. Тест выполняется только при заданных
переменных окружения тестового контура; иначе явно пропускается.

```bash
export REPORT_TEST_DATABASE_URL='postgresql://ocenka_report:...@127.0.0.1:5432/ocenka_report_test'
export REPORT_TEST_S3_ENDPOINT='http://127.0.0.1:9000'
export REPORT_TEST_S3_BUCKET='ocenka-report-test'
export REPORT_TEST_S3_ACCESS_KEY='...'
export REPORT_TEST_S3_SECRET_KEY='...'
python -m pytest -q tests/integration/report_pipeline_test.py
```

Перед запуском примените миграции:
`MIGRATE_DB_URL=... alembic -c services/report/alembic.ini upgrade head`.
"""

from __future__ import annotations

import json
import os
import sys
import uuid
from pathlib import Path
from types import SimpleNamespace

import pytest

REPO_ROOT = Path(__file__).resolve().parents[2]
SERVICE_ROOT = REPO_ROOT / "services" / "report"
if str(SERVICE_ROOT) not in sys.path:
    sys.path.insert(0, str(SERVICE_ROOT))

pytestmark = pytest.mark.integration

FIXTURES = REPO_ROOT / "tests" / "fixtures" / "report"
REQUIRED_ENV = (
    "REPORT_TEST_DATABASE_URL",
    "REPORT_TEST_S3_ENDPOINT",
    "REPORT_TEST_S3_BUCKET",
)


def _load(name: str) -> dict:
    return json.loads((FIXTURES / name).read_text(encoding="utf-8"))


def _settings():
    missing = [name for name in REQUIRED_ENV if not os.environ.get(name)]
    if missing:
        pytest.skip(
            "интеграционное окружение не настроено: отсутствуют "
            + ", ".join(missing)
            + " (моки вместо инфраструктуры не используются)"
        )
    from app.config import Settings

    return Settings(
        env="test",
        log_level="warning",
        internal_service_token="integration-internal-token",
        database_url=os.environ["REPORT_TEST_DATABASE_URL"],
        s3_endpoint=os.environ["REPORT_TEST_S3_ENDPOINT"],
        s3_bucket=os.environ["REPORT_TEST_S3_BUCKET"],
        s3_access_key=os.environ.get("REPORT_TEST_S3_ACCESS_KEY", ""),
        s3_secret_key=os.environ.get("REPORT_TEST_S3_SECRET_KEY", ""),
        s3_path_style=True,
        consumer_enabled=False,
        outbox_relay_enabled=False,
        render_timeout_seconds=int(os.environ.get("REPORT_RENDER_TIMEOUT_SECONDS", "120")),
    )


@pytest.fixture(scope="module")
def infra():
    settings = _settings()

    from sqlalchemy import text

    from app.db import make_engine, make_session_factory
    from app.rendering.pdf import PdfConverter
    from app.repository import SqlRepository
    from app.service import ReportService
    from app.storage import S3Storage

    engine = make_engine(settings)
    try:
        with engine.connect() as connection:
            connection.execute(text("SELECT 1 FROM templates LIMIT 1"))
    except Exception as exc:  # схема не применена
        engine.dispose()
        pytest.skip(f"схема ocenka_report не готова, примените миграции: {exc.__class__.__name__}")

    session_factory = make_session_factory(engine)
    repository = SqlRepository(session_factory)
    storage = S3Storage(settings)
    converter = PdfConverter(timeout_seconds=settings.render_timeout_seconds)
    service = ReportService(
        repository=repository,
        storage=storage,
        converter=converter,
        settings=settings,
    )
    yield SimpleNamespace(
        settings=settings,
        engine=engine,
        session_factory=session_factory,
        repository=repository,
        storage=storage,
        converter=converter,
        service=service,
    )
    engine.dispose()


def _command(payload: dict, *, tenant: uuid.UUID, stage: str = "draft", formats=("docx", "xlsx")):
    from app.domain import CreateReportCommand

    return CreateReportCommand(
        project_id=uuid.UUID(str(payload["project"]["id"])),
        revision=int(payload["project"]["revision"]),
        stage=stage,
        formats=tuple(formats),
        template_code="system.neutral",
        snapshot=payload,
        idempotency_key=f"it-{tenant}-{uuid.uuid4()}",
    )


def test_system_template_seeded(infra):
    templates = infra.repository.list_templates(uuid.uuid4())
    codes = {template.code for template in templates}
    assert "system.neutral" in codes


def test_draft_render_is_persisted_and_idempotent(infra):
    from app.storage import sha256_hex

    tenant = uuid.uuid4()
    actor = uuid.uuid4()
    payload = _load("snapshot_draft.json")
    command = _command(payload, tenant=tenant)

    run, created = infra.service.create_report(tenant, actor, command)
    assert created is True
    replay, created_again = infra.service.create_report(tenant, actor, command)
    assert created_again is False
    assert replay.id == run.id

    rendered, artifacts = infra.service.render(tenant, run.id)
    assert rendered.status == "ready"
    assert {artifact.format for artifact in artifacts} == {"docx", "xlsx"}
    for artifact in artifacts:
        stored = infra.storage.get_bytes(artifact.s3_key)
        assert sha256_hex(stored) == artifact.sha256
        assert len(stored) == artifact.size_bytes
        assert artifact.s3_key.startswith(
            f"{tenant}/projects/{payload['project']['id']}/revisions/3/reports/{run.id}/"
        )
    again, artifacts_again = infra.service.render(tenant, run.id)
    assert len(artifacts_again) == len(artifacts) == 2

    from app.events import ROUTING_DRAFT_CREATED

    events = infra.repository.pending_events(200)
    assert any(
        event.routing_key == ROUTING_DRAFT_CREATED
        and event.envelope["payload"]["report_request_id"] == str(run.id)
        for event in events
    )


def test_rls_isolates_tenants(infra):
    tenant = uuid.uuid4()
    other = uuid.uuid4()
    payload = _load("snapshot_draft.json")
    run, _ = infra.service.create_report(
        tenant, uuid.uuid4(), _command(payload, tenant=tenant, formats=("docx",))
    )
    infra.service.render(tenant, run.id)

    assert infra.repository.get_run(other, run.id) is None
    assert infra.repository.list_artifacts(other, run.id) == []
    assert infra.repository.get_artifact(other, run.id, "docx") is None


def test_final_gate_and_final_artifact(infra):
    from app.problem import ProblemError

    tenant = uuid.uuid4()
    draft_payload = _load("snapshot_draft.json")
    with pytest.raises(ProblemError) as info:
        infra.service.create_report(
            tenant,
            uuid.uuid4(),
            _command(draft_payload, tenant=tenant, stage="final", formats=("docx",)),
        )
    assert info.value.code == "final_requires_approval"

    final_payload = _load("snapshot_final.json")
    run, _ = infra.service.create_report(
        tenant,
        uuid.uuid4(),
        _command(final_payload, tenant=tenant, stage="final", formats=("docx",)),
    )
    _, artifacts = infra.service.render(tenant, run.id)
    assert [artifact.status for artifact in artifacts] == ["final"]

    from app.events import ROUTING_FINALIZED

    events = infra.repository.pending_events(500)
    assert any(event.routing_key == ROUTING_FINALIZED for event in events)


def test_template_versions_are_immutable(infra):
    from sqlalchemy import text
    from sqlalchemy.exc import DBAPIError

    with infra.engine.begin() as connection:
        connection.execute(
            text("SELECT set_config('app.tenant_id', '00000000-0000-0000-0000-000000000000', true)")
        )
        row = connection.execute(
            text("SELECT id FROM template_versions ORDER BY created_at LIMIT 1")
        ).first()
        assert row is not None
        with pytest.raises(DBAPIError) as info:
            connection.execute(
                text("UPDATE template_versions SET status = 'verified' WHERE id = :id"),
                {"id": row.id},
            )
        assert "immutable" in str(info.value).lower()


def test_pdf_conversion_optional(infra):
    tenant = uuid.uuid4()
    available, detail = infra.converter.available()
    if not available:
        pytest.skip(f"LibreOffice недоступен в тестовом контуре: {detail}")
    payload = _load("snapshot_draft.json")
    run, _ = infra.service.create_report(
        tenant, uuid.uuid4(), _command(payload, tenant=tenant, formats=("pdf",))
    )
    _, artifacts = infra.service.render(tenant, run.id)
    assert len(artifacts) == 1
    data = infra.storage.get_bytes(artifacts[0].s3_key)
    assert data.startswith(b"%PDF-")
