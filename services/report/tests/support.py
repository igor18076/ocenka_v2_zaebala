"""Вспомогательные функции тестов Report Service."""

from __future__ import annotations

import json
import uuid
from datetime import datetime, timezone
from pathlib import Path
from typing import Any

from app.config import Settings
from app.domain import CreateReportCommand
from app.rendering.common import RenderContext, RenderMeta, build_context
from app.service import ReportService

REPO_ROOT = Path(__file__).resolve().parents[3]
FIXTURES_DIR = REPO_ROOT / "tests" / "fixtures" / "report"

PROJECT_ID = uuid.UUID("11111111-1111-4111-8111-111111111111")
TENANT_ID = uuid.UUID("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")
OTHER_TENANT_ID = uuid.UUID("bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb")
ACTOR_ID = uuid.UUID("cccccccc-cccc-4ccc-8ccc-cccccccccccc")


def load_snapshot(name: str = "snapshot_draft.json") -> dict[str, Any]:
    return json.loads((FIXTURES_DIR / name).read_text(encoding="utf-8"))


def make_test_settings(**overrides: Any) -> Settings:
    base = dict(
        env="test",
        log_level="warning",
        internal_service_token="test-internal-token",
        database_url="",
        rabbitmq_url="",
        s3_bucket="test-bucket",
        consumer_enabled=False,
        outbox_relay_enabled=False,
        render_timeout_seconds=5,
    )
    base.update(overrides)
    return Settings(**base)


def make_service(
    *,
    repository,
    storage,
    converter=None,
    settings: Settings | None = None,
    id_factory=None,
) -> ReportService:
    from fakes import UnavailablePdfConverter

    return ReportService(
        repository=repository,
        storage=storage,
        converter=converter or UnavailablePdfConverter(),
        settings=settings or make_test_settings(),
        id_factory=id_factory,
    )


def make_command(
    payload: dict[str, Any],
    *,
    stage: str = "draft",
    formats: tuple[str, ...] = ("docx", "xlsx"),
    template_code: str | None = "system.neutral",
    idempotency_key: str | None = "test-idempotency-key",
    report_request_id: uuid.UUID | None = None,
    revision: int | None = None,
) -> CreateReportCommand:
    return CreateReportCommand(
        project_id=uuid.UUID(str(payload["project"]["id"])),
        revision=revision if revision is not None else int(payload["project"]["revision"]),
        stage=stage,
        formats=formats,
        template_code=template_code,
        snapshot=payload,
        report_request_id=report_request_id,
        idempotency_key=idempotency_key,
    )


def build_test_context(
    payload: dict[str, Any],
    *,
    stage: str = "draft",
    template_is_builtin: bool = True,
    report_version: str | None = None,
    warnings: list[str] | None = None,
) -> RenderContext:
    from app.snapshot import Snapshot

    snapshot = Snapshot.model_validate(payload)
    report = snapshot.report
    meta = RenderMeta(
        report_id=uuid.UUID("dddddddd-dddd-4ddd-8ddd-dddddddddddd"),
        tenant_id=TENANT_ID,
        project_id=snapshot.project.id,
        revision=snapshot.project.revision,
        stage=stage,
        report_version=report_version or (report.version if report else str(snapshot.project.revision)),
        prepared_at=report.prepared_at if report else datetime.now(timezone.utc),
        responsible=(report.responsible if report else None) or snapshot.project.assignee,
        template_code="system.neutral",
        template_version=1,
        template_status="requires_review" if template_is_builtin else "verified",
        template_is_builtin=template_is_builtin,
        input_hash="b" * 64,
        generated_at=datetime.now(timezone.utc),
    )
    return build_context(snapshot, meta, warnings or [])


def make_template_docx(path: Path) -> Path:
    """Синтетический шаблон организации с плейсхолдерами и маркером тела."""

    from docx import Document

    document = Document()
    document.add_heading("Шаблон организации (синтетический)", level=1)
    document.add_paragraph("Проект: {{project.code}} — {{project.title}}")
    document.add_paragraph("Адрес объекта: {{asset.address}}")
    document.add_paragraph("Дата оценки: {{assignment.valuation_date}}")
    document.add_paragraph("Ответственный: {{report.responsible}}")
    document.add_paragraph("Маркер вставки тела: {{REPORT_BODY}}")
    document.add_paragraph("Подпись: ЭП не реализована")
    document.save(path)
    return path
