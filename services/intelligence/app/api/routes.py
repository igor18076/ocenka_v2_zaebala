"""Внутренний HTTP API ``/internal/v1`` (только внутри docker-сети).

Каждый маршрут требует служебный Bearer-токен и tenant-контекст от core.
Права проверяются явно (deny by default), tenant-изоляция — фильтрами запросов
и RLS, а также проверкой принадлежности объекта.
"""

from __future__ import annotations

import uuid
from typing import Any

from fastapi import APIRouter, Depends, Query, Request

from app.api.schemas import (
    ExtractRequest,
    ExtractResponse,
    GenerateRequest,
    GenerateResponse,
    InferenceRequest,
    InferenceResponse,
    KnowledgeDocumentCreate,
    KnowledgeDocumentList,
    KnowledgeDocumentOut,
    KnowledgeVersionCreate,
    KnowledgeVersionOut,
    ModelList,
    ModelRegisterRequest,
    ModelOut,
    RetrievalRequest,
    RetrievalResponse,
    RuleCreate,
    RuleList,
    RuleOut,
    ValidationRequest,
    ValidationResponse,
)
from app.auth import (
    PERM_DOCUMENT_WRITE,
    PERM_DRAFT_WRITE,
    PERM_KNOWLEDGE_MANAGE,
    PERM_VALIDATION_RUN,
    Principal,
    principal_dependency,
)
from app.config import Settings
from app.db import repository as repo
from app.db.session import tenant_session
from app.extraction.types import ExtractionError
from app.knowledge import service as knowledge
from app.knowledge.retrieval import RetrievalFilters
from app.model_registry import registry as model_registry
from app.obs import metrics
from app.obs.logging import get_logger
from app.problem import bad_request, too_large, unavailable, unprocessable
from app.services import (
    extract_document,
    generate_draft,
    persist_extraction,
    persist_generation,
    persist_validation,
    public_extraction_result,
    validate_draft,
)
from app.storage.s3 import ObjectStorageProtocol, StorageUnavailable

log = get_logger(__name__)

router = APIRouter(prefix="/internal/v1", tags=["intelligence"])


def _settings(request: Request) -> Settings:
    return request.app.state.settings


def _storage(request: Request) -> ObjectStorageProtocol | None:
    return getattr(request.app.state, "storage", None)


# ---------------------------------------------------------------- извлечение
@router.post("/extract", response_model=ExtractResponse, summary="Извлечение документа")
async def extract_endpoint(
    body: ExtractRequest,
    request: Request,
    principal: Principal = Depends(principal_dependency),
) -> dict[str, Any]:
    principal.require(PERM_DOCUMENT_WRITE)
    cfg = _settings(request)
    if body.extract_schema is not None:
        schema = body.extract_schema
        if not isinstance(schema, dict) or schema.get("type", "object") != "object":
            raise unprocessable(
                "invalid_extract_schema",
                "extract_schema must be an object schema",
                field_errors=[
                    {
                        "field": "extract_schema",
                        "code": "invalid_schema",
                        "message": "type must be 'object'",
                    }
                ],
            )

    bucket = body.s3_bucket or cfg.s3_bucket_core
    try:
        result = await extract_document(
            tenant_id=principal.tenant_id,
            document_id=body.document_id,
            s3_bucket=bucket,
            s3_key=body.s3_key,
            mime=body.mime,
            filename=body.filename,
            sha256=body.sha256,
            extract_schema=body.extract_schema,
            storage=_storage(request),
            settings=cfg,
        )
    except StorageUnavailable as exc:
        raise unavailable(
            "object_storage_unavailable", "object storage is unavailable or object not readable"
        ) from exc
    except ExtractionError as exc:
        status = exc.status
        if status == 413:
            raise too_large(exc.code, exc.message) from exc
        raise unprocessable(exc.code, exc.message) from exc

    run_id = await persist_extraction(
        tenant_id=principal.tenant_id,
        document_id=body.document_id,
        result=result,
        settings=cfg,
    )
    response = public_extraction_result(result)
    response["run_id"] = str(run_id)
    return response


# ----------------------------------------------------------------- генерация
@router.post("/generate", response_model=GenerateResponse, summary="Генерация черновика")
async def generate_endpoint(
    body: GenerateRequest,
    request: Request,
    principal: Principal = Depends(principal_dependency),
) -> dict[str, Any]:
    principal.require(PERM_DRAFT_WRITE)
    cfg = _settings(request)
    payload = body.model_dump(mode="json", exclude_none=False)
    result = await generate_draft(payload=payload, settings=cfg)
    run_id = await persist_generation(
        tenant_id=principal.tenant_id,
        result=result,
        draft_request_id=body.draft_request_id,
        settings=cfg,
    )
    result["run_id"] = str(run_id)
    return result


