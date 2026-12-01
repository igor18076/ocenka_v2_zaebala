"""Валидация черновика: структура, доказательства, числа, единицы, правила.

Ошибки блокируют финализацию; предупреждения требуют явного решения эксперта
в core. Проверки детерминированы и не зависят от LLM (семантическая LLM-проверка
не реализована и не заявляется).

Допуск сравнения чисел: относительный ``VALIDATION_NUMBER_RTOL`` = 0.5 % и
абсолютный ``VALIDATION_NUMBER_ATOL`` = 1.0 в единицах величины. Значения
сравниваются как ``Decimal``.
"""

from __future__ import annotations

from collections import Counter
from decimal import Decimal
from typing import Any, Iterable, Sequence

from app.config import Settings, get_settings
from app.generation.deterministic import collect_calculation_numbers
from app.generation.templates import DEFAULT_TEMPLATE_CODE, get_template
from app.numbers import (
    VALIDATION_NUMBER_ATOL,
    VALIDATION_NUMBER_RTOL,
    is_number,
    normalize_unit,
    parse_decimal,
    relative_difference,
    to_decimal_string,
    units_compatible,
    within_tolerance,
)

SEVERITY_ORDER = {"error": 0, "warning": 1, "info": 2}
MONEY_UNITS = {"RUB", "USD", "EUR"}
MAX_SECTIONS = 50
SUPPORTED_RULE_TYPES = (
    "require_section",
    "require_evidence",
    "number_min",
    "number_max",
    "require_fact",
    "comparables_price_per_m2_deviation",
)


class _Findings:
    def __init__(self) -> None:
        self.items: list[dict[str, Any]] = []
        self._seen: set[tuple[str, str | None, str]] = set()

    def add(
        self,
        severity: str,
        code: str,
        message: str,
        *,
        location: str | None = None,
        evidence_ids: Sequence[str] | None = None,
    ) -> None:
        key = (code, location, message)
        if key in self._seen:
            return
        self._seen.add(key)
        finding: dict[str, Any] = {
            "code": code,
            "severity": severity,
            "message": message,
        }
        if location:
            finding["location"] = location
        if evidence_ids:
            finding["evidence_ids"] = [str(item) for item in evidence_ids]
        self.items.append(finding)

    def error(self, code: str, message: str, **kwargs: Any) -> None:
        self.add("error", code, message, **kwargs)

    def warning(self, code: str, message: str, **kwargs: Any) -> None:
        self.add("warning", code, message, **kwargs)

    def info(self, code: str, message: str, **kwargs: Any) -> None:
        self.add("info", code, message, **kwargs)

    def counts(self) -> dict[str, int]:
        counter = Counter(item["severity"] for item in self.items)
        return {
            "errors": counter.get("error", 0),
            "warnings": counter.get("warning", 0),
            "info": counter.get("info", 0),
            "total": len(self.items),
        }

    def sorted_items(self) -> list[dict[str, Any]]:
        return sorted(
            self.items,
            key=lambda item: (
                SEVERITY_ORDER.get(item["severity"], 9),
                item["code"],
                item.get("location") or "",
            ),
        )


def _evidence_map(payload: dict[str, Any]) -> dict[str, dict[str, Any]]:
    details = payload.get("evidence")
    mapping: dict[str, dict[str, Any]] = {}
    if isinstance(details, list):
        for item in details:
            if isinstance(item, dict):
                evidence_id = item.get("id") or item.get("evidence_id")
                if evidence_id:
                    mapping[str(evidence_id)] = item
    return mapping


def _fact_map(payload: dict[str, Any]) -> dict[str, dict[str, Any]]:
    """Значения фактов для числовой сверки: ``facts`` либо детали ``evidence``.

    core может передать как отдельный список фактов, так и расширенные записи
    evidence; оба варианта содержат ``value_num`` и одинаково пригодны.
    """
    mapping: dict[str, dict[str, Any]] = {}
    sources = []
    if isinstance(payload.get("facts"), list):
        sources.append(payload["facts"])
    if isinstance(payload.get("evidence"), list):
        sources.append(payload["evidence"])
    for group in sources:
        for item in group:
            if not isinstance(item, dict):
                continue
            evidence_id = item.get("evidence_id") or item.get("id")
            if evidence_id:
                mapping.setdefault(str(evidence_id), item)
    return mapping


def _template_for(payload: dict[str, Any], draft: dict[str, Any]):
    code = payload.get("template_code") or draft.get("template_code") or DEFAULT_TEMPLATE_CODE
    return str(code), get_template(str(code))


