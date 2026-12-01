"""Рендеринг отчёта в DOCX (python-docx).

Два режима:

* **встроенный нейтральный шаблон** — используется, если шаблон организации не
  передан/не найден; содержит явную пометку «Требует проверки методики и
  оформления»;
* **шаблон организации** — DOCX из S3, в котором подставляются документированные
  плейсхолдеры ``{{...}}``; сформированные разделы вставляются в позицию
  маркера ``{{REPORT_BODY}}`` либо добавляются в конец документа.

Обязательные разделы: титул, задание на оценку, сведения об объекте, аналоги
(таблица), корректировки (таблица), расчёт по подходам и согласование
(таблица + шаги), источники (нумерованные, с URL/датами/идентификаторами),
проверка (протокол findings), ограничения, приложения, версия/дата/ответственный.
"""

from __future__ import annotations

import io
import logging
import re
from decimal import Decimal

from docx import Document
from docx.document import Document as DocumentType
from docx.enum.table import WD_TABLE_ALIGNMENT
from docx.enum.text import WD_ALIGN_PARAGRAPH
from docx.oxml import OxmlElement
from docx.oxml.ns import qn
from docx.shared import Mm, Pt, RGBColor
from docx.table import _Cell

from app.rendering.charts import bar_chart_png
from app.rendering.common import (
    DASH,
    RenderContext,
    adjustment_rows,
    approach_rows,
    body_lines,
    fmt_bool,
    fmt_date,
    fmt_datetime,
    fmt_decimal,
    fmt_money,
    fmt_money_compact,
    fmt_percent,
    fmt_score,
    fmt_weight,
    limitations,
    sanitize_text,
    source_numbers_for_refs,
    source_refs_text,
    source_text,
    stage_notice,
    template_notice,
    text_or_dash,
)

logger = logging.getLogger("app.render.docx")

FONT = "DejaVu Sans"
MONO_FONT = "DejaVu Sans Mono"
CONTENT_WIDTH_MM = 175
PLACEHOLDER_RE = re.compile(r"\{\{\s*([A-Za-z0-9_.]+)\s*\}\}")
BODY_MARKER = "{{REPORT_BODY}}"
NOTICE_COLOR = RGBColor(0x8A, 0x1B, 0x00)
MUTED_COLOR = RGBColor(0x55, 0x5B, 0x66)

ASSET_KIND_LABELS = {
    "residential_house": "жилой дом",
    "apartment": "квартира",
    "commercial": "коммерческая недвижимость",
    "land": "земельный участок",
    "other": "иной объект",
}
SEVERITY_LABELS = {"error": "ошибка", "warning": "предупреждение", "info": "информация"}
VALIDATION_LABELS = {
    "passed": "пройдена",
    "failed": "не пройдена",
    "warnings": "пройдена с предупреждениями",
}


def render_docx(context: RenderContext, template_bytes: bytes | None = None) -> bytes:
    """Сформировать DOCX. ``template_bytes=None`` — встроенный нейтральный шаблон."""

    if template_bytes:
        document = _load_template(template_bytes)
        _fill_placeholders(document, context)
        _insert_body(document, context)
        _ensure_footer(document, context)
    else:
        document = _new_document()
        _build_title_page(document, context)
        document.add_page_break()
        _build_body(document, context)
        _add_footer(document, context)

    buffer = io.BytesIO()
    document.save(buffer)
    return buffer.getvalue()


# --- документ, стили, поля --------------------------------------------------


def _new_document() -> DocumentType:
    document = Document()
    for section in document.sections:
        section.page_width = Mm(210)
        section.page_height = Mm(297)
        section.left_margin = Mm(20)
        section.right_margin = Mm(15)
        section.top_margin = Mm(18)
        section.bottom_margin = Mm(18)
        section.footer_distance = Mm(10)
    _configure_styles(document)
    return document


def _load_template(template_bytes: bytes) -> DocumentType:
    document = Document(io.BytesIO(template_bytes))
    _configure_styles(document)
    return document


def _set_rfonts(element, font_name: str) -> None:
    rpr = element.get_or_add_rPr()
    rfonts = rpr.find(qn("w:rFonts"))
    if rfonts is None:
        rfonts = OxmlElement("w:rFonts")
        rpr.insert(0, rfonts)
    for attribute in ("w:ascii", "w:hAnsi", "w:cs", "w:eastAsia"):
        rfonts.set(qn(attribute), font_name)


def _configure_styles(document: DocumentType) -> None:
    try:
        normal = document.styles["Normal"]
    except KeyError:  # pragma: no cover - шаблон без стиля Normal
        return
    normal.font.name = FONT
    normal.font.size = Pt(10.5)
    _set_rfonts(normal.element, FONT)
    lang = OxmlElement("w:lang")
    lang.set(qn("w:val"), "ru-RU")
    lang.set(qn("w:eastAsia"), "ru-RU")
    normal.element.get_or_add_rPr().append(lang)


def _style_run(run, *, size: float | None = None, bold: bool | None = None,
               italic: bool | None = None, color: RGBColor | None = None,
               font: str = FONT) -> None:
    run.font.name = font
    _set_rfonts(run._r, font)
    if size is not None:
        run.font.size = Pt(size)
    if bold is not None:
        run.font.bold = bold
    if italic is not None:
        run.font.italic = italic
    if color is not None:
        run.font.color.rgb = color


