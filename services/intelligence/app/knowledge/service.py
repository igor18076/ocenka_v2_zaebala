"""Прикладной слой базы знаний: документы, версии, правила, RAG-ретрив."""

from __future__ import annotations

import hashlib
import uuid
from datetime import date
from typing import Any, Sequence

from sqlalchemy.ext.asyncio import AsyncSession

from app.config import Settings, get_settings
from app.db import repository as repo
from app.db.models import SYSTEM_TENANT, KnowledgeDocument, KnowledgeRule
from app.knowledge.chunking import Chunk, chunk_from_fragments, chunk_text
from app.knowledge.retrieval import (
    MODE_HYBRID,
    MODE_LEXICAL,
    RetrievalFilters,
    assign_scores,
    build_retrieval_response,
    candidate_visible,
    filter_candidates,
    merge_hybrid_scores,
)
from app.obs.logging import get_logger
from app.problem import bad_request, conflict, forbidden, not_found, unprocessable
from app.storage.s3 import ObjectStorageProtocol, StorageUnavailable

log = get_logger(__name__)


# --------------------------------------------------------------- документы
def _document_payload(
    document: KnowledgeDocument,
    *,
    latest_version: int | None,
    approval_status: str | None,
    versions: Sequence[Any] | None = None,
) -> dict[str, Any]:
    payload: dict[str, Any] = {
        "id": str(document.id),
        "title": document.title,
        "kind": document.kind,
        "jurisdiction": document.jurisdiction,
        "scope": document.scope,
        "status": document.status,
        "description": document.description,
        "latest_version": latest_version,
        "approval_status": approval_status,
        "created_at": document.created_at.isoformat() if document.created_at else None,
        "updated_at": document.updated_at.isoformat() if document.updated_at else None,
    }
    if versions is not None:
        payload["versions"] = versions
    return payload


def _version_payload(version: Any, *, chunks: int | None = None) -> dict[str, Any]:
    payload = {
        "id": str(version.id),
        "version": version.version,
        "effective_from": version.effective_from.isoformat() if version.effective_from else None,
        "effective_to": version.effective_to.isoformat() if version.effective_to else None,
        "approval_status": version.approval_status,
        "sha256": version.sha256,
        "text_key": version.text_key,
        "page_count": version.page_count,
        "notes": version.notes,
        "created_at": version.created_at.isoformat() if version.created_at else None,
    }
    if chunks is not None:
        payload["chunks"] = chunks
    return payload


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
) -> dict[str, Any]:
    for value, allowed, field in (
        (scope, repo.ALLOWED_SCOPES, "scope"),
        (kind, repo.ALLOWED_KINDS, "kind"),
        (status, repo.ALLOWED_DOC_STATUS, "status"),
    ):
        if value is not None and value not in allowed:
            raise unprocessable(
                "invalid_filter",
                f"{field} must be one of {list(allowed)}",
                field_errors=[
                    {"field": field, "code": "invalid_value", "message": f"allowed: {list(allowed)}"}
                ],
            )
    rows, total = await repo.list_documents(
        session,
        tenant_id=tenant_id,
        scope=scope,
        kind=kind,
        status=status,
        jurisdiction=jurisdiction,
        limit=limit,
        offset=offset,
    )
    items = [
        _document_payload(document, latest_version=latest, approval_status=approval)
        for document, latest, approval in rows
    ]
    next_offset = offset + len(items) if offset + len(items) < total else None
    return {"items": items, "total": total, "next_offset": next_offset}


async def get_document(session: AsyncSession, *, tenant_id: uuid.UUID, document_id: uuid.UUID) -> dict[str, Any]:
    document = await repo.get_document(session, document_id)
    if document is None or document.tenant_id not in (tenant_id, SYSTEM_TENANT):
        raise not_found("knowledge_document_not_found", "knowledge document not found")
    versions = await repo.list_versions(session, document_id)
    latest = versions[0].version if versions else None
    approval = versions[0].approval_status if versions else None
    payload = _document_payload(
        document,
        latest_version=latest,
        approval_status=approval,
        versions=[_version_payload(version) for version in versions],
    )
    return payload