def evaluate(
    payload: dict[str, Any],
    *,
    rules: Sequence[dict[str, Any]] | None = None,
    settings: Settings | None = None,
) -> dict[str, Any]:
    """Чистая (без БД) проверка черновика. Возвращает протокол проверки."""
    cfg = settings or get_settings()
    findings = _Findings()
    checks_performed: list[str] = ["structure"]

    draft = payload.get("draft") if isinstance(payload.get("draft"), dict) else {}
    calculation = payload.get("calculation") if isinstance(payload.get("calculation"), dict) else {}
    template_code, template = _template_for(payload, draft)

    if not draft:
        findings.error("draft_invalid", "draft object is required for validation")
        raw_sections: list[Any] = []
    else:
        raw_sections = draft.get("sections") if isinstance(draft.get("sections"), list) else []
        if not raw_sections:
            findings.error("draft_empty", "draft has no sections")

    if template is None:
        findings.error("unknown_template", f"template '{template_code}' is not registered")

    if len(raw_sections) > min(MAX_SECTIONS, cfg.max_sections_per_draft):
        findings.error(
            "too_many_sections",
            f"draft has {len(raw_sections)} sections, limit is {min(MAX_SECTIONS, cfg.max_sections_per_draft)}",
        )

    sections: list[dict[str, Any]] = []
    codes: list[str] = []
    for index, raw in enumerate(raw_sections):
        if not isinstance(raw, dict):
            findings.error("invalid_section", f"section #{index + 1} is not an object")
            continue
        code = str(raw.get("code") or "").strip()
        if not code:
            findings.error("required_field_missing", "section.code is required", location=f"section:{index + 1}")
            continue
        codes.append(code)
        sections.append(raw)
        title = str(raw.get("title") or "").strip()
        body = str(raw.get("body") or "").strip()
        if not title:
            findings.error("required_field_missing", "section.title is required", location=f"section:{code}")
        if not body:
            findings.error("required_field_missing", "section.body is required", location=f"section:{code}")
        known = template.section(code) if template else None
        if template is not None and known is None:
            findings.warning(
                "unknown_section_code",
                f"section '{code}' is not defined by template '{template.code}'",
                location=f"section:{code}",
            )

    duplicates = [code for code, count in Counter(codes).items() if count > 1]
    for code in duplicates:
        findings.error(
            "duplicate_section_code",
            f"section code '{code}' appears more than once",
            location=f"section:{code}",
        )

    # ---------------------------------------------------------- обязательные
    if template is not None:
        checks_performed.append("required_sections")
        present = set(codes)
        for required in template.required_codes():
            if required not in present:
                findings.error(
                    "required_section_missing",
                    f"обязательный раздел '{required}' отсутствует",
                    location=f"section:{required}",
                )

    # ------------------------------------------------------------ evidence
    checks_performed.append("evidence")
    evidence_scope_provided = payload.get("evidence_ids") is not None
    accessible = {str(item) for item in (payload.get("evidence_ids") or [])}
    evidence_details = _evidence_map(payload)
    facts = _fact_map(payload)
    referenced_evidence: list[str] = []
    unapproved_referenced: list[str] = []

    for section in sections:
        code = str(section.get("code"))
        evidence_ids = [str(item) for item in (section.get("evidence_ids") or []) if str(item)]
        referenced_evidence.extend(evidence_ids)
        spec = template.section(code) if template else None
        if spec is not None and spec.requires_evidence and not evidence_ids:
            findings.error(
                "insufficient_evidence",
                f"раздел '{code}' требует ссылок на evidence_ids, но они отсутствуют",
                location=f"section:{code}",
            )
        if not evidence_scope_provided and evidence_ids:
            findings.warning(
                "evidence_not_verified",
                "список доступных evidence_ids не передан: ссылки не проверены",
                location=f"section:{code}",
                evidence_ids=evidence_ids,
            )
        for evidence_id in evidence_ids:
            if evidence_scope_provided and evidence_id not in accessible:
                findings.error(
                    "unknown_evidence_id",
                    f"evidence_id {evidence_id} не существует или недоступен tenant",
                    location=f"section:{code}",
                    evidence_ids=[evidence_id],
                )
                continue
            detail = evidence_details.get(evidence_id)
            if evidence_details and detail is None:
                findings.error(
                    "unknown_evidence_id",
                    f"evidence_id {evidence_id} отсутствует в переданных evidence",
                    location=f"section:{code}",
                    evidence_ids=[evidence_id],
                )
                continue
            if detail is not None:
                status = detail.get("review_status") or detail.get("status")
                if status is None:
                    findings.warning(
                        "evidence_status_unknown",
                        f"статус evidence {evidence_id} не передан",
                        location=f"section:{code}",
                        evidence_ids=[evidence_id],
                    )
                elif str(status) != "approved":
                    unapproved_referenced.append(evidence_id)
                    findings.error(
                        "evidence_not_approved",
                        f"использован неподтверждённый факт {evidence_id} (статус {status})",
                        location=f"section:{code}",
                        evidence_ids=[evidence_id],
                    )

    # -------------------------------------------------------------- числа
    checks_performed.append("numbers")
    calc_numbers = collect_calculation_numbers(calculation)
    currency = _calculation_currency(calculation)
    numbers_checked = 0
    numbers_with_mismatch = 0
    fact_values_provided = bool(facts)
    reported_fact_gap = False

    for section in sections:
        code = str(section.get("code"))
        raw_numbers = section.get("numbers") or []
        if not isinstance(raw_numbers, list):
            findings.error("invalid_numbers", "section.numbers must be an array", location=f"section:{code}")
            continue
        for index, raw in enumerate(raw_numbers):
            if not isinstance(raw, dict):
                findings.error("invalid_number", "number entry must be an object", location=f"section:{code}#{index + 1}")
                continue
            numbers_checked += 1
            location = f"section:{code}#number:{raw.get('code') or index + 1}"
            value = raw.get("value")
            if not is_number(value):
                findings.error("invalid_number", f"значение '{value}' не является числом", location=location)
                continue
            number = parse_decimal(value)
            source = str(raw.get("source") or "")
            unit_check = _check_units(raw, currency)
            if unit_check:
                findings.error("unit_mismatch", unit_check, location=location)

            if source == "calculation":
                calc_key = str(raw.get("calc_key") or "")
                if not calc_key:
                    findings.error(
                        "calculation_reference_missing",
                        "число из расчёта должно содержать calc_key",
                        location=location,
                    )
                    continue
                expected = calc_numbers.get(calc_key)
                if expected is None:
                    findings.error(
                        "unknown_calculation_reference",
                        f"calc_key '{calc_key}' отсутствует в расчёте",
                        location=location,
                    )
                    continue
                actual = parse_decimal(value)
                if actual is None or not within_tolerance(
                    actual, expected, rtol=cfg.validation_number_rtol_decimal, atol=cfg.validation_number_atol_decimal
                ):
                    numbers_with_mismatch += 1
                    findings.error(
                        "number_mismatch",
                        f"значение {value} не совпадает с расчётом {to_decimal_string(expected)} "
                        f"(допуск {float(cfg.validation_number_rtol) * 100:.2f}% / "
                        f"{cfg.validation_number_atol})",
                        location=location,
                    )
                elif relative_difference(actual, expected) not in (None, Decimal(0)):
                    findings.info(
                        "number_within_tolerance",
                        f"значение {value} отличается от расчёта {to_decimal_string(expected)} "
                        "в пределах документированного допуска",
                        location=location,
                    )
            elif source == "evidence":
                evidence_id = str(raw.get("evidence_id") or "")
                if not evidence_id:
                    findings.error(
                        "evidence_reference_missing",
                        "число из факта должно содержать evidence_id",
                        location=location,
                    )
                    continue
                if evidence_scope_provided and evidence_id not in accessible:
                    findings.error(
                        "unknown_evidence_id",
                        f"evidence_id {evidence_id} недоступен",
                        location=location,
                        evidence_ids=[evidence_id],
                    )
                    continue
                fact = facts.get(evidence_id)
                if fact is not None:
                    expected = parse_decimal(fact.get("value_num"))
                    if expected is not None and not within_tolerance(
                        value,
                        expected,
                        rtol=cfg.validation_number_rtol_decimal,
                        atol=cfg.validation_number_atol_decimal,
                    ):
                        numbers_with_mismatch += 1
                        findings.error(
                            "number_mismatch",
                            f"значение {value} не совпадает со значением факта {to_decimal_string(expected)}",
                            location=location,
                            evidence_ids=[evidence_id],
                        )
                elif not fact_values_provided and not reported_fact_gap:
                    reported_fact_gap = True
                    findings.info(
                        "fact_values_not_provided",
                        "значения фактов не переданы: сверка чисел с фактами не выполнялась",
                        location=location,
                    )
            else:
                findings.warning(
                    "number_without_source",
                    "число без указания источника (calculation|evidence)",
                    location=location,
                )

    # ------------------------------------------------------------ конфликты
    checks_performed.append("conflicts")
    conflicts = payload.get("conflicts") or []
    for conflict in conflicts if isinstance(conflicts, list) else []:
        if not isinstance(conflict, dict):
            continue
        field_key = str(conflict.get("field_key") or "unknown")
        evidence_ids = [str(item) for item in (conflict.get("evidence_ids") or [])]
        findings.error(
            "fact_conflict",
            f"конфликт фактов по полю '{field_key}' не разрешён экспертом",
            location=f"field:{field_key}",
            evidence_ids=evidence_ids,
        )

    # --------------------------------------------------------------- правила
    checks_performed.append("rules")
    rules_version = str(payload.get("rules_version") or cfg.validation_rules_version)
    if rules:
        _apply_rules(
            rules,
            findings=findings,
            sections=sections,
            calc_numbers=calc_numbers,
            calculation=calculation,
            facts=facts,
            template_codes={section.code for section in template.sections} if template else set(),
        )

    counts = findings.counts()
    status = "passed"
    if counts["errors"]:
        status = "failed"
    elif counts["warnings"]:
        status = "warnings"

    return {
        "status": status,
        "findings": findings.sorted_items(),
        "rules_version": rules_version,
        "blocks_finalization": counts["errors"] > 0,
        "template_code": template_code,
        "summary": {
            **counts,
            "sections_checked": len(sections),
            "numbers_checked": numbers_checked,
            "numbers_with_mismatch": numbers_with_mismatch,
            "evidence_references": len(referenced_evidence),
            "unapproved_evidence_references": len(set(unapproved_referenced)),
        },
        "checks": checks_performed,
        "tolerances": {
            "number_rtol": str(VALIDATION_NUMBER_RTOL),
            "number_atol": str(VALIDATION_NUMBER_ATOL),
            "configured_rtol": str(cfg.validation_number_rtol),
            "configured_atol": str(cfg.validation_number_atol),
        },
    }


