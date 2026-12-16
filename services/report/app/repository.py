"""Репозиторий Report Service (SQLAlchemy 2.x, PostgreSQL, RLS).

Все операции с tenant-owned таблицами выполняются внутри транзакции с
``app.tenant_id``. Изменение состояния run и запись события в outbox выполняются
в одной транзакции — публикация событий идёт только через relay.
"""

from __future__ import annotations

import logging
import uuid
from collections.abc import Sequence
from datetime import datetime, timedelta, timezone
from typing import Any

from sqlalchemy import and_, case, func, or_, select, update
from sqlalchemy.dialects.postgresql import insert as pg_insert
from sqlalchemy.exc import IntegrityError
from sqlalchemy.orm import Session, sessionmaker

from app.db import tenant_session
from app.domain import (
    ArtifactRecord,
    NewArtifact,
    NewRun,
    OutboxEvent,
    OutboxMessage,
    RunRecord,
    TemplateRecord,
)
from app.models import Artifact, InboxMessage, OutboxMessageModel, ReportRun, Template, TemplateVersion

logger = logging.getLogger("app.repository")


class SqlRepository:
    """Доступ к ``ocenka_report``."""

    def __init__(self, session_factory: sessionmaker[Session]) -> None:
        self._session_factory = session_factory

    # --- шаблоны ---------------------------------------------------------

    def list_templates(self, tenant_id: uuid.UUID, kind: str | None = None) -> list[TemplateRecord]:
        with tenant_session(self._session_factory, tenant_id) as session:
            stmt = (
                select(Template)
                .where(
                    or_(Template.tenant_id == tenant_id, Template.scope == "system"),
                    Template.status != "archived",
                )
                .order_by(Template.scope, Template.code)
            )
            if kind:
                stmt = stmt.where(Template.kind == kind)
            templates = list(session.scalars(stmt))
            return [self._with_latest_version(session, template) for template in templates]

    def resolve_template(self, tenant_id: uuid.UUID, code: str) -> TemplateRecord | None:
        with tenant_session(self._session_factory, tenant_id) as session:
            stmt = (
                select(Template)
                .where(
                    Template.code == code,
                    Template.status != "archived",
                    or_(Template.tenant_id == tenant_id, Template.scope == "system"),
                )
                .order_by(case((Template.tenant_id == tenant_id, 0), else_=1))
                .limit(1)
            )
            template = session.scalars(stmt).first()
            if template is None:
                return None
            return self._with_latest_version(session, template)

    def get_template_version(self, tenant_id: uuid.UUID, version_id: uuid.UUID) -> TemplateRecord | None:
        with tenant_session(self._session_factory, tenant_id) as session:
            version = session.get(TemplateVersion, version_id)
            if version is None:
                return None
            template = session.get(Template, version.template_id)
            if template is None:
                return None
            if template.tenant_id != tenant_id and template.scope != "system":
                return None
            return _template_record(template, version)

    @staticmethod
    def _with_latest_version(session: Session, template: Template) -> TemplateRecord:
        stmt = (
            select(TemplateVersion)
            .where(
                TemplateVersion.template_id == template.id,
                TemplateVersion.status != "deprecated",
            )
            .order_by(TemplateVersion.version.desc())
            .limit(1)
        )
        version = session.scalars(stmt).first()
        return _template_record(template, version)

    # --- запуски ---------------------------------------------------------

    def create_run(self, new_run: NewRun, events: Sequence[OutboxMessage]) -> tuple[RunRecord, bool]:
        """Создать run + outbox в одной транзакции.

        Возвращает ``(run, created)``; при конфликте уникальности idempotency
        key или report_request_id возвращается существующий run.
        """

        try:
            with tenant_session(self._session_factory, new_run.tenant_id) as session:
                row = ReportRun(
                    id=new_run.id,
                    tenant_id=new_run.tenant_id,
                    project_id=new_run.project_id,
                    revision=new_run.revision,
                    job_id=new_run.job_id,
                    status="queued",
                    stage=new_run.stage,
                    formats=list(new_run.formats),
                    template_code=new_run.template_code,
                    template_version=new_run.template_version,
                    template_version_id=new_run.template_version_id,
                    input_hash=new_run.input_hash,
                    input_snapshot=new_run.snapshot,
                    warnings=list(new_run.warnings),
                    report_request_id=new_run.report_request_id,
                    idempotency_key=new_run.idempotency_key,
                    created_by=new_run.created_by,
                )
                session.add(row)
                session.flush()
                _add_outbox(session, new_run.tenant_id, events)
                return _run_record(row), True
        except IntegrityError:
            logger.info("report run already exists, returning existing", extra={"event": "idempotent_replay"})
            existing = None
            if new_run.idempotency_key:
                existing = self.get_run_by_idempotency(new_run.tenant_id, new_run.idempotency_key)
            if existing is None and new_run.report_request_id:
                existing = self.get_run_by_request(new_run.tenant_id, new_run.report_request_id)
            if existing is None:
                raise
            return existing, False

    def get_run(self, tenant_id: uuid.UUID, run_id: uuid.UUID) -> RunRecord | None:
        with tenant_session(self._session_factory, tenant_id) as session:
            row = session.get(ReportRun, run_id)
            if row is None or row.tenant_id != tenant_id:
                return None
            return _run_record(row)

    def get_run_by_idempotency(self, tenant_id: uuid.UUID, key: str) -> RunRecord | None:
        with tenant_session(self._session_factory, tenant_id) as session:
            row = session.scalars(
                select(ReportRun).where(
                    ReportRun.tenant_id == tenant_id, ReportRun.idempotency_key == key
                )
            ).first()
            return _run_record(row) if row else None

    def get_run_by_request(
        self, tenant_id: uuid.UUID, report_request_id: uuid.UUID
    ) -> RunRecord | None:
        with tenant_session(self._session_factory, tenant_id) as session:
            row = session.scalars(
                select(ReportRun).where(
                    ReportRun.tenant_id == tenant_id,
                    ReportRun.report_request_id == report_request_id,
                )
            ).first()
            return _run_record(row) if row else None

    def claim_run(
        self, tenant_id: uuid.UUID, run_id: uuid.UUID, stale_after_seconds: int = 600
    ) -> tuple[RunRecord | None, str]:
        """Атомарно перевести run в ``rendering``.

        Захват разрешён для ``queued``/``failed``, а также для «зависшего»
        ``rendering`` (``render_started_at`` старше порога) — так повторная
        доставка сообщения восстанавливает работу после падения worker.

        Возвращает ``(run, state)``, где state ∈
        ``claimed | ready | rendering | missing``.
        """

        stale_before = datetime.now(timezone.utc) - timedelta(
            seconds=max(1, stale_after_seconds)
        )
        with tenant_session(self._session_factory, tenant_id) as session:
            result = session.execute(
                update(ReportRun)
                .where(
                    ReportRun.id == run_id,
                    ReportRun.tenant_id == tenant_id,
                    or_(
                        ReportRun.status.in_(("queued", "failed")),
                        and_(
                            ReportRun.status == "rendering",
                            ReportRun.render_started_at.is_(None)
                            | (ReportRun.render_started_at < stale_before),
                        ),
                    ),
                )
                .values(
                    status="rendering",
                    render_started_at=func.now(),
                    error_code=None,
                    error_detail=None,
                )
                .returning(ReportRun.id)
                .execution_options(synchronize_session=False)
            )
            claimed_id = result.scalar_one_or_none()
            if claimed_id is None:
                row = session.get(ReportRun, run_id)
                if row is None or row.tenant_id != tenant_id:
                    return None, "missing"
                return _run_record(row), "ready" if row.status == "ready" else "rendering"
            row = session.get(ReportRun, run_id)
            assert row is not None
            return _run_record(row), "claimed"

    def complete_run(
        self,
        tenant_id: uuid.UUID,
        run_id: uuid.UUID,
        artifacts: Sequence[NewArtifact],
        events: Sequence[OutboxMessage],
        warnings: Sequence[str],
    ) -> RunRecord:
        """Сохранить артефакты и перевести run в ``ready`` одной транзакцией."""

        with tenant_session(self._session_factory, tenant_id) as session:
            row = session.get(ReportRun, run_id)
            if row is None or row.tenant_id != tenant_id:
                raise LookupError("report run not found")
            existing = {
                artifact.format
                for artifact in session.scalars(
                    select(Artifact).where(Artifact.report_run_id == run_id)
                )
            }
            rows = [
                {
                    "id": uuid.uuid4(),
                    "tenant_id": tenant_id,
                    "report_run_id": run_id,
                    "project_id": row.project_id,
                    "revision": row.revision,
                    "format": item.format,
                    "s3_key": item.s3_key,
                    "mime": item.mime,
                    "size_bytes": item.size_bytes,
                    "sha256": item.sha256,
                    "status": item.status,
                }
                for item in artifacts
                if item.format not in existing
            ]
            if rows:
                # Гонка двух воркеров не должна превращать готовый отчёт в ошибку:
                # уникальность (report_run_id, format) разрешается DO NOTHING.
                session.execute(
                    pg_insert(Artifact)
                    .values(rows)
                    .on_conflict_do_nothing(index_elements=["report_run_id", "format"])
                )
            row.status = "ready"
            row.error_code = None
            row.error_detail = None
            row.warnings = list(warnings)
            row.finished_at = datetime.now(timezone.utc)
            _add_outbox(session, tenant_id, events)
            session.flush()
            return _run_record(row)

    def fail_run(
        self,
        tenant_id: uuid.UUID,
        run_id: uuid.UUID,
        error_code: str,
        error_detail: str,
        events: Sequence[OutboxMessage],
    ) -> RunRecord | None:
        with tenant_session(self._session_factory, tenant_id) as session:
            row = session.get(ReportRun, run_id)
            if row is None or row.tenant_id != tenant_id:
                return None
            if row.status == "ready":
                # Успешный рендер нельзя перевести в failed поздним сбоем.
                return _run_record(row)
            row.status = "failed"
            row.error_code = error_code
            row.error_detail = error_detail[:2000]
            row.finished_at = datetime.now(timezone.utc)
            _add_outbox(session, tenant_id, events)
            session.flush()
            return _run_record(row)

    def reset_run_for_retry(self, tenant_id: uuid.UUID, run_id: uuid.UUID, detail: str) -> None:
        with tenant_session(self._session_factory, tenant_id) as session:
            session.execute(
                update(ReportRun)
                .where(
                    ReportRun.id == run_id,
                    ReportRun.tenant_id == tenant_id,
                    ReportRun.status == "rendering",
                )
                .values(status="queued", error_code="retry_scheduled", error_detail=detail[:2000])
                .execution_options(synchronize_session=False)
            )

    # --- артефакты -------------------------------------------------------

    def list_artifacts(self, tenant_id: uuid.UUID, run_id: uuid.UUID) -> list[ArtifactRecord]:
        with tenant_session(self._session_factory, tenant_id) as session:
            rows = session.scalars(
                select(Artifact)
                .where(Artifact.tenant_id == tenant_id, Artifact.report_run_id == run_id)
                .order_by(Artifact.format)
            )
            return [_artifact_record(row) for row in rows]

    def get_artifact(
        self, tenant_id: uuid.UUID, run_id: uuid.UUID, artifact_format: str
    ) -> ArtifactRecord | None:
        with tenant_session(self._session_factory, tenant_id) as session:
            row = session.scalars(
                select(Artifact).where(
                    Artifact.tenant_id == tenant_id,
                    Artifact.report_run_id == run_id,
                    Artifact.format == artifact_format,
                )
            ).first()
            return _artifact_record(row) if row else None

    # --- outbox / inbox --------------------------------------------------

    def pending_events(self, limit: int = 50) -> list[OutboxEvent]:
        with self._session_factory() as session:
            rows = list(
                session.scalars(
                    select(OutboxMessageModel)
                    .where(OutboxMessageModel.published_at.is_(None))
                    .order_by(OutboxMessageModel.created_at)
                    .limit(limit)
                )
            )
            events = [
                OutboxEvent(
                    id=row.id,
                    exchange=row.exchange,
                    routing_key=row.routing_key,
                    envelope=row.envelope,
                    attempts=row.attempts,
                )
                for row in rows
            ]
            # Read-only опрос outbox: закрываем транзакцию коммитом, иначе
            # SQLAlchemy при закрытии сессии делает ROLLBACK каждые 0.5 с и
            # раздувает xact_rollback (алерт Netdata rollback_ratio).
            session.commit()
            return events

    def mark_event_published(self, event_id: uuid.UUID) -> None:
        with self._session_factory() as session:
            session.execute(
                update(OutboxMessageModel)
                .where(OutboxMessageModel.id == event_id)
                .values(
                    published_at=datetime.now(timezone.utc),
                    attempts=OutboxMessageModel.attempts + 1,
                    last_error=None,
                )
            )
            session.commit()

    def mark_event_failed(self, event_id: uuid.UUID, error: str) -> None:
        with self._session_factory() as session:
            session.execute(
                update(OutboxMessageModel)
                .where(OutboxMessageModel.id == event_id)
                .values(
                    attempts=OutboxMessageModel.attempts + 1,
                    last_error=error[:500],
                )
            )
            session.commit()

    def message_seen(self, message_id: uuid.UUID) -> bool:
        """Проверить, обрабатывалось ли сообщение (read-only)."""

        with self._session_factory() as session:
            seen = session.get(InboxMessage, message_id) is not None
            session.commit()
            return seen

    def mark_message_seen(self, message_id: uuid.UUID, consumer: str) -> None:
        """Зафиксировать успешную обработку сообщения (идемпотентно)."""

        try:
            with self._session_factory() as session:
                session.add(InboxMessage(message_id=message_id, consumer=consumer))
                session.commit()
        except IntegrityError:
            return

    def enqueue_event(self, tenant_id: uuid.UUID, event: OutboxMessage) -> None:
        """Записать одно событие в outbox (для ошибок без строки run)."""

        with tenant_session(self._session_factory, tenant_id) as session:
            _add_outbox(session, tenant_id, [event])


