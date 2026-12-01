"""Оркестрация формирования отчёта.

Сервис принимает только снимок, не обращается в чужие БД и не изменяет
результат оценки. Изменение состояния run и запись событий выполняются в одной
транзакции репозитория (outbox), рендеринг идемпотентен: уникальность
``report_run_id + format`` и статус ``ready`` исключают дубли.
"""

from __future__ import annotations

import logging
import time
import uuid
from datetime import datetime, timezone
from typing import Callable, Sequence

from app.config import BUILTIN_TEMPLATE_CODE, SYSTEM_TENANT_ID, Settings
from app.domain import (
    ARTIFACT_FORMATS,
    SUPPORTED_MIME,
    ArtifactRecord,
    CreateReportCommand,
    JobError,
    NewArtifact,
    NewRun,
    RunRecord,
    TemplateRecord,
)
from app.events import (
    job_failed_message,
    report_result_message,
    render_requested_message,
)
from app.observability import ARTIFACT_BYTES, RENDERS, RENDER_SECONDS, SERVICE_ERRORS
from app.problem import (
    ProblemError,
    bad_request,
    conflict,
    not_found,
    unprocessable,
    unavailable,
)
from app.rendering import RenderError
from app.rendering.common import RenderContext, RenderMeta, build_context
from app.rendering.docx_renderer import render_docx
from app.rendering.pdf import PdfConverter
from app.rendering.xlsx_renderer import render_xlsx
from app.snapshot import (
    Snapshot,
    assert_stage_allowed,
    compute_input_hash,
    validate_snapshot,
)
from app.storage import StorageError, artifact_key, sha256_hex

logger = logging.getLogger("app.service")

BUILTIN_TEMPLATE_ID = uuid.UUID("00000000-0000-0000-0000-0000000000aa")


