"""Детерминированная генерация разделов из утверждённых фактов и расчёта.

Гарантии:

* работает без LLM и без OCR (ручной сценарий платформы);
* использует **только** факты со ``review_status == "approved"``; факты без
  статуса не считаются подтверждёнными и исключаются с предупреждением;
* не вычисляет собственные значения: все числа — пересказ фактов и результата
  расчёта, каждое число снабжено ``calc_key`` или ``evidence_id``;
* одинаковый вход даёт идентичный текст (нет случайности, дат «сейчас»,
  сортировка стабильная).
"""

from __future__ import annotations

from dataclasses import dataclass, field
from decimal import Decimal
from typing import Any, Iterable, Sequence

from app.extraction.structured import humanize
from app.generation.templates import (
    DEFAULT_TEMPLATE_CODE,
    SectionSpec,
    TemplateSpec,
    get_template,
)
from app.numbers import format_money, format_ru, normalize_unit, parse_decimal, to_decimal_string

ASSET_KIND_LABELS = {
    "residential_house": "жилой дом",
    "apartment": "квартира",
    "commercial": "коммерческая недвижимость",
    "land": "земельный участок",
    "other": "иное",
}

TOTAL_KEYS = (
    "value",
    "result.value",
    "total",
    "result.total",
    "market_value",
    "result.market_value",
)
CURRENCY_KEYS = ("currency", "result.currency")
APPROACH_KEYS = ("approaches", "result.approaches")
COMPARABLE_KEYS = ("comparables", "result.comparables")
METHOD_CODE_KEYS = ("method_code", "result.method_code")
METHOD_VERSION_KEYS = ("method_version", "result.method_version")
PER_UNIT_KEYS = ("value_per_m2", "result.value_per_m2", "price_per_m2", "result.price_per_m2")

LIMITATIONS_TEXT = (
    "Раздел сформирован детерминированным шаблоном сервиса intelligence.\n"
    "Использованы только утверждённые факты и результаты расчёта; "
    "отсутствующие данные не подставлялись.\n"
    "Текст не является юридическим заключением и подлежит экспертной проверке."
)


@dataclass(slots=True)
class ApprovedFact:
    field_key: str
    label: str
    value_type: str
    display: str
    evidence_id: str | None = None
    unit: str | None = None
    currency: str | None = None
    confidence: float | None = None
    numeric: Decimal | None = None

    def reference(self) -> str:
        return f"[{self.evidence_id}]" if self.evidence_id else "[без источника]"


@dataclass(slots=True)
class GeneratedSection:
    code: str
    title: str
    body: str
    evidence_ids: list[str] = field(default_factory=list)
    numbers: list[dict[str, Any]] = field(default_factory=list)

    def to_payload(self) -> dict[str, Any]:
        return {
            "code": self.code,
            "title": self.title,
            "body": self.body,
            "evidence_ids": list(dict.fromkeys(self.evidence_ids)),
            "numbers": self.numbers,
        }


@dataclass(slots=True)
class GenerationResult:
    sections: list[GeneratedSection]
    warnings: list[str] = field(default_factory=list)
    generator: str = "deterministic"
    model_version: str | None = None
    template_code: str = DEFAULT_TEMPLATE_CODE

    def to_payload(self) -> dict[str, Any]:
        return {
            "template_code": self.template_code,
            "generator": self.generator,
            "model_version": self.model_version,
            "sections": [section.to_payload() for section in self.sections],
            "warnings": list(self.warnings),
        }

    def evidence_ids(self) -> list[str]:
        collected: list[str] = []
        for section in self.sections:
            for evidence_id in section.evidence_ids:
                if evidence_id not in collected:
                    collected.append(evidence_id)
        return collected

    def numbers(self) -> list[dict[str, Any]]:
        collected: list[dict[str, Any]] = []
        for section in self.sections:
            collected.extend(section.numbers)
        return collected


