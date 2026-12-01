"""Реестр версий моделей и baseline inference."""

from app.model_registry import baseline
from app.model_registry.registry import (
    BUILTIN_MODELS,
    builtin_model_codes,
    list_models,
    register_model,
    run_inference,
)

__all__ = [
    "BUILTIN_MODELS",
    "baseline",
    "builtin_model_codes",
    "list_models",
    "register_model",
    "run_inference",
]
