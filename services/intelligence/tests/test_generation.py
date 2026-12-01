"""Детерминированная генерация: только утверждённые факты, ссылки, числа."""

from __future__ import annotations

import asyncio

import pytest

from app.config import Settings
from app.generation.deterministic import (
    collect_calculation_numbers,
    generate_deterministic,
    prepare_facts,
)
from app.generation.service import generate
from app.generation.templates import get_template, required_sections, template_codes

from samples import (
    CALCULATION,
    CONTEXT,
    EV_ADDRESS,
    EV_AREA,
    EV_CADASTRAL,
    EV_CUSTOMER,
    FACTS,
    KNOWLEDGE_SOURCES,
    generation_payload,
)


def test_template_registry() -> None:
    assert "valuation_report_v1" in template_codes()
    assert required_sections("valuation_report_v1") == (
        "object_and_assignment",
        "facts",
        "calculation",
        "conclusion",
        "sources",
    )
    assert get_template("unknown") is None


def test_only_approved_facts_are_used() -> None:
    approved, warnings = prepare_facts(FACTS)
    keys = {fact.field_key for fact in approved}
    assert "customer" not in keys
    assert any("fact_not_approved:customer" in warning for warning in warnings)

    facts_without_status = [{"field_key": "area_m2", "value_type": "number", "value_num": "1"}]
    approved2, warnings2 = prepare_facts(facts_without_status)
    assert approved2 == []
    assert any("fact_status_unknown" in warning for warning in warnings2)


def test_generation_contains_evidence_ids_and_numbers() -> None:
    result = generate_deterministic(
        template_code="valuation_report_v1",
        facts=FACTS,
        calculation=CALCULATION,
        context=CONTEXT,
        sources=KNOWLEDGE_SOURCES,
    )
    sections = {section.code: section for section in result.sections}
    assert set(sections) == {
        "object_and_assignment",
        "facts",
        "comparables",
        "calculation",
        "conclusion",
        "sources",
        "limitations",
    }
    assert EV_ADDRESS in sections["object_and_assignment"].evidence_ids
    assert EV_AREA in sections["facts"].evidence_ids
    assert EV_CUSTOMER not in sections["facts"].evidence_ids

    conclusion = sections["conclusion"]
    assert "23 200 000,00 ₽" in conclusion.body
    total = next(number for number in conclusion.numbers if number["code"] == "total")
    assert total["value"] == "23200000.00"
    assert total["calc_key"] == "value"
    assert total["source"] == "calculation"

    calc_numbers = collect_calculation_numbers(CALCULATION)
    for number in result.numbers():
        if number["source"] == "calculation":
            assert number["calc_key"] in calc_numbers, number


def test_generation_is_deterministic() -> None:
    first = generate_deterministic(
        template_code="valuation_report_v1",
        facts=FACTS,
        calculation=CALCULATION,
        context=CONTEXT,
        sources=KNOWLEDGE_SOURCES,
    ).to_payload()
    second = generate_deterministic(
        template_code="valuation_report_v1",
        facts=list(reversed(FACTS)),
        calculation=CALCULATION,
        context=CONTEXT,
        sources=KNOWLEDGE_SOURCES,
    ).to_payload()
    assert first["sections"] == second["sections"]


def test_generation_without_facts_is_honest() -> None:
    result = generate_deterministic(
        template_code="valuation_report_v1",
        facts=[],
        calculation={},
        context={},
        sources=[],
    )
    bodies = "\n".join(section.body for section in result.sections)
    assert "отсутствуют" in bodies or "не переданы" in bodies
    assert any("calculation_total_missing" in warning for warning in result.warnings)
    assert any("conclusion_without_total" in warning for warning in result.warnings)
    # никаких придуманных чисел
    assert all(not section.numbers for section in result.sections)


def test_generation_marks_missing_total() -> None:
    calculation = {"currency": "RUB", "approaches": []}
    result = generate_deterministic(
        template_code="valuation_report_v1",
        facts=FACTS,
        calculation=calculation,
        context=CONTEXT,
        sources=[],
    )
    assert any("calculation_total_missing" in warning for warning in result.warnings)


def test_unknown_template_is_rejected() -> None:
    with pytest.raises(ValueError):
        generate_deterministic(template_code="nope", facts=[], calculation={})


def test_short_template_has_fewer_sections() -> None:
    result = generate_deterministic(
        template_code="valuation_summary_v1",
        facts=FACTS,
        calculation=CALCULATION,
        context=CONTEXT,
    )
    assert [section.code for section in result.sections] == [
        "object_and_assignment",
        "calculation",
        "conclusion",
    ]


def test_service_generation_payload_shape(settings: Settings) -> None:
    result = asyncio.run(generate(generation_payload(), settings=settings))
    assert result["generator"] == "deterministic"
    assert result["template_code"] == "valuation_report_v1"
    assert result["model_version"] is None
    assert result["sections_count"] == len(result["sections"])
    assert result["numbers_count"] >= 1
    assert set(result["evidence_ids"]) >= {EV_ADDRESS, EV_AREA, EV_CADASTRAL}


def test_service_llm_disabled_is_reported_honestly(settings: Settings) -> None:
    local = Settings(
        internal_service_token="t" * 20,
        env="test",
        llm_enabled=True,
        llm_api_key="",
        llm_model="",
    )
    result = asyncio.run(
        generate(generation_payload(allow_llm=True), settings=local)
    )
    assert result["generator"] == "deterministic"
    assert any(
        warning.startswith("llm_requested_but_unavailable")
        for warning in result["warnings"]
    )


def test_service_unknown_template_raises_problem(settings: Settings) -> None:
    from app.problem import ProblemError

    with pytest.raises(ProblemError) as excinfo:
        asyncio.run(generate(generation_payload(template_code="nope"), settings=settings))
    assert excinfo.value.code == "unknown_template"
    assert excinfo.value.status == 422


def test_service_rejects_too_many_facts(settings: Settings) -> None:
    from app.problem import ProblemError

    many = [dict(FACTS[0]) for _ in range(5_001)]
    with pytest.raises(ProblemError) as excinfo:
        asyncio.run(generate(generation_payload(facts=many), settings=settings))
    assert excinfo.value.code == "too_many_facts"
