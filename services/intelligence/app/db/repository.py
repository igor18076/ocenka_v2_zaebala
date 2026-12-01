"""Репозиторий БД: только явные выборки колонок, без ``SELECT *``.

Каждая функция принимает открытую сессию (внутри ``tenant_session`` /
``system_session``), поэтому RLS-контекст задаёт вызывающий слой.
"""

from __future__ import annotations

import uuid
from datetime import date, datetime
from typing import Any, Sequence

from sqlalchemy import and_, func, select, text, update
from sqlalchemy.ext.asyncio import AsyncSession

from app.db.models import (
    SYSTEM_TENANT,
    ExtractionRun,
    GenerationRun,
    InboxMessage,
    KnowledgeChunk,
    KnowledgeDocument,
    KnowledgeRule,
    KnowledgeVersion,
    ModelVersion,
    OutboxMessage,
    ValidationRun,
)

ALLOWED_KINDS = ("normative", "methodology", "template", "rule", "other")
ALLOWED_DOC_STATUS = ("draft", "published", "archived")
ALLOWED_APPROVAL = ("pending", "approved", "rejected")
ALLOWED_SCOPES = ("system", "tenant")
ALLOWED_RULE_SEVERITY = ("error", "warning", "info")
ALLOWED_MODEL_KINDS = ("ranking", "extraction", "generation", "validation")
ALLOWED_MODEL_STATUS = ("registered", "active", "retired")


# --------------------------------------------------------------------- знания
async def create_document(
    session: AsyncSession,
    *,
    tenant_id: uuid.UUID,
    scope: str,
    title: str,
    kind: str,
    jurisdiction: str | None,
    status: str = "draft",
    description: str | None = None,
    created_by: uuid.UUID | None = None,
) -> KnowledgeDocument:
    doc = KnowledgeDocument(
        tenant_id=tenant_id,
        scope=scope,
        title=title,
        kind=kind,
        jurisdiction=jurisdiction,
        status=status,
        description=description,
        created_by=created_by,
    )
    session.add(doc)
    await session.flush()
    return doc


async def get_document(
    session: AsyncSession, document_id: uuid.UUID
) -> KnowledgeDocument | None:
    return await session.get(KnowledgeDocument, document_id)


async def set_document_status(
    session: AsyncSession, document_id: uuid.UUID, status: str
) -> None:
    await session.execute(
        update(KnowledgeDocument)
        .where(KnowledgeDocument.id == document_id)
        .values(status=status, updated_at=func.now())
    )


