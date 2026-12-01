"""XLSX-приложение к отчёту (openpyxl).

Листы: «Расчёт» (входные данные, подходы, шаги с формулами-значениями,
единицами и идентификаторами источников), «Аналоги», «Проверка».

Защита от spreadsheet formula injection: любая пользовательская строка,
начинающаяся с ``=``, ``+``, ``-``, ``@``, TAB или CR, записывается с префиксом
``'`` и остаётся текстом (см. ``escape_formula`` и тест
``test_xlsx.py::test_formula_injection_is_escaped``). Числовые значения
(Decimal/int/float) пишутся числами и не экранируются.
"""

from __future__ import annotations

import io
import logging
from datetime import date, datetime
from decimal import Decimal
from typing import Any

from openpyxl import Workbook
from openpyxl.styles import Alignment, Border, Font, PatternFill, Side
from openpyxl.utils import get_column_letter

from app.rendering.common import (
    DASH,
    RenderContext,
    adjustment_rows,
    approach_rows,
    fmt_date,
    fmt_datetime,
    sanitize_text,
    source_refs_text,
    stage_notice,
    template_notice,
    text_or_dash,
)

logger = logging.getLogger("app.render.xlsx")

UNSAFE_PREFIXES = ("=", "+", "-", "@", "\t", "\r", "\n")

TITLE_FONT = Font(name="DejaVu Sans", size=14, bold=True, color="FF1B2A44")
SECTION_FONT = Font(name="DejaVu Sans", size=11, bold=True, color="FF1B2A44")
HEADER_FONT = Font(name="DejaVu Sans", size=9, bold=True, color="FF10233A")
BODY_FONT = Font(name="DejaVu Sans", size=9)
NOTE_FONT = Font(name="DejaVu Sans", size=8, italic=True, color="FF555B66")
HEADER_FILL = PatternFill("solid", fgColor="FFE7EEF7")
SECTION_FILL = PatternFill("solid", fgColor="FFF4F6F9")
WARN_FILL = PatternFill("solid", fgColor="FFFFF1CC")
THIN = Side(style="thin", color="FFBFC7D5")
BORDER = Border(left=THIN, right=THIN, top=THIN, bottom=THIN)
WRAP = Alignment(wrap_text=True, vertical="top")
WRAP_RIGHT = Alignment(wrap_text=True, vertical="top", horizontal="right")

MONEY_FORMAT = "#,##0.00"
AREA_FORMAT = "#,##0.00"
SCORE_FORMAT = "0.0000"
WEIGHT_FORMAT = "0.0000"
PERCENT_FORMAT = "0.00"

PRICE_KIND_LABELS = {"offer": "предложение", "transaction": "сделка"}
ASSET_KIND_LABELS = {
    "residential_house": "жилой дом",
    "apartment": "квартира",
    "commercial": "коммерческая недвижимость",
    "land": "земельный участок",
    "other": "иной объект",
}


def escape_formula(value: str) -> str:
    """Экранировать строку, опасную как формула Excel/LibreOffice."""

    if not value:
        return value
    stripped = value.lstrip(" \t\r\n")
    if value.startswith(UNSAFE_PREFIXES) or (
        stripped != value and stripped.startswith(UNSAFE_PREFIXES)
    ):
        return "'" + value
    return value


def safe_cell(value: Any) -> Any:
    """Значение для ячейки: числа остаются числами, строки экранируются."""

    if value is None:
        return ""
    if isinstance(value, bool):
        return "да" if value else "нет"
    if isinstance(value, (int, float, Decimal)):
        return value
    if isinstance(value, (date, datetime)):
        return fmt_date(value)
    return escape_formula(sanitize_text(value))


def render_xlsx(context: RenderContext) -> bytes:
    workbook = Workbook()
    workbook.properties.creator = "ocenka-report"
    workbook.properties.title = f"Отчёт {context.meta.report_id}"

    calc_sheet = workbook.active
    calc_sheet.title = "Расчёт"
    _build_calculation_sheet(calc_sheet, context)

    comparables_sheet = workbook.create_sheet("Аналоги")
    _build_comparables_sheet(comparables_sheet, context)

    validation_sheet = workbook.create_sheet("Проверка")
    _build_validation_sheet(validation_sheet, context)

    buffer = io.BytesIO()
    workbook.save(buffer)
    return buffer.getvalue()


# --- вспомогательные средства записи ----------------------------------------


