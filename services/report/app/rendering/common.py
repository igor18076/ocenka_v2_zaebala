"""Общие помощники рендеринга: форматирование, санитизация текста, источники.

Все тексты проходят санитизацию: управляющие символы удаляются (иначе DOCX/XML
падает), переводы строк нормализуются. Деньги выводятся как Decimal с
округлением HALF_UP, без float-погрешностей.
"""

from __future__ import annotations

import re
import uuid
from dataclasses import dataclass, field
from datetime import date, datetime, timezone
from decimal import ROUND_HALF_UP, Decimal

from app.domain import ARTIFACT_FORMATS  # noqa: F401  (реэкспорт для рендереров)
from app.snapshot import Comparable, Snapshot

CURRENCY_SYMBOLS = {
    "RUB": "₽",
    "USD": "$",
    "EUR": "€",
    "KZT": "₸",
    "BYN": "Br",
}
DASH = "—"
NBSP = "\u00a0"
_INVALID_XML = re.compile(r"[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]")
_MONEY_QUANT = Decimal("0.01")


@dataclass(frozen=True, slots=True)
class RenderMeta:
    """Технические метаданные конкретного артефакта."""

    report_id: uuid.UUID
    tenant_id: uuid.UUID
    project_id: uuid.UUID
    revision: int
    stage: str
    report_version: str
    prepared_at: datetime
    responsible: str | None
    template_code: str
    template_version: int | None
    template_status: str | None
    template_is_builtin: bool
    input_hash: str
    generated_at: datetime

    @property
    def stage_label(self) -> str:
        return "Финальный" if self.stage == "final" else "Черновик"


@dataclass(frozen=True, slots=True)
class SourceEntry:
    number: int
    kind: str
    title: str
    url: str | None
    observed_at: str | None
    accessed_at: str | None
    identifier: str | None
    publisher: str | None
    note: str | None


@dataclass(frozen=True, slots=True)
class RenderContext:
    snapshot: Snapshot
    meta: RenderMeta
    sources: tuple[SourceEntry, ...] = ()
    source_numbers: dict[str, int] = field(default_factory=dict)
    comparable_source_numbers: tuple[int, ...] = ()
    warnings: tuple[str, ...] = ()

    @property
    def currency(self) -> str:
        return self.snapshot.valuation_currency


# --- форматирование ---------------------------------------------------------


def sanitize_text(value: object, *, max_length: int = 50_000) -> str:
    """Убрать недопустимые для XML/DOCX символы и нормализовать переводы строк."""

    if value is None:
        return ""
    text = _INVALID_XML.sub("", str(value))
    text = text.replace("\r\n", "\n").replace("\r", "\n")
    return text[:max_length]


def text_or_dash(value: object) -> str:
    cleaned = sanitize_text(value).strip()
    return cleaned if cleaned else DASH


def _group_int(digits: str) -> str:
    parts: list[str] = []
    while len(digits) > 3:
        parts.insert(0, digits[-3:])
        digits = digits[:-3]
    parts.insert(0, digits)
    return NBSP.join(parts)


def fmt_decimal(value: Decimal | None, *, places: int = 2) -> str:
    if value is None:
        return DASH
    quant = Decimal(1).scaleb(-places)
    rounded = Decimal(value).quantize(quant, rounding=ROUND_HALF_UP)
    sign = "-" if rounded < 0 else ""
    rounded = abs(rounded)
    rendered = f"{rounded:.{places}f}"
    integer, _, fraction = rendered.partition(".")
    grouped = _group_int(integer)
    return f"{sign}{grouped},{fraction}" if places else f"{sign}{grouped}"


def fmt_money(value: Decimal | None, currency: str = "RUB") -> str:
    if value is None:
        return DASH
    symbol = CURRENCY_SYMBOLS.get(currency.upper(), currency.upper())
    return f"{fmt_decimal(value)} {symbol}"


def fmt_money_compact(value: Decimal | None, currency: str = "RUB") -> str:
    """Деньги без копеек для таблиц: «23 200 000 ₽».

    В отчёте суммы в таблицах аналогов/расчёта не требуют копеек, а полный
    формат ломает узкие колонки (перенос «23 200 000,0 0 ₽»).
    """
    if value is None:
        return DASH
    symbol = CURRENCY_SYMBOLS.get(currency.upper(), currency.upper())
    whole = value.to_integral_value(rounding="ROUND_HALF_UP")
    return f"{fmt_decimal(whole, places=0)} {symbol}"


def fmt_percent(value: Decimal | None, *, places: int = 2) -> str:
    if value is None:
        return DASH
    return f"{fmt_decimal(value, places=places)} %"


