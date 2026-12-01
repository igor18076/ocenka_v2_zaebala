"""Прикладные сервисы Intelligence: общий код для HTTP API и брокера.

Разделение намеренное: «работа» (S3/парсинг/генерация/правила) выполняется вне
долгой SQL-транзакции, а запись прогона — короткой транзакцией. Для брокера
прогон, отметка inbox и событие outbox пишутся в одной транзакции (Transactional
Outbox), поэтому событие не может «оторваться» от сохранённого результата.

HTTP-вызовы не публикуют события: по конвенции одна операция не запускается
одновременно HTTP-вызовом и сообщением брокера.
"""

from __future__ import annotations

import uuid
from datetime import date
from typing import Any

from sqlalchemy.ext.asyncio import AsyncSession

from app.config import Settings, get_settings
from app.db import repository as repo
from app.db.session import tenant_session
from app.extraction.pipeline import ExtractionRequest, apply_structured, extract
from app.extraction.types import STATUS_FAILED, ExtractionError
from app.generation.service import generate as generate_sections
from app.knowledge.service import load_applicable_rules
from app.obs import metrics
from app.obs.logging import get_logger
from app.storage.s3 import ObjectStorageProtocol, StorageUnavailable
from app.validation.service import evaluate

log = get_logger(__name__)


# --------------------------------------------------------------- извлечение
async def extract_document(
    *,
    tenant_id: uuid.UUID,
    document_id: uuid.UUID,
    s3_bucket: str,
    s3_key: str,
    mime: str | None,
    filename: str | None = None,
    sha256: str | None = None,
    extract_schema: dict[str, Any] | None = None,
    storage: ObjectStorageProtocol | None,
    settings: Settings | None = None,
) -> dict[str, Any]:
    """Извлекает документ из S3 и сохраняет текст; НЕ пишет прогон в БД."""
    cfg = settings or get_settings()
    if storage is None:
        raise StorageUnavailable("object storage is not configured")

    data = await storage.get_bytes(s3_bucket, s3_key, cfg.max_extract_bytes)
    document = extract(
        ExtractionRequest(data=data, mime=mime or "", filename=filename), cfg
    )
    structured = apply_structured(document, extract_schema)
    text_key: str | None = None
    if document.text.strip():
        key = storage.extracted_text_key(
            tenant_id=str(tenant_id), document_id=str(document_id), sha256=str(sha256 or "")
        )
        try:
            text_key = await storage.put_text(key, document.text)
        except StorageUnavailable:
            document.warnings.append("text_not_persisted: объектное хранилище недоступно")

    result = document.to_result(text_key=text_key, sha256=sha256)
    # статус для контракта события (OCR-недоступность маппится в requires_review)
    result["contract_status"] = document.contract_status
    if structured is not None:
        result["structured"] = structured.to_payload()
    result["facts"] = structured.facts() if structured is not None else []
    result["document_id"] = str(document_id)
    result["_document"] = document
    return result


def public_extraction_result(result: dict[str, Any]) -> dict[str, Any]:
    """Ответ без внутренних объектов (сериализуемо в JSON)."""
    payload = {key: value for key, value in result.items() if not key.startswith("_")}
    return payload


async def persist_extraction(
    *,
    tenant_id: uuid.UUID,
    document_id: uuid.UUID,
    result: dict[str, Any],
    job_id: uuid.UUID | None = None,
    settings: Settings | None = None,
    session: AsyncSession | None = None,
) -> uuid.UUID:
    cfg = settings or get_settings()
    document = result.get("_document")
    status = str(result.get("status") or (document.status if document else ""))
    engine = result.get("engine")
    warnings = list(result.get("warnings") or [])
    pages = result.get("pages")
    confidence = result.get("confidence")
    text_key = result.get("text_key")
    sha256 = result.get("sha256")

    async def _write(active: AsyncSession) -> uuid.UUID:
        return await repo.insert_extraction_run(
            active,
            tenant_id=tenant_id,
            document_id=document_id,
            job_id=job_id,
            status=status,
            pages=pages,
            engine=engine,
            confidence=confidence,
            text_key=text_key,
            sha256=sha256,
            result=public_extraction_result(result),
            warnings=warnings,
        )

    if session is not None:
        run_id = await _write(session)
    else:
        async with tenant_session(tenant_id, cfg) as active:
            run_id = await _write(active)
    metrics.EXTRACTIONS.labels(status=status, engine=engine or "none").inc()
    return run_id