def _check_scope_allowed(*, scope: str, principal_can_write_system: bool) -> None:
    if scope == "system" and not principal_can_write_system:
        raise forbidden(
            "system_scope_forbidden",
            "creating system-scope knowledge requires platform_admin",
        )


def _derive_text(payload: dict[str, Any]) -> tuple[str, list[dict[str, Any]] | None]:
    """Текст редакции: либо plain text, либо готовые фрагменты от core."""
    fragments = payload.get("fragments")
    if fragments:
        if not isinstance(fragments, list):
            raise bad_request("invalid_fragments", "fragments must be an array")
        pages = []
        for fragment in fragments:
            if not isinstance(fragment, dict) or not fragment.get("text"):
                raise bad_request("invalid_fragments", "each fragment needs text")
            page = fragment.get("page")
            pages.append((page if isinstance(page, int) else None, str(fragment["text"])))
        text = "\n\n".join(str(fragment["text"]) for fragment in fragments)
        return text, [{"page": page, "text": part} for page, part in pages]
    text = payload.get("text")
    if not isinstance(text, str) or not text.strip():
        raise bad_request(
            "text_required",
            "either text or fragments are required for a knowledge version",
        )
    return text, None


async def create_document(
    session: AsyncSession,
    *,
    tenant_id: uuid.UUID,
    actor_id: uuid.UUID | None,
    payload: dict[str, Any],
    can_write_system: bool,
    storage: ObjectStorageProtocol | None = None,
    settings: Settings | None = None,
) -> dict[str, Any]:
    cfg = settings or get_settings()
    scope = str(payload.get("scope") or "tenant")
    if scope not in repo.ALLOWED_SCOPES:
        raise unprocessable("invalid_scope", "scope must be system or tenant")
    _check_scope_allowed(scope=scope, principal_can_write_system=can_write_system)
    kind = str(payload.get("kind") or "")
    if kind not in repo.ALLOWED_KINDS:
        raise unprocessable(
            "invalid_kind",
            f"kind must be one of {list(repo.ALLOWED_KINDS)}",
        )
    title = str(payload.get("title") or "").strip()
    if not title:
        raise bad_request("title_required", "title is required")
    status = str(payload.get("status") or "draft")
    if status not in repo.ALLOWED_DOC_STATUS:
        raise unprocessable("invalid_status", f"status must be one of {list(repo.ALLOWED_DOC_STATUS)}")
    approval_status = str(payload.get("approval_status") or "pending")
    if approval_status not in repo.ALLOWED_APPROVAL:
        raise unprocessable(
            "invalid_approval_status",
            f"approval_status must be one of {list(repo.ALLOWED_APPROVAL)}",
        )

    text, fragments = _derive_text(payload)
    target_tenant = SYSTEM_TENANT if scope == "system" else tenant_id

    document = await repo.create_document(
        session,
        tenant_id=target_tenant,
        scope=scope,
        title=title,
        kind=kind,
        jurisdiction=(str(payload["jurisdiction"]).strip() if payload.get("jurisdiction") else None),
        status=status,
        description=payload.get("description"),
        created_by=actor_id,
    )
    version_payload = await _insert_version_rows(
        session,
        document=document,
        version=1,
        text=text,
        fragments=fragments,
        approval_status=approval_status,
        effective_from=_parse_date(payload.get("effective_from")),
        effective_to=_parse_date(payload.get("effective_to")),
        notes=payload.get("notes"),
        sha256=payload.get("sha256"),
        actor_id=actor_id,
        storage=storage,
        settings=cfg,
    )
    result = _document_payload(
        document,
        latest_version=1,
        approval_status=approval_status,
        versions=[version_payload],
    )
    return result


