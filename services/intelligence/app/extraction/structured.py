"""Структурированное извлечение по JSON-Schema-подобному описанию.

Правила:

* каждое значение ссылается на фрагмент (``source_fragment_id``) и страницу,
  если страница известна;
* ``confidence`` — ``None``: это детерминированная эвристика по меткам, а не
  измеренная вероятность;
* разные значения одного поля (или разные единицы) → ``requires_review``;
* отсутствие обязательного поля → ``requires_review``;
* решение об утверждении фактов принимает core, не этот сервис.

Поддерживаемое подмножество схемы: ``type`` (string|number|integer|boolean),
``format`` (date|money), ``enum``, ``description``, ``required``,
``x-labels`` (список явных меток), ``x-unit``, ``x-value-type``.
"""

from __future__ import annotations

import re
from dataclasses import dataclass, field
from datetime import date
from decimal import Decimal, InvalidOperation
from typing import Any

from app.extraction.types import ExtractionDocument

_CURRENCY_TOKENS: tuple[tuple[str, str], ...] = (
    ("₽", "RUB"),
    ("руб", "RUB"),
    ("rub", "RUB"),
    ("р.", "RUB"),
    ("$", "USD"),
    ("usd", "USD"),
    ("€", "EUR"),
    ("eur", "EUR"),
)

_NUMBER_RE = re.compile(r"-?\d[\d\s\u00a0]*(?:[.,]\d+)?")
_DATE_DMY_RE = re.compile(r"\b(\d{1,2})[./](\d{1,2})[./](\d{4})\b")
_DATE_ISO_RE = re.compile(r"\b(\d{4})-(\d{2})-(\d{2})\b")
_TRUE_WORDS = {"да", "true", "истина", "yes", "есть", "имеется"}
_FALSE_WORDS = {"нет", "false", "ложь", "no", "отсутствует"}


def humanize(field_key: str) -> str:
    return field_key.replace("_", " ").strip().capitalize()


def _value_type(spec: dict[str, Any]) -> str:
    explicit = spec.get("x-value-type")
    if explicit in ("string", "number", "money", "date", "bool", "enum"):
        return str(explicit)
    fmt = spec.get("format")
    if fmt == "money":
        return "money"
    if fmt == "date":
        return "date"
    json_type = spec.get("type")
    if json_type in ("number", "integer"):
        return "number"
    if json_type == "boolean":
        return "bool"
    if "enum" in spec:
        return "enum"
    return "string"


def _labels(field_key: str, spec: dict[str, Any]) -> list[str]:
    labels: list[str] = []
    for raw in spec.get("x-labels") or []:
        if isinstance(raw, str) and raw.strip():
            labels.append(raw.strip())
    description = spec.get("description")
    if isinstance(description, str) and 0 < len(description.strip()) <= 80:
        labels.append(description.strip())
    labels.append(humanize(field_key))
    labels.append(field_key)
    deduped: list[str] = []
    for label in labels:
        if label.lower() not in {item.lower() for item in deduped}:
            deduped.append(label)
    return deduped


def _label_pattern(label: str) -> re.Pattern[str]:
    return re.compile(
        rf"(?<!\w){re.escape(label)}(?!\w)\s*[:\-—–]?\s*", re.IGNORECASE
    )


def _cut_value(remainder: str) -> str:
    cut = len(remainder)
    for stop in ("\n", ";", "|"):
        position = remainder.find(stop)
        if position != -1:
            cut = min(cut, position)
    return remainder[:cut].strip()


def normalize_decimal(raw: str) -> str | None:
    cleaned = raw.replace("\u00a0", "").replace(" ", "").replace(",", ".")
    try:
        value = Decimal(cleaned)
    except (InvalidOperation, ValueError):
        return None
    if value == value.to_integral_value():
        return f"{value:.0f}"
    return format(value.normalize(), "f")


def _detect_currency(text: str) -> str | None:
    lowered = text.lower()
    for token, code in _CURRENCY_TOKENS:
        if token in lowered or token in text:
            return code
    return None


