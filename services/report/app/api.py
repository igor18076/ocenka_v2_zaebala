"""Внутренний HTTP API ``/internal/v1``.

Маршруты (``SERVICE_CONVENTIONS.md`` §6): ``GET /templates``,
``POST /reports``, ``GET /reports/{id}``,
``GET /reports/{id}/artifacts/{format}``. Дополнительно —
``POST /reports/{id}/render``: синхронный рендер уже созданного запуска,
используется тестами и эксплуатационными проверками (в обычном потоке запуск
рендерится воркером из очереди).

Любой маршрут требует служебный Bearer-токен и tenant-контекст; права
проверяются deny-by-default по ``X-Permissions``.
"""

from __future__ import annotations

import uuid
from datetime import datetime
from typing import Annotated, Any, Literal

from fastapi import APIRouter, Depends, Header, Query, Request, Response
from fastapi.responses import StreamingResponse
from pydantic import BaseModel, ConfigDict, Field

from app.auth import Principal, require_permission, require_tenant
from app.domain import ArtifactRecord, CreateReportCommand, RunRecord, TemplateRecord
from app.problem import ProblemError, bad_request, unprocessable
from app.service import ReportService
from app.storage import content_disposition

router = APIRouter(prefix="/internal/v1", tags=["reports"])


# --- зависимости ------------------------------------------------------------


def get_service(request: Request) -> ReportService:
    return request.app.state.service


def principal_dependency(request: Request) -> Principal:
    authenticator: Authenticator = request.app.state.authenticator
    return authenticator.authenticate(request)


PrincipalDep = Annotated[Principal, Depends(principal_dependency)]
ServiceDep = Annotated[ReportService, Depends(get_service)]


# --- модели ответов ---------------------------------------------------------


class TemplateVersionView(BaseModel):
    id: uuid.UUID | None = None
    version: int | None = None
    status: str | None = None
    sha256: str | None = None


class TemplateView(BaseModel):
    id: uuid.UUID
    code: str
    name: str
    kind: str
    scope: str
    status: str
    latest_version: TemplateVersionView | None = None


class TemplatesResponse(BaseModel):
    items: list[TemplateView]


class ReportCreateRequest(BaseModel):
    model_config = ConfigDict(extra="ignore")

    project_id: uuid.UUID
    revision: int = Field(ge=1)
    template_code: str | None = Field(default=None, max_length=128)
    format_list: list[Literal["docx", "pdf", "xlsx"]] = Field(min_length=1, max_length=3)
    artifact_stage: Literal["draft", "final"]
    job_id: uuid.UUID | None = None
    report_request_id: uuid.UUID | None = None
    payload: dict[str, Any]


class ArtifactView(BaseModel):
    format: str
    mime: str
    size_bytes: int
    sha256: str
    status: str
    s3_key: str
    created_at: datetime | None = None


class ReportView(BaseModel):
    report_id: uuid.UUID
    tenant_id: uuid.UUID
    project_id: uuid.UUID
    revision: int
    status: str
    stage: str
    template_code: str | None = None
    template_version: int | None = None
    formats: list[str]
    input_hash: str
    created_at: datetime | None = None
    finished_at: datetime | None = None
    error_code: str | None = None
    error_detail: str | None = None
    warnings: list[str] = Field(default_factory=list)
    artifacts: list[ArtifactView] = Field(default_factory=list)


class ReportCreateResponse(BaseModel):
    report_id: uuid.UUID
    status: str
    stage: str
    project_id: uuid.UUID
    revision: int
    template_code: str | None = None
    template_version: int | None = None
    formats: list[str]
    created: bool


# --- преобразование ---------------------------------------------------------


def _template_view(record: TemplateRecord) -> TemplateView:
    latest = None
    if record.version is not None or record.version_id is not None:
        latest = TemplateVersionView(
            id=record.version_id,
            version=record.version,
            status=record.version_status,
            sha256=record.sha256,
        )
    return TemplateView(
        id=record.id,
        code=record.code,
        name=record.name,
        kind=record.kind,
        scope=record.scope,
        status=record.status,
        latest_version=latest,
    )


def _artifact_view(artifact: ArtifactRecord) -> ArtifactView:
    return ArtifactView(
        format=artifact.format,
        mime=artifact.mime,
        size_bytes=artifact.size_bytes,
        sha256=artifact.sha256,
        status=artifact.status,
        s3_key=artifact.s3_key,
        created_at=artifact.created_at,
    )


def _report_view(run: RunRecord, artifacts: list[ArtifactRecord]) -> ReportView:
    return ReportView(
        report_id=run.id,
        tenant_id=run.tenant_id,
        project_id=run.project_id,
        revision=run.revision,
        status=run.status,
        stage=run.stage,
        template_code=run.template_code,
        template_version=run.template_version,
        formats=list(run.formats),
        input_hash=run.input_hash,
        created_at=run.created_at,
        finished_at=run.finished_at,
        error_code=run.error_code,
        error_detail=run.error_detail,
        warnings=list(run.warnings),
        artifacts=[_artifact_view(item) for item in artifacts],
    )


