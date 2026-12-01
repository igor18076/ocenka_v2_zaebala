"""Зафиксированный снимок (snapshot) и правила допуска стадии ``final``.

Report Service принимает **только** снимок: проект, задание, объект, аналоги,
расчёт, черновик текста, протокол проверки, шаблон. Сервис не ходит в чужие БД и
не может изменить результат оценки.

Схема снимка версионируется (``schema_version``). Денежные значения приходят
строками (``"23840000.00"``), даты — ISO 8601, UUID — строками; запятая в
денежном значении допускается только как десятичный разделитель и
нормализуется.
"""

from __future__ import annotations

import hashlib
import json
import re
import uuid
from datetime import date, datetime
from decimal import Decimal, InvalidOperation
from typing import Annotated, Any, Literal

from pydantic import BaseModel, BeforeValidator, ConfigDict, Field, field_validator, model_validator

from app.problem import ProblemError

Severity = Literal["error", "warning", "info"]
ValidationStatus = Literal["passed", "failed", "warnings"]
ArtifactStage = Literal["draft", "final"]

_SPACE_RE = re.compile(r"[\s\u00a0]")
MAX_COMPARABLES = 200
MAX_STEPS = 500
MAX_FINDINGS = 500
MAX_SOURCES = 500
MAX_SECTIONS = 100


def parse_decimal(value: Any) -> Any:
    """Нормализовать денежное/числовое значение в Decimal без потери точности."""

    if value is None or isinstance(value, Decimal):
        return value
    if isinstance(value, bool):
        raise ValueError("логическое значение не является числом")
    if isinstance(value, (int, float)):
        return Decimal(str(value))
    if isinstance(value, str):
        cleaned = _SPACE_RE.sub("", value.strip())
        if cleaned in {"", "-"}:
            return None
        cleaned = cleaned.replace(",", ".")
        try:
            parsed = Decimal(cleaned)
        except InvalidOperation as exc:
            raise ValueError(f"некорректное числовое значение: {value!r}") from exc
        if not parsed.is_finite():
            raise ValueError("числовое значение должно быть конечным")
        return parsed
    raise ValueError(f"неподдерживаемый тип числового значения: {type(value).__name__}")


Money = Annotated[Decimal, BeforeValidator(parse_decimal)]
PositiveInt = Annotated[int, Field(ge=1)]


class SnapshotModel(BaseModel):
    model_config = ConfigDict(extra="ignore", str_strip_whitespace=True, validate_assignment=False)


class Project(SnapshotModel):
    id: uuid.UUID
    code: str = Field(min_length=1, max_length=64)
    title: str = Field(min_length=1, max_length=500)
    status: str | None = Field(default=None, max_length=64)
    stage: str | None = Field(default=None, max_length=64)
    revision: PositiveInt
    assignee: str | None = Field(default=None, max_length=256)
    created_at: datetime | None = None


class Assignment(SnapshotModel):
    purpose: str = Field(min_length=1, max_length=1000)
    value_type: str = Field(min_length=1, max_length=256)
    valuation_date: date
    customer: str | None = Field(default=None, max_length=500)
    restrictions: str | None = Field(default=None, max_length=4000)
    basis: str | None = Field(default=None, max_length=1000)


class Asset(SnapshotModel):
    kind: str = Field(min_length=1, max_length=64)
    address: str | None = Field(default=None, max_length=1000)
    region: str | None = Field(default=None, max_length=256)
    city: str | None = Field(default=None, max_length=256)
    cadastral_no: str | None = Field(default=None, max_length=64)
    area_m2: Money | None = None
    floors: int | None = Field(default=None, ge=-5, le=500)
    year_built: int | None = Field(default=None, ge=1000, le=2200)
    walls: str | None = Field(default=None, max_length=128)
    condition: str | None = Field(default=None, max_length=128)
    lat: float | None = Field(default=None, ge=-90, le=90)
    lon: float | None = Field(default=None, ge=-180, le=180)
    attributes: dict[str, str | int | float | bool] = Field(default_factory=dict)


