"""Реестр версий моделей и интерфейс inference.

Baseline-ранжировщик зарегистрирован в коде и в БД (системная запись без
tenant-владельца). Обученные модели могут регистрироваться через API; пока их
нет, ``inference`` работает только для baseline и честно сообщает
``is_ml: false``/``quality: not_measured``.
"""

from __future__ import annotations

import uuid
from typing import Any, Sequence

from sqlalchemy.ext.asyncio import AsyncSession

from app.db import repository as repo
from app.model_registry import baseline
from app.numbers import parse_decimal
from app.obs.logging import get_logger
from app.problem import bad_request, conflict, not_found, unprocessable

log = get_logger(__name__)

BUILTIN_MODELS: dict[tuple[str, int], dict[str, Any]] = {
    (baseline.BASELINE_CODE, baseline.BASELINE_VERSION): baseline.describe()
}

SUPPORTED_INFERENCE_KINDS = ("ranking",)


def _row_payload(row: Any) -> dict[str, Any]:
    return {
        "id": str(row.id),
        "code": row.code,
        "version": row.version,
        "kind": row.kind,
        "status": row.status,
        "metrics": row.metrics or {},
        "artifact_key": row.artifact_key,
        "description": row.description,
        "created_at": row.created_at.isoformat() if row.created_at else None,
        "registered_in_db": True,
        "inference_available": (row.code, row.version) in BUILTIN_MODELS,
    }


async def list_models(
    session: AsyncSession | None,
    *,
    kind: str | None = None,
    status: str | None = None,
) -> dict[str, Any]:
    """Список моделей: записи БД + встроенные реализации, которых нет в БД."""
    if kind is not None and kind not in repo.ALLOWED_MODEL_KINDS:
        raise unprocessable(
            "invalid_kind", f"kind must be one of {list(repo.ALLOWED_MODEL_KINDS)}"
        )
    if status is not None and status not in repo.ALLOWED_MODEL_STATUS:
        raise unprocessable(
            "invalid_status", f"status must be one of {list(repo.ALLOWED_MODEL_STATUS)}"
        )

    items: list[dict[str, Any]] = []
    seen: set[tuple[str, int]] = set()
    if session is not None:
        rows = await repo.list_models(session, kind=kind, status=status)
        for row in rows:
            payload = _row_payload(row)
            seen.add((row.code, row.version))
            if kind and row.kind != kind:
                continue
            if status and row.status != status:
                continue
            items.append(payload)

    for (code, version), description in BUILTIN_MODELS.items():
        if (code, version) in seen:
            continue
        if kind and description["kind"] != kind:
            continue
        if status and description["status"] != status:
            continue
        items.append(
            {
                **description,
                "id": None,
                "registered_in_db": False,
                "inference_available": True,
            }
        )

    items.sort(key=lambda item: (item["code"], -int(item["version"])))
    return {"items": items, "total": len(items)}


async def register_model(
    session: AsyncSession,
    *,
    payload: dict[str, Any],
    actor_id: uuid.UUID | None,
) -> dict[str, Any]:
    code = str(payload.get("code") or "").strip()
    if not code:
        raise bad_request("code_required", "model code is required")
    kind = str(payload.get("kind") or "")
    if kind not in repo.ALLOWED_MODEL_KINDS:
        raise unprocessable(
            "invalid_kind", f"kind must be one of {list(repo.ALLOWED_MODEL_KINDS)}"
        )
    status = str(payload.get("status") or "registered")
    if status not in repo.ALLOWED_MODEL_STATUS:
        raise unprocessable(
            "invalid_status", f"status must be one of {list(repo.ALLOWED_MODEL_STATUS)}"
        )
    version = payload.get("version")
    if version is None:
        version = 1
    try:
        version = int(version)
    except (TypeError, ValueError) as exc:
        raise unprocessable("invalid_version", "version must be an integer") from exc
    if version < 1:
        raise unprocessable("invalid_version", "version must be >= 1")

    existing = await repo.get_model(session, code=code, version=version)
    if existing is not None:
        raise conflict(
            "model_version_exists",
            f"model {code} version {version} is already registered",
        )

    metrics = payload.get("metrics") if isinstance(payload.get("metrics"), dict) else {}
    artifact_key = payload.get("artifact_key")
    description = payload.get("description")
    row = await repo.insert_model(
        session,
        code=code,
        version=version,
        kind=kind,
        status=status,
        metrics=metrics,
        artifact_key=str(artifact_key) if artifact_key else None,
        description=str(description) if description else None,
    )
    log.info(
        "model registered",
        extra={"model_code": code, "model_version": version, "kind": kind, "actor": str(actor_id)},
    )
    payload_out = _row_payload(row)
    payload_out["artifact_key_present"] = bool(artifact_key)
    return payload_out