class _Writer:
    """Последовательная запись строк с оформлением и форматами чисел."""

    def __init__(self, sheet) -> None:
        self.sheet = sheet
        self.row = 1
        self.max_columns = 1

    def title(self, text: str) -> None:
        cell = self.sheet.cell(row=self.row, column=1, value=safe_cell(text))
        cell.font = TITLE_FONT
        self.sheet.merge_cells(
            start_row=self.row, start_column=1, end_row=self.row, end_column=8
        )
        self.row += 2

    def note(self, text: str, *, fill: PatternFill | None = None) -> None:
        cell = self.sheet.cell(row=self.row, column=1, value=safe_cell(text))
        cell.font = NOTE_FONT
        cell.alignment = WRAP
        if fill is not None:
            cell.fill = fill
        self.sheet.merge_cells(
            start_row=self.row, start_column=1, end_row=self.row, end_column=8
        )
        self.row += 1

    def section(self, text: str) -> None:
        cell = self.sheet.cell(row=self.row, column=1, value=safe_cell(text))
        cell.font = SECTION_FONT
        cell.fill = SECTION_FILL
        self.sheet.merge_cells(
            start_row=self.row, start_column=1, end_row=self.row, end_column=8
        )
        self.row += 1

    def kv(self, label: str, value: Any, number_format: str | None = None) -> None:
        label_cell = self.sheet.cell(row=self.row, column=1, value=safe_cell(label))
        label_cell.font = HEADER_FONT
        label_cell.fill = SECTION_FILL
        label_cell.border = BORDER
        label_cell.alignment = WRAP
        value_cell = self.sheet.cell(row=self.row, column=2, value=safe_cell(value))
        value_cell.font = BODY_FONT
        value_cell.border = BORDER
        value_cell.alignment = WRAP
        if number_format and isinstance(value_cell.value, (int, float)):
            value_cell.number_format = number_format
        self.sheet.merge_cells(
            start_row=self.row, start_column=2, end_row=self.row, end_column=8
        )
        self.row += 1

    def header(self, headers: list[str]) -> None:
        for index, header in enumerate(headers, start=1):
            cell = self.sheet.cell(row=self.row, column=index, value=safe_cell(header))
            cell.font = HEADER_FONT
            cell.fill = HEADER_FILL
            cell.border = BORDER
            cell.alignment = WRAP
        self.max_columns = max(self.max_columns, len(headers))
        self.row += 1

    def data(
        self,
        values: list[Any],
        *,
        formats: dict[int, str] | None = None,
        bold: bool = False,
        fill: PatternFill | None = None,
    ) -> None:
        formats = formats or {}
        for index, value in enumerate(values, start=1):
            converted = safe_cell(value)
            cell = self.sheet.cell(row=self.row, column=index, value=converted)
            cell.font = Font(name="DejaVu Sans", size=9, bold=bold)
            cell.border = BORDER
            cell.alignment = WRAP_RIGHT if index in formats else WRAP
            if index in formats and isinstance(converted, (int, float)):
                cell.number_format = formats[index]
            if fill is not None:
                cell.fill = fill
        self.max_columns = max(self.max_columns, len(values))
        self.row += 1

    def blank(self) -> None:
        self.row += 1

    def set_widths(self, widths: list[float]) -> None:
        for index, width in enumerate(widths, start=1):
            self.sheet.column_dimensions[get_column_letter(index)].width = width


def _money(value: Decimal | None) -> float | str:
    if value is None:
        return ""
    return float(value)


def _number(value: Decimal | None) -> float | str:
    if value is None:
        return ""
    return float(value)


# --- лист «Расчёт» ----------------------------------------------------------