def _paragraph(document: DocumentType, text: str = "", *, size: float = 10.5,
               bold: bool = False, italic: bool = False, color: RGBColor | None = None,
               align=None, space_before: float | None = None,
               space_after: float | None = None, keep_with_next: bool = False,
               font: str = FONT):
    paragraph = document.add_paragraph()
    paragraph.alignment = align if align is not None else WD_ALIGN_PARAGRAPH.LEFT
    if space_before is not None:
        paragraph.paragraph_format.space_before = Pt(space_before)
    if space_after is not None:
        paragraph.paragraph_format.space_after = Pt(space_after)
    if keep_with_next:
        paragraph.paragraph_format.keep_with_next = True
    if text:
        run = paragraph.add_run(sanitize_text(text))
        _style_run(run, size=size, bold=bold, italic=italic, color=color, font=font)
    return paragraph


def _heading(document: DocumentType, text: str, level: int = 1) -> None:
    """Заголовок раздела со стилем Heading N.

    Стиль нужен не только для вида: Word строит по нему навигацию и оглавление,
    поэтому «жирный абзац» здесь недопустим. Оформление (шрифт, цвет, отступы)
    задаётся поверх стиля, чтобы дизайн отчёта не менялся.
    """
    size = 14.0 if level == 1 else 11.5
    paragraph = document.add_paragraph(style=f"Heading {1 if level == 1 else 2}")
    paragraph.alignment = WD_ALIGN_PARAGRAPH.LEFT
    paragraph.paragraph_format.space_before = Pt(12 if level == 1 else 8)
    paragraph.paragraph_format.space_after = Pt(4)
    paragraph.paragraph_format.keep_with_next = True
    run = paragraph.add_run(sanitize_text(text))
    _style_run(run, size=size, bold=True, color=RGBColor(0x11, 0x2A, 0x44))
    return paragraph


def _bullet(document: DocumentType, text: str, *, size: float = 10) -> None:
    paragraph = document.add_paragraph(style=None)
    paragraph.paragraph_format.left_indent = Mm(6)
    paragraph.paragraph_format.space_after = Pt(2)
    run = paragraph.add_run("• " + sanitize_text(text))
    _style_run(run, size=size)


def _note(document: DocumentType, text: str) -> None:
    _paragraph(document, text, size=9, italic=True, color=MUTED_COLOR, space_after=4)


def _add_field(paragraph, code: str, *, size: float = 8) -> None:
    """Вставить поле Word (PAGE/NUMPAGES) в параграф."""

    run = paragraph.add_run()
    _style_run(run, size=size, color=MUTED_COLOR)
    begin = OxmlElement("w:fldChar")
    begin.set(qn("w:fldCharType"), "begin")
    instruction = OxmlElement("w:instrText")
    instruction.set(qn("xml:space"), "preserve")
    instruction.text = f" {code} "
    separate = OxmlElement("w:fldChar")
    separate.set(qn("w:fldCharType"), "separate")
    placeholder = OxmlElement("w:t")
    placeholder.text = "1"
    end = OxmlElement("w:fldChar")
    end.set(qn("w:fldCharType"), "end")
    for element in (begin, instruction, separate, placeholder, end):
        run._r.append(element)


def _footer_text(context: RenderContext) -> str:
    return (
        f"{context.snapshot.project.code} · отчёт {context.meta.report_version} · "
        f"{context.meta.stage_label.lower()} · стр. "
    )


def _add_footer(document: DocumentType, context: RenderContext) -> None:
    for section in document.sections:
        footer = section.footer
        footer.is_linked_to_previous = False
        paragraph = footer.paragraphs[0] if footer.paragraphs else footer.add_paragraph()
        paragraph.text = ""
        paragraph.alignment = WD_ALIGN_PARAGRAPH.CENTER
        run = paragraph.add_run(_footer_text(context))
        _style_run(run, size=8, color=MUTED_COLOR)
        _add_field(paragraph, "PAGE")
        run = paragraph.add_run(" из ")
        _style_run(run, size=8, color=MUTED_COLOR)
        _add_field(paragraph, "NUMPAGES")


def _ensure_footer(document: DocumentType, context: RenderContext) -> None:
    """В шаблоне организации не затирать готовый футер, но добавить нумерацию."""

    for section in document.sections:
        footer = section.footer
        footer.is_linked_to_previous = False
        existing = "".join(paragraph.text for paragraph in footer.paragraphs).strip()
        if existing:
            paragraph = footer.paragraphs[-1]
            separator = paragraph.add_run("  ·  ")
            _style_run(separator, size=8, color=MUTED_COLOR)
            _add_field(paragraph, "PAGE")
            run = paragraph.add_run(" из ")
            _style_run(run, size=8, color=MUTED_COLOR)
            _add_field(paragraph, "NUMPAGES")
            continue
        paragraph = footer.paragraphs[0] if footer.paragraphs else footer.add_paragraph()
        paragraph.text = ""
        paragraph.alignment = WD_ALIGN_PARAGRAPH.CENTER
        run = paragraph.add_run(_footer_text(context))
        _style_run(run, size=8, color=MUTED_COLOR)
        _add_field(paragraph, "PAGE")
        run = paragraph.add_run(" из ")
        _style_run(run, size=8, color=MUTED_COLOR)
        _add_field(paragraph, "NUMPAGES")