# ------------------------------------------------------------------ факты
def _fact_display(raw: dict[str, Any]) -> tuple[str | None, Decimal | None, str | None, str | None]:
    """(display, numeric, unit, currency) для значения факта."""
    value_type = str(raw.get("value_type") or "").lower()
    unit = raw.get("unit")
    currency = raw.get("currency")

    if value_type in ("money", "number") or raw.get("value_num") is not None:
        number = parse_decimal(raw.get("value_num", raw.get("value")))
        if number is None:
            return None, None, unit, currency
        places = 2 if value_type == "money" else 2
        display = format_ru(number, places=places)
        if value_type == "money" or currency:
            display = format_money(number, currency)
        elif unit:
            display = f"{display} {unit}"
        return display, number, unit, currency

    if value_type == "date" or raw.get("value_date"):
        value = raw.get("value_date") or raw.get("value")
        return (str(value) if value else None), None, None, None

    if value_type == "bool" or raw.get("value_bool") is not None:
        value = raw.get("value_bool")
        if value is None:
            value = raw.get("value")
        if isinstance(value, str):
            value = value.strip().lower() in {"true", "1", "да", "yes"}
        return ("да" if value else "нет"), None, None, None

    value = raw.get("value_text")
    if value is None:
        value = raw.get("value")
    if value is None:
        return None, None, unit, currency
    return str(value).strip() or None, None, unit, currency


def prepare_facts(
    raw_facts: Iterable[dict[str, Any]] | None,
) -> tuple[list[ApprovedFact], list[str]]:
    """Оставляет только утверждённые факты, остальные — в предупреждения."""
    warnings: list[str] = []
    approved: list[ApprovedFact] = []
    excluded_unapproved = 0
    excluded_unknown_status = 0
    without_value = 0

    for raw in raw_facts or []:
        if not isinstance(raw, dict):
            continue
        field_key = str(raw.get("field_key") or raw.get("code") or "").strip()
        if not field_key:
            continue
        status = raw.get("review_status") or raw.get("status")
        if status is None:
            excluded_unknown_status += 1
            warnings.append(f"fact_status_unknown:{field_key}")
            continue
        if str(status) != "approved":
            excluded_unapproved += 1
            warnings.append(f"fact_not_approved:{field_key}")
            continue
        display, numeric, unit, currency = _fact_display(raw)
        if display is None:
            without_value += 1
            warnings.append(f"fact_without_value:{field_key}")
            continue
        approved.append(
            ApprovedFact(
                field_key=field_key,
                label=str(raw.get("label") or humanize(field_key)),
                value_type=str(raw.get("value_type") or "string"),
                display=display,
                evidence_id=(str(raw["evidence_id"]) if raw.get("evidence_id") else (str(raw["id"]) if raw.get("id") else None)),
                unit=unit,
                currency=currency,
                confidence=raw.get("confidence"),
                numeric=numeric,
            )
        )

    if excluded_unapproved:
        warnings.append(f"facts_excluded_not_approved:{excluded_unapproved}")
    if excluded_unknown_status:
        warnings.append(f"facts_excluded_status_unknown:{excluded_unknown_status}")
    if without_value:
        warnings.append(f"facts_excluded_without_value:{without_value}")

    approved.sort(key=lambda item: (item.field_key, item.evidence_id or ""))
    return approved, warnings


def fact_matching(facts: Sequence[ApprovedFact], keywords: Sequence[str]) -> list[ApprovedFact]:
    matched: list[ApprovedFact] = []
    for fact in facts:
        haystack = f"{fact.field_key} {fact.label}".casefold()
        if any(keyword in haystack for keyword in keywords):
            matched.append(fact)
    return matched


# --------------------------------------------------------------- расчёт
def collect_calculation_numbers(value: Any, prefix: str = "") -> dict[str, Decimal]:
    """Индексирует все числа расчёта по dotted-путям (для сверки в валидации)."""
    collected: dict[str, Decimal] = {}
    if isinstance(value, dict):
        for key, item in value.items():
            path = f"{prefix}.{key}" if prefix else str(key)
            collected.update(collect_calculation_numbers(item, path))
    elif isinstance(value, list):
        for index, item in enumerate(value):
            path = f"{prefix}.{index}" if prefix else str(index)
            collected.update(collect_calculation_numbers(item, path))
    else:
        number = parse_decimal(value)
        if number is not None and prefix:
            collected[prefix] = number
    return collected


