"""In-memory реализации инфраструктуры для unit-тестов.

Тесты сервиса не требуют PostgreSQL/S3/RabbitMQ: они проверяют прикладную
логику (гейт final, идемпотентность, рендеринг, события). Интеграционные тесты
с реальными контейнерами — в ``tests/integration/report_*``.
"""

from __future__ import annotations

import uuid
from dataclasses import replace
from datetime import datetime, timezone

from app.domain import (
    ArtifactRecord,
    NewRun,
    OutboxEvent,
    OutboxMessage,
    RunRecord,
    TemplateRecord,
)
from app.rendering import RenderError


class FakeRepository:
    """Репозиторий в памяти с теми же гарантиями уникальности."""

    def __init__(self, templates: list[TemplateRecord] | None = None) -> None:
        self.templates: list[TemplateRecord] = list(templates or [])
        self.runs: dict[uuid.UUID, RunRecord] = {}
        self.artifacts: dict[uuid.UUID, list[ArtifactRecord]] = {}
        self.events: list[OutboxEvent] = []
        self.published: list[uuid.UUID] = []
        self.inbox: set[uuid.UUID] = set()
        self.calls = {"create_run": 0, "complete_run": 0, "fail_run": 0, "claim_run": 0}

    # --- шаблоны ---------------------------------------------------------

    def list_templates(self, tenant_id: uuid.UUID, kind: str | None = None) -> list[TemplateRecord]:
        return [
            template
            for template in self.templates
            if (template.tenant_id == tenant_id or template.scope == "system")
            and (kind is None or template.kind == kind)
        ]

    def resolve_template(self, tenant_id: uuid.UUID, code: str) -> TemplateRecord | None:
        candidates = [
            template
            for template in self.templates
            if template.code == code
            and (template.tenant_id == tenant_id or template.scope == "system")
        ]
        candidates.sort(key=lambda item: 0 if item.tenant_id == tenant_id else 1)
        return candidates[0] if candidates else None

    def get_template_version(
        self, tenant_id: uuid.UUID, version_id: uuid.UUID
    ) -> TemplateRecord | None:
        for template in self.templates:
            if template.version_id == version_id and (
                template.tenant_id == tenant_id or template.scope == "system"
            ):
                return template
        return None

    # --- запуски ---------------------------------------------------------

    def _find_existing(self, new_run: NewRun) -> RunRecord | None:
        for run in self.runs.values():
            if run.tenant_id != new_run.tenant_id:
                continue
            if new_run.idempotency_key and run.idempotency_key == new_run.idempotency_key:
                return run
            if (
                new_run.report_request_id
                and run.report_request_id == new_run.report_request_id
            ):
                return run
        return None

    def create_run(self, new_run: NewRun, events) -> tuple[RunRecord, bool]:
        self.calls["create_run"] += 1
        existing = self._find_existing(new_run)
        if existing is not None:
            return existing, False
        run = RunRecord(
            id=new_run.id,
            tenant_id=new_run.tenant_id,
            project_id=new_run.project_id,
            revision=new_run.revision,
            status="queued",
            stage=new_run.stage,
            formats=new_run.formats,
            template_code=new_run.template_code,
            template_version=new_run.template_version,
            template_version_id=new_run.template_version_id,
            input_hash=new_run.input_hash,
            snapshot=new_run.snapshot,
            warnings=list(new_run.warnings),
            job_id=new_run.job_id,
            report_request_id=new_run.report_request_id,
            idempotency_key=new_run.idempotency_key,
            created_by=new_run.created_by,
            created_at=datetime.now(timezone.utc),
        )
        self.runs[run.id] = run
        self._append_events(new_run.tenant_id, events)
        return run, True

    def get_run(self, tenant_id: uuid.UUID, run_id: uuid.UUID) -> RunRecord | None:
        run = self.runs.get(run_id)
        if run is None or run.tenant_id != tenant_id:
            return None
        return run

    def get_run_by_idempotency(self, tenant_id: uuid.UUID, key: str) -> RunRecord | None:
        for run in self.runs.values():
            if run.tenant_id == tenant_id and run.idempotency_key == key:
                return run
        return None

    def get_run_by_request(
        self, tenant_id: uuid.UUID, report_request_id: uuid.UUID
    ) -> RunRecord | None:
        for run in self.runs.values():
            if run.tenant_id == tenant_id and run.report_request_id == report_request_id:
                return run
        return None

    def claim_run(
        self, tenant_id: uuid.UUID, run_id: uuid.UUID, stale_after_seconds: int = 600
    ) -> tuple[RunRecord | None, str]:
        self.calls["claim_run"] += 1
        run = self.get_run(tenant_id, run_id)
        if run is None:
            return None, "missing"
        if run.status == "ready":
            return run, "ready"
        if run.status in {"queued", "failed"}:
            updated = replace(run, status="rendering", error_code=None, error_detail=None)
            self.runs[run_id] = updated
            return updated, "claimed"
        return run, "rendering"

    def complete_run(
        self,
        tenant_id: uuid.UUID,
        run_id: uuid.UUID,
        artifacts,
        events,
        warnings,
    ) -> RunRecord:
        self.calls["complete_run"] += 1
        run = self.get_run(tenant_id, run_id)
        assert run is not None, "run not found"
        bucket = self.artifacts.setdefault(run_id, [])
        existing = {artifact.format for artifact in bucket}
        for item in artifacts:
            if item.format in existing:
                continue
            bucket.append(
                ArtifactRecord(
                    id=uuid.uuid4(),
                    report_run_id=run_id,
                    tenant_id=tenant_id,
                    project_id=run.project_id,
                    revision=run.revision,
                    format=item.format,
                    mime=item.mime,
                    s3_key=item.s3_key,
                    sha256=item.sha256,
                    size_bytes=item.size_bytes,
                    status=item.status,
                    created_at=datetime.now(timezone.utc),
                )
            )
        updated = replace(
            run,
            status="ready",
            warnings=list(warnings),
            error_code=None,
            error_detail=None,
            finished_at=datetime.now(timezone.utc),
        )
        self.runs[run_id] = updated
        self._append_events(tenant_id, events)
        return updated

    def fail_run(
        self,
        tenant_id: uuid.UUID,
        run_id: uuid.UUID,
        error_code: str,
        error_detail: str,
        events,
    ) -> RunRecord | None:
        self.calls["fail_run"] += 1
        run = self.get_run(tenant_id, run_id)
        if run is None:
            return None
        if run.status == "ready":
            return run
        updated = replace(
            run,
            status="failed",
            error_code=error_code,
            error_detail=error_detail[:2000],
            finished_at=datetime.now(timezone.utc),
        )
        self.runs[run_id] = updated
        self._append_events(tenant_id, events)
        return updated

    def reset_run_for_retry(self, tenant_id: uuid.UUID, run_id: uuid.UUID, detail: str) -> None:
        run = self.get_run(tenant_id, run_id)
        if run is None or run.status != "rendering":
            return
        self.runs[run_id] = replace(
            run, status="queued", error_code="retry_scheduled", error_detail=detail[:2000]
        )

    # --- артефакты -------------------------------------------------------

    def list_artifacts(self, tenant_id: uuid.UUID, run_id: uuid.UUID) -> list[ArtifactRecord]:
        if self.get_run(tenant_id, run_id) is None:
            return []
        return list(self.artifacts.get(run_id, []))

    def get_artifact(
        self, tenant_id: uuid.UUID, run_id: uuid.UUID, artifact_format: str
    ) -> ArtifactRecord | None:
        for artifact in self.list_artifacts(tenant_id, run_id):
            if artifact.format == artifact_format:
                return artifact
        return None

    # --- outbox / inbox --------------------------------------------------

    def _append_events(self, tenant_id: uuid.UUID, events) -> None:
        for event in events:
            self.events.append(
                OutboxEvent(
                    id=uuid.UUID(str(event.envelope["message_id"])),
                    exchange=event.exchange,
                    routing_key=event.routing_key,
                    envelope=event.envelope,
                    attempts=0,
                )
            )

    def pending_events(self, limit: int = 50) -> list[OutboxEvent]:
        return [event for event in self.events if event.id not in self.published][:limit]

    def mark_event_published(self, event_id: uuid.UUID) -> None:
        self.published.append(event_id)

    def mark_event_failed(self, event_id: uuid.UUID, error: str) -> None:
        self.events = [
            replace(event, attempts=event.attempts + 1)
            if event.id == event_id
            else event
            for event in self.events
        ]

    def enqueue_event(self, tenant_id: uuid.UUID, event: OutboxMessage) -> None:
        self._append_events(tenant_id, [event])

    def message_seen(self, message_id: uuid.UUID) -> bool:
        return message_id in self.inbox

    def mark_message_seen(self, message_id: uuid.UUID, consumer: str) -> None:
        self.inbox.add(message_id)