# ----------------------------------------------------------------- валидация
@router.post("/validate", response_model=ValidationResponse, summary="Проверка черновика")
async def validate_endpoint(
    body: ValidationRequest,
    request: Request,
    principal: Principal = Depends(principal_dependency),
) -> dict[str, Any]:
    principal.require(PERM_VALIDATION_RUN)
    cfg = _settings(request)
    payload = body.model_dump(mode="json")
    result = await validate_draft(tenant_id=principal.tenant_id, payload=payload, settings=cfg)
    run_id = await persist_validation(
        tenant_id=principal.tenant_id,
        result=result,
        validation_request_id=body.validation_request_id,
        settings=cfg,
    )
    result["run_id"] = str(run_id)
    return result


# --------------------------------------------------------------- база знаний
@router.post(
    "/knowledge/retrieve", response_model=RetrievalResponse, summary="RAG-ретрив знаний"
)
async def retrieve_endpoint(
    body: RetrievalRequest,
    request: Request,
    principal: Principal = Depends(principal_dependency),
) -> dict[str, Any]:
    cfg = _settings(request)
    valuation_date = None
    if body.valuation_date:
        try:
            from datetime import date  # noqa: PLC0415

            valuation_date = date.fromisoformat(body.valuation_date[:10])
        except ValueError as exc:
            raise bad_request(
                "invalid_valuation_date", "valuation_date must be an ISO date"
            ) from exc

    if body.kinds:
        for kind in body.kinds:
            if kind not in repo.ALLOWED_KINDS:
                raise unprocessable(
                    "invalid_kind", f"kind must be one of {list(repo.ALLOWED_KINDS)}"
                )

    filters = RetrievalFilters(
        tenant_id=principal.tenant_id,
        valuation_date=valuation_date,
        jurisdiction=body.jurisdiction,
        kinds=tuple(body.kinds) if body.kinds else None,
        allowed_document_ids=tuple(body.allowed_document_ids)
        if body.allowed_document_ids is not None
        else None,
        limit=body.limit or cfg.knowledge_default_limit,
        min_score=body.min_score if body.min_score is not None else cfg.knowledge_min_score,
    )
    async with tenant_session(principal.tenant_id, cfg) as session:
        response = await knowledge.retrieve(
            session,
            tenant_id=principal.tenant_id,
            query=body.query,
            filters=filters,
            query_embedding=body.query_embedding,
            settings=cfg,
        )
    metrics.RETRIEVALS.labels(
        result="insufficient" if response["insufficient_evidence"] else "ok",
        mode=response["mode"],
    ).inc()
    return response


@router.get(
    "/knowledge/documents",
    response_model=KnowledgeDocumentList,
    summary="Документы базы знаний (свои + системные)",
)
async def list_documents_endpoint(
    request: Request,
    principal: Principal = Depends(principal_dependency),
    scope: str | None = Query(default=None),
    kind: str | None = Query(default=None),
    status: str | None = Query(default=None),
    jurisdiction: str | None = Query(default=None),
    limit: int = Query(default=50, ge=1, le=200),
    offset: int = Query(default=0, ge=0),
) -> dict[str, Any]:
    cfg = _settings(request)
    async with tenant_session(principal.tenant_id, cfg) as session:
        return await knowledge.list_documents(
            session,
            tenant_id=principal.tenant_id,
            scope=scope,
            kind=kind,
            status=status,
            jurisdiction=jurisdiction,
            limit=limit,
            offset=offset,
        )


@router.post(
    "/knowledge/documents",
    response_model=KnowledgeDocumentOut,
    status_code=201,
    summary="Создать документ знаний с первой редакцией",
)
async def create_document_endpoint(
    body: KnowledgeDocumentCreate,
    request: Request,
    principal: Principal = Depends(principal_dependency),
) -> dict[str, Any]:
    principal.require(PERM_KNOWLEDGE_MANAGE)
    cfg = _settings(request)
    payload = body.model_dump(mode="json")
    async with tenant_session(principal.tenant_id, cfg) as session:
        return await knowledge.create_document(
            session,
            tenant_id=principal.tenant_id,
            actor_id=principal.actor_id,
            payload=payload,
            can_write_system=principal.can_write_system_scope,
            storage=_storage(request),
            settings=cfg,
        )


@router.get(
    "/knowledge/documents/{document_id}",
    response_model=KnowledgeDocumentOut,
    summary="Документ знаний с версиями",
)
async def get_document_endpoint(
    document_id: uuid.UUID,
    request: Request,
    principal: Principal = Depends(principal_dependency),
) -> dict[str, Any]:
    cfg = _settings(request)
    async with tenant_session(principal.tenant_id, cfg) as session:
        return await knowledge.get_document(
            session, tenant_id=principal.tenant_id, document_id=document_id
        )


