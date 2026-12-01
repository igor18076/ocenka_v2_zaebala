"""Диаграммы отчёта: PNG без внешних зависимостей и вставка в DOCX (LA29)."""

from __future__ import annotations

from pathlib import Path

from docx import Document
from docx.shared import Mm

from app.rendering.charts import bar_chart_png, format_compact
from app.rendering.docx_renderer import render_docx
from support import build_test_context, load_snapshot

PNG_SIGNATURE = b"\x89PNG\r\n\x1a\n"


def _png_size(data: bytes) -> tuple[int, int]:
    width = int.from_bytes(data[16:20], "big")
    height = int.from_bytes(data[20:24], "big")
    return width, height


def test_bar_chart_png_is_valid_png(tmp_path: Path) -> None:
    path = tmp_path / "chart.png"
    bar_chart_png([("comparative", 25_640_792.0), ("income", 13_093_461.0), ("cost", 28_577_982.0)], path)
    data = path.read_bytes()
    assert data.startswith(PNG_SIGNATURE)
    width, height = _png_size(data)
    assert width > 400 and height > 150
    # IDAT присутствует и читается (данные не пустые)
    assert b"IDAT" in data and len(data) > 2000


def test_bar_chart_handles_zero_values(tmp_path: Path) -> None:
    path = tmp_path / "zero.png"
    bar_chart_png([("a", 0.0), ("b", 0.0)], path)
    assert path.read_bytes().startswith(PNG_SIGNATURE)


def test_format_compact() -> None:
    assert "м₽" in format_compact(25_640_792)
    assert "млрд₽" in format_compact(1_200_000_000)
    assert "т₽" in format_compact(250_000)


def test_docx_contains_chart_and_heading_styles() -> None:
    context = build_test_context(load_snapshot("snapshot_draft.json"))
    payload = render_docx(context)
    document = Document(__import__("io").BytesIO(payload))

    # Стили заголовков: навигация Word и оглавление.
    styles = {paragraph.style.name for paragraph in document.paragraphs}
    assert "Heading 1" in styles
    assert "Heading 2" in styles

    # Диаграмма вставлена как изображение, подпись «Рисунок 1» присутствует.
    assert len(document.inline_shapes) >= 1
    captions = [p.text for p in document.paragraphs if p.text.startswith("Рисунок 1.")]
    assert captions, "ожидалась подпись под диаграммой"
    shape = document.inline_shapes[0]
    assert shape.width == Mm(150)


def test_docx_chart_can_be_disabled_by_single_approach() -> None:
    context = build_test_context(load_snapshot("snapshot_draft.json"))
    # Оставляем один применённый подход — диаграмма не рисуется (мало данных).
    snapshot = context.snapshot
    for approach in snapshot.calculation.approaches[1:]:
        approach.applied = False
    payload = render_docx(context)
    document = Document(__import__("io").BytesIO(payload))
    assert not any(p.text.startswith("Рисунок 1.") for p in document.paragraphs)