async def list_documents(
    session: AsyncSession,
    *,
    tenant_id: uuid.UUID,
    scope: str | None = None,
    kind: str | None = None,
    status: str | None = None,
    jurisdiction: str | None = None,
    limit: int = 50,
    offset: int = 0,
) -> tuple[list[tuple[KnowledgeDocument, int | None, str | None]], int]:
    """Список документов, доступных tenant: свои + системные.

    Возвращает строки ``(document, latest_version, latest_approval)`` и общее
    количество документов по фильтру.
    """
    conditions = [
        KnowledgeDocument.tenant_id.in_([tenant_id, SYSTEM_TENANT]),
    ]
    if scope:
        conditions.append(KnowledgeDocument.scope == scope)
    if kind:
        conditions.append(KnowledgeDocument.kind == kind)
    if status:
        conditions.append(KnowledgeDocument.status == status)
    if jurisdiction:
        conditions.append(KnowledgeDocument.jurisdiction == jurisdiction)

    where = and_(*conditions)

    total = await session.scalar(
        select(func.count()).select_from(KnowledgeDocument).where(where)
    )

    latest_version = (
        select(
            KnowledgeVersion.document_id.label("document_id"),
            func.max(KnowledgeVersion.version).label("latest_version"),
        )
        .group_by(KnowledgeVersion.document_id)
        .subquery()
    )
    latest_row = (
        select(
            KnowledgeVersion.document_id.label("document_id"),
            KnowledgeVersion.version.label("version"),
            KnowledgeVersion.approval_status.label("approval_status"),
        )
        .subquery()
    )

    stmt = (
        select(
            KnowledgeDocument.id,
            KnowledgeDocument.tenant_id,
            KnowledgeDocument.scope,
            KnowledgeDocument.title,
            KnowledgeDocument.jurisdiction,
            KnowledgeDocument.kind,
            KnowledgeDocument.status,
            KnowledgeDocument.description,
            KnowledgeDocument.created_at,
            KnowledgeDocument.updated_at,
            latest_version.c.latest_version,
            latest_row.c.approval_status,
        )
        .outerjoin(latest_version, latest_version.c.document_id == KnowledgeDocument.id)
        .outerjoin(
            latest_row,
            and_(
                latest_row.c.document_id == KnowledgeDocument.id,
                latest_row.c.version == latest_version.c.latest_version,
            ),
        )
        .where(where)
        .order_by(KnowledgeDocument.created_at.desc(), KnowledgeDocument.id)
        .limit(limit)
        .offset(offset)
    )
    rows = (await session.execute(stmt)).all()
    items = [
        (
            KnowledgeDocument(
                id=row.id,
                tenant_id=row.tenant_id,
                scope=row.scope,
                title=row.title,
                jurisdiction=row.jurisdiction,
                kind=row.kind,
                status=row.status,
                description=row.description,
                created_at=row.created_at,
                updated_at=row.updated_at,
            ),
            row.latest_version,
            row.approval_status,
        )
        for row in rows
    ]
    return items, int(total or 0)


async def next_version_number(session: AsyncSession, document_id: uuid.UUID) -> int:
    current = await session.scalar(
        select(func.coalesce(func.max(KnowledgeVersion.version), 0)).where(
            KnowledgeVersion.document_id == document_id
        )
    )
    return int(current or 0) + 1


async def create_version(
    session: AsyncSession,
    *,
    document_id: uuid.UUID,
    version: int,
    effective_from: date | None,
    effective_to: date | None,
    approval_status: str,
    s3_key: str | None,
    sha256: str | None,
    text_key: str | None,
    page_count: int | None,
    notes: str | None,
) -> KnowledgeVersion:
    row = KnowledgeVersion(
        document_id=document_id,
        version=version,
        effective_from=effective_from,
        effective_to=effective_to,
        approval_status=approval_status,
        s3_key=s3_key,
        sha256=sha256,
        text_key=text_key,
        page_count=page_count,
        notes=notes,
    )
    session.add(row)
    await session.flush()
    return row


async def get_version(
    session: AsyncSession, version_id: uuid.UUID
) -> KnowledgeVersion | None:
    return await session.get(KnowledgeVersion, version_id)


async def list_versions(
    session: AsyncSession, document_id: uuid.UUID
) -> list[KnowledgeVersion]:
    stmt = (
        select(KnowledgeVersion)
        .where(KnowledgeVersion.document_id == document_id)
        .order_by(KnowledgeVersion.version.desc())
    )
    return list((await session.scalars(stmt)).all())


async def approve_version(
    session: AsyncSession,
    *,
    version_id: uuid.UUID,
    approved_by: uuid.UUID | None,
    approval_status: str = "approved",
) -> None:
    await session.execute(
        update(KnowledgeVersion)
        .where(KnowledgeVersion.id == version_id)
        .values(
            approval_status=approval_status,
            approved_by=approved_by,
            approved_at=func.now(),
        )
    )


async def insert_chunks(
    session: AsyncSession,
    *,
    version_id: uuid.UUID,
    chunks: Sequence[dict[str, Any]],
) -> int:
    """Вставляет фрагменты; ``content_tsv`` заполняется генерируемой колонкой."""
    for index, chunk in enumerate(chunks, start=1):
        session.add(
            KnowledgeChunk(
                version_id=version_id,
                chunk_no=int(chunk.get("chunk_no", index)),
                content=str(chunk["content"]),
                page_from=chunk.get("page_from"),
                page_to=chunk.get("page_to"),
            )
        )
    await session.flush()
    return len(chunks)