class Adjustment(SnapshotModel):
    factor: str = Field(min_length=1, max_length=200)
    percent: Money | None = None
    amount: Money | None = None
    note: str | None = Field(default=None, max_length=1000)


class Comparable(SnapshotModel):
    observation_id: str | None = Field(default=None, max_length=128)
    rank: int | None = Field(default=None, ge=1, le=10_000)
    source: str | None = Field(default=None, max_length=200)
    source_url: str | None = Field(default=None, max_length=2000)
    observed_at: datetime | None = None
    address: str | None = Field(default=None, max_length=1000)
    price: Money | None = None
    currency: str = Field(default="RUB", min_length=3, max_length=3)
    price_kind: Literal["offer", "transaction"] | None = None
    area_m2: Money | None = None
    price_per_m2: Money | None = None
    adjusted_price_per_m2: Money | None = None
    score: float | None = Field(default=None, ge=0, le=1)
    weight: Money | None = None
    included: bool | None = None
    selection_reason: str | None = Field(default=None, max_length=2000)
    adjustments: list[Adjustment] = Field(default_factory=list, max_length=50)

    @field_validator("source_url")
    @classmethod
    def _check_url(cls, value: str | None) -> str | None:
        if value is None:
            return None
        if not value.lower().startswith(("http://", "https://")):
            raise ValueError("URL источника должен начинаться с http:// или https://")
        return value


class CalculationStep(SnapshotModel):
    step_no: int = Field(ge=1, le=10_000)
    code: str = Field(min_length=1, max_length=128)
    label: str = Field(min_length=1, max_length=500)
    formula: str | None = Field(default=None, max_length=1000)
    output: Money | None = None
    unit: str | None = Field(default=None, max_length=64)
    note: str | None = Field(default=None, max_length=2000)
    source_refs: list[str] = Field(default_factory=list, max_length=200)


class Approach(SnapshotModel):
    code: str = Field(min_length=1, max_length=64)
    name: str = Field(min_length=1, max_length=256)
    value: Money | None = None
    weight: Money | None = None
    applied: bool = True
    note: str | None = Field(default=None, max_length=2000)


class Calculation(SnapshotModel):
    calculation_id: uuid.UUID
    method_code: str = Field(min_length=1, max_length=128)
    method_version: PositiveInt
    input_hash: str = Field(pattern=r"^[a-f0-9]{64}$")
    value: Money | None = None
    currency: str = Field(default="RUB", min_length=3, max_length=3)
    status: str | None = Field(default=None, max_length=32)
    computed_at: datetime | None = None
    approaches: list[Approach] = Field(default_factory=list, max_length=20)
    steps: list[CalculationStep] = Field(default_factory=list, max_length=MAX_STEPS)
    warnings: list[str] = Field(default_factory=list, max_length=100)
    # Входные параметры расчёта (income.* — для таблицы аренды, legacy REP-06).
    inputs: dict[str, Any] = Field(default_factory=dict)


class DraftSection(SnapshotModel):
    code: str = Field(min_length=1, max_length=64)
    title: str = Field(min_length=1, max_length=500)
    body: str = Field(default="", max_length=50_000)
    evidence_ids: list[str] = Field(default_factory=list, max_length=500)


class Draft(SnapshotModel):
    draft_id: uuid.UUID
    revision: PositiveInt
    status: Literal["draft", "approved"]
    generator: Literal["deterministic", "llm"] | None = None
    model_version: str | None = Field(default=None, max_length=128)
    sections: list[DraftSection] = Field(default_factory=list, max_length=MAX_SECTIONS)


class Finding(SnapshotModel):
    code: str = Field(min_length=1, max_length=64)
    severity: Severity
    message: str = Field(min_length=1, max_length=2000)
    location: str | None = Field(default=None, max_length=500)
    evidence_ids: list[str] = Field(default_factory=list, max_length=200)


class Validation(SnapshotModel):
    validation_id: uuid.UUID
    status: ValidationStatus
    findings: list[Finding] = Field(default_factory=list, max_length=MAX_FINDINGS)
    rules_version: str | None = Field(default=None, max_length=128)
    created_at: datetime | None = None