def _lookup(calculation: dict[str, Any], paths: Sequence[str]) -> tuple[str | None, Any]:
    for path in paths:
        current: Any = calculation
        found = True
        for part in path.split("."):
            if isinstance(current, dict) and part in current:
                current = current[part]
            elif isinstance(current, list) and part.isdigit() and int(part) < len(current):
                current = current[int(part)]
            else:
                found = False
                break
        if found and current not in (None, ""):
            return path, current
    return None, None


def _number_entry(
    *,
    code: str,
    label: str,
    value: Any,
    calc_key: str,
    unit: str | None,
    currency: str | None,
) -> dict[str, Any] | None:
    canonical = to_decimal_string(value)
    if canonical is None:
        return None
    entry: dict[str, Any] = {
        "code": code,
        "label": label,
        "value": canonical,
        "source": "calculation",
        "calc_key": calc_key,
    }
    if unit:
        entry["unit"] = unit
    if currency:
        entry["currency"] = currency
    return entry


def _money_text(value: Any, currency: str | None) -> str:
    if currency:
        return format_money(value, currency)
    return format_ru(value)


# --------------------------------------------------------------- разделы
def _section_object(
    template_section: SectionSpec,
    facts: Sequence[ApprovedFact],
    context: dict[str, Any],
    warnings: list[str],
) -> GeneratedSection:
    lines: list[str] = []
    evidence_ids: list[str] = []
    numbers: list[dict[str, Any]] = []
    section = GeneratedSection(
        code=template_section.code, title=template_section.title, body="", evidence_ids=evidence_ids, numbers=numbers
    )

    asset = context.get("asset") if isinstance(context.get("asset"), dict) else {}
    assignment = context.get("assignment") if isinstance(context.get("assignment"), dict) else {}

    kind = asset.get("kind")
    if kind:
        lines.append(f"Вид объекта: {ASSET_KIND_LABELS.get(str(kind), str(kind))}.")

    seen_fields: set[str] = set()
    for keyword_set, label in (
        (("address", "адрес"), "Адрес"),
        (("cadastral", "кадастр"), "Кадастровый номер"),
        (("area", "площад"), "Площадь"),
    ):
        for fact in fact_matching(facts, keyword_set):
            if fact.field_key in seen_fields:
                continue
            seen_fields.add(fact.field_key)
            lines.append(f"{label}: {fact.display} {fact.reference()}".strip())
            if fact.evidence_id:
                evidence_ids.append(fact.evidence_id)
            if fact.numeric is not None and fact.evidence_id:
                entry: dict[str, Any] = {
                    "code": f"fact:{fact.field_key}",
                    "label": fact.label,
                    "value": to_decimal_string(fact.numeric),
                    "source": "evidence",
                    "evidence_id": fact.evidence_id,
                }
                if fact.unit:
                    entry["unit"] = normalize_unit(fact.unit)
                if fact.currency:
                    entry["currency"] = fact.currency
                numbers.append(entry)

    if assignment.get("valuation_date"):
        lines.append(f"Дата оценки: {assignment['valuation_date']}.")
    if assignment.get("purpose"):
        lines.append(f"Цель оценки: {assignment['purpose']}.")
    if assignment.get("value_type"):
        lines.append(f"Вид стоимости: {assignment['value_type']}.")

    if not lines:
        lines.append("Утверждённые сведения об объекте оценки отсутствуют.")
        warnings.append(f"missing_facts:{template_section.code}")

    section.body = "\n".join(lines)
    return section