def _parse_date(text: str) -> str | None:
    match = _DATE_DMY_RE.search(text)
    if match:
        day, month, year = (int(part) for part in match.groups())
        try:
            return date(year, month, day).isoformat()
        except ValueError:
            return None
    match = _DATE_ISO_RE.search(text)
    if match:
        year, month, day = (int(part) for part in match.groups())
        try:
            return date(year, month, day).isoformat()
        except ValueError:
            return None
    return None


@dataclass(slots=True)
class StructuredValue:
    field_key: str
    value_type: str
    normalized: str | None
    raw: str
    fragment_id: str
    page: int | None
    location: str | None
    unit: str | None = None
    currency: str | None = None
    requires_review: bool = False
    reason: str | None = None

    def to_payload(self) -> dict[str, Any]:
        payload: dict[str, Any] = {
            "field_key": self.field_key,
            "value_type": self.value_type,
            "source_fragment_id": self.fragment_id,
            "confidence": None,
            "raw": self.raw,
        }
        if self.page is not None:
            payload["source_page"] = self.page
        if self.location:
            payload["source_location"] = self.location
        if self.unit:
            payload["unit"] = self.unit
        if self.currency:
            payload["currency"] = self.currency
        if self.normalized is not None:
            if self.value_type == "number":
                payload["value_num"] = self.normalized
            elif self.value_type == "money":
                payload["value_num"] = self.normalized
                payload["value_type"] = "money"
            elif self.value_type == "date":
                payload["value_date"] = self.normalized
            elif self.value_type == "bool":
                payload["value_bool"] = self.normalized == "true"
            else:
                payload["value_text"] = self.normalized
        if self.requires_review:
            payload["requires_review"] = True
            payload["reason"] = self.reason
        return payload

    def to_fact(self) -> dict[str, Any]:
        fact: dict[str, Any] = {
            "field_key": self.field_key,
            "value_type": self.value_type,
        }
        if self.normalized is not None:
            if self.value_type in ("number", "money"):
                fact["value_num"] = self.normalized
            elif self.value_type == "date":
                fact["value_date"] = self.normalized
            elif self.value_type == "bool":
                fact["value_bool"] = self.normalized == "true"
            else:
                fact["value_text"] = self.normalized
        if self.unit:
            fact["unit"] = self.unit
        if self.currency:
            fact["currency"] = self.currency
        if self.page is not None:
            fact["source_page"] = self.page
        fact["source_fragment"] = self.raw[:500]
        return fact


@dataclass(slots=True)
class StructuredExtraction:
    status: str
    values: list[StructuredValue] = field(default_factory=list)
    ambiguous: list[dict[str, Any]] = field(default_factory=list)
    missing: list[str] = field(default_factory=list)
    unknown_fields: list[str] = field(default_factory=list)
    warnings: list[str] = field(default_factory=list)
    reasons: list[str] = field(default_factory=list)

    def to_payload(self) -> dict[str, Any]:
        return {
            "status": self.status,
            "values": [value.to_payload() for value in self.values],
            "ambiguous": self.ambiguous,
            "missing": self.missing,
            "warnings": list(self.warnings),
            "reasons": list(self.reasons),
        }

    def facts(self) -> list[dict[str, Any]]:
        """Факты для ``document.extracted.v1`` (только однозначные значения)."""
        ambiguous_keys = {item["field_key"] for item in self.ambiguous}
        return [
            value.to_fact()
            for value in self.values
            if value.field_key not in ambiguous_keys and value.normalized is not None
        ]


def _strip_leading(remainder: str) -> str:
    """Убирает разделители между меткой и значением («|», «:», тире)."""
    text = remainder.lstrip()
    while text and text[0] in "|:;—–":
        text = text[1:].lstrip()
    # дефис убираем только если это разделитель, а не знак числа
    while text.startswith("-") and (len(text) == 1 or not text[1].isdigit()):
        text = text[1:].lstrip()
    return text


_PREFIX_RE = re.compile(r"^[^\s:]{1,30}:\s*")


def _parse_typed(remainder: str, value_type: str, spec: dict[str, Any]) -> tuple[str | None, str | None, str | None]:
    """(нормализованное значение, unit, currency) для найденного остатка текста."""
    text = _strip_leading(remainder)
    value = _parse_once(text, value_type, spec)
    if value[0] is not None:
        return value
    # Раскладка «Заголовок: значение» внутри одной ячейки/строки: убираем префикс
    # только если после него действительно есть значение нужного типа.
    if value_type in ("number", "money", "date", "bool", "enum"):
        stripped = _PREFIX_RE.sub("", text, count=1)
        if stripped != text:
            retry = _parse_once(_strip_leading(stripped), value_type, spec)
            if retry[0] is not None:
                return retry
    return value