def _build_calculation_sheet(sheet, context: RenderContext) -> None:
    snapshot = context.snapshot
    meta = context.meta
    writer = _Writer(sheet)

    writer.title("Расчёт стоимости объекта оценки")
    writer.kv("Идентификатор отчёта", str(meta.report_id))
    writer.kv("Проект", f"{snapshot.project.code} · {snapshot.project.title}")
    writer.kv("Ревизия проекта", snapshot.project.revision)
    writer.kv("Версия отчёта", meta.report_version)
    writer.kv("Стадия", meta.stage_label)
    writer.kv("Дата составления", fmt_date(meta.prepared_at))
    writer.kv("Ответственный", text_or_dash(meta.responsible))
    writer.kv("Шаблон", f"{meta.template_code} (версия {meta.template_version or DASH})")
    writer.kv("Идентификатор расчёта", str(snapshot.calculation.calculation_id))
    writer.kv("Методика", f"{snapshot.calculation.method_code} (версия {snapshot.calculation.method_version})")
    writer.kv("Валюта", context.currency)
    writer.kv("SHA-256 снимка входа", meta.input_hash)
    writer.blank()

    writer.section("Входные данные")
    writer.header(["Показатель", "Значение", "Единица"])
    writer.data(["Вид объекта", ASSET_KIND_LABELS.get(snapshot.asset.kind, snapshot.asset.kind), ""])
    writer.data(["Адрес", text_or_dash(snapshot.asset.address), ""])
    writer.data(["Кадастровый номер", text_or_dash(snapshot.asset.cadastral_no), ""])
    writer.data(
        ["Площадь", _number(snapshot.asset.area_m2), "м²"],
        formats={2: AREA_FORMAT},
    )
    writer.data(["Этажность", snapshot.asset.floors if snapshot.asset.floors is not None else "", ""])
    writer.data(["Год постройки", snapshot.asset.year_built if snapshot.asset.year_built is not None else "", ""])
    writer.data(["Дата оценки", fmt_date(snapshot.assignment.valuation_date), ""])
    writer.data(["Вид стоимости", snapshot.assignment.value_type, ""])
    writer.data(["Цель оценки", snapshot.assignment.purpose, ""])
    writer.data(["Заказчик", text_or_dash(snapshot.assignment.customer), ""])
    writer.blank()

    writer.section("Подходы и согласование")
    writer.header(
        ["Подход", "Стоимость", "Валюта", "Вес, %", "Вклад", "Применяется", "Примечание"]
    )
    rows, total_weight, total_contribution = approach_rows(snapshot)
    for row in rows:
        writer.data(
            [
                row.name,
                _money(row.value),
                context.currency,
                _number(row.weight),
                _money(row.contribution),
                "да" if row.applied else "нет",
                text_or_dash(row.note),
            ],
            formats={2: MONEY_FORMAT, 4: PERCENT_FORMAT, 5: MONEY_FORMAT},
        )
    writer.data(
        [
            "Итого по согласованию",
            _money(snapshot.calculation.value),
            context.currency,
            _number(total_weight),
            _money(total_contribution),
            "",
            "",
        ],
        formats={2: MONEY_FORMAT, 4: PERCENT_FORMAT, 5: MONEY_FORMAT},
        bold=True,
        fill=SECTION_FILL,
    )
    if total_weight is not None and abs(total_weight - Decimal(100)) > Decimal("0.01"):
        writer.note(
            f"Сумма весов подходов равна {float(total_weight):.2f} % — согласование требует проверки.",
            fill=WARN_FILL,
        )
    writer.blank()

    writer.section("Шаги расчёта")
    writer.header(
        ["№", "Код", "Наименование", "Формула", "Значение", "Единица", "Источники"]
    )
    steps = sorted(snapshot.calculation.steps, key=lambda step: step.step_no)
    if steps:
        for step in steps:
            writer.data(
                [
                    step.step_no,
                    step.code,
                    step.label,
                    text_or_dash(step.formula),
                    _money(step.output),
                    text_or_dash(step.unit),
                    _source_refs_display(context, step.source_refs),
                ],
                formats={1: "0", 5: MONEY_FORMAT},
            )
    else:
        writer.data(["", "", "Пошаговый расчёт не передан в снимке.", "", "", "", ""])
    writer.data(
        [
            "",
            "",
            "Итоговая стоимость",
            "",
            _money(snapshot.calculation.value),
            context.currency,
            "",
        ],
        formats={5: MONEY_FORMAT},
        bold=True,
        fill=SECTION_FILL,
    )
    writer.blank()

    notice = template_notice(meta)
    if notice:
        writer.note(notice, fill=WARN_FILL)
    draft_notice = stage_notice(meta)
    if draft_notice:
        writer.note(draft_notice, fill=WARN_FILL)
    if context.warnings:
        for warning in context.warnings:
            writer.note(f"Предупреждение формирования: {warning}")
    for warning in snapshot.calculation.warnings:
        writer.note(f"Предупреждение расчёта: {warning}")

    writer.set_widths([34, 18, 10, 10, 16, 12, 34])


# --- лист «Аналоги» ---------------------------------------------------------


