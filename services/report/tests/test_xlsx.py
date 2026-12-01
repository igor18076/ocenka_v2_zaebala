"""XLSX: листы, значения, единицы, источники и защита от formula injection."""

from __future__ import annotations

import copy
import io
from decimal import Decimal

import pytest
from openpyxl import load_workbook

from app.rendering.xlsx_renderer import escape_formula, render_xlsx, safe_cell
from support import build_test_context


def _sheet_values(sheet) -> list:
    return [cell.value for row in sheet.iter_rows() for cell in row]


def _all_values(workbook) -> list:
    values = []
    for sheet in workbook.worksheets:
        values.extend(_sheet_values(sheet))
    return values


def test_sheets_and_required_content(draft_payload):
    data = render_xlsx(build_test_context(draft_payload))
    workbook = load_workbook(io.BytesIO(data))
    assert workbook.sheetnames == ["Расчёт", "Аналоги", "Проверка"]

    calc_values = _sheet_values(workbook["Расчёт"])
    assert "Итоговая стоимость" in calc_values
    assert 23840000.0 in calc_values
    assert "RUB/m2" in calc_values
    # Шаги содержат формулы-значения и идентификаторы источников.
    assert "comp.mean_price_per_m2" in calc_values
    assert "Σ(price_i / area_i) / N" in calc_values
    assert any(
        isinstance(value, str) and "obs-syn-0001" in value and "[1]" in value
        for value in calc_values
    ), "идентификатор источника с номером должен быть на листе «Расчёт»"
    # Входные данные.
    assert "Дата оценки" in calc_values
    assert "20.11.2026" in calc_values

    comparables_values = _sheet_values(workbook["Аналоги"])
    assert "obs-syn-0004" in comparables_values
    assert "https://example.invalid/market/obs-syn-0004" in comparables_values
    assert "Тестовая область, г. Примерный, ул. Тестовая, д. 5" in comparables_values
    assert "Торг" in comparables_values

    validation_values = _sheet_values(workbook["Проверка"])
    assert "VAL-010" in validation_values
    assert "passed" in validation_values


def test_numeric_cells_are_numbers(draft_payload):
    workbook = load_workbook(io.BytesIO(render_xlsx(build_test_context(draft_payload))))
    numbers = [
        value
        for value in _sheet_values(workbook["Расчёт"])
        if isinstance(value, (int, float)) and not isinstance(value, bool)
    ]
    assert any(abs(float(value) - 23840000.0) < 0.01 for value in numbers)
    assert all(not isinstance(value, str) for value in numbers)


@pytest.mark.parametrize(
    "raw",
    [
        "=1+1",
        "=cmd|'/C calc'!A0",
        "+1+1",
        "-2+3",
        "@SUM(A1:A2)",
        "\tTAB",
        "\rCR",
        " =HYPERLINK(\"http://example.invalid\")",
    ],
)
def test_escape_formula_prefixes_unsafe_strings(raw):
    escaped = escape_formula(raw)
    assert escaped.startswith("'")


def test_escape_formula_keeps_safe_text():
    assert escape_formula("Обычный текст") == "Обычный текст"
    assert escape_formula("Дом 12, корпус 3") == "Дом 12, корпус 3"
    assert escape_formula("") == ""


def test_safe_cell_keeps_numbers_as_numbers():
    assert safe_cell(Decimal("23840000.00")) == Decimal("23840000.00")
    assert safe_cell(12) == 12
    assert safe_cell(1.5) == 1.5
    assert safe_cell(True) == "да"
    assert safe_cell(None) == ""


def test_formula_injection_is_escaped(draft_payload):
    payload = copy.deepcopy(draft_payload)
    payload["project"]["title"] = "=2+2"
    payload["asset"]["address"] = "+1 000 000"
    payload["comparables"][0]["address"] = "-2+3"
    payload["comparables"][0]["adjustments"][0]["note"] = "@SUM(A1)"
    payload["comparables"][0]["source"] = "=cmd|'/C calc'!A0"
    payload["comparables"][0]["selection_reason"] = "\tTAB-начало"
    payload["validation"]["findings"][0]["location"] = '=HYPERLINK("http://example.invalid")'
    payload["validation"]["findings"][0]["message"] = "=1+1"

    workbook = load_workbook(io.BytesIO(render_xlsx(build_test_context(payload))))
    values = _all_values(workbook)

    unsafe = [
        "+1 000 000",
        "-2+3",
        "@SUM(A1)",
        "=cmd|'/C calc'!A0",
        '=HYPERLINK("http://example.invalid")',
        "=1+1",
    ]
    for raw in unsafe:
        assert raw not in values, f"неэкранированное значение попало в ячейку: {raw!r}"
        escaped_present = any(
            isinstance(value, str) and value == "'" + raw for value in values
        )
        assert escaped_present, f"не найдено экранированное значение для {raw!r}"

    tab_cells = [value for value in values if isinstance(value, str) and "TAB-начало" in value]
    assert tab_cells, "значение с TAB не попало в книгу"
    # text_or_dash снимает ведущие пробельные символы, поэтому TAB/CR-начало либо
    # нормализуется, либо экранируется — в любом случае ячейка остаётся текстом.
    assert all(not value.startswith(("\t", "\r", "=", "+", "-", "@")) for value in tab_cells)

    # Проверка самой функции экранирования для TAB/CR-строк.
    assert safe_cell("\tTAB") == "'\tTAB"
    assert safe_cell("\rCR") == "'\nCR"
    assert safe_cell("=SUM(A1)") == "'=SUM(A1)"

    # Название проекта входит в составную строку «Проект: код · название» и не
    # может начинаться с «=», поэтому формулой не становится.
    title_cells = [value for value in values if isinstance(value, str) and "=2+2" in value]
    assert title_cells
    assert all(not value.startswith(("=", "+", "-", "@")) for value in title_cells)

    for sheet in workbook.worksheets:
        for row in sheet.iter_rows():
            for cell in row:
                assert cell.data_type != "f", "в книге не должно быть формул из пользовательских строк"
                if isinstance(cell.value, str):
                    assert not cell.value.startswith(
                        ("=", "+", "-", "@")
                    ), f"ячейка начинается с опасного префикса: {cell.value!r}"