def _calculation_currency(calculation: dict[str, Any]) -> str | None:
    for path in ("currency", "result.currency"):
        current: Any = calculation
        for part in path.split("."):
            if isinstance(current, dict) and part in current:
                current = current[part]
            else:
                current = None
                break
        if isinstance(current, str) and current.strip():
            return current.strip().upper()
    return None


def _check_units(number: dict[str, Any], calculation_currency: str | None) -> str | None:
    unit = number.get("unit")
    currency = number.get("currency")
    if currency and calculation_currency:
        if normalize_unit(currency) != normalize_unit(calculation_currency):
            return f"валюта {currency} не совпадает с валютой расчёта {calculation_currency}"
    if unit and currency and not units_compatible(unit, currency):
        return f"единица {unit} не совместима с валютой {currency}"
    if unit and normalize_unit(unit) in MONEY_UNITS and calculation_currency:
        if normalize_unit(unit) != normalize_unit(calculation_currency):
            return f"единица {unit} не совпадает с валютой расчёта {calculation_currency}"
    return None


def _apply_rules(
    rules: Iterable[dict[str, Any]],
    *,
    findings: _Findings,
    sections: Sequence[dict[str, Any]],
    calc_numbers: dict[str, Decimal],
    calculation: dict[str, Any],
    facts: dict[str, dict[str, Any]],
    template_codes: set[str],
) -> None:
    present_codes = {str(section.get("code")) for section in sections}
    sections_by_code = {str(section.get("code")): section for section in sections}

    for rule in rules:
        if not isinstance(rule, dict):
            continue
        code = str(rule.get("code") or "")
        if not code:
            continue
        severity = str(rule.get("severity") or "warning")
        if severity not in SEVERITY_ORDER:
            severity = "warning"
        approved = rule.get("approved")
        if approved is None:
            approved = str(rule.get("approval_status") or "") == "approved"
        if not approved:
            findings.info(
                "rule_not_approved_skipped",
                f"правило {code} не утверждено и не применяется",
                location=f"rule:{code}",
            )
            continue
        condition = rule.get("condition") if isinstance(rule.get("condition"), dict) else {}
        condition_type = str(condition.get("type") or "")
        title = str(rule.get("title") or code)
        message = str(rule.get("description") or title)

        if condition_type not in SUPPORTED_RULE_TYPES:
            findings.info(
                "rule_unknown_condition",
                f"правило {code}: тип условия '{condition_type}' не поддерживается",
                location=f"rule:{code}",
            )
            continue

        if condition_type == "require_section":
            section_code = str(condition.get("section_code") or "")
            if section_code and section_code not in present_codes:
                findings.add(
                    severity,
                    f"rule_{code}",
                    message,
                    location=f"section:{section_code}",
                )
            continue

        if condition_type == "require_evidence":
            section_code = str(condition.get("section_code") or "")
            section = sections_by_code.get(section_code)
            if section_code and (section is None or not section.get("evidence_ids")):
                findings.add(
                    severity,
                    f"rule_{code}",
                    message,
                    location=f"section:{section_code}",
                )
            continue

        if condition_type in ("number_min", "number_max"):
            calc_key = str(condition.get("calc_key") or "")
            bound = condition.get("min") if condition_type == "number_min" else condition.get("max")
            value = calc_numbers.get(calc_key)
            if value is None:
                findings.info(
                    "rule_skipped_missing_value",
                    f"правило {code}: в расчёте нет значения '{calc_key}'",
                    location=f"rule:{code}",
                )
                continue
            bound_decimal = parse_decimal(bound)
            if bound_decimal is None:
                findings.info(
                    "rule_invalid_bound",
                    f"правило {code}: граница '{bound}' не является числом",
                    location=f"rule:{code}",
                )
                continue
            violated = value < bound_decimal if condition_type == "number_min" else value > bound_decimal
            if violated:
                findings.add(
                    severity,
                    f"rule_{code}",
                    message,
                    location=f"calc:{calc_key}",
                )
            continue

        if condition_type == "require_fact":
            field_key = str(condition.get("field_key") or "")
            if not facts:
                findings.info(
                    "rule_skipped_no_facts",
                    f"правило {code}: значения фактов не переданы",
                    location=f"rule:{code}",
                )
                continue
            found = any(
                str(fact.get("field_key") or "") == field_key for fact in facts.values()
            )
            if field_key and not found:
                findings.add(
                    severity,
                    f"rule_{code}",
                    message,
                    location=f"field:{field_key}",
                )
            continue

        if condition_type == "comparables_price_per_m2_deviation":
            comparables = _lookup_comparables(calculation)
            if not comparables:
                findings.info(
                    "rule_skipped_no_comparables",
                    f"правило {code}: аналоги не переданы в расчёте",
                    location=f"rule:{code}",
                )
                continue
            max_percent = parse_decimal(condition.get("max_percent") or condition.get("max"))
            if max_percent is None:
                findings.info(
                    "rule_invalid_bound",
                    f"правило {code}: max_percent не является числом",
                    location=f"rule:{code}",
                )
                continue
            values = [
                parse_decimal(item.get("price_per_m2"))
                for item in comparables
                if isinstance(item, dict) and parse_decimal(item.get("price_per_m2")) is not None
            ]
            if len(values) < 2:
                findings.info(
                    "rule_skipped_insufficient_sample",
                    f"правило {code}: недостаточно аналогов с ценой за м2",
                    location=f"rule:{code}",
                )
                continue
            median = _median([value for value in values if value is not None])
            for index, value in enumerate(values):
                if value is None or median == 0:
                    continue
                deviation = abs(value - median) / median * Decimal(100)
                if deviation > max_percent:
                    findings.add(
                        severity,
                        f"rule_{code}",
                        f"{message}: аналог {index + 1} отклоняется от медианы на "
                        f"{float(deviation):.1f}% (порог {float(max_percent):.1f}%)",
                        location=f"comparable:{index + 1}",
                    )
            continue


def _lookup_comparables(calculation: dict[str, Any]) -> list[Any]:
    for path in ("comparables", "result.comparables"):
        current: Any = calculation
        for part in path.split("."):
            if isinstance(current, dict) and part in current:
                current = current[part]
            else:
                current = None
                break
        if isinstance(current, list):
            return current
    return []


def _median(values: Sequence[Decimal]) -> Decimal:
    ordered = sorted(values)
    count = len(ordered)
    if count == 0:
        return Decimal(0)
    middle = count // 2
    if count % 2 == 1:
        return ordered[middle]
    return (ordered[middle - 1] + ordered[middle]) / Decimal(2)


__all__ = [
    "MAX_SECTIONS",
    "SEVERITY_ORDER",
    "SUPPORTED_RULE_TYPES",
    "evaluate",
]