class Finalization(SnapshotModel):
    approved_revision: PositiveInt
    validation_id: uuid.UUID
    approved_by: uuid.UUID
    approved_at: datetime
    approved_by_name: str | None = Field(default=None, max_length=256)
    comment: str | None = Field(default=None, max_length=2000)


class Source(SnapshotModel):
    kind: str = Field(default="other", max_length=32)
    title: str = Field(min_length=1, max_length=1000)
    url: str | None = Field(default=None, max_length=2000)
    observed_at: date | None = None
    accessed_at: date | None = None
    identifier: str | None = Field(default=None, max_length=256)
    publisher: str | None = Field(default=None, max_length=256)
    note: str | None = Field(default=None, max_length=2000)

    @field_validator("url")
    @classmethod
    def _check_url(cls, value: str | None) -> str | None:
        if value is None:
            return None
        if not value.lower().startswith(("http://", "https://")):
            raise ValueError("URL источника должен начинаться с http:// или https://")
        return value


class Appendix(SnapshotModel):
    title: str = Field(min_length=1, max_length=500)
    description: str | None = Field(default=None, max_length=4000)
    source_refs: list[str] = Field(default_factory=list, max_length=200)


class ReportMeta(SnapshotModel):
    version: str = Field(min_length=1, max_length=32)
    prepared_at: datetime
    responsible: str | None = Field(default=None, max_length=256)
    prepared_by: str | None = Field(default=None, max_length=256)


class Appraiser(SnapshotModel):
    """Исполнитель отчёта: ФИО и реквизиты СРО (CORE-15)."""

    full_name: str = Field(min_length=1, max_length=300)
    sro_registry: str | None = Field(default=None, max_length=200)
    sro_number: str | None = Field(default=None, max_length=100)
    email: str | None = Field(default=None, max_length=254)
    phone: str | None = Field(default=None, max_length=64)


class TemplateRef(SnapshotModel):
    code: str | None = Field(default=None, max_length=128)
    version: int | None = Field(default=None, ge=1)


class Snapshot(SnapshotModel):
    """Неизменяемый вход рендеринга."""

    model_config = ConfigDict(
        extra="forbid", str_strip_whitespace=True, validate_assignment=False
    )

    schema_version: Literal[1] = 1
    project: Project
    assignment: Assignment
    asset: Asset
    comparables: list[Comparable] = Field(default_factory=list, max_length=MAX_COMPARABLES)
    calculation: Calculation
    draft: Draft | None = None
    validation: Validation | None = None
    finalization: Finalization | None = None
    sources: list[Source] = Field(default_factory=list, max_length=MAX_SOURCES)
    appendices: list[Appendix] = Field(default_factory=list, max_length=100)
    appraiser: Appraiser | None = None
    template: TemplateRef | None = None
    report: ReportMeta | None = None

    @model_validator(mode="after")
    def _check_currency(self) -> "Snapshot":
        if self.calculation.currency != self.calculation.currency.upper():
            self.calculation.currency = self.calculation.currency.upper()
        return self

    @property
    def valuation_currency(self) -> str:
        return self.calculation.currency or "RUB"


def validate_snapshot(payload: Any) -> Snapshot:
    """Разобрать снимок; ошибки — Problem Details с field_errors."""

    if not isinstance(payload, dict):
        raise ProblemError(
            422,
            "snapshot_invalid",
            "Снимок не принят",
            "payload должен быть JSON-объектом зафиксированного снимка",
            [{"field": "payload", "code": "type_error", "message": "ожидался объект"}],
        )
    try:
        return Snapshot.model_validate(payload)
    except Exception as exc:  # pydantic.ValidationError
        field_errors = _pydantic_field_errors(exc)
        raise ProblemError(
            422,
            "snapshot_invalid",
            "Снимок не принят",
            "Снимок не соответствует схеме report snapshot v1",
            field_errors,
        ) from exc