def fmt_weight(value: Decimal | None) -> str:
    """Вес подхода/аналога: 4 знака без символа процента (как в исходном UI)."""

    if value is None:
        return DASH
    return fmt_decimal(value, places=4)


def fmt_score(value: float | None) -> str:
    if value is None:
        return DASH
    return f"{value:.4f}"


def fmt_date(value: date | datetime | None) -> str:
    if value is None:
        return DASH
    if isinstance(value, datetime):
        value = value.astimezone(timezone.utc).date() if value.tzinfo else value.date()
    return value.strftime("%d.%m.%Y")


def fmt_datetime(value: datetime | None) -> str:
    if value is None:
        return DASH
    if value.tzinfo is None:
        value = value.replace(tzinfo=timezone.utc)
    return value.astimezone(timezone.utc).strftime("%d.%m.%Y %H:%M UTC")


def fmt_bool(value: bool | None) -> str:
    if value is None:
        return DASH
    return "да" if value else "нет"


def body_lines(body: str) -> list[str]:
    """Разбить текст раздела на абзацы (без пустых строк)."""

    return [line.strip() for line in sanitize_text(body).split("\n") if line.strip()]


# --- данные для таблиц ------------------------------------------------------


@dataclass(frozen=True, slots=True)
class ApproachRow:
    code: str
    name: str
    value: Decimal | None
    weight: Decimal | None
    contribution: Decimal | None
    applied: bool
    note: str | None


def approach_rows(snapshot: Snapshot) -> tuple[list[ApproachRow], Decimal | None, Decimal | None]:
    """Строки согласования подходов, сумма весов и сумма вкладов."""

    currency_rows: list[ApproachRow] = []
    total_weight: Decimal | None = None
    total_contribution: Decimal | None = None
    for approach in snapshot.calculation.approaches:
        total_weight = (total_weight or Decimal(0)) + (approach.weight or Decimal(0))
        contribution: Decimal | None = None
        if approach.value is not None and approach.weight is not None:
            contribution = (approach.value * approach.weight / Decimal(100)).quantize(
                _MONEY_QUANT, rounding=ROUND_HALF_UP
            )
            total_contribution = (total_contribution or Decimal(0)) + contribution
        currency_rows.append(
            ApproachRow(
                code=approach.code,
                name=approach.name,
                value=approach.value,
                weight=approach.weight,
                contribution=contribution,
                applied=approach.applied,
                note=approach.note,
            )
        )
    if not currency_rows and snapshot.calculation.value is not None:
        currency_rows.append(
            ApproachRow(
                code=snapshot.calculation.method_code,
                name="Итог расчёта (методика valuation)",
                value=snapshot.calculation.value,
                weight=None,
                contribution=snapshot.calculation.value,
                applied=True,
                note=None,
            )
        )
    return currency_rows, total_weight, total_contribution


@dataclass(frozen=True, slots=True)
class AdjustmentRow:
    comparable_number: int
    comparable_address: str
    factor: str
    percent: Decimal | None
    amount: Decimal | None
    note: str | None


def adjustment_rows(
    snapshot: Snapshot, *, max_rows: int = 2000
) -> tuple[list[AdjustmentRow], bool]:
    """Плоский список корректировок. Возвращает (строки, усечено_ли)."""

    rows: list[AdjustmentRow] = []
    truncated = False
    for index, comparable in enumerate(snapshot.comparables, start=1):
        for adjustment in comparable.adjustments:
            if len(rows) >= max_rows:
                truncated = True
                break
            rows.append(
                AdjustmentRow(
                    comparable_number=index,
                    comparable_address=comparable.address or DASH,
                    factor=adjustment.factor,
                    percent=adjustment.percent,
                    amount=adjustment.amount,
                    note=adjustment.note,
                )
            )
        if truncated:
            break
    return rows, truncated


def source_refs_text(numbers: list[int] | tuple[int, ...]) -> str:
    if not numbers:
        return DASH
    return ", ".join(f"[{number}]" for number in numbers)


# --- источники --------------------------------------------------------------


def _normalize_key(value: str | None) -> str | None:
    if not value:
        return None
    return value.strip().lower()