def _build_comparables_sheet(sheet, context: RenderContext) -> None:
    snapshot = context.snapshot
    writer = _Writer(sheet)
    writer.title("Аналоги (сравнительный подход)")
    writer.kv("Проект", f"{snapshot.project.code} · {snapshot.project.title}")
    writer.kv("Ревизия проекта", snapshot.project.revision)
    writer.kv("Дата оценки", fmt_date(snapshot.assignment.valuation_date))
    writer.kv("Валюта", context.currency)
    writer.blank()

    if not snapshot.comparables:
        writer.note("Аналоги не представлены в зафиксированном снимке.")
        writer.set_widths([24, 18, 18, 30, 14, 30])
        return

    writer.header(
        [
            "№",
            "Идентификатор наблюдения",
            "Источник",
            "URL",
            "Дата наблюдения",
            "Адрес",
            "Цена",
            "Валюта",
            "Тип цены",
            "Площадь, м²",
            "Цена за м²",
            "Score",
            "Вес",
            "Учитывается",
            "Причина выбора",
            "Источник [№]",
        ]
    )
    for index, comparable in enumerate(snapshot.comparables, start=1):
        number = (
            context.comparable_source_numbers[index - 1]
            if index - 1 < len(context.comparable_source_numbers)
            else None
        )
        writer.data(
            [
                index,
                text_or_dash(comparable.observation_id),
                text_or_dash(comparable.source),
                text_or_dash(comparable.source_url),
                fmt_date(comparable.observed_at),
                text_or_dash(comparable.address),
                _money(comparable.price),
                comparable.currency or context.currency,
                PRICE_KIND_LABELS.get(comparable.price_kind or "", ""),
                _number(comparable.area_m2),
                _number(comparable.price_per_m2),
                comparable.score if comparable.score is not None else "",
                _number(comparable.weight),
                "да" if comparable.included else ("нет" if comparable.included is False else ""),
                text_or_dash(comparable.selection_reason),
                source_refs_text([number]) if number else "",
            ],
            formats={
                7: MONEY_FORMAT,
                10: AREA_FORMAT,
                11: MONEY_FORMAT,
                12: SCORE_FORMAT,
                13: WEIGHT_FORMAT,
            },
        )
    writer.blank()

    rows, truncated = adjustment_rows(snapshot)
    writer.section("Корректировки")
    writer.header(["Аналог", "Фактор", "Изменение, %", "Сумма", "Примечание"])
    if rows:
        for row in rows:
            writer.data(
                [
                    f"Аналог {row.comparable_number}",
                    row.factor,
                    _number(row.percent),
                    _money(row.amount),
                    text_or_dash(row.note),
                ],
                formats={3: PERCENT_FORMAT, 4: MONEY_FORMAT},
            )
        if truncated:
            writer.note("Показаны первые 2000 корректировок: снимок содержит больше строк.")
    else:
        writer.data(["", "Корректировки не представлены в снимке.", "", "", ""])

    writer.set_widths([5, 22, 18, 34, 14, 34, 14, 8, 12, 12, 14, 10, 10, 12, 40, 12])


# --- лист «Проверка» --------------------------------------------------------


def _build_validation_sheet(sheet, context: RenderContext) -> None:
    snapshot = context.snapshot
    writer = _Writer(sheet)
    writer.title("Проверка (протокол findings)")
    writer.kv("Проект", f"{snapshot.project.code} · {snapshot.project.title}")
    writer.kv("Ревизия проекта", snapshot.project.revision)
    validation = snapshot.validation
    if validation is None:
        writer.note(
            "Проверка не выполнялась: протокол отсутствует в зафиксированном снимке.",
            fill=WARN_FILL,
        )
        writer.set_widths([14, 16, 30, 60, 30])
        return

    writer.kv("Идентификатор проверки", str(validation.validation_id))
    writer.kv("Статус", validation.status)
    writer.kv("Версия правил", text_or_dash(validation.rules_version))
    writer.kv("Выполнена", fmt_datetime(validation.created_at))
    writer.blank()

    writer.header(["Код", "Важность", "Место", "Замечание", "Доказательства"])
    if validation.findings:
        for finding in validation.findings:
            writer.data(
                [
                    finding.code,
                    finding.severity,
                    text_or_dash(finding.location),
                    finding.message,
                    ", ".join(finding.evidence_ids[:10]) or DASH,
                ]
            )
    else:
        writer.data(["", "", "", "Замечаний нет.", ""])

    errors = sum(1 for finding in validation.findings if finding.severity == "error")
    warnings = sum(1 for finding in validation.findings if finding.severity == "warning")
    infos = sum(1 for finding in validation.findings if finding.severity == "info")
    writer.blank()
    writer.note(f"Итого: ошибок {errors}, предупреждений {warnings}, info {infos}.")
    writer.set_widths([14, 16, 30, 60, 30])


def _source_refs_display(context: RenderContext, refs: list[str]) -> str:
    """Идентификаторы источников с их номерами: ``obs-syn-0001 [1]``."""

    parts: list[str] = []
    for ref in refs:
        number = context.source_numbers.get(ref.strip().lower())
        parts.append(f"{ref} [{number}]" if number else ref)
    return ", ".join(parts) or DASH
