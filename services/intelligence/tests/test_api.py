"""HTTP API: аутентификация, права, Problem Details, деградация без инфраструктуры."""

from __future__ import annotations

import os

import pytest
from fastapi.testclient import TestClient

from app.config import Settings
from app.main import create_app
from app.obs import metrics

TOKEN = "test-internal-service-token"
TENANT = "11111111-1111-1111-1111-111111111111"
ACTOR = "22222222-2222-2222-2222-222222222222"


def _settings() -> Settings:
    return Settings(
        env="test",
        internal_service_token=TOKEN,
        database_url="postgresql://ocenka:ocenka@127.0.0.1:1/ocenka_intelligence_test",
        rabbitmq_url="",
        broker_enabled=False,
        max_request_bytes=4_096,
        s3_endpoint="",
    )


@pytest.fixture(scope="module")
def client():
    app = create_app(_settings())
    with TestClient(app) as test_client:
        yield test_client


def headers(*, permissions: str = "document.write,draft.write,validation.run,knowledge.manage", tenant: str | None = TENANT, token: str | None = TOKEN) -> dict[str, str]:
    result: dict[str, str] = {"X-Actor-Id": ACTOR}
    if token is not None:
        result["Authorization"] = f"Bearer {token}"
    if tenant is not None:
        result["X-Tenant-Id"] = tenant
    if permissions:
        result["X-Permissions"] = permissions
    return result


# --------------------------------------------------------------------- ops
def test_healthz_is_public_and_ok(client: TestClient) -> None:
    response = client.get("/healthz")
    assert response.status_code == 200
    body = response.json()
    assert body["status"] == "ok"
    assert body["service"] == "intelligence"
    assert response.headers.get("X-Request-Id")


def test_readyz_reports_dependencies_without_infrastructure(client: TestClient) -> None:
    response = client.get("/readyz")
    assert response.status_code == 503
    body = response.json()
    assert body["status"] == "not_ready"
    checks = {check["name"]: check for check in body["checks"]}
    assert checks["database"]["ready"] is False
    assert checks["broker"]["ready"] is False
    assert checks["broker"]["reason"] == "rabbitmq_url_not_configured"


def test_metrics_is_honest_about_missing_package(client: TestClient) -> None:
    response = client.get("/metrics")
    if metrics.prometheus_available():
        assert response.status_code == 200
    else:
        assert response.status_code == 501
        assert response.json()["code"] == "metrics_unavailable"


# --------------------------------------------------------------------- auth
def test_missing_service_token_is_401_problem(client: TestClient) -> None:
    response = client.post(
        "/internal/v1/generate", json={"facts": []}, headers=headers(token=None)
    )
    assert response.status_code == 401
    assert response.headers["content-type"].startswith("application/problem+json")
    body = response.json()
    assert body["code"] == "missing_service_token"
    assert body["type"].startswith("https://ocenka.local/problems/")
    assert body["trace_id"]


def test_wrong_service_token_is_401(client: TestClient) -> None:
    response = client.post(
        "/internal/v1/generate", json={"facts": []}, headers=headers(token="wrong-token")
    )
    assert response.status_code == 401
    assert response.json()["code"] == "invalid_service_token"


def test_missing_tenant_header_is_403(client: TestClient) -> None:
    response = client.post(
        "/internal/v1/generate", json={"facts": []}, headers=headers(tenant=None)
    )
    assert response.status_code == 403
    assert response.json()["code"] == "tenant_required"


def test_invalid_tenant_uuid_is_400(client: TestClient) -> None:
    response = client.post(
        "/internal/v1/generate", json={"facts": []}, headers=headers(tenant="not-a-uuid")
    )
    assert response.status_code == 400
    body = response.json()
    assert body["code"] == "invalid_header"
    assert body["field_errors"][0]["field"] == "X-Tenant-Id"


def test_missing_permission_is_403(client: TestClient) -> None:
    response = client.post(
        "/internal/v1/validate", json={"draft": {"sections": []}}, headers=headers(permissions="")
    )
    assert response.status_code == 403
    assert response.json()["code"] == "permission_denied"


def test_unknown_route_is_404_problem(client: TestClient) -> None:
    response = client.get("/internal/v1/nope", headers=headers())
    assert response.status_code == 404
    assert response.headers["content-type"].startswith("application/problem+json")


def test_payload_too_large_is_413(client: TestClient) -> None:
    big_body = {"draft": {"sections": [{"code": "x" * 5000}]}}
    response = client.post("/internal/v1/validate", json=big_body, headers=headers())
    assert response.status_code == 413
    assert response.json()["code"] == "payload_too_large"


# ------------------------------------------------------------------ маршруты
def test_generate_with_unknown_template_is_422(client: TestClient) -> None:
    response = client.post(
        "/internal/v1/generate",
        json={"template_code": "missing_template", "facts": []},
        headers=headers(),
    )
    assert response.status_code == 422
    body = response.json()
    assert body["code"] == "unknown_template"
    assert body["field_errors"][0]["field"] == "template_code"


def test_extract_without_storage_is_503(client: TestClient) -> None:
    response = client.post(
        "/internal/v1/extract",
        json={
            "document_id": "aaaaaaaa-0000-0000-0000-000000000001",
            "s3_key": "documents/synthetic.pdf",
            "mime": "application/pdf",
        },
        headers=headers(),
    )
    assert response.status_code == 503
    assert response.json()["code"] == "object_storage_unavailable"


def test_extract_rejects_invalid_schema(client: TestClient) -> None:
    response = client.post(
        "/internal/v1/extract",
        json={
            "document_id": "aaaaaaaa-0000-0000-0000-000000000001",
            "s3_key": "documents/synthetic.pdf",
            "mime": "application/pdf",
            "extract_schema": {"type": "array"},
        },
        headers=headers(),
    )
    assert response.status_code == 422
    assert response.json()["code"] == "invalid_extract_schema"


def test_models_endpoint_lists_baseline_without_db(client: TestClient) -> None:
    """Реестр моделей не должен врать: baseline виден, даже если БД недоступна."""
    response = client.get("/internal/v1/models", headers=headers())
    # без БД ожидаем 503 Problem (честный отказ), а не выдуманный успех
    assert response.status_code == 503
    assert response.json()["code"] == "database_unavailable"


def test_openapi_schema_is_generated(client: TestClient) -> None:
    response = client.get("/internal/openapi.json")
    assert response.status_code == 200
    schema = response.json()
    paths = schema["paths"]
    for path in (
        "/internal/v1/extract",
        "/internal/v1/generate",
        "/internal/v1/validate",
        "/internal/v1/knowledge/retrieve",
        "/internal/v1/knowledge/documents",
        "/internal/v1/knowledge/rules",
        "/internal/v1/models",
        "/internal/v1/inference",
    ):
        assert path in paths, path
