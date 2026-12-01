"""Валидация: числа, evidence, единицы, правила, конфликты, блокировка финализации."""

from __future__ import annotations

import copy

from app.config import Settings
from app.generation.deterministic import generate_deterministic
from app.validation.service import evaluate

from samples import (
    CALCULATION,
    CONTEXT,
    EV_ADDRESS,
    EV_AREA,
    EV_CUSTOMER,
    EV_UNKNOWN,
    FACTS,
    KNOWLEDGE_SOURCES,
    validation_payload,
)


def _sections() -> list[dict]:
    result = generate_deterministic(
        template_code="valuation_report_v1",
        facts=FACTS,
        calculation=CALCULATION,
        context=CONTEXT,
        sources=KNOWLEDGE_SOURCES,
    )
    return [section.to_payload() for section in result.sections]


def _section(sections: list[dict], code: str) -> dict:
    return next(section for section in sections if section["code"] == code)


def test_clean_draft_passes(settings: Settings) -> None:
    result = evaluate(validation_payload(_sections()), settings=settings)
    assert result["status"] == "passed", result["findings"]
    assert result["blocks_finalization"] is False
    assert result["summary"]["errors"] == 0
    assert set(result["checks"]) == {
        "structure",
        "required_sections",
        "evidence",
        "numbers",
        "conflicts",
        "rules",
    }
    assert result["tolerances"]["number_rtol"] == "0.005"


def test_number_mismatch_blocks_finalization(settings: Settings) -> None:
    sections = _sections()
    conclusion = _section(sections, "conclusion")
    conclusion["numbers"][0]["value"] = "24000000.00"  # +3.4 %
    result = evaluate(validation_payload(sections), settings=settings)

    assert result["status"] == "failed"
    assert result["blocks_finalization"] is True
    codes = {finding["code"] for finding in result["findings"]}
    assert "number_mismatch" in codes
    mismatch = next(f for f in result["findings"] if f["code"] == "number_mismatch")
    assert mismatch["severity"] == "error"


def test_small_difference_within_tolerance_is_info(settings: Settings) -> None:
    sections = _sections()
    conclusion = _section(sections, "conclusion")
    conclusion["numbers"][0]["value"] = "23250000.00"  # +0.22 %
    result = evaluate(validation_payload(sections), settings=settings)

    codes = {finding["code"] for finding in result["findings"]}
    assert "number_within_tolerance" in codes
    assert "number_mismatch" not in codes
    assert result["status"] in ("passed", "warnings")


def test_unknown_evidence_id_is_error(settings: Settings) -> None:
    sections = _sections()
    _section(sections, "facts")["evidence_ids"].append(EV_UNKNOWN)
    result = evaluate(validation_payload(sections), settings=settings)

    finding = next(f for f in result["findings"] if f["code"] == "unknown_evidence_id")
    assert finding["severity"] == "error"
    assert EV_UNKNOWN in finding["evidence_ids"]


def test_unapproved_evidence_is_error(settings: Settings) -> None:
    sections = _sections()
    _section(sections, "facts")["evidence_ids"].append(EV_CUSTOMER)  # proposed
    result = evaluate(validation_payload(sections), settings=settings)

    finding = next(f for f in result["findings"] if f["code"] == "evidence_not_approved")
    assert finding["severity"] == "error"
    assert result["blocks_finalization"] is True


def test_missing_required_section_is_error(settings: Settings) -> None:
    sections = [section for section in _sections() if section["code"] != "conclusion"]
    result = evaluate(validation_payload(sections), settings=settings)

    finding = next(f for f in result["findings"] if f["code"] == "required_section_missing")
    assert "conclusion" in finding["message"]


def test_section_without_evidence_is_error(settings: Settings) -> None:
    sections = _sections()
    _section(sections, "sources")["evidence_ids"] = []
    result = evaluate(validation_payload(sections), settings=settings)

    finding = next(f for f in result["findings"] if f["code"] == "insufficient_evidence")
    assert finding["severity"] == "error"
    assert finding["location"] == "section:sources"


def test_conflicts_are_blocking_errors(settings: Settings) -> None:
    payload = validation_payload(
        _sections(),
        conflicts=[{"field_key": "area_m2", "evidence_ids": [EV_ADDRESS, EV_AREA]}],
    )
    result = evaluate(payload, settings=settings)

    finding = next(f for f in result["findings"] if f["code"] == "fact_conflict")
    assert finding["severity"] == "error"
    assert set(finding["evidence_ids"]) == {EV_ADDRESS, EV_AREA}


def test_empty_body_is_required_field_error(settings: Settings) -> None:
    sections = _sections()
    _section(sections, "facts")["body"] = "   "
    result = evaluate(validation_payload(sections), settings=settings)
    finding = next(f for f in result["findings"] if f["code"] == "required_field_missing")
    assert finding["location"] == "section:facts"


def test_unit_mismatch_is_error(settings: Settings) -> None:
    sections = _sections()
    calculation = _section(sections, "calculation")
    total = next(number for number in calculation["numbers"] if number["code"] == "total")
    total["currency"] = "USD"
    total["unit"] = "USD"
    result = evaluate(validation_payload(sections), settings=settings)

    finding = next(f for f in result["findings"] if f["code"] == "unit_mismatch")
    assert finding["severity"] == "error"