async def add_version(
    session: AsyncSession,
    *,
    tenant_id: uuid.UUID,
    actor_id: uuid.UUID | None,
    document_id: uuid.UUID,
    payload: dict[str, Any],
    can_write_system: bool,
    storage: ObjectStorageProtocol | None = None,
    settings: Settings | None = None,
) -> dict[str, Any]:
    cfg = settings or get_settings()
    document = await repo.get_document(session, document_id)
    if document is None or document.tenant_id not in (tenant_id, SYSTEM_TENANT):
        raise not_found("knowledge_document_not_found", "knowledge document not found")
    _check_scope_allowed(
        scope=document.scope, principal_can_write_system=can_write_system
    )
    if document.status == "archived":
        raise conflict("document_archived", "archived document cannot receive new versions")

    approval_status = str(payload.get("approval_status") or "pending")
    if approval_status not in repo.ALLOWED_APPROVAL:
        raise unprocessable(
            "invalid_approval_status",
            f"approval_status must be one of {list(repo.ALLOWED_APPROVAL)}",
        )
    text, fragments = _derive_text(payload)
    version_number = await repo.next_version_number(session, document_id)
    version_payload = await _insert_version_rows(
        session,
        document=document,
        version=version_number,
        text=text,
        fragments=fragments,
        approval_status=approval_status,
        effective_from=_parse_date(payload.get("effective_from")),
        effective_to=_parse_date(payload.get("effective_to")),
        notes=payload.get("notes"),
        sha256=payload.get("sha256"),
        actor_id=actor_id,
        storage=storage,
        settings=cfg,
    )
    return version_payload


async def _insert_version_rows(
    session: AsyncSession,
    *,
    document: KnowledgeDocument,
    version: int,
    text: str,
    fragments: list[dict[str, Any]] | None,
    approval_status: str,
    effective_from: date | None,
    effective_to: date | None,
    notes: str | None,
    sha256: str | None,
    actor_id: uuid.UUID | None,
    storage: ObjectStorageProtocol | None,
    settings: Settings,
) -> dict[str, Any]:
    if effective_from and effective_to and effective_to < effective_from:
        raise unprocessable(
            "invalid_period", "effective_to must be greater than or equal to effective_from"
        )

    if fragments:
        chunks: list[Chunk] = chunk_from_fragments(
            fragments,
            max_chars=settings.knowledge_chunk_max_chars,
            overlap_chars=settings.knowledge_chunk_overlap_chars,
        )
    else:
        chunks = [
            Chunk(chunk_no=index, content=content)
            for index, content in enumerate(
                chunk_text(
                    text,
                    max_chars=settings.knowledge_chunk_max_chars,
                    overlap_chars=settings.knowledge_chunk_overlap_chars,
                ),
                start=1,
            )
        ]
    if not chunks:
        raise unprocessable("empty_version", "knowledge version has no text content")

    computed_sha = hashlib.sha256(text.encode("utf-8")).hexdigest()
    text_key: str | None = None
    warnings: list[str] = []
    if storage is not None:
        key = _knowledge_key(document=document, version=version)
        try:
            text_key = await storage.put_text(key, text)
        except StorageUnavailable:
            warnings.append("text_not_persisted: объектное хранилище недоступно")

    row = await repo.create_version(
        session,
        document_id=document.id,
        version=version,
        effective_from=effective_from,
        effective_to=effective_to,
        approval_status=approval_status,
        s3_key=None,
        sha256=sha256 or computed_sha,
        text_key=text_key,
        page_count=max((chunk.page_to or 0) for chunk in chunks) or None,
        notes=notes,
    )
    inserted = await repo.insert_chunks(
        session,
        version_id=row.id,
        chunks=[
            {
                "chunk_no": chunk.chunk_no,
                "content": chunk.content,
                "page_from": chunk.page_from,
                "page_to": chunk.page_to,
            }
            for chunk in chunks
        ],
    )
    payload = _version_payload(row, chunks=inserted)
    if warnings:
        payload["warnings"] = warnings
    return payload


def _knowledge_key(*, document: KnowledgeDocument, version: int) -> str:
    return (
        f"knowledge/{document.tenant_id}/{document.id}/v{version}.txt"
    )