def _pydantic_field_errors(exc: Exception) -> list[dict[str, str]]:
    errors = getattr(exc, "errors", None)
    if not callable(errors):  # pragma: no cover
        return [{"field": "payload", "code": "invalid", "message": str(exc)[:500]}]
    result: list[dict[str, str]] = []
    for item in errors():
        location = [str(part) for part in item.get("loc", ())]
        field = ".".join(location) or "payload"
        result.append(
            {
                "field": f"payload.{field}" if not field.startswith("payload") else field,
                "code": str(item.get("type", "invalid")),
                "message": str(item.get("msg", "некорректное значение"))[:500],
            }
        )
    return result[:50]


def compute_input_hash(payload: Any) -> str:
    """SHA-256 канонического JSON снимка (фиксирует вход рендеринга)."""

    canonical = json.dumps(
        payload,
        sort_keys=True,
        ensure_ascii=False,
        separators=(",", ":"),
        default=str,
    )
    return hashlib.sha256(canonical.encode("utf-8")).hexdigest()


def assert_stage_allowed(snapshot: Snapshot, stage: str) -> list[str]:
    """Проверить право на стадию артефакта.

    * ``draft`` — разрешён всегда (это предварительный документ);
    * ``final`` — только при наличии подтверждающих атрибутов в снимке:
      утверждённая ревизия, успешная проверка именно этого текста, отсутствие
      блокирующих findings. Проверку выполняет core, но report обязан
      перепроверить атрибуты и отвергнуть запрос без них.
    """

    if stage not in {"draft", "final"}:
        raise ProblemError(
            422, "stage_invalid", "Некорректная стадия", "artifact_stage ∈ {draft, final}"
        )

    if stage == "draft":
        # Противоречивый запрос: снимок заявляет финализацию, а стадия — draft.
        if snapshot.finalization is not None:
            raise ProblemError(
                422,
                "stage_mismatch",
                "Противоречивый запрос",
                "payload содержит финализацию, но artifact_stage=draft; "
                "финальный артефакт запрашивается только с artifact_stage=final",
            )
        return []

    warnings: list[str] = []
    finalization = snapshot.finalization
    if finalization is None:
        raise ProblemError(
            422,
            "final_requires_approval",
            "Финализация не подтверждена",
            "для artifact_stage=final требуется payload.finalization "
            "(approved_revision, validation_id, approved_by, approved_at)",
        )
    if snapshot.validation is None:
        raise ProblemError(
            422,
            "final_requires_passed_validation",
            "Нет протокола проверки",
            "для artifact_stage=final требуется payload.validation со статусом passed",
        )
    if snapshot.validation.status != "passed":
        raise ProblemError(
            422,
            "final_requires_passed_validation",
            "Проверка не пройдена",
            f"статус проверки {snapshot.validation.status!r}; финализация запрещена",
        )
    if finalization.validation_id != snapshot.validation.validation_id:
        raise ProblemError(
            422,
            "final_validation_mismatch",
            "Проверка не соответствует утверждению",
            "finalization.validation_id не совпадает с validation.validation_id",
        )
    if finalization.approved_revision != snapshot.project.revision:
        raise ProblemError(
            422,
            "final_revision_mismatch",
            "Утверждена другая ревизия",
            f"finalization.approved_revision={finalization.approved_revision}, "
            f"project.revision={snapshot.project.revision}",
        )
    if snapshot.draft is not None:
        if snapshot.draft.revision != snapshot.project.revision:
            raise ProblemError(
                422,
                "final_revision_mismatch",
                "Черновик относится к другой ревизии",
                f"draft.revision={snapshot.draft.revision}, project.revision={snapshot.project.revision}",
            )
        if snapshot.draft.status != "approved":
            raise ProblemError(
                422,
                "final_requires_approved_draft",
                "Текст не утверждён",
                "для artifact_stage=final требуется draft.status=approved",
            )
    blocking = [finding for finding in snapshot.validation.findings if finding.severity == "error"]
    if blocking:
        raise ProblemError(
            422,
            "final_has_blocking_findings",
            "Есть блокирующие замечания",
            f"проверка содержит {len(blocking)} findings со severity=error",
        )
    if snapshot.calculation.value is None:
        raise ProblemError(
            422,
            "final_requires_calculation",
            "Нет результата расчёта",
            "для artifact_stage=final требуется calculation.value",
        )
    if snapshot.draft is None:
        warnings.append("final_without_draft")
    return warnings