def _parse_once(remainder: str, value_type: str, spec: dict[str, Any]) -> tuple[str | None, str | None, str | None]:
    remainder = _strip_leading(remainder)
    if not remainder:
        return None, None, None

    if value_type == "number":
        match = _NUMBER_RE.match(remainder)
        if not match:
            return None, None, None
        return normalize_decimal(match.group(0)), spec.get("x-unit"), None

    if value_type == "money":
        match = _NUMBER_RE.match(remainder)
        if not match:
            return None, None, None
        return (
            normalize_decimal(match.group(0)),
            None,
            _detect_currency(remainder[:60]),
        )

    if value_type == "date":
        return _parse_date(remainder[:40]), None, None

    if value_type == "bool":
        head = remainder[:24].strip().lower()
        first = re.split(r"[\s,.;|]+", head, maxsplit=1)[0] if head else ""
        if first in _TRUE_WORDS:
            return "true", None, None
        if first in _FALSE_WORDS:
            return "false", None, None
        return None, None, None

    if value_type == "enum":
        allowed = [str(item) for item in spec.get("enum") or []]
        lowered = remainder.lower()
        for item in allowed:
            if lowered.startswith(item.lower()):
                return item, None, None
        return None, None, None

    text = _cut_value(remainder)[:200].strip(" .,:;—-")
    if not text:
        return None, None, None
    if _DATE_DMY_RE.fullmatch(text) or _DATE_ISO_RE.fullmatch(text):
        return text, None, None
    return re.sub(r"\s{2,}", " ", text), spec.get("x-unit"), None


def _sheet_candidate(
    fragment: Any,
    labels: list[str],
    value_type: str,
    spec: dict[str, Any],
    field_key: str,
) -> StructuredValue | None:
    """Значение из строки XLSX: колонка-заголовок сравнивается с метками поля."""
    cells = getattr(fragment, "meta", None)
    if not isinstance(cells, dict):
        return None
    cell_map = cells.get("cells")
    if not isinstance(cell_map, dict):
        return None
    lowered_labels = [label.casefold() for label in labels]
    items = [(str(column), cell_value) for column, cell_value in cell_map.items()]

    # (а) заголовок колонки совпадает с меткой поля
    for column, cell_value in items:
        column_lower = column.casefold().strip()
        if not any(
            column_lower == label or column_lower.startswith(label)
            for label in lowered_labels
        ):
            continue
        normalized, unit, currency = _parse_typed(str(cell_value), value_type, spec)
        if normalized is None:
            continue
        return StructuredValue(
            field_key=field_key,
            value_type=value_type,
            normalized=normalized,
            raw=f"{column}: {cell_value}",
            fragment_id=fragment.fragment_id,
            page=fragment.page,
            location=fragment.location,
            unit=unit,
            currency=currency,
        )

    # (б) раскладка «показатель / значение»: метка находится в значении одной
    # колонки, а само значение — в соседней колонке («Значение», «Value»).
    for index, (column, cell_value) in enumerate(items):
        value_lower = str(cell_value).casefold().strip()
        if not any(
            value_lower == label or value_lower.startswith(label)
            for label in lowered_labels
        ):
            continue
        sibling: str | None = None
        for column2, cell_value2 in items:
            header2 = str(column2).casefold()
            if "значен" in header2 or "value" in header2:
                sibling = str(cell_value2)
                break
        if sibling is None and index + 1 < len(items):
            sibling = str(items[index + 1][1])
        if sibling is None:
            continue
        normalized, unit, currency = _parse_typed(sibling, value_type, spec)
        if normalized is None:
            continue
        return StructuredValue(
            field_key=field_key,
            value_type=value_type,
            normalized=normalized,
            raw=f"{cell_value}: {sibling}",
            fragment_id=fragment.fragment_id,
            page=fragment.page,
            location=fragment.location,
            unit=unit,
            currency=currency,
        )
    return None