async def count_chunks(session: AsyncSession, version_id: uuid.UUID) -> int:
    total = await session.scalar(
        select(func.count())
        .select_from(KnowledgeChunk)
        .where(KnowledgeChunk.version_id == version_id)
    )
    return int(total or 0)


async def delete_chunks(session: AsyncSession, version_id: uuid.UUID) -> None:
    await session.execute(
        KnowledgeChunk.__table__.delete().where(KnowledgeChunk.version_id == version_id)
    )


# ------------------------------------------------------------------- правила
async def create_rule(
    session: AsyncSession,
    *,
    tenant_id: uuid.UUID,
    scope: str,
    code: str,
    version: int,
    title: str,
    description: str | None,
    severity: str,
    condition: dict[str, Any],
    approval_status: str,
    effective_from: date | None,
    effective_to: date | None,
    document_id: uuid.UUID | None,
    created_by: uuid.UUID | None,
) -> KnowledgeRule:
    row = KnowledgeRule(
        tenant_id=tenant_id,
        scope=scope,
        code=code,
        version=version,
        title=title,
        description=description,
        severity=severity,
        condition=condition,
        approval_status=approval_status,
        effective_from=effective_from,
        effective_to=effective_to,
        document_id=document_id,
        created_by=created_by,
    )
    session.add(row)
    await session.flush()
    return row


async def next_rule_version(
    session: AsyncSession, *, tenant_id: uuid.UUID, code: str
) -> int:
    current = await session.scalar(
        select(func.coalesce(func.max(KnowledgeRule.version), 0)).where(
            KnowledgeRule.tenant_id == tenant_id, KnowledgeRule.code == code
        )
    )
    return int(current or 0) + 1


async def list_rules(
    session: AsyncSession,
    *,
    tenant_id: uuid.UUID,
    valuation_date: date | None = None,
    approval_status: str | None = None,
    limit: int = 200,
) -> list[KnowledgeRule]:
    conditions = [KnowledgeRule.tenant_id.in_([tenant_id, SYSTEM_TENANT])]
    if approval_status:
        conditions.append(KnowledgeRule.approval_status == approval_status)
    if valuation_date is not None:
        conditions.append(
            (KnowledgeRule.effective_from.is_(None))
            | (KnowledgeRule.effective_from <= valuation_date)
        )
        conditions.append(
            (KnowledgeRule.effective_to.is_(None))
            | (KnowledgeRule.effective_to >= valuation_date)
        )
    stmt = (
        select(KnowledgeRule)
        .where(and_(*conditions))
        .order_by(KnowledgeRule.code, KnowledgeRule.version.desc())
        .limit(limit)
    )
    return list((await session.scalars(stmt)).all())


# -------------------------------------------------------------------- прогоны
async def insert_extraction_run(
    session: AsyncSession,
    *,
    tenant_id: uuid.UUID,
    document_id: uuid.UUID,
    job_id: uuid.UUID | None,
    status: str,
    pages: int | None,
    engine: str | None,
    confidence: float | None,
    text_key: str | None,
    sha256: str | None,
    result: dict[str, Any],
    warnings: list[str],
    error_code: str | None = None,
) -> uuid.UUID:
    row = ExtractionRun(
        tenant_id=tenant_id,
        document_id=document_id,
        job_id=job_id,
        status=status,
        pages=pages,
        engine=engine,
        confidence=confidence,
        text_key=text_key,
        sha256=sha256,
        result=result,
        warnings=warnings,
        error_code=error_code,
    )
    session.add(row)
    await session.flush()
    return row.id


