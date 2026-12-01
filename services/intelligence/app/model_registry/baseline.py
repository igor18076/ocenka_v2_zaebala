"""Baseline-ранжировщик: объяснимая эвристика, явно НЕ ML-модель.

Требование платформы: не заявлять качество без измерений. Поэтому метрики
baseline содержат ``quality: "not_measured"``, а ответ inference явно помечает
``is_ml: false``. Обученная модель может быть зарегистрирована в
``model_versions`` позже; отсутствие обученной модели не блокирует baseline.
"""

from __future__ import annotations

from datetime import date, datetime
from decimal import Decimal
from typing import Any, Iterable, Sequence

from app.numbers import parse_decimal

BASELINE_CODE = "baseline-ranking"
BASELINE_VERSION = 1
ALGORITHM = "heuristic_baseline"
ALGORITHM_VERSION = "1.0"

BASELINE_METRICS: dict[str, Any] = {
    "quality": "not_measured",
    "measurement": "none",
    "note": (
        "Эвристический baseline без обучения. Метрики качества (например, "
        "Spearman/NDCG на размеченной выборке) не измерялись и не заявляются."
    ),
    "algorithm": ALGORITHM,
    "algorithm_version": ALGORITHM_VERSION,
    "is_ml": False,
}

DEFAULT_WEIGHTS: dict[str, float] = {
    "price_per_m2": 0.30,
    "area_m2": 0.20,
    "distance_m": 0.20,
    "floor": 0.10,
    "observed_at": 0.10,
    "condition": 0.10,
}

MAX_ITEMS = 500
MAX_DISTANCE_M = 5_000.0
MAX_RECENCY_DAYS = 730


def _as_date(value: Any) -> date | None:
    if isinstance(value, datetime):
        return value.date()
    if isinstance(value, date):
        return value
    if isinstance(value, str) and value:
        try:
            return datetime.fromisoformat(value.replace("Z", "+00:00")).date()
        except ValueError:
            try:
                return date.fromisoformat(value[:10])
            except ValueError:
                return None
    return None


def _ratio_closeness(candidate: Decimal | None, reference: Decimal | None) -> float | None:
    if candidate is None or reference is None or reference == 0:
        return None
    difference = abs(candidate - reference) / abs(reference)
    return float(max(Decimal(0), Decimal(1) - min(Decimal(1), difference)))


def _closeness(candidate: float | None, reference: float | None, scale: float) -> float | None:
    if candidate is None or reference is None:
        return None
    return float(max(0.0, 1.0 - min(1.0, abs(candidate - reference) / scale)))