# --- таблицы ----------------------------------------------------------------


def _shade(cell: _Cell, hex_color: str) -> None:
    tc_pr = cell._tc.get_or_add_tcPr()
    shading = OxmlElement("w:shd")
    shading.set(qn("w:val"), "clear")
    shading.set(qn("w:color"), "auto")
    shading.set(qn("w:fill"), hex_color)
    tc_pr.append(shading)


def _repeat_header(row) -> None:
    tr_pr = row._tr.get_or_add_trPr()
    header = OxmlElement("w:tblHeader")
    header.set(qn("w:val"), "true")
    tr_pr.append(header)


def _set_cell(cell: _Cell, value: str, *, bold: bool = False, size: float = 8.5,
              align=None) -> None:
    paragraph = cell.paragraphs[0]
    paragraph.text = ""
    paragraph.alignment = align if align is not None else WD_ALIGN_PARAGRAPH.LEFT
    paragraph.paragraph_format.space_after = Pt(0)
    run = paragraph.add_run(sanitize_text(value))
    _style_run(run, size=size, bold=bold)


def _widths(weights: list[float]) -> list:
    total = sum(weights) or 1.0
    return [Mm(CONTENT_WIDTH_MM * weight / total) for weight in weights]


def _table(document: DocumentType, headers: list[str], rows: list[list[str]], *,
           weights: list[float] | None = None, right_columns: set[int] | None = None,
           font_size: float = 8.5) -> None:
    if not rows:
        return
    table = document.add_table(rows=1, cols=len(headers))
    try:
        table.style = "Table Grid"
    except KeyError:  # pragma: no cover - шаблон без стиля Table Grid
        pass
    table.alignment = WD_TABLE_ALIGNMENT.CENTER
    table.autofit = False
    column_weights = weights or [1.0] * len(headers)
    widths = _widths(column_weights)
    for index, width in enumerate(widths):
        table.columns[index].width = width
    # Фиксированная раскладка: иначе Word/LibreOffice пересчитывает ширины и
    # заголовки вроде «Площадь, м²» ломаются посреди слова.
    layout = OxmlElement("w:tblLayout")
    layout.set(qn("w:type"), "fixed")
    table._tbl.tblPr.append(layout)
    table_props = table._tbl.tblPr
    margins = OxmlElement("w:tblCellMar")
    for side in ("left", "right"):
        node = OxmlElement(f"w:{side}")
        node.set(qn("w:w"), "57")
        node.set(qn("w:type"), "dxa")
        margins.append(node)
    table_props.append(margins)

    right_columns = right_columns or set()
    header_row = table.rows[0]
    _repeat_header(header_row)
    for index, header in enumerate(headers):
        cell = header_row.cells[index]
        cell.width = widths[index]
        _shade(cell, "E7EEF7")
        _set_cell(
            cell,
            header,
            bold=True,
            size=font_size,
            align=WD_ALIGN_PARAGRAPH.RIGHT if index in right_columns else WD_ALIGN_PARAGRAPH.LEFT,
        )

    for values in rows:
        row = table.add_row()
        for index, value in enumerate(values):
            cell = row.cells[index]
            cell.width = widths[index]
            _set_cell(
                cell,
                value,
                size=font_size,
                align=(
                    WD_ALIGN_PARAGRAPH.RIGHT if index in right_columns else WD_ALIGN_PARAGRAPH.LEFT
                ),
            )
    _paragraph(document, "", size=4, space_after=2)


def _kv_table(document: DocumentType, rows: list[tuple[str, str]], *,
              font_size: float = 9) -> None:
    filtered = [(label, value) for label, value in rows if value not in ("", None)]
    if not filtered:
        return
    table = document.add_table(rows=len(filtered), cols=2)
    try:
        table.style = "Table Grid"
    except KeyError:  # pragma: no cover
        pass
    table.autofit = False
    widths = _widths([34, 66])
    for index, width in enumerate(widths):
        table.columns[index].width = width
    for row, (label, value) in zip(table.rows, filtered):
        row.cells[0].width = widths[0]
        row.cells[1].width = widths[1]
        _shade(row.cells[0], "F4F6F9")
        _set_cell(row.cells[0], label, bold=True, size=font_size)
        _set_cell(row.cells[1], value, size=font_size)
    _paragraph(document, "", size=4, space_after=2)


def _notice_box(document: DocumentType, text: str) -> None:
    """Выделенная рамкой и фоном пометка (абзац, а не таблица)."""

    paragraph = document.add_paragraph()
    paragraph.paragraph_format.space_before = Pt(6)
    paragraph.paragraph_format.space_after = Pt(8)
    paragraph.paragraph_format.left_indent = Mm(2)
    paragraph.paragraph_format.right_indent = Mm(2)
    properties = paragraph._p.get_or_add_pPr()
    shading = OxmlElement("w:shd")
    shading.set(qn("w:val"), "clear")
    shading.set(qn("w:color"), "auto")
    shading.set(qn("w:fill"), "FFF1CC")
    borders = OxmlElement("w:pBdr")
    for edge in ("top", "left", "bottom", "right"):
        border = OxmlElement(f"w:{edge}")
        border.set(qn("w:val"), "single")
        border.set(qn("w:sz"), "8")
        border.set(qn("w:space"), "4")
        border.set(qn("w:color"), "C9A227")
        borders.append(border)
    # Порядок дочерних элементов w:pPr по схеме: pBdr перед shd и до spacing/ind.
    properties.insert(0, shading)
    properties.insert(0, borders)
    run = paragraph.add_run(sanitize_text(text))
    _style_run(run, size=10, bold=True, color=NOTICE_COLOR)


