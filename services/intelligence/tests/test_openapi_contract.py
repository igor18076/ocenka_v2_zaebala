"""Контрактный тест: OpenAPI реализации покрывает внутренний контракт."""

from __future__ import annotations

from pathlib import Path

import pytest
import yaml

from app.config import Settings
from app.main import create_app

REPO_ROOT = Path(__file__).resolve().parents[3]
CONTRACT_PATH = REPO_ROOT / "contracts" / "openapi" / "internal" / "intelligence.v1.yaml"

# Ops-маршрут FastAPI не попадает в сгенерированную схему, но документирован.
ALLOWED_DOCUMENTED_ONLY = {("get", "/internal/openapi.json")}
ALLOWED_IMPLEMENTED_ONLY: set[tuple[str, str]] = set()


def _pairs(ops_by_path: dict) -> set[tuple[str, str]]:
    result: set[tuple[str, str]] = set()
    for path, ops in ops_by_path.items():
        for method in ops:
            if method in {"parameters", "summary", "description"}:
                continue
            result.add((method.lower(), path))
    return result


@pytest.fixture(scope="module")
def contract() -> dict:
    if not CONTRACT_PATH.exists():  # pragma: no cover - контракт лежит в репозитории
        pytest.skip(f"contract is missing: {CONTRACT_PATH}")
    with CONTRACT_PATH.open(encoding="utf-8") as handle:
        return yaml.safe_load(handle)


def test_contract_is_openapi_31(contract: dict) -> None:
    assert contract["openapi"].startswith("3.1")
    assert contract["info"]["version"] == "1.0.0"
    assert contract["paths"]


def test_every_implemented_route_is_documented(contract: dict) -> None:
    app = create_app(Settings(env="test", internal_service_token="t" * 20))
    implemented = _pairs(app.openapi()["paths"])
    documented = _pairs(contract["paths"])

    undocumented = implemented - documented - ALLOWED_IMPLEMENTED_ONLY
    assert not undocumented, f"маршруты без контракта: {sorted(undocumented)}"

    absent = documented - implemented - ALLOWED_DOCUMENTED_ONLY
    assert not absent, f"контракт описывает отсутствующие маршруты: {sorted(absent)}"


def test_problem_schema_matches_service(contract: dict) -> None:
    problem = contract["components"]["schemas"]["Problem"]
    assert set(problem["required"]) >= {"type", "title", "status", "code"}
    assert "field_errors" in problem["properties"]
    field_error = contract["components"]["schemas"]["FieldError"]
    assert set(field_error["required"]) == {"field", "code", "message"}


def test_security_scheme_is_bearer_token(contract: dict) -> None:
    scheme = contract["components"]["securitySchemes"]["serviceToken"]
    assert scheme["type"] == "http"
    assert scheme["scheme"] == "bearer"


def test_required_internal_routes_present(contract: dict) -> None:
    paths = set(contract["paths"])
    for required in (
        "/internal/v1/extract",
        "/internal/v1/generate",
        "/internal/v1/validate",
        "/internal/v1/knowledge/retrieve",
        "/internal/v1/knowledge/documents",
        "/internal/v1/knowledge/rules",
        "/internal/v1/models",
        "/internal/v1/inference",
        "/healthz",
        "/readyz",
        "/metrics",
    ):
        assert required in paths, required
