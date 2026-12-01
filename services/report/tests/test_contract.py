"""Контракт OpenAPI ``contracts/openapi/internal/report.v1.yaml`` и реализация."""

from __future__ import annotations

import re
from pathlib import Path

import yaml

from app.main import create_app
from support import make_test_settings

CONTRACT_PATH = (
    Path(__file__).resolve().parents[3]
    / "contracts"
    / "openapi"
    / "internal"
    / "report.v1.yaml"
)

REF_PATTERN = re.compile(r"#/components/schemas/([A-Za-z0-9_]+)")


def _contract() -> dict:
    assert CONTRACT_PATH.is_file(), f"контракт отсутствует: {CONTRACT_PATH}"
    return yaml.safe_load(CONTRACT_PATH.read_text(encoding="utf-8"))


def test_contract_paths_match_implementation():
    contract = _contract()
    app_schema = create_app(make_test_settings()).openapi()
    assert set(contract["paths"]) == set(app_schema["paths"])


def test_contract_methods_match_implementation():
    contract = _contract()
    app_schema = create_app(make_test_settings()).openapi()
    for path, operations in contract["paths"].items():
        contract_methods = {
            method for method in operations if method in {"get", "post", "put", "patch", "delete"}
        }
        app_methods = {
            method
            for method in app_schema["paths"].get(path, {})
            if method in {"get", "post", "put", "patch", "delete"}
        }
        assert contract_methods <= app_methods, f"методы {path} не совпадают"


def test_all_schema_refs_exist():
    contract = _contract()
    text = CONTRACT_PATH.read_text(encoding="utf-8")
    referenced = set(REF_PATTERN.findall(text))
    defined = set(contract["components"]["schemas"])
    assert referenced <= defined, f"не найдены схемы: {referenced - defined}"


def test_contract_describes_final_gate_and_idempotency():
    contract = _contract()
    create = contract["paths"]["/internal/v1/reports"]["post"]
    parameters = {parameter["name"] for parameter in create.get("parameters", [])}
    assert "Idempotency-Key" in parameters
    schema = contract["components"]["schemas"]["ReportCreateRequest"]
    assert "artifact_stage" in schema["required"]
    assert set(schema["properties"]["artifact_stage"]["enum"]) == {"draft", "final"}
    assert (
        "final" in schema["properties"]["artifact_stage"]["description"].lower()
        or "финал" in schema["properties"]["artifact_stage"]["description"].lower()
    )
    problem = contract["components"]["schemas"]["Problem"]
    for field in ("type", "title", "status", "code", "trace_id"):
        assert field in problem["properties"], f"в Problem нет поля {field}"


def test_contract_server_and_version():
    contract = _contract()
    assert contract["openapi"].startswith("3.1")
    assert contract["servers"][0]["url"] == "/"
    for path in contract["paths"]:
        assert path.startswith("/internal/v1/") or path in {"/healthz", "/readyz"}