# --- титул ------------------------------------------------------------------


def _build_title_page(document: DocumentType, context: RenderContext) -> None:
    snapshot = context.snapshot
    meta = context.meta

    _paragraph(document, "Платформа Ocenka · сервис формирования отчётов", size=9,
               color=MUTED_COLOR, align=WD_ALIGN_PARAGRAPH.CENTER, space_after=36)
    _paragraph(document, "ОТЧЁТ ОБ ОЦЕНКЕ", size=24, bold=True,
               align=WD_ALIGN_PARAGRAPH.CENTER, space_after=6)
    _paragraph(document, snapshot.project.title, size=15,
               align=WD_ALIGN_PARAGRAPH.CENTER, space_after=4)
    if snapshot.asset.address:
        _paragraph(document, snapshot.asset.address, size=11,
                   align=WD_ALIGN_PARAGRAPH.CENTER, space_after=24)
    else:
        _paragraph(document, "", size=8, space_after=18)

    total = snapshot.calculation.value
    _kv_table(
        document,
        [
            ("Номер отчёта", f"{snapshot.project.code}-ОТ-{context.meta.report_version}"),
            ("Версия отчёта", context.meta.report_version),
            ("Стадия", meta.stage_label),
            ("Дата составления", fmt_date(meta.prepared_at)),
            ("Ответственный", text_or_dash(meta.responsible)),
            ("Заказчик", text_or_dash(snapshot.assignment.customer)),
            ("Дата оценки", fmt_date(snapshot.assignment.valuation_date)),
            (
                "Итоговая стоимость",
                fmt_money(total, context.currency) if total is not None else DASH,
            ),
            ("Шаблон", f"{meta.template_code} (версия {meta.template_version or DASH})"),
        ],
        font_size=10,
    )

    notice = template_notice(meta)
    if notice:
        _notice_box(document, notice)
    draft_notice = stage_notice(meta)
    if draft_notice:
        _notice_box(document, draft_notice)

    _paragraph(
        document,
        "Документ сформирован автоматически. Электронная подпись не реализована: "
        "отчёт не является подписанным документом.",
        size=9,
        italic=True,
        color=MUTED_COLOR,
        space_before=18,
        align=WD_ALIGN_PARAGRAPH.LEFT,
    )


# --- разделы ----------------------------------------------------------------


def _build_body(document: DocumentType, context: RenderContext) -> None:
    _section_assignment(document, context)
    _section_asset(document, context)
    _section_comparables(document, context)
    _section_adjustments(document, context)
    _section_calculation(document, context)
    _section_rent(document, context)
    _section_draft(document, context)
    _section_sources(document, context)
    _section_validation(document, context)
    _section_limitations(document, context)
    _section_appendices(document, context)
    _section_meta(document, context)


def _section_assignment(document: DocumentType, context: RenderContext) -> None:
    snapshot = context.snapshot
    assignment = snapshot.assignment
    _heading(document, "1. Задание на оценку")
    _kv_table(
        document,
        [
            ("Цель оценки", assignment.purpose),
            ("Вид стоимости", assignment.value_type),
            ("Дата оценки", fmt_date(assignment.valuation_date)),
            ("Заказчик", text_or_dash(assignment.customer)),
            ("Основание", text_or_dash(assignment.basis)),
            ("Проект", f"{snapshot.project.code} · {snapshot.project.title}"),
            ("Ревизия проекта", str(snapshot.project.revision)),
            ("Ответственный", text_or_dash(snapshot.project.assignee or context.meta.responsible)),
        ],
    )
    # Исполнитель и СРО из профиля (CORE-15): печатаются только если заполнены.
    appraiser = snapshot.appraiser
    if appraiser is not None:
        rows = [("Исполнитель", text_or_dash(appraiser.full_name))]
        if appraiser.sro_registry:
            rows.append(("Реестр СРО", text_or_dash(appraiser.sro_registry)))
        if appraiser.sro_number:
            rows.append(("Номер в реестре СРО", text_or_dash(appraiser.sro_number)))
        if appraiser.email:
            rows.append(("E-mail исполнителя", text_or_dash(appraiser.email)))
        _paragraph(document, "Исполнитель отчёта", size=10, bold=True, space_before=6)
        _kv_table(document, rows)
    if assignment.restrictions:
        _note(document, f"Ограничения задания: {sanitize_text(assignment.restrictions)}")