def _add_outbox(session: Session, tenant_id: uuid.UUID, events: Sequence[OutboxMessage]) -> None:
    for event in events:
        envelope: dict[str, Any] = event.envelope
        session.add(
            OutboxMessageModel(
                id=uuid.UUID(str(envelope["message_id"])),
                tenant_id=tenant_id,
                exchange=event.exchange,
                routing_key=event.routing_key,
                envelope=envelope,
            )
        )


def _template_record(template: Template, version: TemplateVersion | None) -> TemplateRecord:
    return TemplateRecord(
        id=template.id,
        tenant_id=template.tenant_id,
        scope=template.scope,
        code=template.code,
        name=template.name,
        kind=template.kind,
        status=template.status,
        version_id=version.id if version else None,
        version=version.version if version else None,
        version_status=version.status if version else None,
        sha256=version.sha256 if version else None,
        s3_key=version.s3_key if version else None,
        created_at=template.created_at,
    )


def _run_record(row: ReportRun) -> RunRecord:
    return RunRecord(
        id=row.id,
        tenant_id=row.tenant_id,
        project_id=row.project_id,
        revision=row.revision,
        status=row.status,
        stage=row.stage,  # type: ignore[arg-type]
        formats=tuple(row.formats or ()),
        template_code=row.template_code,
        template_version=row.template_version,
        template_version_id=row.template_version_id,
        input_hash=row.input_hash,
        snapshot=row.input_snapshot,
        warnings=list(row.warnings or []),
        error_code=row.error_code,
        error_detail=row.error_detail,
        job_id=row.job_id,
        report_request_id=row.report_request_id,
        idempotency_key=row.idempotency_key,
        created_by=row.created_by,
        created_at=row.created_at,
        finished_at=row.finished_at,
    )


def _artifact_record(row: Artifact) -> ArtifactRecord:
    return ArtifactRecord(
        id=row.id,
        report_run_id=row.report_run_id,
        tenant_id=row.tenant_id,
        project_id=row.project_id,
        revision=row.revision,
        format=row.format,
        mime=row.mime,
        s3_key=row.s3_key,
        sha256=row.sha256,
        size_bytes=row.size_bytes,
        status=row.status,
        created_at=row.created_at,
    )