async def insert_generation_run(
    session: AsyncSession,
    *,
    tenant_id: uuid.UUID,
    project_id: uuid.UUID | None,
    job_id: uuid.UUID | None,
    draft_request_id: uuid.UUID | None,
    template_code: str | None,
    status: str,
    generator: str,
    model_version: str | None,
    prompt_hash: str | None,
    result: dict[str, Any],
    warnings: list[str],
) -> uuid.UUID:
    row = GenerationRun(
        tenant_id=tenant_id,
        project_id=project_id,
        job_id=job_id,
        draft_request_id=draft_request_id,
        template_code=template_code,
        status=status,
        generator=generator,
        model_version=model_version,
        prompt_hash=prompt_hash,
        result=result,
        warnings=warnings,
    )
    session.add(row)
    await session.flush()
    return row.id


async def insert_validation_run(
    session: AsyncSession,
    *,
    tenant_id: uuid.UUID,
    project_id: uuid.UUID | None,
    job_id: uuid.UUID | None,
    validation_request_id: uuid.UUID | None,
    status: str,
    rules_version: str | None,
    result: dict[str, Any],
) -> uuid.UUID:
    row = ValidationRun(
        tenant_id=tenant_id,
        project_id=project_id,
        job_id=job_id,
        validation_request_id=validation_request_id,
        status=status,
        rules_version=rules_version,
        result=result,
    )
    session.add(row)
    await session.flush()
    return row.id


# ------------------------------------------------------------ реестр моделей
async def list_models(
    session: AsyncSession,
    *,
    kind: str | None = None,
    status: str | None = None,
    code: str | None = None,
) -> list[ModelVersion]:
    conditions = []
    if kind:
        conditions.append(ModelVersion.kind == kind)
    if status:
        conditions.append(ModelVersion.status == status)
    if code:
        conditions.append(ModelVersion.code == code)
    stmt = select(ModelVersion).order_by(
        ModelVersion.code, ModelVersion.version.desc()
    )
    if conditions:
        stmt = stmt.where(and_(*conditions))
    return list((await session.scalars(stmt)).all())


async def get_model(
    session: AsyncSession, *, code: str, version: int | None = None
) -> ModelVersion | None:
    stmt = select(ModelVersion).where(ModelVersion.code == code)
    if version is None:
        stmt = stmt.where(ModelVersion.status == "active").order_by(
            ModelVersion.version.desc()
        )
    else:
        stmt = stmt.where(ModelVersion.version == version)
    return await session.scalar(stmt.limit(1))


async def insert_model(
    session: AsyncSession,
    *,
    code: str,
    version: int,
    kind: str,
    status: str,
    metrics: dict[str, Any],
    artifact_key: str | None,
    description: str | None,
) -> ModelVersion:
    row = ModelVersion(
        code=code,
        version=version,
        kind=kind,
        status=status,
        metrics=metrics,
        artifact_key=artifact_key,
        description=description,
    )
    session.add(row)
    await session.flush()
    return row


# ------------------------------------------------------------------ outbox
async def enqueue_outbox(
    session: AsyncSession,
    *,
    envelope: dict[str, Any],
    exchange: str,
    routing_key: str,
) -> None:
    """Кладёт событие в outbox в той же транзакции, что доменное изменение.

    ``payload`` хранит конверт целиком — relay публикует его без пересборки,
    поэтому гарантия «событие соответствует зафиксированному состоянию»
    выполняется буквально.
    """
    session.add(
        OutboxMessage(
            tenant_id=uuid.UUID(str(envelope["tenant_id"])) if envelope.get("tenant_id") else None,
            message_id=uuid.UUID(str(envelope["message_id"])),
            exchange=exchange,
            routing_key=routing_key,
            type=str(envelope["type"]),
            payload=envelope,
            headers={"x-envelope": str(envelope["type"])},
        )
    )
    await session.flush()


async def claim_outbox_batch(
    session: AsyncSession, limit: int, *, max_attempts: int = 20
) -> list[OutboxMessage]:
    stmt = (
        select(OutboxMessage)
        .where(OutboxMessage.published_at.is_(None))
        .where(OutboxMessage.attempts < max_attempts)
        .order_by(OutboxMessage.created_at)
        .limit(limit)
        .with_for_update(skip_locked=True)
    )
    return list((await session.scalars(stmt)).all())