async def approve_version(
    session: AsyncSession,
    *,
    tenant_id: uuid.UUID,
    actor_id: uuid.UUID | None,
    document_id: uuid.UUID,
    version_number: int,
    can_write_system: bool,
    approve: bool = True,
) -> dict[str, Any]:
    document = await repo.get_document(session, document_id)
    if document is None or document.tenant_id not in (tenant_id, SYSTEM_TENANT):
        raise not_found("knowledge_document_not_found", "knowledge document not found")
    _check_scope_allowed(
        scope=document.scope, principal_can_write_system=can_write_system
    )
    versions = await repo.list_versions(session, document_id)
    target = next((item for item in versions if item.version == version_number), None)
    if target is None:
        raise not_found("knowledge_version_not_found", "knowledge version not found")
    approval_status = "approved" if approve else "rejected"
    await repo.approve_version(
        session, version_id=target.id, approved_by=actor_id, approval_status=approval_status
    )
    if approve and document.status != "published":
        await repo.set_document_status(session, document.id, "published")
    refreshed = await repo.get_version(session, target.id)
    assert refreshed is not None
    return _version_payload(refreshed)


# ------------------------------------------------------------------ правила
def _rule_payload(rule: KnowledgeRule) -> dict[str, Any]:
    return {
        "id": str(rule.id),
        "code": rule.code,
        "version": rule.version,
        "severity": rule.severity,
        "title": rule.title,
        "description": rule.description,
        "scope": rule.scope,
        "condition": rule.condition,
        "approved": rule.approval_status == "approved",
        "approval_status": rule.approval_status,
        "effective_from": rule.effective_from.isoformat() if rule.effective_from else None,
        "effective_to": rule.effective_to.isoformat() if rule.effective_to else None,
        "document_id": str(rule.document_id) if rule.document_id else None,
    }


async def list_rules(
    session: AsyncSession,
    *,
    tenant_id: uuid.UUID,
    valuation_date: date | None,
    approval_status: str | None,
    limit: int,
    settings: Settings | None = None,
) -> dict[str, Any]:
    cfg = settings or get_settings()
    if approval_status is not None and approval_status not in repo.ALLOWED_APPROVAL:
        raise unprocessable(
            "invalid_approval_status",
            f"approval_status must be one of {list(repo.ALLOWED_APPROVAL)}",
        )
    rules = await repo.list_rules(
        session,
        tenant_id=tenant_id,
        valuation_date=valuation_date,
        approval_status=approval_status,
        limit=min(limit, cfg.max_rules_per_evaluation),
    )
    return {"items": [_rule_payload(rule) for rule in rules]}


async def create_rule(
    session: AsyncSession,
    *,
    tenant_id: uuid.UUID,
    actor_id: uuid.UUID | None,
    payload: dict[str, Any],
    can_write_system: bool,
) -> dict[str, Any]:
    code = str(payload.get("code") or "").strip()
    if not code:
        raise bad_request("code_required", "rule code is required")
    severity = str(payload.get("severity") or "")
    if severity not in repo.ALLOWED_RULE_SEVERITY:
        raise unprocessable(
            "invalid_severity", f"severity must be one of {list(repo.ALLOWED_RULE_SEVERITY)}"
        )
    scope = str(payload.get("scope") or "tenant")
    if scope not in repo.ALLOWED_SCOPES:
        raise unprocessable("invalid_scope", "scope must be system or tenant")
    _check_scope_allowed(scope=scope, principal_can_write_system=can_write_system)
    condition = payload.get("condition")
    if not isinstance(condition, dict) or not condition:
        raise bad_request("condition_required", "condition object is required")
    approval_status = str(payload.get("approval_status") or "pending")
    if approval_status not in repo.ALLOWED_APPROVAL:
        raise unprocessable(
            "invalid_approval_status",
            f"approval_status must be one of {list(repo.ALLOWED_APPROVAL)}",
        )
    target_tenant = SYSTEM_TENANT if scope == "system" else tenant_id
    version = payload.get("version")
    if version is None:
        version = await repo.next_rule_version(session, tenant_id=target_tenant, code=code)
    rule = await repo.create_rule(
        session,
        tenant_id=target_tenant,
        scope=scope,
        code=code,
        version=int(version),
        title=str(payload.get("title") or code),
        description=payload.get("description"),
        severity=severity,
        condition=condition,
        approval_status=approval_status,
        effective_from=_parse_date(payload.get("effective_from")),
        effective_to=_parse_date(payload.get("effective_to")),
        document_id=_parse_uuid(payload.get("document_id")),
        created_by=actor_id,
    )
    return _rule_payload(rule)