async def persist_failed_extraction(
    *,
    tenant_id: uuid.UUID,
    document_id: uuid.UUID,
    error_code: str,
    job_id: uuid.UUID | None = None,
    sha256: str | None = None,
    settings: Settings | None = None,
) -> uuid.UUID:
    cfg = settings or get_settings()
    async with tenant_session(tenant_id, cfg) as session:
        run_id = await repo.insert_extraction_run(
            session,
            tenant_id=tenant_id,
            document_id=document_id,
            job_id=job_id,
            status=STATUS_FAILED,
            pages=None,
            engine=None,
            confidence=None,
            text_key=None,
            sha256=sha256,
            result={"status": STATUS_FAILED, "reasons": [error_code]},
            warnings=[],
            error_code=error_code,
        )
    metrics.EXTRACTIONS.labels(status=STATUS_FAILED, engine="none").inc()
    return run_id


# ----------------------------------------------------------------- генерация
async def generate_draft(
    *,
    payload: dict[str, Any],
    settings: Settings | None = None,
) -> dict[str, Any]:
    cfg = settings or get_settings()
    return await generate_sections(payload, settings=cfg)


async def persist_generation(
    *,
    tenant_id: uuid.UUID,
    result: dict[str, Any],
    project_id: uuid.UUID | None = None,
    job_id: uuid.UUID | None = None,
    draft_request_id: uuid.UUID | None = None,
    settings: Settings | None = None,
    session: AsyncSession | None = None,
) -> uuid.UUID:
    cfg = settings or get_settings()

    async def _write(active: AsyncSession) -> uuid.UUID:
        return await repo.insert_generation_run(
            active,
            tenant_id=tenant_id,
            project_id=project_id,
            job_id=job_id,
            draft_request_id=draft_request_id,
            template_code=result.get("template_code"),
            status=str(result.get("status") or "generated"),
            generator=str(result.get("generator") or "deterministic"),
            model_version=result.get("model_version"),
            prompt_hash=result.get("prompt_hash"),
            result=result,
            warnings=list(result.get("warnings") or []),
        )

    if session is not None:
        run_id = await _write(session)
    else:
        async with tenant_session(tenant_id, cfg) as active:
            run_id = await _write(active)
    metrics.GENERATIONS.labels(
        generator=str(result.get("generator") or "deterministic"), status="generated"
    ).inc()
    return run_id


# ----------------------------------------------------------------- валидация
async def load_rules_for_tenant(
    *,
    tenant_id: uuid.UUID,
    valuation_date: date | None,
    settings: Settings | None = None,
) -> tuple[list[dict[str, Any]], list[str]]:
    cfg = settings or get_settings()
    try:
        async with tenant_session(tenant_id, cfg) as session:
            return await load_applicable_rules(
                session, tenant_id=tenant_id, valuation_date=valuation_date, settings=cfg
            )
    except Exception as exc:  # noqa: BLE001 - правила не должны ронять проверку
        log.error("failed to load rules", extra={"error_type": type(exc).__name__})
        return [], ["rules_unavailable"]


async def validate_draft(
    *,
    tenant_id: uuid.UUID,
    payload: dict[str, Any],
    rules: list[dict[str, Any]] | None = None,
    settings: Settings | None = None,
) -> dict[str, Any]:
    cfg = settings or get_settings()
    valuation_date = parse_date(payload.get("valuation_date"))
    rule_warnings: list[str] = []
    if rules is None:
        rules, rule_warnings = await load_rules_for_tenant(
            tenant_id=tenant_id, valuation_date=valuation_date, settings=cfg
        )
    result = evaluate(payload, rules=rules, settings=cfg)
    result["rules_warnings"] = rule_warnings
    return result


async def persist_validation(
    *,
    tenant_id: uuid.UUID,
    result: dict[str, Any],
    project_id: uuid.UUID | None = None,
    job_id: uuid.UUID | None = None,
    validation_request_id: uuid.UUID | None = None,
    settings: Settings | None = None,
    session: AsyncSession | None = None,
) -> uuid.UUID:
    cfg = settings or get_settings()

    async def _write(active: AsyncSession) -> uuid.UUID:
        return await repo.insert_validation_run(
            active,
            tenant_id=tenant_id,
            project_id=project_id,
            job_id=job_id,
            validation_request_id=validation_request_id,
            status=str(result["status"]),
            rules_version=result.get("rules_version"),
            result=result,
        )

    if session is not None:
        run_id = await _write(session)
    else:
        async with tenant_session(tenant_id, cfg) as active:
            run_id = await _write(active)
    metrics.VALIDATIONS.labels(status=str(result["status"])).inc()
    return run_id


def parse_date(value: Any) -> date | None:
    if not value:
        return None
    try:
        return date.fromisoformat(str(value)[:10])
    except ValueError:
        return None


def parse_uuid(value: Any) -> uuid.UUID | None:
    if not value:
        return None
    try:
        return uuid.UUID(str(value))
    except (ValueError, TypeError):
        return None


__all__ = [
    "extract_document",
    "generate_draft",
    "load_rules_for_tenant",
    "parse_date",
    "parse_uuid",
    "persist_extraction",
    "persist_failed_extraction",
    "persist_generation",
    "persist_validation",
    "public_extraction_result",
    "validate_draft",
]