class FakeStorage:
    """S3-подобное хранилище в памяти."""

    def __init__(self) -> None:
        self.objects: dict[str, tuple[bytes, str]] = {}
        self.puts = 0
        self.fail_put = False

    def put_bytes(self, key: str, data: bytes, content_type: str) -> None:
        from app.storage import StorageError

        if self.fail_put:
            raise StorageError("storage_put_failed", "тестовый отказ хранилища")
        self.puts += 1
        self.objects[key] = (data, content_type)

    def get_bytes(self, key: str) -> bytes:
        from app.storage import StorageError

        if key not in self.objects:
            raise StorageError("storage_get_failed", f"объект {key} отсутствует")
        return self.objects[key][0]

    def open_stream(self, key: str):
        data = self.get_bytes(key)
        for start in range(0, len(data), 4096):
            yield data[start : start + 4096]

    def healthcheck(self) -> tuple[bool, str]:
        return True, "fake"


class UnavailablePdfConverter:
    """Конвертер, которого «нет»: проверяет честную деградацию без фиктивного PDF."""

    def available(self) -> tuple[bool, str]:
        return False, "LibreOffice отсутствует в тестовом окружении"

    def convert(self, docx_bytes: bytes) -> bytes:
        raise RenderError(
            "renderer_unavailable",
            "LibreOffice (soffice) недоступен: PDF не сформирован",
            retryable=True,
        )