def _section_asset(document: DocumentType, context: RenderContext) -> None:
    asset = context.snapshot.asset
    _heading(document, "2. Сведения об объекте оценки")
    coordinates = DASH
    if asset.lat is not None and asset.lon is not None:
        coordinates = f"{asset.lat:.6f}, {asset.lon:.6f}"
    _kv_table(
        document,
        [
            ("Вид объекта", ASSET_KIND_LABELS.get(asset.kind, asset.kind)),
            ("Адрес", text_or_dash(asset.address)),
            ("Регион", text_or_dash(asset.region)),
            ("Населённый пункт", text_or_dash(asset.city)),
            ("Кадастровый номер", text_or_dash(asset.cadastral_no)),
            ("Площадь, м²", fmt_decimal(asset.area_m2)),
            ("Этажность", str(asset.floors) if asset.floors is not None else DASH),
            ("Год постройки", str(asset.year_built) if asset.year_built is not None else DASH),
            ("Стены", text_or_dash(asset.walls)),
            ("Состояние", text_or_dash(asset.condition)),
            ("Координаты", coordinates),
        ],
    )
    if asset.attributes:
        _paragraph(document, "Дополнительные характеристики", size=10, bold=True, space_before=4)
        _table(
            document,
            ["Показатель", "Значение"],
            [[key, text_or_dash(value)] for key, value in asset.attributes.items()],
            weights=[40, 60],
        )


def _section_comparables(document: DocumentType, context: RenderContext) -> None:
    snapshot = context.snapshot
    _heading(document, "3. Аналоги (сравнительный подход)")
    comparables = snapshot.comparables
    if not comparables:
        _paragraph(document, "Аналоги не представлены в зафиксированном снимке.")
        return
    rows: list[list[str]] = []
    for index, comparable in enumerate(comparables, start=1):
        rows.append(
            [
                str(index),
                source_refs_text(
                    [context.comparable_source_numbers[index - 1]]
                    if index - 1 < len(context.comparable_source_numbers)
                    else []
                ),
                text_or_dash(comparable.address),
                fmt_date(comparable.observed_at),
                fmt_decimal(comparable.area_m2),
                fmt_money_compact(comparable.price, comparable.currency or context.currency),
                fmt_decimal(comparable.price_per_m2),
                fmt_score(comparable.score),
                fmt_weight(comparable.weight),
                fmt_bool(comparable.included),
            ]
        )
    _table(
        document,
        ["№", "Источник", "Адрес", "Дата", "Площадь", "Цена", "Цена/м²", "Score", "Вес", "Учёт"],
        rows,
        weights=[4, 10, 18, 11, 11, 14, 13, 7, 7, 8],
        right_columns={0, 4, 5, 6, 7, 8},
        font_size=7.0,
    )
    reasons = [
        (index, comparable.selection_reason)
        for index, comparable in enumerate(comparables, start=1)
        if comparable.selection_reason
    ]
    if reasons:
        _paragraph(document, "Причины выбора аналогов", size=10, bold=True, space_before=4)
        for index, reason in reasons:
            _bullet(document, f"Аналог {index}: {sanitize_text(reason)}", size=9)


def _section_adjustments(document: DocumentType, context: RenderContext) -> None:
    _heading(document, "4. Корректировки")
    rows, truncated = adjustment_rows(context.snapshot)
    if not rows:
        _paragraph(document, "Корректировки не представлены в зафиксированном снимке.")
        return
    table_rows = [
        [
            f"Аналог {row.comparable_number}",
            row.factor,
            fmt_percent(row.percent),
            fmt_money_compact(row.amount, context.currency),
            text_or_dash(row.note),
        ]
        for row in rows
    ]
    _table(
        document,
        ["Аналог", "Фактор", "Изм., %", "Сумма", "Примечание"],
        table_rows,
        weights=[14, 20, 15, 17, 34],
        right_columns={2, 3},
        font_size=8,
    )
    if truncated:
        _note(document, "Показаны первые 2000 корректировок: снимок содержит больше строк.")


def _section_calculation(document: DocumentType, context: RenderContext) -> None:
    snapshot = context.snapshot
    calculation = snapshot.calculation
    _heading(document, "5. Расчёт по подходам и согласование")
    _kv_table(
        document,
        [
            ("Методика", calculation.method_code),
            ("Версия методики", str(calculation.method_version)),
            ("Идентификатор расчёта", str(calculation.calculation_id)),
            ("Статус расчёта", text_or_dash(calculation.status)),
            ("Время расчёта", fmt_datetime(calculation.computed_at)),
            ("Валюта", context.currency),
        ],
    )

    rows, total_weight, total_contribution = approach_rows(snapshot)
    table_rows = [
        [
            row.name,
            fmt_money_compact(row.value, context.currency),
            fmt_percent(row.weight),
            fmt_money_compact(row.contribution, context.currency),
            fmt_bool(row.applied),
            text_or_dash(row.note),
        ]
        for row in rows
    ]
    table_rows.append(
        [
            "Итого по согласованию",
            fmt_money_compact(calculation.value, context.currency),
            fmt_percent(total_weight) if total_weight is not None else DASH,
            fmt_money(total_contribution, context.currency),
            DASH,
            DASH,
        ]
    )
    _table(
        document,
        ["Подход", "Стоимость", "Вес", "Вклад", "Прим.", "Примечание"],
        table_rows,
        weights=[24, 17, 11, 16, 10, 22],
        right_columns={1, 2, 3},
        font_size=8.5,
    )
    _approach_chart(document, context, rows)
    _paragraph(
        document,
        f"Итоговая стоимость: {fmt_money(calculation.value, context.currency)}",
        size=11,
        bold=True,
        space_before=2,
    )
    if total_weight is not None and abs(total_weight - 100) > Decimal("0.01"):
        _note(
            document,
            f"Сумма весов подходов равна {fmt_percent(total_weight)} — согласование требует проверки.",
        )

    _paragraph(document, "Шаги расчёта", size=10, bold=True, space_before=6)
    steps = sorted(calculation.steps, key=lambda step: step.step_no)
    if not steps:
        _paragraph(document, "Пошаговый расчёт не передан в зафиксированном снимке.")
        return
    step_rows: list[list[str]] = []
    for step in steps:
        step_rows.append(
            [
                str(step.step_no),
                step.code,
                step.label,
                text_or_dash(step.formula),
                fmt_decimal(step.output, places=2),
                text_or_dash(step.unit),
                source_refs_text(source_numbers_for_refs(context, step.source_refs)),
            ]
        )
    _table(
        document,
        ["№", "Код", "Показатель", "Формула", "Значение", "Единица", "Источники"],
        step_rows,
        weights=[4, 11, 24, 25, 13, 10, 13],
        right_columns={0, 4},
        font_size=7.0,
    )


