"""Обработчики команд Intelligence Service.

Каждый обработчик:

1. валидирует payload по контракту;
2. выполняет работу вне долгой SQL-транзакции;
3. одной короткой транзакцией пишет прогон, отметку inbox и событие outbox;
4. подтверждает сообщение только после коммита (at-least-once).

Ошибки: восстановимые пробрасываются (брокер повторит с backoff), окончательные
фиксируются ``job.failed.v1`` и сообщение подтверждается.
"""

from __future__ import annotations

import uuid
from typing import Any

from app.broker.envelope import (
    EVENTS_EXCHANGE,
    TYPE_DOCUMENT_EXTRACTED,
    TYPE_DRAFT_GENERATED,
    TYPE_EXTRACT_REQUESTED,
    TYPE_GENERATION_REQUESTED,
    TYPE_JOB_FAILED,
    TYPE_JOB_PROGRESS,
    TYPE_VALIDATION_COMPLETED,
    TYPE_VALIDATION_REQUESTED,
)
from app.config import Settings, get_settings
from app.contracts import ContractError, build_envelope, validate_payload
from app.db import repository as repo
from app.db.session import raw_session, tenant_session
from app.extraction.types import ExtractionError
from app.obs.logging import get_logger
from app.problem import ProblemError
from app.services import (
    extract_document,
    generate_draft,
    persist_extraction,
    persist_failed_extraction,
    persist_generation,
    persist_validation,
    validate_draft,
)
from app.storage.s3 import ObjectStorageProtocol, StorageUnavailable

log = get_logger(__name__)

ERROR_DETAIL_LIMIT = 2_000
MAX_FACTS_IN_EVENT = 500
MAX_WARNINGS_IN_EVENT = 100


class RetryableCommandError(RuntimeError):
    """Временная ошибка: сообщение нужно повторить (брокер с backoff)."""


class PermanentCommandError(RuntimeError):
    """Окончательная ошибка: фиксируется ``job.failed.v1``."""

    def __init__(self, code: str, detail: str, *, retryable: bool = False) -> None:
        super().__init__(detail)
        self.code = code
        self.detail = detail
        self.retryable = retryable