def build_context(snapshot: Snapshot, meta: RenderMeta, warnings: list[str]) -> RenderContext:
    """Собрать нумерованный перечень источников и карту ссылок."""

    entries: list[SourceEntry] = []
    lookup: dict[str, int] = {}
    comparable_numbers: list[int] = []

    def add(
        *,
        kind: str,
        title: str,
        url: str | None,
        observed_at: date | None,
        accessed_at: date | None,
        identifier: str | None,
        publisher: str | None,
        note: str | None,
    ) -> int:
        number = len(entries) + 1
        entries.append(
            SourceEntry(
                number=number,
                kind=kind,
                title=title,
                url=url,
                observed_at=fmt_date(observed_at) if observed_at else None,
                accessed_at=fmt_date(accessed_at) if accessed_at else None,
                identifier=identifier,
                publisher=publisher,
                note=note,
            )
        )
        for key in (_normalize_key(identifier), _normalize_key(url)):
            if key:
                lookup.setdefault(key, number)
        return number

    for source in snapshot.sources:
        add(
            kind=source.kind,
            title=source.title,
            url=source.url,
            observed_at=source.observed_at,
            accessed_at=source.accessed_at,
            identifier=source.identifier,
            publisher=source.publisher,
            note=source.note,
        )

    for comparable in snapshot.comparables:
        number = _existing_number(lookup, comparable)
        if number is None:
            title = comparable.source or "Источник не указан"
            number = add(
                kind="market",
                title=title,
                url=comparable.source_url,
                observed_at=(
                    comparable.observed_at.date()
                    if comparable.observed_at
                    else None
                ),
                accessed_at=None,
                identifier=comparable.observation_id,
                publisher=comparable.source,
                note=comparable.selection_reason,
            )
        comparable_numbers.append(number)

    return RenderContext(
        snapshot=snapshot,
        meta=meta,
        sources=tuple(entries),
        source_numbers=lookup,
        comparable_source_numbers=tuple(comparable_numbers),
        warnings=tuple(warnings),
    )


def _existing_number(lookup: dict[str, int], comparable: Comparable) -> int | None:
    for key in (_normalize_key(comparable.observation_id), _normalize_key(comparable.source_url)):
        if key and key in lookup:
            return lookup[key]
    return None


def source_numbers_for_refs(ctx: RenderContext, refs: list[str]) -> list[int]:
    numbers: list[int] = []
    for ref in refs:
        number = ctx.source_numbers.get(_normalize_key(ref) or "")
        if number is not None and number not in numbers:
            numbers.append(number)
    return sorted(numbers)


def source_text(entry: SourceEntry) -> str:
    """Одна строка списка источников: название, идентификатор, URL, даты."""

    parts: list[str] = [sanitize_text(entry.title)]
    if entry.identifier:
        parts.append(f"идентификатор: {sanitize_text(entry.identifier)}")
    if entry.publisher and entry.publisher != entry.title:
        parts.append(f"источник: {sanitize_text(entry.publisher)}")
    if entry.observed_at:
        parts.append(f"дата наблюдения: {entry.observed_at}")
    if entry.accessed_at:
        parts.append(f"дата получения: {entry.accessed_at}")
    if entry.url:
        parts.append(sanitize_text(entry.url))
    if entry.note:
        parts.append(f"примечание: {sanitize_text(entry.note)}")
    return "; ".join(part for part in parts if part)


def template_notice(meta: RenderMeta) -> str | None:
    """Явная пометка о статусе шаблона (требование 4.6 ТЗ)."""

    if meta.template_is_builtin:
        return (
            "Требует проверки методики и оформления. Использован встроенный нейтральный "
            "шаблон: переданный шаблон организации отсутствует или не найден. "
            "Перед выдачей отчёта проверьте состав разделов, оформление и соответствие методике."
        )
    if meta.template_status == "requires_review":
        return (
            "Требует проверки оформления: версия шаблона имеет статус requires_review "
            "и не подтверждена экспертом."
        )
    return None


def stage_notice(meta: RenderMeta) -> str | None:
    if meta.stage == "final":
        return None
    return (
        "ЧЕРНОВИК. Документ сформирован для проверки и не является финальным артефактом "
        "утверждённой ревизии."
    )


def limitations(snapshot: Snapshot, meta: RenderMeta) -> list[str]:
    items = [
        "Отчёт сформирован сервисом report по зафиксированному снимку данных, переданному core; "
        "report не изменяет результат оценки и не выполняет расчёт стоимости.",
        "Результаты расчёта получены сервисом valuation; отчёт воспроизводит их без пересчёта.",
        "Документ не подписан электронной подписью: механизм подписи в платформе не реализован.",
        "Документ не является юридическим подтверждением стоимости без проверки и утверждения "
        "оценщиком в соответствии с применимыми требованиями.",
    ]
    if snapshot.assignment.restrictions:
        items.insert(
            0,
            f"Ограничения задания на оценку: {sanitize_text(snapshot.assignment.restrictions)}",
        )
    if meta.stage != "final":
        items.insert(0, "Документ имеет статус черновика и не подлежит выдаче как финальный отчёт.")
    return items


def ensure_utc(value: datetime) -> datetime:
    if value.tzinfo is None:
        return value.replace(tzinfo=timezone.utc)
    return value.astimezone(timezone.utc)
