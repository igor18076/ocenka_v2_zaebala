"""Структурированное извлечение по схеме: ссылки на фрагмент, неоднозначность."""

from __future__ import annotations

import pytest

from app.config import Settings
from app.extraction.pipeline import ExtractionRequest, extract
from app.extraction.structured import extract_structured, humanize, normalize_decimal
from app.extraction.types import STATUS_EXTRACTED, STATUS_REQUIRES_REVIEW

from fixtures import (
    SYNTHETIC_CADASTRAL,
    default_xlsx,
    docx_with_ambiguous_area,
    docx_with_facts,
)

DOCX_MIME = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
XLSX_MIME = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"

SCHEMA = {
    "type": "object",
    "properties": {
        "cadastral_no": {"type": "string", "description": "Кадастровый номер"},
        "area_m2": {"type": "number", "x-unit": "м2", "description": "Площадь, кв. м"},
        "valuation_date": {"type": "string", "format": "date", "description": "Дата оценки"},
    },
    "required": ["cadastral_no", "area_m2"],
}


def _docx(data: bytes, settings: Settings):
    return extract(ExtractionRequest(data=data, mime=DOCX_MIME), settings)


def test_values_reference_fragment_and_page(settings: Settings) -> None:
    document = _docx(docx_with_facts(), settings)
    structured = extract_structured(document, SCHEMA)

    assert structured.status == "ok"
    assert structured.missing == []
    by_field = {value.field_key: value for value in structured.values}
    assert by_field["cadastral_no"].normalized == SYNTHETIC_CADASTRAL
    assert by_field["area_m2"].normalized == "214.6"
    assert by_field["area_m2"].unit == "м2"
    assert by_field["valuation_date"].normalized == "2026-03-01"

    for value in structured.values:
        assert value.fragment_id.startswith("frag_")
        payload = value.to_payload()
        assert payload["source_fragment_id"] == value.fragment_id
        assert payload["confidence"] is None  # эвристика, не измеренная вероятность
        assert payload["raw"]
        # DOCX: страницы неизвестны и не выдумываются
        assert "source_page" not in payload


def test_facts_payload_is_contract_shaped(settings: Settings) -> None:
    document = _docx(docx_with_facts(), settings)
    facts = extract_structured(document, SCHEMA).facts()

    assert len(facts) == 3
    area = next(fact for fact in facts if fact["field_key"] == "area_m2")
    assert area["value_type"] == "number"
    assert area["value_num"] == "214.6"
    assert area["unit"] == "м2"
    assert area["source_fragment"]
    date_fact = next(fact for fact in facts if fact["field_key"] == "valuation_date")
    assert date_fact["value_date"] == "2026-03-01"


def test_ambiguous_values_require_review(settings: Settings) -> None:
    document = _docx(docx_with_ambiguous_area(), settings)
    structured = extract_structured(document, SCHEMA)

    assert structured.status == STATUS_REQUIRES_REVIEW
    assert "ambiguous_value" in structured.reasons
    ambiguous = {item["field_key"] for item in structured.ambiguous}
    assert "area_m2" in ambiguous
    assert sorted(structured.ambiguous[0]["distinct_values"]) == ["214.6", "218.3"]
    # неоднозначное значение не превращается в факт
    assert all(fact["field_key"] != "area_m2" for fact in structured.facts())


def test_missing_required_field_requires_review(settings: Settings) -> None:
    schema = {
        "type": "object",
        "properties": {"cadastral_no": {"type": "string", "description": "Кадастровый номер"}},
        "required": ["cadastral_no", "inn"],
    }
    document = _docx(docx_with_facts(), settings)
    structured = extract_structured(document, schema)
    assert structured.status == STATUS_REQUIRES_REVIEW
    assert "inn" in structured.missing
    assert any("missing_required" in warning for warning in structured.warnings)


def test_xlsx_structured_extraction_key_value_layout(settings: Settings) -> None:
    pytest.importorskip("openpyxl")
    document = extract(ExtractionRequest(data=default_xlsx(), mime=XLSX_MIME), settings)
    structured = extract_structured(document, SCHEMA)

    assert structured.status == "ok"
    by_field = {value.field_key: value for value in structured.values}
    assert by_field["cadastral_no"].normalized == SYNTHETIC_CADASTRAL
    assert by_field["area_m2"].normalized == "214.6"
    assert "Объект" in (by_field["area_m2"].location or "")


def test_schema_without_properties_returns_empty(settings: Settings) -> None:
    document = _docx(docx_with_facts(), settings)
    structured = extract_structured(document, {"type": "object"})
    assert structured.status == "ok"
    assert structured.values == []


def test_invalid_schema_type_is_rejected(settings: Settings) -> None:
    document = _docx(docx_with_facts(), settings)
    with pytest.raises(ValueError):
        extract_structured(document, {"type": "array"})


def test_decimal_normalization_and_humanize() -> None:
    assert normalize_decimal("23 200 000,00") == "23200000"
    assert normalize_decimal("214,6") == "214.6"
    assert normalize_decimal("не число") is None
    assert humanize("cadastral_no") == "Cadastral no"