def test_unknown_calculation_reference(settings: Settings) -> None:
    sections = _sections()
    calculation = _section(sections, "calculation")
    calculation["numbers"][0]["calc_key"] = "nonexistent.path"
    result = evaluate(validation_payload(sections), settings=settings)
    codes = {finding["code"] for finding in result["findings"]}
    assert "unknown_calculation_reference" in codes


def test_approved_rule_violation_is_reported(settings: Settings) -> None:
    rules = [
        {
            "code": "value_limit",
            "version": 1,
            "severity": "error",
            "title": "Ограничение итоговой величины",
            "description": "Итоговая величина превышает допустимый предел правила",
            "approved": True,
            "condition": {"type": "number_max", "calc_key": "value", "max": "1000000"},
        }
    ]
    result = evaluate(validation_payload(_sections()), rules=rules, settings=settings)

    finding = next(f for f in result["findings"] if f["code"] == "rule_value_limit")
    assert finding["severity"] == "error"
    assert result["blocks_finalization"] is True


def test_unapproved_rule_never_blocks(settings: Settings) -> None:
    rules = [
        {
            "code": "value_limit",
            "version": 1,
            "severity": "error",
            "approved": False,
            "condition": {"type": "number_max", "calc_key": "value", "max": "1"},
        }
    ]
    result = evaluate(validation_payload(_sections()), rules=rules, settings=settings)
    codes = {finding["code"] for finding in result["findings"]}
    assert "rule_not_approved_skipped" in codes
    assert not any(code.startswith("rule_value_limit") for code in codes)
    assert result["status"] == "passed"


def test_rule_require_section(settings: Settings) -> None:
    rules = [
        {
            "code": "need_market",
            "version": 1,
            "severity": "warning",
            "approved": True,
            "condition": {"type": "require_section", "section_code": "market_analysis"},
        }
    ]
    result = evaluate(validation_payload(_sections()), rules=rules, settings=settings)
    finding = next(f for f in result["findings"] if f["code"] == "rule_need_market")
    assert finding["severity"] == "warning"
    assert result["status"] == "warnings"
    assert result["blocks_finalization"] is False


def test_rule_comparables_deviation_detects_outlier(settings: Settings) -> None:
    calculation = copy.deepcopy(CALCULATION)
    calculation["comparables"].append(
        {
            "address": "выброс",
            "price": "40000000.00",
            "area_m2": "200.0",
            "price_per_m2": "200000.00",
        }
    )
    rules = [
        {
            "code": "median_deviation",
            "version": 1,
            "severity": "warning",
            "approved": True,
            "condition": {
                "type": "comparables_price_per_m2_deviation",
                "max_percent": "20",
            },
        }
    ]
    payload = validation_payload(_sections(), calculation=calculation)
    result = evaluate(payload, rules=rules, settings=settings)
    findings = [f for f in result["findings"] if f["code"] == "rule_median_deviation"]
    assert findings, result["findings"]
    assert findings[0]["severity"] == "warning"


def test_unknown_rule_condition_is_info(settings: Settings) -> None:
    rules = [
        {
            "code": "weird",
            "version": 1,
            "severity": "error",
            "approved": True,
            "condition": {"type": "ml_only_check"},
        }
    ]
    result = evaluate(validation_payload(_sections()), rules=rules, settings=settings)
    codes = {finding["code"] for finding in result["findings"]}
    assert "rule_unknown_condition" in codes
    assert result["status"] == "passed"


def test_numbers_are_checked_against_fact_values(settings: Settings) -> None:
    sections = _sections()
    facts_section = _section(sections, "facts")
    area_number = next(
        number for number in facts_section["numbers"] if number["code"] == "fact:area_m2"
    )
    area_number["value"] = "250.00"
    result = evaluate(validation_payload(sections), settings=settings)
    finding = next(
        f
        for f in result["findings"]
        if f["code"] == "number_mismatch" and f.get("location") == "section:facts#number:fact:area_m2"
    )
    assert finding["severity"] == "error"


def test_duplicate_section_codes_detected(settings: Settings) -> None:
    sections = _sections()
    sections.append(dict(sections[1]))
    result = evaluate(validation_payload(sections), settings=settings)
    codes = {finding["code"] for finding in result["findings"]}
    assert "duplicate_section_code" in codes


def test_draft_without_sections(settings: Settings) -> None:
    result = evaluate(
        {"draft": {"sections": []}, "calculation": {}, "template_code": "valuation_report_v1"},
        settings=settings,
    )
    assert result["status"] == "failed"
    codes = {finding["code"] for finding in result["findings"]}
    assert "draft_empty" in codes


def test_evidence_scope_not_provided_is_warning(settings: Settings) -> None:
    payload = validation_payload(_sections())
    payload.pop("evidence_ids")
    payload.pop("evidence")
    result = evaluate(payload, settings=settings)
    codes = {finding["code"] for finding in result["findings"]}
    assert "evidence_not_verified" in codes
    assert result["status"] == "warnings"