def _section_facts(
    template_section: SectionSpec,
    facts: Sequence[ApprovedFact],
    warnings: list[str],
) -> GeneratedSection:
    lines: list[str] = []
    evidence_ids: list[str] = []
    numbers: list[dict[str, Any]] = []
    if not facts:
        lines.append("Утверждённые факты не переданы.")
        warnings.append(f"missing_facts:{template_section.code}")
    for fact in facts:
        lines.append(f"— {fact.label}: {fact.display} {fact.reference()}".strip())
        if fact.evidence_id:
            evidence_ids.append(fact.evidence_id)
            if fact.numeric is not None:
                entry: dict[str, Any] = {
                    "code": f"fact:{fact.field_key}",
                    "label": fact.label,
                    "value": to_decimal_string(fact.numeric),
                    "source": "evidence",
                    "evidence_id": fact.evidence_id,
                }
                if fact.unit:
                    entry["unit"] = normalize_unit(fact.unit)
                if fact.currency:
                    entry["currency"] = fact.currency
                numbers.append(entry)
    return GeneratedSection(
        code=template_section.code,
        title=template_section.title,
        body="\n".join(lines),
        evidence_ids=evidence_ids,
        numbers=numbers,
    )


def _section_comparables(
    template_section: SectionSpec,
    calculation: dict[str, Any],
    currency: str | None,
    warnings: list[str],
) -> GeneratedSection:
    path, raw_items = _lookup(calculation, COMPARABLE_KEYS)
    lines: list[str] = []
    numbers: list[dict[str, Any]] = []
    if isinstance(raw_items, list) and raw_items:
        for index, item in enumerate(raw_items):
            if not isinstance(item, dict):
                continue
            parts: list[str] = []
            address = item.get("address") or item.get("source") or item.get("title")
            if address:
                parts.append(str(address))
            price = item.get("price")
            if price is not None:
                parts.append(f"цена {_money_text(price, item.get('currency') or currency)}")
                entry = _number_entry(
                    code=f"comparable:{index}:price",
                    label=f"Цена аналога {index + 1}",
                    value=price,
                    calc_key=f"{path}.{index}.price",
                    unit=item.get("currency") or currency,
                    currency=item.get("currency") or currency,
                )
                if entry:
                    numbers.append(entry)
            area = item.get("area_m2")
            if area is not None:
                parts.append(f"площадь {format_ru(area, places=2)} м2")
                entry = _number_entry(
                    code=f"comparable:{index}:area",
                    label=f"Площадь аналога {index + 1}",
                    value=area,
                    calc_key=f"{path}.{index}.area_m2",
                    unit="m2",
                    currency=None,
                )
                if entry:
                    numbers.append(entry)
            per_unit = item.get("price_per_m2")
            if per_unit is not None:
                parts.append(f"цена за м2 {_money_text(per_unit, currency)}")
                entry = _number_entry(
                    code=f"comparable:{index}:price_per_m2",
                    label=f"Цена за м2 аналога {index + 1}",
                    value=per_unit,
                    calc_key=f"{path}.{index}.price_per_m2",
                    unit=item.get("currency") or currency,
                    currency=item.get("currency") or currency,
                )
                if entry:
                    numbers.append(entry)
            observed = item.get("observed_at")
            if observed:
                parts.append(f"дата наблюдения {observed}")
            lines.append(f"— {'; '.join(parts) if parts else f'аналог {index + 1} (без данных)'}")
    else:
        lines.append("Утверждённые аналоги в расчёте отсутствуют.")
        warnings.append(f"comparables_missing:{template_section.code}")

    return GeneratedSection(
        code=template_section.code,
        title=template_section.title,
        body="\n".join(lines),
        evidence_ids=[],
        numbers=numbers,
    )