class CommandHandlers:
    def __init__(
        self,
        *,
        storage: ObjectStorageProtocol | None,
        settings: Settings | None = None,
    ) -> None:
        self._settings = settings or get_settings()
        self._storage = storage

    # ------------------------------------------------------------- dispatch
    async def handle(self, envelope: dict[str, Any]) -> str:
        event_type = str(envelope.get("type") or "")
        if event_type == TYPE_EXTRACT_REQUESTED:
            return await self.handle_extract(envelope)
        if event_type == TYPE_GENERATION_REQUESTED:
            return await self.handle_generation(envelope)
        if event_type == TYPE_VALIDATION_REQUESTED:
            return await self.handle_validation(envelope)
        raise PermanentCommandError("unsupported_command", f"unsupported type {event_type}")

    # ---------------------------------------------------------------- общее
    @staticmethod
    def _tenant(envelope: dict[str, Any]) -> uuid.UUID:
        raw = envelope.get("tenant_id")
        if not raw:
            raise PermanentCommandError("tenant_required", "envelope has no tenant_id")
        try:
            return uuid.UUID(str(raw))
        except ValueError as exc:
            raise PermanentCommandError("invalid_tenant_id", "tenant_id is not a UUID") from exc

    @staticmethod
    def _optional_uuid(value: Any) -> uuid.UUID | None:
        if not value:
            return None
        try:
            return uuid.UUID(str(value))
        except (ValueError, TypeError):
            return None

    async def persist_failure(
        self, envelope: dict[str, Any], error: PermanentCommandError
    ) -> None:
        tenant_id = self._optional_uuid(envelope.get("tenant_id"))
        job_id = self._optional_uuid(envelope.get("job_id"))
        if tenant_id is None or job_id is None:
            log.error(
                "cannot emit job.failed without tenant/job",
                extra={"event_type": envelope.get("type"), "code": error.code},
            )
            return
        try:
            payload = {
                "job_id": str(job_id),
                "failed_type": str(envelope.get("type") or ""),
                "error_code": error.code,
                "error_detail": error.detail[:ERROR_DETAIL_LIMIT],
                "retryable": error.retryable,
            }
            validate_payload(TYPE_JOB_FAILED, payload)
            outbox = build_envelope(
                TYPE_JOB_FAILED,
                payload,
                tenant_id=tenant_id,
                job_id=job_id,
                project_id=self._optional_uuid(envelope.get("project_id")),
                correlation_id=self._optional_uuid(envelope.get("correlation_id")),
                causation_id=self._optional_uuid(envelope.get("message_id")),
            )
            async with tenant_session(tenant_id, self._settings) as session:
                await repo.enqueue_outbox(
                    session,
                    envelope=outbox,
                    exchange=EVENTS_EXCHANGE,
                    routing_key=TYPE_JOB_FAILED,
                )
        except Exception as exc:  # noqa: BLE001 - не теряем основную ошибку
            log.error(
                "failed to persist job.failed",
                extra={"error_type": type(exc).__name__, "code": error.code},
            )

    async def _emit_progress(
        self, envelope: dict[str, Any], percent: int, message: str
    ) -> None:
        tenant_id = self._optional_uuid(envelope.get("tenant_id"))
        job_id = self._optional_uuid(envelope.get("job_id"))
        if tenant_id is None or job_id is None:
            return
        try:
            payload = {
                "job_id": str(job_id),
                "percent": int(percent),
                "message": message[:200],
            }
            validate_payload(TYPE_JOB_PROGRESS, payload)
            outbox = build_envelope(
                TYPE_JOB_PROGRESS,
                payload,
                tenant_id=tenant_id,
                job_id=job_id,
                project_id=self._optional_uuid(envelope.get("project_id")),
                causation_id=self._optional_uuid(envelope.get("message_id")),
            )
            async with tenant_session(tenant_id, self._settings) as session:
                await repo.enqueue_outbox(
                    session,
                    envelope=outbox,
                    exchange=EVENTS_EXCHANGE,
                    routing_key=TYPE_JOB_PROGRESS,
                )
        except Exception as exc:  # noqa: BLE001 - прогресс не критичен
            log.warning("failed to emit progress", extra={"error_type": type(exc).__name__})

    # ------------------------------------------------------------ extraction
    async def handle_extract(self, envelope: dict[str, Any]) -> str:
        tenant_id = self._tenant(envelope)
        message_id = uuid.UUID(str(envelope["message_id"]))
        payload = envelope.get("payload") or {}
        try:
            validate_payload(TYPE_EXTRACT_REQUESTED, payload)
        except ContractError as exc:
            raise PermanentCommandError("invalid_payload", str(exc)) from exc

        document_id = uuid.UUID(str(payload["document_id"]))
        job_id = self._optional_uuid(envelope.get("job_id"))
        sha256 = payload.get("sha256")
        await self._emit_progress(envelope, 5, "extraction started")

        try:
            result = await extract_document(
                tenant_id=tenant_id,
                document_id=document_id,
                s3_bucket=str(payload["s3_bucket"]),
                s3_key=str(payload["s3_key"]),
                mime=payload.get("mime"),
                filename=payload.get("filename"),
                sha256=str(sha256) if sha256 else None,
                extract_schema=payload.get("extract_schema"),
                storage=self._storage,
                settings=self._settings,
            )
        except StorageUnavailable as exc:
            raise RetryableCommandError("object storage unavailable") from exc
        except ExtractionError as exc:
            if exc.retryable or exc.status >= 500:
                raise RetryableCommandError(exc.message) from exc
            await persist_failed_extraction(
                tenant_id=tenant_id,
                document_id=document_id,
                error_code=exc.code,
                job_id=job_id,
                sha256=str(sha256) if sha256 else None,
                settings=self._settings,
            )
            raise PermanentCommandError(exc.code, exc.message) from exc

        event_payload: dict[str, Any] = {
            "document_id": str(document_id),
            "status": str(result["contract_status"]),
            "engine": str(result["engine"]),
            "warnings": list(result.get("warnings") or [])[:MAX_WARNINGS_IN_EVENT],
        }
        if result.get("pages") is not None:
            event_payload["pages"] = int(result["pages"])
        if result.get("text_key"):
            event_payload["text_key"] = str(result["text_key"])
        if sha256:
            event_payload["sha256"] = str(sha256)
        facts = result.get("facts") or []
        if facts:
            event_payload["facts"] = facts[:MAX_FACTS_IN_EVENT]
        try:
            validate_payload(TYPE_DOCUMENT_EXTRACTED, event_payload)
        except ContractError as exc:
            raise PermanentCommandError("event_contract_violation", str(exc)) from exc

        outbox = build_envelope(
            TYPE_DOCUMENT_EXTRACTED,
            event_payload,
            tenant_id=tenant_id,
            project_id=self._optional_uuid(envelope.get("project_id")),
            project_revision=envelope.get("project_revision"),
            job_id=job_id,
            correlation_id=self._optional_uuid(envelope.get("correlation_id")),
            causation_id=message_id,
        )

        async with tenant_session(tenant_id, self._settings) as session:
            fresh = await repo.register_inbox(
                session, message_id=message_id, consumer=self._settings.consumer_name
            )
            if not fresh:
                log.info("duplicate extract command ignored", extra={"message_id": str(message_id)})
                return "duplicate"
            run_id = await persist_extraction(
                tenant_id=tenant_id,
                document_id=document_id,
                result=result,
                job_id=job_id,
                settings=self._settings,
                session=session,
            )
            await repo.enqueue_outbox(
                session,
                envelope=outbox,
                exchange=EVENTS_EXCHANGE,
                routing_key=TYPE_DOCUMENT_EXTRACTED,
            )
            await repo.set_inbox_result(session, message_id=message_id, result_ref=str(run_id))
        await self._emit_progress(envelope, 100, "extraction finished")
        log.info("extraction completed", extra={"run_id": str(run_id), "status": result.get("status")})
        return f"extraction_run:{run_id}"

    # ------------------------------------------------------------ generation
    async def handle_generation(self, envelope: dict[str, Any]) -> str:
        tenant_id = self._tenant(envelope)
        message_id = uuid.UUID(str(envelope["message_id"]))
        payload = envelope.get("payload") or {}
        try:
            validate_payload(TYPE_GENERATION_REQUESTED, payload)
        except ContractError as exc:
            raise PermanentCommandError("invalid_payload", str(exc)) from exc

        draft_request_id = uuid.UUID(str(payload["draft_request_id"]))
        job_id = self._optional_uuid(envelope.get("job_id"))
        await self._emit_progress(envelope, 5, "generation started")

        try:
            result = await generate_draft(payload=payload, settings=self._settings)
        except ProblemError as exc:
            raise PermanentCommandError(exc.code, exc.detail) from exc
        except Exception as exc:  # noqa: BLE001 - доменная ошибка генерации
            raise PermanentCommandError("generation_failed", str(exc)[:ERROR_DETAIL_LIMIT]) from exc

        event_payload: dict[str, Any] = {
            "draft_request_id": str(draft_request_id),
            "status": "generated",
            "generator": str(result["generator"]),
            "sections": list(result["sections"]),
            "warnings": list(result.get("warnings") or [])[:MAX_WARNINGS_IN_EVENT],
        }
        if result.get("model_version"):
            event_payload["model_version"] = str(result["model_version"])
        try:
            validate_payload(TYPE_DRAFT_GENERATED, event_payload)
        except ContractError as exc:
            raise PermanentCommandError("event_contract_violation", str(exc)) from exc

        outbox = build_envelope(
            TYPE_DRAFT_GENERATED,
            event_payload,
            tenant_id=tenant_id,
            project_id=self._optional_uuid(envelope.get("project_id")),
            project_revision=envelope.get("project_revision"),
            job_id=job_id,
            correlation_id=self._optional_uuid(envelope.get("correlation_id")),
            causation_id=message_id,
        )

        async with tenant_session(tenant_id, self._settings) as session:
            fresh = await repo.register_inbox(
                session, message_id=message_id, consumer=self._settings.consumer_name
            )
            if not fresh:
                return "duplicate"
            run_id = await persist_generation(
                tenant_id=tenant_id,
                result=result,
                project_id=self._optional_uuid(envelope.get("project_id")),
                job_id=job_id,
                draft_request_id=draft_request_id,
                settings=self._settings,
                session=session,
            )
            await repo.enqueue_outbox(
                session,
                envelope=outbox,
                exchange=EVENTS_EXCHANGE,
                routing_key=TYPE_DRAFT_GENERATED,
            )
            await repo.set_inbox_result(session, message_id=message_id, result_ref=str(run_id))
        await self._emit_progress(envelope, 100, "generation finished")
        return f"generation_run:{run_id}"

    # ------------------------------------------------------------ validation
    async def handle_validation(self, envelope: dict[str, Any]) -> str:
        tenant_id = self._tenant(envelope)
        message_id = uuid.UUID(str(envelope["message_id"]))
        payload = envelope.get("payload") or {}
        try:
            validate_payload(TYPE_VALIDATION_REQUESTED, payload)
        except ContractError as exc:
            raise PermanentCommandError("invalid_payload", str(exc)) from exc

        validation_request_id = uuid.UUID(str(payload["validation_request_id"]))
        job_id = self._optional_uuid(envelope.get("job_id"))
        await self._emit_progress(envelope, 5, "validation started")

        result = await validate_draft(
            tenant_id=tenant_id, payload=payload, settings=self._settings
        )
        event_payload: dict[str, Any] = {
            "validation_request_id": str(validation_request_id),
            "status": str(result["status"]),
            "findings": list(result["findings"]),
            "rules_version": str(result.get("rules_version") or self._settings.validation_rules_version),
        }
        try:
            validate_payload(TYPE_VALIDATION_COMPLETED, event_payload)
        except ContractError as exc:
            raise PermanentCommandError("event_contract_violation", str(exc)) from exc

        outbox = build_envelope(
            TYPE_VALIDATION_COMPLETED,
            event_payload,
            tenant_id=tenant_id,
            project_id=self._optional_uuid(envelope.get("project_id")),
            project_revision=envelope.get("project_revision"),
            job_id=job_id,
            correlation_id=self._optional_uuid(envelope.get("correlation_id")),
            causation_id=message_id,
        )

        async with tenant_session(tenant_id, self._settings) as session:
            fresh = await repo.register_inbox(
                session, message_id=message_id, consumer=self._settings.consumer_name
            )
            if not fresh:
                return "duplicate"
            run_id = await persist_validation(
                tenant_id=tenant_id,
                result=result,
                project_id=self._optional_uuid(envelope.get("project_id")),
                job_id=job_id,
                validation_request_id=validation_request_id,
                settings=self._settings,
                session=session,
            )
            await repo.enqueue_outbox(
                session,
                envelope=outbox,
                exchange=EVENTS_EXCHANGE,
                routing_key=TYPE_VALIDATION_COMPLETED,
            )
            await repo.set_inbox_result(session, message_id=message_id, result_ref=str(run_id))
        await self._emit_progress(envelope, 100, "validation finished")
        return f"validation_run:{run_id}"


async def already_processed(message_id: uuid.UUID, settings: Settings) -> bool:
    """Быстрая проверка дедупликации до тяжёлой работы."""
    try:
        async with raw_session(settings) as session:
            return await repo.inbox_seen(session, message_id)
    except Exception:  # noqa: BLE001 - при недоступной БД работа всё равно не начнётся
        return False


__all__ = [
    "CommandHandlers",
    "PermanentCommandError",
    "RetryableCommandError",
    "already_processed",
]