async def mark_outbox_published(session: AsyncSession, message_id: uuid.UUID) -> None:
    await session.execute(
        update(OutboxMessage)
        .where(OutboxMessage.message_id == message_id)
        .values(published_at=func.now(), last_error=None)
    )


async def mark_outbox_failed(
    session: AsyncSession, message_id: uuid.UUID, error: str
) -> None:
    await session.execute(
        update(OutboxMessage)
        .where(OutboxMessage.message_id == message_id)
        .values(attempts=OutboxMessage.attempts + 1, last_error=error[:500])
    )


# ------------------------------------------------------------------- inbox
async def register_inbox(
    session: AsyncSession, *, message_id: uuid.UUID, consumer: str
) -> bool:
    """True — сообщение новое; False — уже обработано (дедупликация).

    Используется ``INSERT ... ON CONFLICT DO NOTHING``: повторная доставка не
    прерывает транзакцию и не создаёт дубль результата.
    """
    from sqlalchemy.dialects.postgresql import insert as pg_insert

    stmt = (
        pg_insert(InboxMessage)
        .values(message_id=message_id, consumer=consumer)
        .on_conflict_do_nothing(index_elements=["message_id"])
        .returning(InboxMessage.message_id)
    )
    inserted = await session.scalar(stmt)
    return inserted is not None


async def inbox_seen(session: AsyncSession, message_id: uuid.UUID) -> bool:
    """Быстрая проверка перед обработкой (точная дедупликация — в транзакции)."""
    found = await session.scalar(
        select(InboxMessage.message_id).where(InboxMessage.message_id == message_id)
    )
    return found is not None


async def set_inbox_result(
    session: AsyncSession, *, message_id: uuid.UUID, result_ref: str
) -> None:
    await session.execute(
        update(InboxMessage)
        .where(InboxMessage.message_id == message_id)
        .values(result_ref=result_ref)
    )


# --------------------------------------------------------------- FTS-поиск
async def lexical_search(
    session: AsyncSession,
    *,
    query: str,
    tenant_id: uuid.UUID,
    limit: int,
    jurisdiction: str | None = None,
    kinds: Sequence[str] | None = None,
    allowed_document_ids: Sequence[uuid.UUID] | None = None,
    valuation_date: date | None = None,
) -> list[dict[str, Any]]:
    """Полнотекстовый поиск по русской конфигурации PostgreSQL.

    Фильтры: доступный tenant scope (свой + системный), опубликованный документ,
    утверждённая редакция, период действия редакции и явный allowlist
    документов от core. Параметры передаются только bind-параметрами.
    """
    conditions: list[str] = [
        "c.content_tsv @@ q.tsq",
        "d.status = 'published'",
        "v.approval_status = 'approved'",
        "d.tenant_id IN (:tenant_id, :system_tenant)",
    ]
    params: dict[str, Any] = {
        "query": query,
        "tenant_id": str(tenant_id),
        "system_tenant": str(SYSTEM_TENANT),
        "limit": int(limit),
    }
    if jurisdiction:
        conditions.append("(d.jurisdiction IS NULL OR d.jurisdiction = :jurisdiction)")
        params["jurisdiction"] = jurisdiction
    if kinds:
        conditions.append("d.kind = ANY(CAST(:kinds AS text[]))")
        params["kinds"] = list(kinds)
    if allowed_document_ids is not None:
        conditions.append("d.id = ANY(CAST(:allowed_docs AS uuid[]))")
        params["allowed_docs"] = list(allowed_document_ids)
    if valuation_date is not None:
        conditions.append(
            "(v.effective_from IS NULL OR v.effective_from <= CAST(:valuation_date AS date))"
        )
        conditions.append(
            "(v.effective_to IS NULL OR v.effective_to >= CAST(:valuation_date AS date))"
        )
        params["valuation_date"] = valuation_date

    sql = f"""
        WITH q AS (SELECT websearch_to_tsquery('russian', :query) AS tsq)
        SELECT c.id::text        AS chunk_id,
               c.chunk_no        AS chunk_no,
               c.content         AS content,
               c.page_from       AS page_from,
               c.page_to         AS page_to,
               v.id::text        AS version_id,
               v.version         AS version,
               v.approval_status AS approval_status,
               v.effective_from  AS effective_from,
               v.effective_to    AS effective_to,
               d.id::text        AS document_id,
               d.title           AS title,
               d.kind            AS kind,
               d.status          AS status,
               d.jurisdiction    AS jurisdiction,
               d.scope           AS scope,
               d.tenant_id::text AS tenant_id,
               ts_rank(c.content_tsv, q.tsq) AS raw_score
          FROM knowledge_chunks c
          JOIN knowledge_versions v ON v.id = c.version_id
          JOIN knowledge_documents d ON d.id = v.document_id
          CROSS JOIN q
         WHERE {' AND '.join(conditions)}
         ORDER BY raw_score DESC, d.id, c.chunk_no
         LIMIT :limit
    """
    result = await session.execute(text(sql), params)
    return [dict(row._mapping) for row in result.all()]