def _section_calculation(
    template_section: SectionSpec,
    calculation: dict[str, Any],
    warnings: list[str],
) -> GeneratedSection:
    lines: list[str] = []
    numbers: list[dict[str, Any]] = []

    currency_path, currency_value = _lookup(calculation, CURRENCY_KEYS)
    currency = str(currency_value) if currency_value else None
    if not currency:
        warnings.append("currency_not_provided")

    method_path, method_value = _lookup(calculation, METHOD_CODE_KEYS)
    version_path, version_value = _lookup(calculation, METHOD_VERSION_KEYS)
    if method_value:
        method_line = f"Методика: {method_value}"
        if version_value:
            method_line += f" (версия {version_value})"
        lines.append(method_line + ".")

    approach_path, approaches = _lookup(calculation, APPROACH_KEYS)
    if isinstance(approaches, list) and approaches:
        for index, item in enumerate(approaches):
            if not isinstance(item, dict):
                continue
            name = item.get("code") or item.get("name") or item.get("approach") or f"подход {index + 1}"
            value = item.get("value", item.get("result"))
            weight = item.get("weight", item.get("weight_percent"))
            line = f"— {name}"
            if value is not None:
                line += f": {_money_text(value, item.get('currency') or currency)}"
                entry = _number_entry(
                    code=f"approach:{index}:value",
                    label=f"Результат подхода {name}",
                    value=value,
                    calc_key=f"{approach_path}.{index}.value",
                    unit=item.get("currency") or currency,
                    currency=item.get("currency") or currency,
                )
                if entry:
                    numbers.append(entry)
            if weight is not None:
                line += f", вес {format_ru(weight, places=2)}%"
                entry = _number_entry(
                    code=f"approach:{index}:weight",
                    label=f"Вес подхода {name}",
                    value=weight,
                    calc_key=f"{approach_path}.{index}.weight",
                    unit="percent",
                    currency=None,
                )
                if entry:
                    numbers.append(entry)
            lines.append(line)

    total_path, total_value = _lookup(calculation, TOTAL_KEYS)
    if total_value is not None:
        lines.append(f"Итоговая величина: {_money_text(total_value, currency)}.")
        entry = _number_entry(
            code="total",
            label="Итоговая величина",
            value=total_value,
            calc_key=total_path or "value",
            unit=currency,
            currency=currency,
        )
        if entry:
            numbers.append(entry)
    else:
        lines.append("Итоговая величина в расчёте не найдена; раздел требует проверки.")
        warnings.append("calculation_total_missing")

    per_unit_path, per_unit_value = _lookup(calculation, PER_UNIT_KEYS)
    if per_unit_value is not None:
        lines.append(f"Стоимость за единицу площади: {_money_text(per_unit_value, currency)}.")
        entry = _number_entry(
            code="value_per_m2",
            label="Стоимость за м2",
            value=per_unit_value,
            calc_key=per_unit_path or "value_per_m2",
            unit=currency,
            currency=currency,
        )
        if entry:
            numbers.append(entry)

    if not lines:
        lines.append("Данные расчёта не переданы; раздел требует проверки.")
        warnings.append(f"calculation_missing:{template_section.code}")

    return GeneratedSection(
        code=template_section.code,
        title=template_section.title,
        body="\n".join(lines),
        evidence_ids=[],
        numbers=numbers,
    )


def _section_conclusion(
    template_section: SectionSpec,
    calculation: dict[str, Any],
    warnings: list[str],
) -> GeneratedSection:
    currency_path, currency_value = _lookup(calculation, CURRENCY_KEYS)
    currency = str(currency_value) if currency_value else None
    total_path, total_value = _lookup(calculation, TOTAL_KEYS)
    lines: list[str] = []
    numbers: list[dict[str, Any]] = []
    if total_value is not None:
        lines.append(
            f"Итоговая величина стоимости по расчёту: {_money_text(total_value, currency)}."
        )
        entry = _number_entry(
            code="total",
            label="Итоговая величина",
            value=total_value,
            calc_key=total_path or "value",
            unit=currency,
            currency=currency,
        )
        if entry:
            numbers.append(entry)
        if not currency:
            lines.append("Валюта в расчёте не указана — требуется подтверждение.")
    else:
        lines.append("Итоговая величина отсутствует: вывод не сформирован.")
        warnings.append("conclusion_without_total")
    return GeneratedSection(
        code=template_section.code,
        title=template_section.title,
        body="\n".join(lines),
        evidence_ids=[],
        numbers=numbers,
    )