def _check_body_size(request: Request) -> None:
    settings = request.app.state.settings
    raw = request.headers.get("content-length")
    if raw is None:
        return
    try:
        length = int(raw)
    except ValueError:
        raise bad_request("invalid_content_length", "Content-Length должен быть числом")
    if length > settings.max_request_bytes:
        raise ProblemError(
            413,
            "payload_too_large",
            "Снимок слишком велик",
            f"предел {settings.max_request_bytes} байт",
        )


# --- маршруты ---------------------------------------------------------------


@router.get("/templates", response_model=TemplatesResponse, summary="Шаблоны отчётов")
def list_templates(
    principal: PrincipalDep,
    service: ServiceDep,
    kind: str | None = Query(default=None, pattern="^(docx|xlsx)$"),
) -> TemplatesResponse:
    require_permission(principal, "report.read")
    tenant_id = require_tenant(principal)
    templates = service.list_templates(tenant_id, kind)
    return TemplatesResponse(items=[_template_view(record) for record in templates])


@router.post("/reports", response_model=ReportCreateResponse, status_code=202,
             summary="Создать запуск формирования отчёта")
def create_report(
    body: ReportCreateRequest,
    request: Request,
    response: Response,
    principal: PrincipalDep,
    service: ServiceDep,
    idempotency_key: str | None = Header(default=None, alias="Idempotency-Key", max_length=200),
) -> ReportCreateResponse:
    require_permission(principal, "report.read")
    tenant_id = require_tenant(principal)
    _check_body_size(request)
    if not idempotency_key or not idempotency_key.strip():
        raise bad_request(
            "idempotency_key_required",
            "заголовок Idempotency-Key обязателен для создания отчёта",
        )
    if body.artifact_stage == "final":
        require_permission(principal, "report.finalize")

    command = CreateReportCommand(
        project_id=body.project_id,
        revision=body.revision,
        stage=body.artifact_stage,
        formats=tuple(body.format_list),
        template_code=body.template_code,
        snapshot=body.payload,
        job_id=body.job_id,
        report_request_id=body.report_request_id,
        idempotency_key=idempotency_key.strip(),
    )
    run, created = service.create_report(tenant_id, principal.actor_id, command)
    response.status_code = 202 if created else 200
    return ReportCreateResponse(
        report_id=run.id,
        status=run.status,
        stage=run.stage,
        project_id=run.project_id,
        revision=run.revision,
        template_code=run.template_code,
        template_version=run.template_version,
        formats=list(run.formats),
        created=created,
    )


@router.get("/reports/{report_id}", response_model=ReportView, summary="Метаданные и статус отчёта")
def get_report(report_id: uuid.UUID, principal: PrincipalDep, service: ServiceDep) -> ReportView:
    require_permission(principal, "report.read")
    tenant_id = require_tenant(principal)
    run, artifacts = service.get_report(tenant_id, report_id)
    return _report_view(run, artifacts)


@router.post("/reports/{report_id}/render", response_model=ReportView,
             summary="Синхронный рендер запуска (для тестов и эксплуатации)")
def render_report(
    report_id: uuid.UUID, principal: PrincipalDep, service: ServiceDep
) -> ReportView:
    require_permission(principal, "report.read")
    tenant_id = require_tenant(principal)
    run, artifacts = service.render(tenant_id, report_id)
    return _report_view(run, artifacts)


@router.get(
    "/reports/{report_id}/artifacts/{artifact_format}",
    summary="Скачать артефакт отчёта",
    response_class=StreamingResponse,
)
def download_artifact(
    report_id: uuid.UUID,
    artifact_format: str,
    principal: PrincipalDep,
    service: ServiceDep,
) -> StreamingResponse:
    require_permission(principal, "report.read")
    tenant_id = require_tenant(principal)
    if artifact_format not in {"docx", "pdf", "xlsx"}:
        raise unprocessable(
            "format_invalid",
            "format должен быть docx, pdf или xlsx",
            [{"field": "format", "code": "invalid_enum", "message": "docx|pdf|xlsx"}],
        )
    run, artifact, stream = service.open_artifact(tenant_id, report_id, artifact_format)
    filename = f"report-{run.project_id}-rev{run.revision}.{artifact_format}"
    headers = {
        "Content-Disposition": content_disposition(filename),
        "Content-Length": str(artifact.size_bytes),
        "ETag": f'"{artifact.sha256}"',
        "X-Content-SHA256": artifact.sha256,
        "X-Report-Id": str(run.id),
        "X-Report-Stage": run.stage,
        "Cache-Control": "private, no-store",
    }
    return StreamingResponse(
        stream,  # type: ignore[arg-type]
        media_type=artifact.mime,
        headers=headers,
    )
