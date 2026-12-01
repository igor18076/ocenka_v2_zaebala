"""Доменные записи, общие для репозитория, сервиса и тестовых фейков.

Здесь нет ORM: это неизменяемые снимки строк БД, чтобы прикладной слой и тесты
не зависели от SQLAlchemy.
"""

from __future__ import annotations

import uuid
from dataclasses import dataclass, field
from datetime import datetime
from typing import Any, Literal

ArtifactFormat = Literal["docx", "pdf", "xlsx"]
ArtifactStage = Literal["draft", "final"]

ARTIFACT_FORMATS: tuple[ArtifactFormat, ...] = ("docx", "pdf", "xlsx")
SUPPORTED_MIME: dict[str, str] = {
    "docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
    "xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
    "pdf": "application/pdf",
}


@dataclass(frozen=True, slots=True)
class TemplateRecord:
    """Шаблон и его актуальная версия (immutable-версия)."""

    id: uuid.UUID
    tenant_id: uuid.UUID
    scope: str
    code: str
    name: str
    kind: str
    status: str
    version_id: uuid.UUID | None
    version: int | None
    version_status: str | None
    sha256: str | None
    s3_key: str | None
    created_at: datetime | None = None

    @property
    def is_builtin(self) -> bool:
        return bool(self.s3_key and self.s3_key.startswith("builtin:"))


@dataclass(frozen=True, slots=True)
class RunRecord:
    """Запуск формирования отчёта."""

    id: uuid.UUID
    tenant_id: uuid.UUID
    project_id: uuid.UUID
    revision: int
    status: str
    stage: ArtifactStage
    formats: tuple[str, ...]
    template_code: str | None
    template_version: int | None
    template_version_id: uuid.UUID | None
    input_hash: str
    snapshot: dict[str, Any]
    warnings: list[str] = field(default_factory=list)
    error_code: str | None = None
    error_detail: str | None = None
    job_id: uuid.UUID | None = None
    report_request_id: uuid.UUID | None = None
    idempotency_key: str | None = None
    created_by: uuid.UUID | None = None
    created_at: datetime | None = None
    finished_at: datetime | None = None


@dataclass(frozen=True, slots=True)
class NewArtifact:
    """Артефакт, подготовленный к сохранению в БД."""

    format: str
    mime: str
    s3_key: str
    sha256: str
    size_bytes: int
    status: str


@dataclass(frozen=True, slots=True)
class ArtifactRecord:
    id: uuid.UUID
    report_run_id: uuid.UUID
    tenant_id: uuid.UUID
    project_id: uuid.UUID
    revision: int
    format: str
    mime: str
    s3_key: str
    sha256: str
    size_bytes: int
    status: str
    created_at: datetime | None = None


@dataclass(frozen=True, slots=True)
class OutboxMessage:
    """Событие, записываемое в outbox в одной транзакции с изменением состояния."""

    exchange: str
    routing_key: str
    envelope: dict[str, Any]


@dataclass(frozen=True, slots=True)
class OutboxEvent:
    """Неопубликованная строка outbox."""

    id: uuid.UUID
    exchange: str
    routing_key: str
    envelope: dict[str, Any]
    attempts: int


@dataclass(frozen=True, slots=True)
class NewRun:
    """Данные нового запуска (события пишутся в той же транзакции)."""

    id: uuid.UUID
    tenant_id: uuid.UUID
    project_id: uuid.UUID
    revision: int
    stage: ArtifactStage
    formats: tuple[str, ...]
    template_code: str | None
    template_version: int | None
    template_version_id: uuid.UUID | None
    input_hash: str
    snapshot: dict[str, Any]
    job_id: uuid.UUID | None
    report_request_id: uuid.UUID | None
    idempotency_key: str | None
    created_by: uuid.UUID | None
    warnings: list[str]


@dataclass(frozen=True, slots=True)
class CreateReportCommand:
    """Нормализованная команда создания отчёта (из HTTP или из очереди)."""

    project_id: uuid.UUID
    revision: int
    stage: str
    formats: tuple[str, ...]
    template_code: str | None
    snapshot: dict[str, Any]
    job_id: uuid.UUID | None = None
    report_request_id: uuid.UUID | None = None
    idempotency_key: str | None = None


class JobError(Exception):
    """Ошибка обработки команды/рендеринга с признаком повторяемости."""

    def __init__(
        self,
        code: str,
        detail: str,
        *,
        retryable: bool = False,
        tenant_id: uuid.UUID | None = None,
        run_id: uuid.UUID | None = None,
    ) -> None:
        super().__init__(detail)
        self.code = code
        self.detail = detail
        self.retryable = retryable
        self.tenant_id = tenant_id
        self.run_id = run_id