class ReportService:
    """Прикладной сервис Report Service."""

    def __init__(
        self,
        *,
        repository,
        storage,
        converter: PdfConverter,
        settings: Settings,
        clock: Callable[[], datetime] | None = None,
        id_factory: Callable[[], uuid.UUID] | None = None,
    ) -> None:
        self._repository = repository
        self._storage = storage
        self._converter = converter
        self._settings = settings
        self._clock = clock or (lambda: datetime.now(timezone.utc))
        self._new_id = id_factory or uuid.uuid4

    # --- шаблоны ---------------------------------------------------------

    def list_templates(self, tenant_id: uuid.UUID, kind: str | None = None) -> list[TemplateRecord]:
        if kind is not None and kind not in {"docx", "xlsx"}:
            raise unprocessable(
                "kind_invalid",
                "kind должен быть docx или xlsx",
                [{"field": "kind", "code": "invalid_enum", "message": "docx|xlsx"}],
            )
        templates = list(self._repository.list_templates(tenant_id, kind))
        if kind in (None, "docx") and not any(
            template.code == BUILTIN_TEMPLATE_CODE and template.scope == "system"
            for template in templates
        ):
            templates.append(self._builtin_template(tenant_id))
        return templates

    @staticmethod
    def _builtin_template(tenant_id: uuid.UUID) -> TemplateRecord:
        return TemplateRecord(
            id=BUILTIN_TEMPLATE_ID,
            tenant_id=uuid.UUID(SYSTEM_TENANT_ID),
            scope="system",
            code=BUILTIN_TEMPLATE_CODE,
            name="Встроенный нейтральный шаблон отчёта (требует проверки)",
            kind="docx",
            status="active",
            version_id=None,
            version=1,
            version_status="requires_review",
            sha256=None,
            s3_key="builtin:neutral",
        )

    def _resolve_template(
        self, tenant_id: uuid.UUID, code: str | None
    ) -> tuple[TemplateRecord, list[str]]:
        warnings: list[str] = []
        if code:
            record = self._repository.resolve_template(tenant_id, code)
            if record is not None and record.version_id is not None:
                if record.version_status == "requires_review":
                    warnings.append("template_requires_review")
                return record, warnings
            warnings.append(f"template_not_found:{code}")
        fallback = self._repository.resolve_template(tenant_id, BUILTIN_TEMPLATE_CODE)
        if fallback is not None and fallback.version_id is not None:
            if fallback.version_status == "requires_review":
                warnings.append("template_requires_review")
            if code:
                warnings.append("neutral_template_used")
            return fallback, warnings
        warnings.append("neutral_template_used")
        return self._builtin_template(tenant_id), warnings

    # --- создание запуска ------------------------------------------------

    def create_report(
        self,
        tenant_id: uuid.UUID,
        actor_id: uuid.UUID | None,
        command: CreateReportCommand,
    ) -> tuple[RunRecord, bool]:
        formats = self._normalize_formats(command.formats)
        if command.revision < 1:
            raise unprocessable("revision_invalid", "revision должен быть >= 1")
        snapshot = validate_snapshot(command.snapshot)
        if snapshot.project.revision != command.revision:
            raise unprocessable(
                "revision_mismatch",
                "ревизия запроса не совпадает с ревизией снимка",
                [
                    {
                        "field": "revision",
                        "code": "mismatch",
                        "message": f"command.revision={command.revision}, "
                        f"snapshot.project.revision={snapshot.project.revision}",
                    }
                ],
            )
        if command.project_id != snapshot.project.id:
            raise unprocessable(
                "project_mismatch",
                "project_id запроса не совпадает с проектом в снимке",
            )
        warnings = assert_stage_allowed(snapshot, command.stage)
        template, template_warnings = self._resolve_template(tenant_id, command.template_code)
        warnings.extend(template_warnings)
        if template.is_builtin:
            warnings.append("neutral_template_requires_review")

        input_hash = compute_input_hash(command.snapshot)
        run_id = self._new_id()
        created_at = self._clock()
        provisional = RunRecord(
            id=run_id,
            tenant_id=tenant_id,
            project_id=command.project_id,
            revision=command.revision,
            status="queued",
            stage=command.stage,  # type: ignore[arg-type]
            formats=formats,
            template_code=template.code,
            template_version=template.version,
            template_version_id=template.version_id,
            input_hash=input_hash,
            snapshot=command.snapshot,
            warnings=list(dict.fromkeys(warnings)),
            job_id=command.job_id,
            report_request_id=command.report_request_id,
            idempotency_key=command.idempotency_key,
            created_by=actor_id,
            created_at=created_at,
        )
        new_run = NewRun(
            id=run_id,
            tenant_id=tenant_id,
            project_id=command.project_id,
            revision=command.revision,
            stage=command.stage,  # type: ignore[arg-type]
            formats=formats,
            template_code=template.code,
            template_version=template.version,
            template_version_id=template.version_id,
            input_hash=input_hash,
            snapshot=command.snapshot,
            job_id=command.job_id,
            report_request_id=command.report_request_id,
            idempotency_key=command.idempotency_key,
            created_by=actor_id,
            warnings=list(dict.fromkeys(warnings)),
        )
        record, created = self._repository.create_run(new_run, [render_requested_message(provisional)])
        logger.info(
            "report run %s",
            "created" if created else "replayed",
            extra={
                "event": "report_run_created" if created else "report_run_replayed",
                "report_id": str(record.id),
                "tenant_id": str(tenant_id),
                "project_id": str(command.project_id),
                "stage": command.stage,
            },
        )
        return record, created

    # --- чтение ----------------------------------------------------------

    def get_report(
        self, tenant_id: uuid.UUID, report_id: uuid.UUID
    ) -> tuple[RunRecord, list[ArtifactRecord]]:
        run = self._repository.get_run(tenant_id, report_id)
        if run is None:
            # Core обращается по report_request_id из своего контракта: если
            # запись не найдена по внутреннему id, ищем по идентификатору запроса.
            run = self._repository.get_run_by_request(tenant_id, report_id)
        if run is None:
            raise not_found("report_not_found", f"отчёт {report_id} не найден")
        return run, self._repository.list_artifacts(tenant_id, run.id)

    def open_artifact(
        self, tenant_id: uuid.UUID, report_id: uuid.UUID, artifact_format: str
    ) -> tuple[RunRecord, ArtifactRecord, object]:
        if artifact_format not in ARTIFACT_FORMATS:
            raise unprocessable(
                "format_invalid",
                "format должен быть docx, pdf или xlsx",
                [{"field": "format", "code": "invalid_enum", "message": "docx|pdf|xlsx"}],
            )
        run, artifacts = self.get_report(tenant_id, report_id)
        artifact = next((item for item in artifacts if item.format == artifact_format), None)
        if artifact is None:
            if run.status == "failed":
                raise conflict(
                    "report_failed",
                    f"отчёт завершился ошибкой {run.error_code or 'unknown'}; артефакт недоступен",
                )
            if run.status in {"queued", "rendering"}:
                raise not_found(
                    "artifact_not_ready",
                    f"артефакт {artifact_format} ещё не сформирован (статус {run.status})",
                )
            raise not_found("artifact_not_found", f"артефакт {artifact_format} не найден")
        try:
            stream = self._storage.open_stream(artifact.s3_key)
        except StorageError as exc:
            raise unavailable("storage_unavailable", exc.detail) from exc
        return run, artifact, stream

    # --- рендеринг -------------------------------------------------------

    def render(self, tenant_id: uuid.UUID, report_id: uuid.UUID) -> tuple[RunRecord, list[ArtifactRecord]]:
        run, state = self._repository.claim_run(
            tenant_id, report_id, self._settings.stale_render_seconds
        )
        if state == "missing" or run is None:
            raise not_found("report_not_found", f"отчёт {report_id} не найден")
        if state == "ready":
            return self.get_report(tenant_id, report_id)
        if state == "rendering":
            raise conflict("render_in_progress", "отчёт уже формируется другим воркером")

        try:
            snapshot = self._parse_snapshot(run)
            gate_warnings = assert_stage_allowed(snapshot, run.stage)
            template_bytes, template_record, template_warnings = self._load_template(run)
            meta = self._render_meta(run, snapshot, template_record)
            warnings = list(
                dict.fromkeys(
                    [*run.warnings, *gate_warnings, *template_warnings]
                )
            )
            context = build_context(snapshot, meta, warnings)
            artifacts = self._render_artifacts(run, context, template_bytes)
            event = report_result_message(run, artifacts, warnings)
            updated = self._repository.complete_run(
                tenant_id, report_id, artifacts, [event], warnings
            )
            logger.info(
                "report rendered",
                extra={
                    "event": "report_rendered",
                    "report_id": str(report_id),
                    "stage": run.stage,
                },
            )
            return updated, self._repository.list_artifacts(tenant_id, report_id)
        except (RenderError, ProblemError, StorageError) as exc:
            code = getattr(exc, "code", "render_failed")
            detail = getattr(exc, "detail", str(exc))
            retryable = getattr(exc, "retryable", False)
            if not self._fail(run, code, detail, retryable=retryable):
                # Параллельный воркер успел завершить рендер: это не ошибка.
                return self.get_report(tenant_id, report_id)
            raise JobError(
                code,
                detail,
                retryable=retryable,
                tenant_id=run.tenant_id,
                run_id=run.id,
            ) from exc
        except Exception as exc:  # pragma: no cover - непредвиденная ошибка
            logger.exception("render failed unexpectedly", extra={"event": "render_error"})
            if not self._fail(run, "render_failed", str(exc)[:500], retryable=False):
                return self.get_report(tenant_id, report_id)
            raise JobError(
                "render_failed",
                str(exc)[:500],
                retryable=False,
                tenant_id=run.tenant_id,
                run_id=run.id,
            ) from exc

    def _render_artifacts(
        self,
        run: RunRecord,
        context: RenderContext,
        template_bytes: bytes | None,
    ) -> list[NewArtifact]:
        artifacts: list[NewArtifact] = []
        docx_bytes: bytes | None = None
        status = "final" if run.stage == "final" else "draft"
        for artifact_format in run.formats:
            started = time.perf_counter()
            try:
                if artifact_format == "docx":
                    docx_bytes = render_docx(context, template_bytes)
                    data = docx_bytes
                elif artifact_format == "pdf":
                    if docx_bytes is None:
                        docx_bytes = render_docx(context, template_bytes)
                    data = self._converter.convert(docx_bytes)
                elif artifact_format == "xlsx":
                    data = render_xlsx(context)
                else:  # pragma: no cover - отфильтровано ранее
                    raise RenderError("format_unsupported", f"формат {artifact_format} не поддержан")
            except RenderError as exc:
                RENDERS.labels(artifact_format, run.stage, "error").inc()
                SERVICE_ERRORS.labels(exc.code).inc()
                raise
            if not data:
                RENDERS.labels(artifact_format, run.stage, "error").inc()
                raise RenderError("render_empty_output", f"пустой результат рендеринга {artifact_format}")
            mime = SUPPORTED_MIME[artifact_format]
            checksum = sha256_hex(data)
            key = artifact_key(
                run.tenant_id, run.project_id, run.revision, run.id, artifact_format
            )
            try:
                self._storage.put_bytes(key, data, mime)
            except StorageError as exc:
                RENDERS.labels(artifact_format, run.stage, "error").inc()
                SERVICE_ERRORS.labels(exc.code).inc()
                raise RenderError(exc.code, exc.detail, retryable=True) from exc
            artifacts.append(
                NewArtifact(
                    format=artifact_format,
                    mime=mime,
                    s3_key=key,
                    sha256=checksum,
                    size_bytes=len(data),
                    status=status,
                )
            )
            RENDERS.labels(artifact_format, run.stage, "ok").inc()
            RENDER_SECONDS.labels(artifact_format, run.stage).observe(
                time.perf_counter() - started
            )
            ARTIFACT_BYTES.labels(artifact_format).observe(len(data))
        return artifacts

    def _parse_snapshot(self, run: RunRecord) -> Snapshot:
        try:
            return Snapshot.model_validate(run.snapshot)
        except Exception as exc:
            raise RenderError("snapshot_invalid", "сохранённый снимок не прошёл валидацию") from exc

    def _load_template(
        self, run: RunRecord
    ) -> tuple[bytes | None, TemplateRecord | None, list[str]]:
        warnings: list[str] = []
        if run.template_version_id is None:
            return None, None, warnings
        record = self._repository.get_template_version(run.tenant_id, run.template_version_id)
        if record is None:
            warnings.append("template_version_missing_fallback")
            return None, None, warnings
        if record.is_builtin or not record.s3_key:
            return None, record, warnings
        try:
            data = self._storage.get_bytes(record.s3_key)
        except StorageError as exc:
            raise RenderError(exc.code, exc.detail, retryable=True) from exc
        if record.sha256 and sha256_hex(data) != record.sha256:
            raise RenderError(
                "template_checksum_mismatch",
                f"SHA-256 шаблона {record.code} v{record.version} не совпал",
            )
        if record.version_status == "requires_review":
            warnings.append("template_requires_review")
        return data, record, warnings

    def _render_meta(
        self, run: RunRecord, snapshot: Snapshot, template: TemplateRecord | None
    ) -> RenderMeta:
        report = snapshot.report
        version = report.version if report else str(run.revision)
        prepared_at = report.prepared_at if report else (run.created_at or self._clock())
        responsible = None
        if report is not None:
            responsible = report.responsible or report.prepared_by
        responsible = responsible or snapshot.project.assignee
        template_code = (template.code if template else run.template_code) or BUILTIN_TEMPLATE_CODE
        template_version = template.version if template else run.template_version
        template_status = template.version_status if template else "requires_review"
        template_is_builtin = template is None or template.is_builtin
        return RenderMeta(
            report_id=run.id,
            tenant_id=run.tenant_id,
            project_id=run.project_id,
            revision=run.revision,
            stage=run.stage,
            report_version=str(version),
            prepared_at=prepared_at,
            responsible=responsible,
            template_code=template_code,
            template_version=template_version,
            template_status=template_status,
            template_is_builtin=template_is_builtin,
            input_hash=run.input_hash,
            generated_at=self._clock(),
        )

    def _fail(self, run: RunRecord, code: str, detail: str, *, retryable: bool) -> bool:
        """Зафиксировать ошибку. False — run уже успешно завершён другим воркером."""

        job_id = run.job_id or run.report_request_id or run.id
        message = job_failed_message(
            tenant_id=run.tenant_id,
            job_id=job_id,
            code=code,
            detail=detail,
            retryable=retryable,
            project_id=run.project_id,
            revision=run.revision,
        )
        failed: RunRecord | None = None
        try:
            failed = self._repository.fail_run(run.tenant_id, run.id, code, detail, [message])
        except Exception:  # pragma: no cover - БД деградировала
            logger.exception("failed to persist report run failure", extra={"error_code": code})
        if failed is not None and failed.status == "ready":
            logger.warning(
                "render failure ignored: run already ready",
                extra={"event": "late_failure_ignored", "report_id": str(run.id)},
            )
            return False
        SERVICE_ERRORS.labels(code).inc()
        return True

    # --- обработка очереди -----------------------------------------------

    def handle_command(self, envelope: dict) -> None:
        tenant_id = uuid.UUID(str(envelope["tenant_id"]))
        payload = envelope["payload"]
        run = self._find_command_run(tenant_id, payload)
        if run is None:
            run = self._create_from_command(tenant_id, envelope)
        if run.status == "ready":
            return
        try:
            self.render(tenant_id, run.id)
        except ProblemError as exc:
            if exc.code == "render_in_progress":
                logger.info(
                    "report is being rendered by another worker",
                    extra={"event": "render_in_progress", "report_id": str(run.id)},
                )
                return
            raise JobError(
                exc.code,
                exc.detail,
                retryable=False,
                tenant_id=tenant_id,
                run_id=run.id,
            ) from exc

    def _find_command_run(self, tenant_id: uuid.UUID, payload: dict) -> RunRecord | None:
        raw_run_id = payload.get("report_run_id")
        if raw_run_id:
            try:
                return self._repository.get_run(tenant_id, uuid.UUID(str(raw_run_id)))
            except ValueError as exc:
                raise JobError("command_invalid", "report_run_id должен быть UUID", tenant_id=tenant_id) from exc
        raw_request_id = payload.get("report_request_id")
        if raw_request_id:
            try:
                return self._repository.get_run_by_request(
                    tenant_id, uuid.UUID(str(raw_request_id))
                )
            except ValueError as exc:
                raise JobError(
                    "command_invalid", "report_request_id должен быть UUID", tenant_id=tenant_id
                ) from exc
        return None

    def _create_from_command(self, tenant_id: uuid.UUID, envelope: dict) -> RunRecord:
        payload = envelope["payload"]
        snapshot_payload = payload.get("payload")
        if not isinstance(snapshot_payload, dict):
            raise JobError(
                "missing_snapshot",
                "команда report.requested.v1 не содержит снимок, а запуск не найден",
                tenant_id=tenant_id,
            )
        formats = payload.get("format_list")
        if not isinstance(formats, list) or not formats:
            raise JobError("command_invalid", "format_list обязателен", tenant_id=tenant_id)
        try:
            project_id = uuid.UUID(str(envelope["project_id"]))
            revision = int(envelope["project_revision"])
            job_id = uuid.UUID(str(envelope["job_id"])) if envelope.get("job_id") else None
            request_id = (
                uuid.UUID(str(payload["report_request_id"]))
                if payload.get("report_request_id")
                else None
            )
            actor_id = uuid.UUID(str(envelope["actor_id"])) if envelope.get("actor_id") else None
        except (KeyError, ValueError, TypeError) as exc:
            raise JobError("command_invalid", "некорректные поля команды", tenant_id=tenant_id) from exc
        command = CreateReportCommand(
            project_id=project_id,
            revision=revision,
            stage=str(payload.get("artifact_stage") or "draft"),
            formats=tuple(str(item) for item in formats),
            template_code=payload.get("template_code"),
            snapshot=snapshot_payload,
            job_id=job_id,
            report_request_id=request_id,
            idempotency_key=payload.get("idempotency_key") or envelope.get("idempotency_key"),
        )
        try:
            run, _ = self.create_report(tenant_id, actor_id, command)
        except ProblemError as exc:
            raise JobError(
                exc.code,
                exc.detail,
                retryable=False,
                tenant_id=tenant_id,
            ) from exc
        return run

    def defer_command(self, envelope: dict, exc: JobError) -> None:
        tenant_id = exc.tenant_id or uuid.UUID(str(envelope["tenant_id"]))
        run_id = exc.run_id or self._payload_run_id(envelope)
        if run_id is None:
            return
        try:
            self._repository.reset_run_for_retry(tenant_id, run_id, exc.detail)
        except Exception:  # pragma: no cover
            logger.exception("failed to reset run for retry")
        logger.warning(
            "report render deferred for retry",
            extra={"event": "render_retry", "report_id": str(run_id), "error_code": exc.code},
        )

    def fail_command(self, envelope: dict, exc: JobError) -> None:
        tenant_id = exc.tenant_id or uuid.UUID(str(envelope["tenant_id"]))
        run_id = exc.run_id or self._payload_run_id(envelope)
        if run_id is not None:
            existing = self._repository.get_run(tenant_id, run_id)
            if existing is not None and existing.status == "failed" and existing.error_code == exc.code:
                # Ошибка уже зафиксирована (например, в render); повторно job.failed
                # не публикуем, чтобы не множить уведомления об одном сбое.
                logger.info(
                    "failure already recorded, skipping duplicate job.failed",
                    extra={"event": "failure_already_recorded", "report_id": str(run_id)},
                )
                return
        job_id_raw = (
            envelope.get("job_id")
            or envelope["payload"].get("report_request_id")
            or run_id
        )
        if not job_id_raw:
            logger.error(
                "cannot publish job.failed without job id",
                extra={"error_code": exc.code, "event": "job_failed_missing_id"},
            )
            return
        try:
            job_id = uuid.UUID(str(job_id_raw))
            project_id = uuid.UUID(str(envelope["project_id"])) if envelope.get("project_id") else None
        except ValueError:  # pragma: no cover
            logger.error("cannot publish job.failed: invalid ids", extra={"error_code": exc.code})
            return
        message = job_failed_message(
            tenant_id=tenant_id,
            job_id=job_id,
            code=exc.code,
            detail=exc.detail,
            retryable=exc.retryable,
            project_id=project_id,
            revision=envelope.get("project_revision"),
        )
        if run_id is not None:
            self._repository.fail_run(tenant_id, run_id, exc.code, exc.detail, [message])
        else:
            self._repository.enqueue_event(tenant_id, message)
        SERVICE_ERRORS.labels(exc.code).inc()
        logger.error(
            "report command failed",
            extra={"event": "command_failed", "error_code": exc.code, "report_id": str(run_id)},
        )

    def _payload_run_id(self, envelope: dict) -> uuid.UUID | None:
        raw = envelope.get("payload", {}).get("report_run_id")
        if not raw:
            return None
        try:
            return uuid.UUID(str(raw))
        except ValueError:
            return None

    def message_seen(self, message_id: uuid.UUID) -> bool:
        return self._repository.message_seen(message_id)

    def mark_message_seen(self, message_id: uuid.UUID) -> None:
        self._repository.mark_message_seen(message_id, "report.commands")

    # --- утилиты ---------------------------------------------------------

    @staticmethod
    def _normalize_formats(formats: Sequence[str]) -> tuple[str, ...]:
        ordered: list[str] = []
        for raw in formats:
            value = str(raw).strip().lower()
            if value not in ARTIFACT_FORMATS:
                raise unprocessable(
                    "formats_invalid",
                    "format_list должен содержать docx, pdf и/или xlsx",
                    [
                        {
                            "field": "format_list",
                            "code": "invalid_enum",
                            "message": f"неподдерживаемый формат {raw!r}",
                        }
                    ],
                )
            if value not in ordered:
                ordered.append(value)
        if not ordered:
            raise bad_request("formats_required", "format_list не может быть пустым")
        return tuple(ordered)