def _approach_chart(document: DocumentType, context: RenderContext, rows) -> None:
    """Столбчатая диаграмма результатов подходов (график в отчёте).

    Диаграмма рисуется без внешних библиотек (см. app/rendering/charts.py) и
    вставляется перед итоговой строкой стоимости; расшифровка цветов — в подписи.
    """
    import tempfile
    from pathlib import Path

    applied = [row for row in rows if row.applied and row.value is not None]
    if len(applied) < 2:
        return
    bars = [(row.name, float(row.value)) for row in applied]
    with tempfile.TemporaryDirectory(prefix="chart-") as tmp:
        path = Path(tmp) / "approaches.png"
        try:
            bar_chart_png(bars, path)
            document.add_picture(str(path), width=Mm(150))
        except Exception as exc:  # noqa: BLE001 - диаграмма не должна валить отчёт
            import logging

            logging.getLogger(__name__).warning("approach chart skipped: %s", exc)
            return
    legend = "; ".join(f"{row.name} — {fmt_money(row.value, context.currency)}" for row in applied)
    _paragraph(
        document,
        "Рисунок 1. Результаты подходов к оценке: " + legend,
        size=8.5,
        italic=True,
        color=MUTED_COLOR,
        space_before=2,
        space_after=6,
    )


def _section_draft(document: DocumentType, context: RenderContext) -> None:
    draft = context.snapshot.draft
    _heading(document, "6. Разделы отчёта (утверждённый текст)")
    if draft is None:
        _paragraph(document, "Текст отчёта не передан: черновик отсутствует в снимке.")
        return
    _note(
        document,
        f"Черновик {draft.draft_id} · ревизия {draft.revision} · статус {draft.status} · "
        f"генератор {text_or_dash(draft.generator)}"
        + (f" · модель {draft.model_version}" if draft.model_version else ""),
    )
    if not draft.sections:
        _paragraph(document, "Черновик не содержит разделов.")
        return
    for section in draft.sections:
        _heading(document, section.title, level=2)
        lines = body_lines(section.body)
        if not lines:
            _paragraph(document, "Раздел не заполнен.")
        for line in lines:
            _paragraph(document, line)
        if section.evidence_ids:
            shown = ", ".join(section.evidence_ids[:20])
            suffix = "" if len(section.evidence_ids) <= 20 else f" и ещё {len(section.evidence_ids) - 20}"
            _note(document, f"Доказательства: {shown}{suffix}")


def _section_sources(document: DocumentType, context: RenderContext) -> None:
    _heading(document, "7. Источники")
    if not context.sources:
        _paragraph(document, "Источники не переданы в зафиксированном снимке.")
        return
    for entry in context.sources:
        _paragraph(document, f"{entry.number}. {source_text(entry)}", size=9.5, space_after=3)


def _section_validation(document: DocumentType, context: RenderContext) -> None:
    validation = context.snapshot.validation
    _heading(document, "8. Проверка (протокол findings)")
    if validation is None:
        _paragraph(document, "Проверка не выполнялась: протокол отсутствует в снимке.")
        return
    errors = sum(1 for finding in validation.findings if finding.severity == "error")
    warnings = sum(1 for finding in validation.findings if finding.severity == "warning")
    infos = sum(1 for finding in validation.findings if finding.severity == "info")
    _kv_table(
        document,
        [
            ("Статус проверки", VALIDATION_LABELS.get(validation.status, validation.status)),
            ("Версия правил", text_or_dash(validation.rules_version)),
            ("Идентификатор проверки", str(validation.validation_id)),
            ("Выполнена", fmt_datetime(validation.created_at)),
            ("Замечания", f"ошибок: {errors}, предупреждений: {warnings}, info: {infos}"),
        ],
    )
    if not validation.findings:
        _paragraph(document, "Замечаний нет.")
        return
    rows = [
        [
            finding.code,
            SEVERITY_LABELS.get(finding.severity, finding.severity),
            text_or_dash(finding.location),
            finding.message,
            ", ".join(finding.evidence_ids[:10]) or DASH,
        ]
        for finding in validation.findings
    ]
    _table(
        document,
        ["Код", "Важность", "Место", "Замечание", "Доказательства"],
        rows,
        weights=[10, 12, 18, 44, 16],
        font_size=7.0,
    )