@router.post(
    "/knowledge/documents/{document_id}/versions",
    response_model=KnowledgeVersionOut,
    status_code=201,
    summary="Новая редакция документа знаний",
)
async def add_version_endpoint(
    document_id: uuid.UUID,
    body: KnowledgeVersionCreate,
    request: Request,
    principal: Principal = Depends(principal_dependency),
) -> dict[str, Any]:
    principal.require(PERM_KNOWLEDGE_MANAGE)
    cfg = _settings(request)
    async with tenant_session(principal.tenant_id, cfg) as session:
        return await knowledge.add_version(
            session,
            tenant_id=principal.tenant_id,
            actor_id=principal.actor_id,
            document_id=document_id,
            payload=body.model_dump(mode="json"),
            can_write_system=principal.can_write_system_scope,
            storage=_storage(request),
            settings=cfg,
        )


@router.post(
    "/knowledge/documents/{document_id}/versions/{version}/approve",
    response_model=KnowledgeVersionOut,
    summary="Утвердить или отклонить редакцию (экспертное решение)",
)
async def approve_version_endpoint(
    document_id: uuid.UUID,
    version: int,
    request: Request,
    principal: Principal = Depends(principal_dependency),
    approve: bool = Query(default=True),
) -> dict[str, Any]:
    principal.require(PERM_KNOWLEDGE_MANAGE)
    cfg = _settings(request)
    async with tenant_session(principal.tenant_id, cfg) as session:
        return await knowledge.approve_version(
            session,
            tenant_id=principal.tenant_id,
            actor_id=principal.actor_id,
            document_id=document_id,
            version_number=version,
            can_write_system=principal.can_write_system_scope,
            approve=approve,
        )


@router.get("/knowledge/rules", response_model=RuleList, summary="Правила проверки")
async def list_rules_endpoint(
    request: Request,
    principal: Principal = Depends(principal_dependency),
    valuation_date: str | None = Query(default=None),
    approval_status: str | None = Query(default=None),
    limit: int = Query(default=100, ge=1, le=200),
) -> dict[str, Any]:
    cfg = _settings(request)
    parsed_date = None
    if valuation_date:
        try:
            from datetime import date  # noqa: PLC0415

            parsed_date = date.fromisoformat(valuation_date[:10])
        except ValueError as exc:
            raise bad_request(
                "invalid_valuation_date", "valuation_date must be an ISO date"
            ) from exc
    async with tenant_session(principal.tenant_id, cfg) as session:
        result = await knowledge.list_rules(
            session,
            tenant_id=principal.tenant_id,
            valuation_date=parsed_date,
            approval_status=approval_status,
            limit=limit,
            settings=cfg,
        )
    result["total"] = len(result["items"])
    return result


@router.post(
    "/knowledge/rules",
    response_model=RuleOut,
    status_code=201,
    summary="Создать версию правила проверки",
)
async def create_rule_endpoint(
    body: RuleCreate,
    request: Request,
    principal: Principal = Depends(principal_dependency),
) -> dict[str, Any]:
    principal.require(PERM_KNOWLEDGE_MANAGE)
    cfg = _settings(request)
    async with tenant_session(principal.tenant_id, cfg) as session:
        return await knowledge.create_rule(
            session,
            tenant_id=principal.tenant_id,
            actor_id=principal.actor_id,
            payload=body.model_dump(mode="json"),
            can_write_system=principal.can_write_system_scope,
        )


# ------------------------------------------------------------ реестр моделей
@router.get("/models", response_model=ModelList, summary="Реестр версий моделей")
async def list_models_endpoint(
    request: Request,
    principal: Principal = Depends(principal_dependency),
    kind: str | None = Query(default=None),
    status: str | None = Query(default=None),
) -> dict[str, Any]:
    cfg = _settings(request)
    async with tenant_session(principal.tenant_id, cfg) as session:
        return await model_registry.list_models(session, kind=kind, status=status)


@router.post(
    "/models",
    response_model=ModelOut,
    status_code=201,
    summary="Зарегистрировать версию модели",
)
async def register_model_endpoint(
    body: ModelRegisterRequest,
    request: Request,
    principal: Principal = Depends(principal_dependency),
) -> dict[str, Any]:
    principal.require(PERM_KNOWLEDGE_MANAGE)
    cfg = _settings(request)
    async with tenant_session(principal.tenant_id, cfg) as session:
        return await model_registry.register_model(
            session, payload=body.model_dump(mode="json"), actor_id=principal.actor_id
        )


@router.post("/inference", response_model=InferenceResponse, summary="Inference baseline")
async def inference_endpoint(
    body: InferenceRequest,
    request: Request,
    principal: Principal = Depends(principal_dependency),
) -> dict[str, Any]:
    cfg = _settings(request)
    async with tenant_session(principal.tenant_id, cfg) as session:
        result = await model_registry.run_inference(
            session, payload=body.model_dump(mode="json")
        )
    if body.limit is not None:
        result["items"] = result["items"][: body.limit]
        result["items_count"] = len(result["items"])
    return result


__all__ = ["router"]