async def run_inference(
    session: AsyncSession | None,
    *,
    payload: dict[str, Any],
) -> dict[str, Any]:
    kind = str(payload.get("kind") or "ranking")
    if kind not in repo.ALLOWED_MODEL_KINDS:
        raise unprocessable(
            "invalid_kind", f"kind must be one of {list(repo.ALLOWED_MODEL_KINDS)}"
        )
    if kind not in SUPPORTED_INFERENCE_KINDS:
        raise unprocessable(
            "inference_not_implemented",
            f"inference for kind '{kind}' is not implemented; only {list(SUPPORTED_INFERENCE_KINDS)}",
        )

    code = str(payload.get("model_code") or baseline.BASELINE_CODE)
    version_raw = payload.get("model_version")
    version = int(version_raw) if version_raw is not None else None

    row = None
    if session is not None:
        row = await repo.get_model(session, code=code, version=version)
    model_key = (code, version or baseline.BASELINE_VERSION)
    builtin = BUILTIN_MODELS.get(model_key)

    if row is None and builtin is None:
        raise not_found("model_not_found", f"model '{code}' is not registered")
    if row is not None and row.status == "retired":
        raise conflict("model_retired", f"model '{code}' v{row.version} is retired")
    if row is not None and row.kind != "ranking":
        raise unprocessable(
            "inference_not_implemented", f"model kind '{row.kind}' is not supported"
        )
    if builtin is None:
        raise unprocessable(
            "inference_not_implemented",
            f"model '{code}' v{row.version if row else version} has no inference implementation",
        )

    items = payload.get("items")
    if not isinstance(items, list) or not items:
        raise bad_request("items_required", "items array is required")
    if len(items) > baseline.MAX_ITEMS:
        raise unprocessable(
            "too_many_items", f"items must not exceed {baseline.MAX_ITEMS}"
        )
    reference = payload.get("reference") if isinstance(payload.get("reference"), dict) else {}
    weights_override = payload.get("weights") if isinstance(payload.get("weights"), dict) else None
    if weights_override:
        weights: dict[str, float] = {}
        for name, value in weights_override.items():
            if name not in baseline.DEFAULT_WEIGHTS:
                raise unprocessable("unknown_weight", f"unknown weight '{name}'")
            number = parse_decimal(value)
            if number is None or number < 0:
                raise unprocessable("invalid_weight", f"weight '{name}' must be a non-negative number")
            weights[name] = float(number)
        if not weights:
            weights = None
    else:
        weights = None

    valuation_date = None
    raw_date = payload.get("valuation_date")
    if raw_date:
        from datetime import date  # noqa: PLC0415

        try:
            valuation_date = date.fromisoformat(str(raw_date)[:10])
        except ValueError as exc:
            raise bad_request("invalid_valuation_date", "valuation_date must be an ISO date") from exc

    ranked = baseline.rank_candidates(
        items,
        reference=reference,
        weights=weights,
        valuation_date=valuation_date,
    )
    metrics = dict(row.metrics) if row is not None and row.metrics else dict(baseline.BASELINE_METRICS)
    return {
        "model_code": code,
        "model_version": row.version if row is not None else baseline.BASELINE_VERSION,
        "kind": "ranking",
        "algorithm": baseline.ALGORITHM,
        "algorithm_version": baseline.ALGORITHM_VERSION,
        "is_ml": False,
        "quality": metrics.get("quality", "not_measured"),
        "metrics": metrics,
        "reference": reference,
        "items": ranked,
        "items_count": len(ranked),
        "note": (
            "Эвристический baseline: scores объяснимы, качество не измерялось. "
            "Не использовать как подтверждённое ML-качество."
        ),
    }


def builtin_model_codes() -> Sequence[str]:
    return tuple(sorted({code for code, _ in BUILTIN_MODELS}))


__all__ = [
    "BUILTIN_MODELS",
    "SUPPORTED_INFERENCE_KINDS",
    "builtin_model_codes",
    "list_models",
    "register_model",
    "run_inference",
]