async def embeddings_available(session: AsyncSession) -> bool:
    """Есть ли pgvector и таблица эмбеддингов (опциональная возможность)."""
    try:
        has_table = await session.scalar(
            text(
                "SELECT to_regclass('public.knowledge_chunk_embeddings') IS NOT NULL"
            )
        )
        if not has_table:
            return False
        has_ext = await session.scalar(
            text("SELECT EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'vector')")
        )
        return bool(has_ext)
    except Exception:  # noqa: BLE001 - отсутствие опции не является ошибкой
        return False


async def chunk_vectors(
    session: AsyncSession, chunk_ids: Sequence[uuid.UUID], model_code: str
) -> dict[str, list[float]]:
    """Читает эмбеддинги фрагментов, если опция включена и данные есть."""
    if not chunk_ids:
        return {}
    try:
        rows = await session.execute(
            text(
                """
                SELECT chunk_id::text AS chunk_id, embedding::text AS embedding
                  FROM knowledge_chunk_embeddings
                 WHERE chunk_id = ANY(CAST(:ids AS uuid[])) AND model_code = :model
                """
            ),
            {"ids": list(chunk_ids), "model": model_code},
        )
    except Exception:  # noqa: BLE001 - таблица может отсутствовать
        return {}
    vectors: dict[str, list[float]] = {}
    for row in rows.all():
        raw = row.embedding
        if isinstance(raw, str) and raw.startswith("[") and raw.endswith("]"):
            try:
                vectors[row.chunk_id] = [float(x) for x in raw[1:-1].split(",") if x]
            except ValueError:
                continue
    return vectors


__all__ = [
    "ALLOWED_APPROVAL",
    "ALLOWED_DOC_STATUS",
    "ALLOWED_KINDS",
    "ALLOWED_MODEL_KINDS",
    "ALLOWED_MODEL_STATUS",
    "ALLOWED_RULE_SEVERITY",
    "ALLOWED_SCOPES",
    "approve_version",
    "chunk_vectors",
    "claim_outbox_batch",
    "count_chunks",
    "create_document",
    "create_rule",
    "create_version",
    "delete_chunks",
    "embeddings_available",
    "enqueue_outbox",
    "get_document",
    "get_model",
    "get_version",
    "insert_chunks",
    "insert_extraction_run",
    "insert_generation_run",
    "insert_model",
    "insert_validation_run",
    "lexical_search",
    "list_documents",
    "list_models",
    "list_rules",
    "list_versions",
    "mark_outbox_failed",
    "mark_outbox_published",
    "next_rule_version",
    "next_version_number",
    "register_inbox",
    "set_document_status",
    "set_inbox_result",
]