def _section_sources(
    template_section: SectionSpec,
    facts: Sequence[ApprovedFact],
    knowledge_sources: Sequence[dict[str, Any]],
    warnings: list[str],
) -> GeneratedSection:
    lines: list[str] = []
    evidence_ids: list[str] = []
    for fact in facts:
        if fact.evidence_id:
            evidence_ids.append(fact.evidence_id)
            lines.append(f"— факт «{fact.label}»: evidence_id {fact.evidence_id}")
    for source in knowledge_sources:
        title = source.get("title") or source.get("source_id")
        revision = source.get("revision")
        page = source.get("page_from")
        parts = [f"База знаний: {title}"]
        if revision is not None:
            parts.append(f"редакция {revision}")
        if page is not None:
            parts.append(f"стр. {page}")
        chunk_id = source.get("chunk_id")
        if chunk_id:
            parts.append(f"фрагмент {chunk_id}")
        score = source.get("score")
        if isinstance(score, (int, float)):
            parts.append(f"релевантность {score:.2f}")
        lines.append("— " + ", ".join(parts))
    if not lines:
        lines.append("Источники не переданы; раздел требует проверки.")
        warnings.append(f"sources_missing:{template_section.code}")
    return GeneratedSection(
        code=template_section.code,
        title=template_section.title,
        body="\n".join(lines),
        evidence_ids=list(dict.fromkeys(evidence_ids)),
        numbers=[],
    )


def _section_limitations(template_section: SectionSpec) -> GeneratedSection:
    return GeneratedSection(
        code=template_section.code,
        title=template_section.title,
        body=LIMITATIONS_TEXT,
        evidence_ids=[],
        numbers=[],
    )


# ------------------------------------------------------------------ API
def generate_deterministic(
    *,
    template_code: str | None = None,
    facts: Iterable[dict[str, Any]] | None = None,
    calculation: dict[str, Any] | None = None,
    context: dict[str, Any] | None = None,
    sources: Sequence[dict[str, Any]] | None = None,
) -> GenerationResult:
    """Собирает разделы детерминированно; шаблон задаёт состав и порядок."""
    template: TemplateSpec | None = get_template(template_code)
    if template is None:
        raise ValueError(f"unknown template_code: {template_code}")

    calculation = calculation if isinstance(calculation, dict) else {}
    context = context if isinstance(context, dict) else {}

    approved, warnings = prepare_facts(facts)
    sections: list[GeneratedSection] = []
    for section_spec in template.sections:
        if section_spec.code == "object_and_assignment":
            sections.append(_section_object(section_spec, approved, context, warnings))
        elif section_spec.code == "facts":
            sections.append(_section_facts(section_spec, approved, warnings))
        elif section_spec.code == "comparables":
            currency_path, currency_value = _lookup(calculation, CURRENCY_KEYS)
            sections.append(
                _section_comparables(
                    section_spec, calculation, str(currency_value) if currency_value else None, warnings
                )
            )
        elif section_spec.code == "calculation":
            sections.append(_section_calculation(section_spec, calculation, warnings))
        elif section_spec.code == "conclusion":
            sections.append(_section_conclusion(section_spec, calculation, warnings))
        elif section_spec.code == "sources":
            sections.append(
                _section_sources(section_spec, approved, sources or [], warnings)
            )
        elif section_spec.code == "limitations":
            sections.append(_section_limitations(section_spec))
        else:  # pragma: no cover - защита от рассинхронизации реестра
            warnings.append(f"unknown_section_builder:{section_spec.code}")

    deduped_warnings = list(dict.fromkeys(warnings))
    return GenerationResult(
        sections=sections,
        warnings=deduped_warnings,
        generator="deterministic",
        model_version=None,
        template_code=template.code,
    )


__all__ = [
    "ASSET_KIND_LABELS",
    "ApprovedFact",
    "GeneratedSection",
    "GenerationResult",
    "collect_calculation_numbers",
    "fact_matching",
    "generate_deterministic",
    "prepare_facts",
]