def _section_limitations(document: DocumentType, context: RenderContext) -> None:
    _heading(document, "9. Ограничения")
    for item in limitations(context.snapshot, context.meta):
        _bullet(document, item)
    for warning in context.warnings:
        _bullet(document, f"Предупреждение формирования: {sanitize_text(warning)}")
    for warning in context.snapshot.calculation.warnings:
        _bullet(document, f"Предупреждение расчёта: {sanitize_text(warning)}")


def _section_appendices(document: DocumentType, context: RenderContext) -> None:
    _heading(document, "10. Приложения")
    appendices = context.snapshot.appendices
    if not appendices:
        _paragraph(document, "Приложения не переданы в зафиксированном снимке.")
        return
    for index, appendix in enumerate(appendices, start=1):
        line = f"{index}. {sanitize_text(appendix.title)}"
        if appendix.description:
            line += f" — {sanitize_text(appendix.description)}"
        _paragraph(document, line, size=9.5, space_after=3)
        if appendix.source_refs:
            _note(
                document,
                "Ссылки: " + source_refs_text(source_numbers_for_refs(context, appendix.source_refs)),
            )


def _section_meta(document: DocumentType, context: RenderContext) -> None:
    meta = context.meta
    _heading(document, "11. Версия отчёта, дата, ответственный")
    _kv_table(
        document,
        [
            ("Идентификатор отчёта", str(meta.report_id)),
            ("Версия отчёта", meta.report_version),
            ("Стадия", meta.stage_label),
            ("Дата составления", fmt_date(meta.prepared_at)),
            ("Дата формирования файла", fmt_datetime(meta.generated_at)),
            ("Ответственный", text_or_dash(meta.responsible)),
            ("Шаблон", f"{meta.template_code} (версия {meta.template_version or DASH}, "
                       f"статус {meta.template_status or DASH})"),
            ("SHA-256 снимка входа", meta.input_hash),
            ("Ревизия проекта", str(meta.revision)),
            ("Проект", f"{meta.project_id}"),
        ],
        font_size=9,
    )


# --- шаблон организации -----------------------------------------------------


PLACEHOLDER_FIELDS = (
    "project.code",
    "project.title",
    "project.revision",
    "project.status",
    "assignment.purpose",
    "assignment.value_type",
    "assignment.valuation_date",
    "assignment.customer",
    "asset.kind",
    "asset.address",
    "asset.cadastral_no",
    "asset.area_m2",
    "calculation.value",
    "calculation.currency",
    "calculation.method_code",
    "calculation.method_version",
    "report.version",
    "report.date",
    "report.responsible",
    "report.number",
    "report.id",
    "template.code",
    "template.version",
    "stage",
    "stage_label",
    "input_hash",
    "generated_at",
)


def _placeholder_values(context: RenderContext) -> dict[str, str]:
    snapshot = context.snapshot
    meta = context.meta
    return {
        "project.code": snapshot.project.code,
        "project.title": snapshot.project.title,
        "project.revision": str(snapshot.project.revision),
        "project.status": snapshot.project.status or "",
        "assignment.purpose": snapshot.assignment.purpose,
        "assignment.value_type": snapshot.assignment.value_type,
        "assignment.valuation_date": fmt_date(snapshot.assignment.valuation_date),
        "assignment.customer": snapshot.assignment.customer or "",
        "asset.kind": ASSET_KIND_LABELS.get(snapshot.asset.kind, snapshot.asset.kind),
        "asset.address": snapshot.asset.address or "",
        "asset.cadastral_no": snapshot.asset.cadastral_no or "",
        "asset.area_m2": fmt_decimal(snapshot.asset.area_m2),
        "calculation.value": fmt_money(snapshot.calculation.value, context.currency),
        "calculation.currency": snapshot.calculation.currency,
        "calculation.method_code": snapshot.calculation.method_code,
        "calculation.method_version": str(snapshot.calculation.method_version),
        "report.version": meta.report_version,
        "report.date": fmt_date(meta.prepared_at),
        "report.responsible": meta.responsible or "",
        "report.number": f"{snapshot.project.code}-ОТ-{meta.report_version}",
        "report.id": str(meta.report_id),
        "template.code": meta.template_code,
        "template.version": str(meta.template_version or ""),
        "stage": meta.stage,
        "stage_label": meta.stage_label,
        "input_hash": meta.input_hash,
        "generated_at": fmt_datetime(meta.generated_at),
    }


def _replace_in_paragraph(paragraph, values: dict[str, str]) -> None:
    runs = paragraph.runs
    full_text = "".join(run.text for run in runs)
    if not full_text or "{{" not in full_text:
        return
    replaced = PLACEHOLDER_RE.sub(
        lambda match: values.get(match.group(1), match.group(0)), full_text
    )
    if replaced == full_text:
        return
    if not runs:  # pragma: no cover - параграф без runs
        paragraph.add_run(replaced)
        return
    runs[0].text = replaced
    for run in runs[1:]:
        run.text = ""


def _iter_paragraphs(document: DocumentType):
    for paragraph in document.paragraphs:
        yield paragraph
    for table in document.tables:
        for row in table.rows:
            for cell in row.cells:
                for paragraph in cell.paragraphs:
                    yield paragraph
    for section in document.sections:
        for container in (section.header, section.footer):
            try:
                paragraphs = container.paragraphs
            except Exception:  # pragma: no cover
                continue
            for paragraph in paragraphs:
                yield paragraph