async def load_applicable_rules(
    session: AsyncSession,
    *,
    tenant_id: uuid.UUID,
    valuation_date: date | None,
    settings: Settings | None = None,
) -> tuple[list[dict[str, Any]], list[str]]:
    """Утверждённые правила на дату оценки (неутверждённые не блокируют)."""
    cfg = settings or get_settings()
    rules = await repo.list_rules(
        session,
        tenant_id=tenant_id,
        valuation_date=valuation_date,
        approval_status=None,
        limit=cfg.max_rules_per_evaluation,
    )
    payload: list[dict[str, Any]] = []
    warnings: list[str] = []
    for rule in rules:
        item = _rule_payload(rule)
        item["tenant_id"] = str(rule.tenant_id)
        payload.append(item)
        if rule.approval_status != "approved":
            warnings.append(f"rule_not_approved_skipped:{rule.code}@{rule.version}")
    return payload, warnings


# ------------------------------------------------------------------- ретрив
async def retrieve(
    session: AsyncSession,
    *,
    tenant_id: uuid.UUID,
    query: str,
    filters: RetrievalFilters,
    query_embedding: Sequence[float] | None = None,
    settings: Settings | None = None,
) -> dict[str, Any]:
    cfg = settings or get_settings()
    query = (query or "").strip()
    if not query:
        raise bad_request("query_required", "query must not be empty")
    if len(query) > 2_000:
        raise bad_request("query_too_long", "query must not exceed 2000 characters")
    if filters.limit < 1 or filters.limit > cfg.knowledge_max_limit:
        raise unprocessable(
            "invalid_limit", f"limit must be between 1 and {cfg.knowledge_max_limit}"
        )

    rows = await repo.lexical_search(
        session,
        query=query,
        tenant_id=tenant_id,
        limit=max(filters.limit * 4, filters.limit),
        jurisdiction=filters.jurisdiction,
        kinds=filters.kinds,
        allowed_document_ids=filters.allowed_document_ids,
        valuation_date=filters.valuation_date,
    )
    visible, excluded = filter_candidates(rows, filters)
    scored = assign_scores(visible)
    scored = [item for item in scored if float(item.get("score") or 0.0) >= filters.min_score]
    lexical_only = True
    embeddings_reason: str | None = "embeddings_not_configured"

    if query_embedding and cfg.embeddings_enabled:
        available = await repo.embeddings_available(session)
        if available:
            vectors = await repo.chunk_vectors(
                session,
                [uuid.UUID(str(item["chunk_id"])) for item in scored],
                "embeddings",
            )
            if vectors:
                scored = merge_hybrid_scores(scored, vectors, query_embedding)
                lexical_only = False
                embeddings_reason = None
            else:
                embeddings_reason = "embeddings_missing"
        else:
            embeddings_reason = "pgvector_unavailable"
    elif not cfg.embeddings_enabled:
        embeddings_reason = "embeddings_disabled"

    scored = scored[: filters.limit]
    response = build_retrieval_response(
        query=query,
        filters=filters,
        hits=scored,
        excluded=excluded,
        lexical_only=lexical_only,
        embeddings_reason=embeddings_reason,
    )
    response["mode"] = MODE_LEXICAL if lexical_only else MODE_HYBRID
    return response


def _parse_date(value: Any) -> date | None:
    if value is None or value == "":
        return None
    if isinstance(value, date):
        return value
    if isinstance(value, str):
        try:
            return date.fromisoformat(value[:10])
        except ValueError as exc:
            raise unprocessable("invalid_date", f"invalid date: {value}") from exc
    raise unprocessable("invalid_date", "date must be an ISO date string")


def _parse_uuid(value: Any) -> uuid.UUID | None:
    if value is None or value == "":
        return None
    if isinstance(value, uuid.UUID):
        return value
    try:
        return uuid.UUID(str(value))
    except ValueError as exc:
        raise bad_request("invalid_uuid", f"invalid uuid: {value}") from exc


__all__ = [
    "add_version",
    "approve_version",
    "create_document",
    "create_rule",
    "get_document",
    "list_documents",
    "list_rules",
    "load_applicable_rules",
    "retrieve",
]
