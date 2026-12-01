"""Decimal-арифметика, единицы и допуски — общие для генерации и валидации.

Деньги и измеримые величины — ``Decimal``; наружу (JSON/события) — строкой
(``"23200000.00"``) по конвенции платформы. Допуск сравнения чисел
документирован: относительный 0.5 % и абсолютный 1.0 (в единицах величины),
по умолчанию ``VALIDATION_NUMBER_RTOL``/``VALIDATION_NUMBER_ATOL``.
"""

from __future__ import annotations

from decimal import Decimal, InvalidOperation, ROUND_HALF_UP
from typing import Any

VALIDATION_NUMBER_RTOL = Decimal("0.005")
VALIDATION_NUMBER_ATOL = Decimal("1.0")

CURRENCY_SYMBOLS = {"RUB": "₽", "USD": "$", "EUR": "€"}

_UNIT_ALIASES: dict[str, str] = {
    # площадь
    "м2": "m2",
    "м²": "m2",
    "кв.м": "m2",
    "кв. м": "m2",
    "кв м": "m2",
    "m2": "m2",
    "m²": "m2",
    "sqm": "m2",
    "sq.m": "m2",
    "квадратный метр": "m2",
    # длина
    "м": "m",
    "m": "m",
    "метр": "m",
    "п.м": "m",
    # проценты и доли
    "%": "percent",
    "процент": "percent",
    "percent": "percent",
    "pct": "percent",
    "доля": "share",
    "доли": "share",
    "share": "share",
    "fraction": "share",
    # деньги
    "руб": "RUB",
    "руб.": "RUB",
    "р.": "RUB",
    "₽": "RUB",
    "rub": "RUB",
    "rur": "RUB",
    "$": "USD",
    "usd": "USD",
    "€": "EUR",
    "eur": "EUR",
    # время
    "год": "year",
    "лет": "year",
    "year": "year",
    "мес": "month",
    "месяц": "month",
    "month": "month",
    "дн": "day",
    "день": "day",
    "day": "day",
}


def parse_decimal(value: Any) -> Decimal | None:
    """Разбирает число/строку в Decimal; ``None`` если это не число."""
    if isinstance(value, Decimal):
        return value
    if isinstance(value, bool) or value is None:
        return None
    if isinstance(value, (int, float)):
        try:
            return Decimal(str(value))
        except InvalidOperation:
            return None
    if isinstance(value, str):
        cleaned = value.strip().replace("\u00a0", "").replace(" ", "").replace(",", ".")
        cleaned = cleaned.replace("₽", "").replace("руб.", "").replace("руб", "")
        if not cleaned:
            return None
        try:
            return Decimal(cleaned)
        except InvalidOperation:
            return None
    return None


def to_decimal_string(value: Any, places: int = 2) -> str | None:
    """Каноническое строковое представление числа (деньги — 2 знака)."""
    number = parse_decimal(value)
    if number is None:
        return None
    quant = Decimal(1).scaleb(-places)
    return format(number.quantize(quant, rounding=ROUND_HALF_UP), "f")


def format_ru(value: Any, *, places: int = 2) -> str:
    """Число в русской записи: пробелы между разрядами, запятая."""
    number = parse_decimal(value)
    if number is None:
        return "—"
    quant = Decimal(1).scaleb(-places)
    quantized = number.quantize(quant, rounding=ROUND_HALF_UP)
    integral, _, fractional = format(quantized, "f").partition(".")
    sign = ""
    if integral.startswith("-"):
        sign, integral = "-", integral[1:]
    groups = []
    while len(integral) > 3:
        groups.insert(0, integral[-3:])
        integral = integral[:-3]
    groups.insert(0, integral)
    grouped = " ".join(groups)
    if places == 0:
        return f"{sign}{grouped}"
    return f"{sign}{grouped},{fractional}"


def format_money(value: Any, currency: str | None, *, places: int = 2) -> str:
    symbol = CURRENCY_SYMBOLS.get((currency or "").upper(), (currency or "").upper())
    formatted = format_ru(value, places=places)
    return f"{formatted} {symbol}".strip()


def normalize_unit(unit: Any) -> str | None:
    if unit is None:
        return None
    text = str(unit).strip().lower()
    if not text:
        return None
    if text in _UNIT_ALIASES:
        return _UNIT_ALIASES[text]
    collapsed = text.replace(" ", "")
    return _UNIT_ALIASES.get(collapsed, text)


def units_compatible(left: Any, right: Any) -> bool:
    normalized_left = normalize_unit(left)
    normalized_right = normalize_unit(right)
    if normalized_left is None or normalized_right is None:
        return True
    if normalized_left == normalized_right:
        return True
    return {normalized_left, normalized_right} <= {"RUB", "USD", "EUR"}


def within_tolerance(
    left: Any,
    right: Any,
    *,
    rtol: Decimal = VALIDATION_NUMBER_RTOL,
    atol: Decimal = VALIDATION_NUMBER_ATOL,
) -> bool:
    """Сравнение чисел с относительным и абсолютным допуском."""
    a = parse_decimal(left)
    b = parse_decimal(right)
    if a is None or b is None:
        return False
    difference = abs(a - b)
    if difference <= atol:
        return True
    scale = max(abs(a), abs(b))
    return difference <= rtol * scale


def relative_difference(left: Any, right: Any) -> Decimal | None:
    a = parse_decimal(left)
    b = parse_decimal(right)
    if a is None or b is None:
        return None
    scale = max(abs(a), abs(b))
    if scale == 0:
        return Decimal(0)
    return (abs(a - b) / scale).quantize(Decimal("0.000001"))


def is_number(value: Any) -> bool:
    return parse_decimal(value) is not None


__all__ = [
    "CURRENCY_SYMBOLS",
    "VALIDATION_NUMBER_ATOL",
    "VALIDATION_NUMBER_RTOL",
    "format_money",
    "format_ru",
    "is_number",
    "normalize_unit",
    "parse_decimal",
    "relative_difference",
    "to_decimal_string",
    "units_compatible",
    "within_tolerance",
]
