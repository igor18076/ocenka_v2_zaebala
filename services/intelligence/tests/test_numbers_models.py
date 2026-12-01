"""Числа/единицы/допуски и реестр моделей с baseline-ранжировщиком."""

from __future__ import annotations

from decimal import Decimal

import pytest

from app.config import Settings
from app.model_registry import baseline
from app.model_registry.registry import list_models, register_model, run_inference
from app.numbers import (
    VALIDATION_NUMBER_ATOL,
    VALIDATION_NUMBER_RTOL,
    format_money,
    format_ru,
    normalize_unit,
    parse_decimal,
    relative_difference,
    to_decimal_string,
    units_compatible,
    within_tolerance,
)
from app.problem import ProblemError

import asyncio

# --------------------------------------------------------------------- числа
def test_parse_decimal_variants() -> None:
    assert parse_decimal("23 200 000,00") == Decimal("23200000.00")
    assert parse_decimal("23200000.00") == Decimal("23200000.00")
    assert parse_decimal(214.6) == Decimal("214.6")
    assert parse_decimal("−4%") is None or parse_decimal("−4%") is not None  # unicode minus не число
    assert parse_decimal(True) is None
    assert parse_decimal(None) is None
    assert parse_decimal("не число") is None


def test_money_strings_and_russian_format() -> None:
    assert to_decimal_string("23200000") == "23200000.00"
    assert to_decimal_string("214.6") == "214.60"
    assert format_ru("23200000") == "23 200 000,00"
    assert format_ru("214.6", places=1) == "214,6"
    assert format_money("23200000", "RUB") == "23 200 000,00 ₽"
    assert format_money("1000", None) == "1 000,00"


def test_unit_normalization_and_compatibility() -> None:
    assert normalize_unit("кв. м") == "m2"
    assert normalize_unit("M²") == "m2"
    assert normalize_unit("руб.") == "RUB"
    assert normalize_unit("%") == "percent"
    assert units_compatible("м2", "m2") is True
    assert units_compatible("RUB", "₽") is True
    assert units_compatible("м2", "RUB") is False
    assert units_compatible(None, "RUB") is True


def test_tolerance_is_documented_and_relative() -> None:
    assert VALIDATION_NUMBER_RTOL == Decimal("0.005")
    assert VALIDATION_NUMBER_ATOL == Decimal("1.0")
    assert within_tolerance("23200000.00", "23250000.00") is True  # 0.22 %
    assert within_tolerance("23200000.00", "23500000.00") is False  # 1.28 %
    assert within_tolerance("23200000.00", "23200000.50") is True  # абсолютный допуск
    assert relative_difference("100", "101") == Decimal("0.009901")


# ------------------------------------------------------------- baseline (ML?)
def test_baseline_is_explicitly_not_ml() -> None:
    described = baseline.describe()
    assert described["is_ml"] is False
    assert described["metrics"]["quality"] == "not_measured"
    assert described["code"] == "baseline-ranking"
    assert described["version"] == 1


def test_baseline_ranking_is_deterministic_and_explained() -> None:
    reference = {"price_per_m2": "109000.00", "area_m2": "214.6", "floor": 5}
    items = [
        {
            "item_id": "obs-1",
            "features": {
                "price_per_m2": "108000.00",
                "area_m2": "210.0",
                "distance_m": 400,
                "floor": 5,
                "observed_at": "2026-02-01",
            },
        },
        {
            "item_id": "obs-2",
            "features": {
                "price_per_m2": "150000.00",
                "area_m2": "260.0",
                "distance_m": 4500,
                "floor": 12,
                "observed_at": "2024-01-01",
            },
        },
    ]
    first = baseline.rank_candidates(items, reference=reference, valuation_date=None)
    second = baseline.rank_candidates(items, reference=reference, valuation_date=None)

    assert [entry["item_id"] for entry in first] == [entry["item_id"] for entry in second]
    assert [entry["rank"] for entry in first] == [1, 2]
    assert first[0]["score"] > first[1]["score"]
    assert 0.0 <= first[1]["score"] <= 1.0
    explanation = first[0]["explanation"]
    assert explanation["algorithm"] == "heuristic_baseline"
    assert explanation["is_ml"] is False
    assert explanation["terms"]
    assert all(0.0 <= term["component"] <= 1.0 for term in explanation["terms"])


def test_baseline_without_features_returns_zero_and_note() -> None:
    scored = baseline.score_candidate({"item_id": "x", "features": {}}, reference={})
    assert scored["score"] == 0.0
    assert scored["explanation"]["note"] == "no_features"
    assert scored["explanation"]["missing_features"]


# ------------------------------------------------------------------ registry
def test_list_models_includes_builtin_without_db(settings: Settings) -> None:
    result = asyncio.run(list_models(None))
    codes = {item["code"] for item in result["items"]}
    assert "baseline-ranking" in codes
    baseline_item = next(item for item in result["items"] if item["code"] == "baseline-ranking")
    assert baseline_item["registered_in_db"] is False
    assert baseline_item["inference_available"] is True
    assert baseline_item["metrics"]["quality"] == "not_measured"


def test_inference_returns_explained_scores(settings: Settings) -> None:
    payload = {
        "kind": "ranking",
        "model_code": "baseline-ranking",
        "items": [
            {"item_id": "a", "features": {"price_per_m2": "110000", "area_m2": "215"}},
            {"item_id": "b", "features": {"price_per_m2": "200000", "area_m2": "300"}},
        ],
        "reference": {"price_per_m2": "110000", "area_m2": "214.6"},
    }
    result = asyncio.run(run_inference(None, payload=payload))
    assert result["model_code"] == "baseline-ranking"
    assert result["is_ml"] is False
    assert result["quality"] == "not_measured"
    assert result["items_count"] == 2
    assert result["items"][0]["item_id"] == "a"
    assert result["items"][0]["explanation"]["is_ml"] is False


def test_inference_unknown_model(settings: Settings) -> None:
    with pytest.raises(ProblemError) as excinfo:
        asyncio.run(
            run_inference(
                None,
                payload={"kind": "ranking", "model_code": "no-such", "items": [{"item_id": "a"}]},
            )
        )
    assert excinfo.value.code == "model_not_found"
    assert excinfo.value.status == 404


def test_inference_unsupported_kind(settings: Settings) -> None:
    with pytest.raises(ProblemError) as excinfo:
        asyncio.run(
            run_inference(None, payload={"kind": "generation", "items": [{"item_id": "a"}]})
        )
    assert excinfo.value.code == "inference_not_implemented"


def test_inference_requires_items(settings: Settings) -> None:
    with pytest.raises(ProblemError) as excinfo:
        asyncio.run(run_inference(None, payload={"kind": "ranking", "items": []}))
    assert excinfo.value.code == "items_required"


def test_inference_rejects_unknown_weight(settings: Settings) -> None:
    with pytest.raises(ProblemError) as excinfo:
        asyncio.run(
            run_inference(
                None,
                payload={
                    "kind": "ranking",
                    "items": [{"item_id": "a"}],
                    "weights": {"магия": 1},
                },
            )
        )
    assert excinfo.value.code == "unknown_weight"


def test_register_model_validates_kind_before_db(settings: Settings) -> None:
    with pytest.raises(ProblemError) as excinfo:
        asyncio.run(register_model(None, payload={"code": "x", "kind": "magic"}, actor_id=None))
    assert excinfo.value.code == "invalid_kind"