def score_candidate(
    item: dict[str, Any],
    *,
    reference: dict[str, Any],
    weights: dict[str, float] | None = None,
    valuation_date: date | None = None,
) -> dict[str, Any]:
    """Оценка одного кандидата 0..1 с объяснением по признакам."""
    active_weights = dict(weights or DEFAULT_WEIGHTS)
    features = item.get("features") if isinstance(item.get("features"), dict) else item
    terms: list[dict[str, Any]] = []
    missing: list[str] = []

    def add(name: str, component: float | None, weight: float, detail: Any = None) -> None:
        if component is None:
            missing.append(name)
            return
        contribution = round(component * weight, 6)
        term: dict[str, Any] = {
            "feature": name,
            "component": round(component, 4),
            "weight": weight,
            "contribution": contribution,
        }
        if detail is not None:
            term["detail"] = detail
        terms.append(term)

    add(
        "price_per_m2",
        _ratio_closeness(
            parse_decimal(features.get("price_per_m2")), parse_decimal(reference.get("price_per_m2"))
        ),
        active_weights["price_per_m2"],
        {"reference": reference.get("price_per_m2"), "value": features.get("price_per_m2")},
    )
    add(
        "area_m2",
        _ratio_closeness(parse_decimal(features.get("area_m2")), parse_decimal(reference.get("area_m2"))),
        active_weights["area_m2"],
        {"reference": reference.get("area_m2"), "value": features.get("area_m2")},
    )
    distance = parse_decimal(features.get("distance_m"))
    add(
        "distance_m",
        None if distance is None else float(max(Decimal(0), Decimal(1) - min(Decimal(1), distance / Decimal(int(MAX_DISTANCE_M))))),
        active_weights["distance_m"],
        {"value": features.get("distance_m"), "scale_m": MAX_DISTANCE_M},
    )
    floor = parse_decimal(features.get("floor"))
    reference_floor = parse_decimal(reference.get("floor"))
    add(
        "floor",
        _closeness(
            float(floor) if floor is not None else None,
            float(reference_floor) if reference_floor is not None else None,
            max(1.0, float(reference_floor) if reference_floor is not None else 1.0),
        ),
        active_weights["floor"],
        {"reference": reference.get("floor"), "value": features.get("floor")},
    )
    observed = _as_date(features.get("observed_at"))
    cutoff = valuation_date or date.today()
    if observed is None:
        add("observed_at", None, active_weights["observed_at"])
    else:
        days = max(0, (cutoff - observed).days)
        add(
            "observed_at",
            float(max(0.0, 1.0 - min(1.0, days / MAX_RECENCY_DAYS))),
            active_weights["observed_at"],
            {"observed_at": observed.isoformat(), "reference_date": cutoff.isoformat(), "days": days},
        )
    condition = features.get("condition")
    if isinstance(condition, str) and condition:
        reference_condition = reference.get("condition")
        if isinstance(reference_condition, str) and reference_condition:
            add(
                "condition",
                1.0 if condition == reference_condition else 0.0,
                active_weights["condition"],
                {"reference": reference_condition, "value": condition},
            )
        else:
            add("condition", None, active_weights["condition"])
    else:
        add("condition", None, active_weights["condition"])

    total_weight = sum(term["weight"] for term in terms)
    if total_weight <= 0:
        score = 0.0
        note = "no_features"
    else:
        score = round(sum(term["contribution"] for term in terms) / total_weight, 4)
        note = "weighted_mean_of_available_features"
    return {
        "item_id": str(item.get("item_id") or item.get("observation_id") or ""),
        "score": max(0.0, min(1.0, score)),
        "explanation": {
            "algorithm": ALGORITHM,
            "algorithm_version": ALGORITHM_VERSION,
            "is_ml": False,
            "note": note,
            "terms": terms,
            "missing_features": missing,
        },
    }


def rank_candidates(
    items: Iterable[dict[str, Any]],
    *,
    reference: dict[str, Any] | None = None,
    weights: dict[str, float] | None = None,
    valuation_date: date | None = None,
) -> list[dict[str, Any]]:
    """Стабильное ранжирование: score desc, затем item_id."""
    reference = reference if isinstance(reference, dict) else {}
    scored = [
        score_candidate(item, reference=reference, weights=weights, valuation_date=valuation_date)
        for item in items
    ]
    scored.sort(key=lambda entry: (-entry["score"], entry["item_id"]))
    for index, entry in enumerate(scored, start=1):
        entry["rank"] = index
    return scored


def describe() -> dict[str, Any]:
    return {
        "code": BASELINE_CODE,
        "version": BASELINE_VERSION,
        "kind": "ranking",
        "status": "active",
        "metrics": dict(BASELINE_METRICS),
        "artifact_key": None,
        "description": (
            "Детерминированный эвристический baseline ранжирования аналогов. "
            "Не является обученной моделью; качество не измерялось."
        ),
        "is_ml": False,
        "weights": dict(DEFAULT_WEIGHTS),
    }


__all__ = [
    "ALGORITHM",
    "ALGORITHM_VERSION",
    "BASELINE_CODE",
    "BASELINE_METRICS",
    "BASELINE_VERSION",
    "DEFAULT_WEIGHTS",
    "MAX_ITEMS",
    "describe",
    "rank_candidates",
    "score_candidate",
]