def extract_structured(
    document: ExtractionDocument,
    schema: dict[str, Any],
    *,
    max_fragments_scanned: int = 20_000,
    max_candidates_per_field: int = 20,
) -> StructuredExtraction:
    """Извлекает значения по схеме из уже полученных фрагментов документа."""
    warnings: list[str] = []
    reasons: list[str] = []
    result = StructuredExtraction(status="ok", warnings=warnings, reasons=reasons)

    if not isinstance(schema, dict) or schema.get("type", "object") != "object":
        raise ValueError("extract_schema must be an object schema")

    properties = schema.get("properties") or {}
    if not isinstance(properties, dict) or not properties:
        return result
    required = [str(key) for key in schema.get("required") or []]

    fragments = document.fragments[:max_fragments_scanned]
    if len(document.fragments) > max_fragments_scanned:
        warnings.append(
            f"schema_scan_truncated: просмотрено {max_fragments_scanned} фрагментов"
        )

    for field_key, raw_spec in properties.items():
        spec = raw_spec if isinstance(raw_spec, dict) else {}
        value_type = _value_type(spec)
        labels = _labels(str(field_key), spec)
        patterns = [(label, _label_pattern(label)) for label in labels]

        candidates: list[StructuredValue] = []
        for fragment in fragments:
            sheet_value = _sheet_candidate(
                fragment, labels, value_type, spec, str(field_key)
            )
            if sheet_value is not None:
                candidates.append(sheet_value)
                if len(candidates) >= max_candidates_per_field:
                    break
                continue
            for label, pattern in patterns:
                for match in pattern.finditer(fragment.text):
                    remainder = fragment.text[match.end() : match.end() + 300]
                    normalized, unit, currency = _parse_typed(
                        remainder, value_type, spec
                    )
                    if normalized is None:
                        continue
                    candidates.append(
                        StructuredValue(
                            field_key=str(field_key),
                            value_type=value_type if value_type != "enum" else "enum",
                            normalized=normalized,
                            raw=f"{label}: {_cut_value(remainder)[:200]}",
                            fragment_id=fragment.fragment_id,
                            page=fragment.page,
                            location=fragment.location,
                            unit=unit,
                            currency=currency,
                        )
                    )
                    if len(candidates) >= max_candidates_per_field:
                        warnings.append(
                            f"candidates_truncated: поле {field_key} — более "
                            f"{max_candidates_per_field} кандидатов"
                        )
                        break
                if len(candidates) >= max_candidates_per_field:
                    break
            if len(candidates) >= max_candidates_per_field:
                break

        if not candidates:
            if str(field_key) in required:
                result.missing.append(str(field_key))
                warnings.append(
                    f"missing_required: обязательное поле {field_key} не найдено в документе"
                )
            else:
                warnings.append(f"field_not_found: поле {field_key} не найдено")
            continue

        distinct = {(item.normalized, item.unit, item.currency) for item in candidates}
        if len(distinct) > 1:
            for item in candidates:
                item.requires_review = True
                item.reason = "ambiguous_value"
            result.ambiguous.append(
                {
                    "field_key": str(field_key),
                    "reason": "ambiguous_value",
                    "candidates": [
                        item.to_payload() for item in candidates[:10]
                    ],
                    "distinct_values": sorted(
                        {str(item.normalized) for item in candidates}
                    ),
                }
            )
            warnings.append(
                f"ambiguous_value: поле {field_key} имеет несколько разных значений"
            )
            result.values.extend(candidates)
            continue

        chosen = candidates[0]
        result.values.append(chosen)

    # обязательные поля, которых нет в properties: их нельзя «найти», но
    # отсутствие всё равно требует экспертного решения
    for required_key in required:
        if required_key not in properties and required_key not in result.missing:
            result.missing.append(required_key)
            warnings.append(
                f"missing_required: обязательное поле {required_key} отсутствует в схеме свойств"
            )

    if result.missing:
        reasons.append("missing_required")
    if result.ambiguous:
        reasons.append("ambiguous_value")
    if reasons:
        result.status = "requires_review"
    return result


__all__ = [
    "StructuredExtraction",
    "StructuredValue",
    "extract_structured",
    "humanize",
    "normalize_decimal",
]