def _fill_placeholders(document: DocumentType, context: RenderContext) -> None:
    values = _placeholder_values(context)
    for paragraph in _iter_paragraphs(document):
        _replace_in_paragraph(paragraph, values)


def _find_body_marker(document: DocumentType):
    for paragraph in document.paragraphs:
        if BODY_MARKER in "".join(run.text for run in paragraph.runs):
            return paragraph
    for table in document.tables:
        for row in table.rows:
            for cell in row.cells:
                for paragraph in cell.paragraphs:
                    if BODY_MARKER in "".join(run.text for run in paragraph.runs):
                        return paragraph
    return None


def _insert_body(document: DocumentType, context: RenderContext) -> None:
    """Сформировать разделы и вставить их в маркер либо в конец документа."""

    temporary = Document()
    _configure_styles(temporary)
    _build_body(temporary, context)
    elements = [
        element for element in temporary.element.body if element.tag != qn("w:sectPr")
    ]
    if not elements:
        return

    marker = _find_body_marker(document)
    if marker is not None:
        anchor = marker._p
        for element in elements:
            anchor.addnext(element)
            anchor = element
        parent = marker._p.getparent()
        if parent is not None:
            parent.remove(marker._p)
        return

    body = document.element.body
    sect_pr = body.find(qn("w:sectPr"))
    if sect_pr is not None:
        for element in elements:
            sect_pr.addprevious(element)
    else:  # pragma: no cover - документ без sectPr
        for element in elements:
            body.append(element)

def _income_decimal(inputs: dict[str, Any], key: str) -> Decimal | None:
    """Привести входной параметр income.* к Decimal (значения приходят строками)."""
    raw = inputs.get(key)
    if raw is None or raw == "":
        return None
    try:
        return Decimal(str(raw))
    except (InvalidOperation, ValueError):
        return None


def _section_rent(document: DocumentType, context: RenderContext) -> None:
    """Таблица 6: аренда и доходный подход (legacy REP-06).

    Строится только для доходного расчёта (в снапшоте есть income.* входы):
    прямая капитализация — PGI = A×R×12, EGI = PGI×(1−vacancy), NOI = EGI×(1−opex),
    C = NOI/(cap/100). Формулы совпадают с методикой valuation (ADR-0008).
    """
    calculation = context.snapshot.calculation
    inputs = calculation.inputs or {}
    area = _income_decimal(inputs, "income.area_m2")
    rent = _income_decimal(inputs, "income.rent_per_m2_month")
    vacancy = _income_decimal(inputs, "income.vacancy_pct")
    opex = _income_decimal(inputs, "income.opex_pct")
    cap_rate = _income_decimal(inputs, "income.cap_rate_pct")
    if area is None or rent is None or vacancy is None or opex is None or cap_rate is None:
        return

    pgi = area * rent * 12
    egi = pgi * (1 - vacancy / 100)
    noi = egi * (1 - opex / 100)
    value = (noi / (cap_rate / 100)) if cap_rate > 0 else Decimal("0")

    _heading(document, "Таблица 6. Аренда и доходный подход")
    _table(
        document,
        ["Показатель", "Значение", "Комментарий"],
        [
            ["Площадь, м²", fmt_decimal(area), "база для потенциального валового дохода"],
            ["Арендная ставка, ₽/м²/мес", fmt_decimal(rent), "рыночная ставка по объекту"],
            ["Потенциальный валовой доход (PGI), ₽", fmt_money(pgi, context.currency), "A × R × 12"],
            ["Недозагрузка, %", fmt_decimal(vacancy), "доля простоя"],
            ["Действительный валовой доход (EGI), ₽", fmt_money(egi, context.currency), "PGI × (1 − недозагрузка)"],
            ["Операционные расходы, % от EGI", fmt_decimal(opex), "без налогов и CAPEX (как в legacy)"],
            ["Чистый операционный доход (NOI), ₽", fmt_money(noi, context.currency), "EGI × (1 − ОР)"],
            ["Ставка капитализации, %", fmt_decimal(cap_rate), "прямая капитализация"],
            ["Стоимость по доходному подходу, ₽", fmt_money(value, context.currency), "NOI / (ставка/100)"],
        ],
        weights=[34, 26, 40],
        right_columns={1},
        font_size=8.5,
    )

    analogs = inputs.get("income.rent_analogs") or []
    if isinstance(analogs, list) and analogs:
        rows = []
        for index, analog in enumerate(analogs[:50], start=1):
            if not isinstance(analog, dict):
                continue
            rows.append(
                [
                    str(index),
                    text_or_dash(analog.get("address")),
                    fmt_decimal(analog.get("rent_per_m2_month")),
                    fmt_decimal(analog.get("weight")),
                    text_or_dash(analog.get("source")),
                ]
            )
        if rows:
            _paragraph(document, "Арендные аналоги (справочно)", size=10, bold=True, space_before=6)
            _table(
                document,
                ["№", "Адрес", "Ставка, ₽/м²/мес", "Вес", "Источник"],
                rows,
                weights=[6, 40, 20, 10, 24],
                right_columns={2, 3},
                font_size=8.5,
            )