"""HTTP API /internal/v1: авторизация, идемпотентность, выдача артефактов, readyz."""

from __future__ import annotations

import uuid

import pytest
from fastapi.testclient import TestClient

from app.main import create_app
from fakes import FakeRepository, FakeStorage
from support import (
    ACTOR_ID,
    OTHER_TENANT_ID,
    PROJECT_ID,
    TENANT_ID,
    make_service,
    make_test_settings,
)

TOKEN = "test-internal-token"


def _headers(tenant=TENANT_ID, permissions="report.read,report.finalize", token=TOKEN) -> dict:
    return {
        "Authorization": f"Bearer {token}",
        "X-Tenant-Id": str(tenant),
        "X-Actor-Id": str(ACTOR_ID),
        "X-Permissions": permissions,
        "X-Request-Id": "test-request-id",
    }


@pytest.fixture()
def app_client():
    repository = FakeRepository()
    storage = FakeStorage()
    settings = make_test_settings()
    service = make_service(repository=repository, storage=storage, settings=settings)
    app = create_app(
        settings,
        service=service,
        health_checks=[("fake", lambda: (True, "ok"))],
    )
    with TestClient(app) as client:
        client.repository = repository  # type: ignore[attr-defined]
        client.storage = storage  # type: ignore[attr-defined]
        client.report_service = service  # type: ignore[attr-defined]
        yield client


def _create_body(payload: dict, *, stage: str = "draft", formats=None) -> dict:
    return {
        "project_id": str(PROJECT_ID),
        "revision": int(payload["project"]["revision"]),
        "template_code": "system.neutral",
        "format_list": formats or ["docx", "xlsx"],
        "artifact_stage": stage,
        "payload": payload,
    }


# --- авторизация ------------------------------------------------------------


def test_missing_token_rejected(app_client, draft_payload):
    response = app_client.get("/internal/v1/templates")
    assert response.status_code == 401
    problem = response.json()
    assert problem["code"] == "missing_service_token"
    assert problem["status"] == 401
    assert "trace_id" in problem


def test_invalid_token_rejected(app_client):
    response = app_client.get(
        "/internal/v1/templates", headers=_headers(token="wrong-token-value")
    )
    assert response.status_code == 401
    assert response.json()["code"] == "invalid_service_token"


def test_permission_denied_by_default(app_client):
    response = app_client.get(
        "/internal/v1/templates", headers=_headers(permissions="evidence.write")
    )
    assert response.status_code == 403
    assert response.json()["code"] == "permission_denied"


def test_tenant_required(app_client):
    headers = _headers()
    headers.pop("X-Tenant-Id")
    response = app_client.get("/internal/v1/templates", headers=headers)
    assert response.status_code == 403
    assert response.json()["code"] == "tenant_required"


# --- шаблоны ----------------------------------------------------------------


def test_templates_list_includes_builtin(app_client):
    response = app_client.get("/internal/v1/templates", headers=_headers())
    assert response.status_code == 200
    items = response.json()["items"]
    codes = {item["code"] for item in items}
    assert "system.neutral" in codes
    neutral = next(item for item in items if item["code"] == "system.neutral")
    assert neutral["latest_version"]["version"] == 1
    assert neutral["latest_version"]["status"] == "requires_review"


# --- создание ---------------------------------------------------------------


def test_create_requires_idempotency_key(app_client, draft_payload):
    response = app_client.post(
        "/internal/v1/reports", headers=_headers(), json=_create_body(draft_payload)
    )
    assert response.status_code == 400
    assert response.json()["code"] == "idempotency_key_required"


def test_create_is_idempotent(app_client, draft_payload):
    headers = {**_headers(), "Idempotency-Key": "api-key-1"}
    first = app_client.post(
        "/internal/v1/reports", headers=headers, json=_create_body(draft_payload)
    )
    assert first.status_code == 202
    body = first.json()
    assert body["created"] is True
    assert body["stage"] == "draft"

    second = app_client.post(
        "/internal/v1/reports", headers=headers, json=_create_body(draft_payload)
    )
    assert second.status_code == 200
    assert second.json()["created"] is False
    assert second.json()["report_id"] == body["report_id"]


def test_final_requires_permission(app_client, final_payload):
    headers = {
        **_headers(permissions="report.read"),
        "Idempotency-Key": "api-final-1",
    }
    response = app_client.post(
        "/internal/v1/reports", headers=headers, json=_create_body(final_payload, stage="final")
    )
    assert response.status_code == 403
    assert response.json()["code"] == "permission_denied"


def test_final_without_approval_rejected(app_client, draft_payload):
    headers = {**_headers(), "Idempotency-Key": "api-final-2"}
    response = app_client.post(
        "/internal/v1/reports", headers=headers, json=_create_body(draft_payload, stage="final")
    )
    assert response.status_code == 422
    assert response.json()["code"] == "final_requires_approval"


def test_final_with_approval_accepted(app_client, final_payload):
    headers = {**_headers(), "Idempotency-Key": "api-final-3"}
    response = app_client.post(
        "/internal/v1/reports",
        headers=headers,
        json=_create_body(final_payload, stage="final", formats=["docx"]),
    )
    assert response.status_code == 202
    assert response.json()["stage"] == "final"


def test_payload_too_large():
    settings = make_test_settings(max_request_bytes=512)
    repository = FakeRepository()
    service = make_service(repository=repository, storage=FakeStorage(), settings=settings)
    app = create_app(settings, service=service, health_checks=[])
    with TestClient(app) as client:
        headers = {**_headers(), "Idempotency-Key": "big-1"}
        body = {
            "project_id": str(PROJECT_ID),
            "revision": 3,
            "format_list": ["docx"],
            "artifact_stage": "draft",
            "payload": {"padding": "x" * 2000},
        }
        response = client.post("/internal/v1/reports", headers=headers, json=body)
        assert response.status_code == 413
        assert response.json()["code"] == "payload_too_large"


# --- чтение, рендер и выдача файла -----------------------------------------


def test_full_draft_flow_download(app_client, draft_payload):
    headers = {**_headers(), "Idempotency-Key": "flow-draft"}
    created = app_client.post(
        "/internal/v1/reports", headers=headers, json=_create_body(draft_payload)
    ).json()
    report_id = created["report_id"]

    queued = app_client.get(f"/internal/v1/reports/{report_id}", headers=_headers())
    assert queued.status_code == 200
    assert queued.json()["status"] == "queued"
    assert queued.json()["artifacts"] == []

    rendered = app_client.post(f"/internal/v1/reports/{report_id}/render", headers=_headers())
    assert rendered.status_code == 200
    body = rendered.json()
    assert body["status"] == "ready"
    assert {item["format"] for item in body["artifacts"]} == {"docx", "xlsx"}
    for artifact in body["artifacts"]:
        assert len(artifact["sha256"]) == 64
        assert artifact["size_bytes"] > 0
        assert artifact["mime"]
        assert artifact["status"] == "draft"

    download = app_client.get(
        f"/internal/v1/reports/{report_id}/artifacts/docx", headers=_headers()
    )
    assert download.status_code == 200
    assert download.content[:2] == b"PK"
    assert download.headers["content-type"].startswith(
        "application/vnd.openxmlformats-officedocument.wordprocessingml"
    )
    docx_artifact = next(
        artifact for artifact in body["artifacts"] if artifact["format"] == "docx"
    )
    assert download.headers["x-content-sha256"] == docx_artifact["sha256"]
    assert download.headers["content-length"] == str(docx_artifact["size_bytes"])
    assert "filename*=UTF-8''" in download.headers["content-disposition"]


def test_other_tenant_cannot_read_report(app_client, draft_payload):
    headers = {**_headers(), "Idempotency-Key": "tenant-a-1"}
    report_id = app_client.post(
        "/internal/v1/reports", headers=headers, json=_create_body(draft_payload)
    ).json()["report_id"]

    response = app_client.get(
        f"/internal/v1/reports/{report_id}", headers=_headers(tenant=OTHER_TENANT_ID)
    )
    assert response.status_code == 404
    assert response.json()["code"] == "report_not_found"

    download = app_client.get(
        f"/internal/v1/reports/{report_id}/artifacts/docx",
        headers=_headers(tenant=OTHER_TENANT_ID),
    )
    assert download.status_code == 404


def test_unknown_report_and_format(app_client):
    headers = _headers()
    missing = app_client.get(f"/internal/v1/reports/{uuid.uuid4()}", headers=headers)
    assert missing.status_code == 404

    report_id = uuid.uuid4()
    bad_format = app_client.get(
        f"/internal/v1/reports/{report_id}/artifacts/rtf", headers=headers
    )
    assert bad_format.status_code == 422
    assert bad_format.json()["code"] == "format_invalid"


# --- наблюдаемость ----------------------------------------------------------


def test_health_ready_metrics(app_client):
    health = app_client.get("/healthz")
    assert health.status_code == 200
    assert health.json()["status"] == "ok"

    ready = app_client.get("/readyz")
    assert ready.status_code == 200
    assert ready.json()["status"] == "ready"

    metrics = app_client.get("/metrics")
    assert metrics.status_code == 200
    assert "report_render_total" in metrics.text


def test_readyz_reports_failure():
    settings = make_test_settings()
    service = make_service(repository=FakeRepository(), storage=FakeStorage(), settings=settings)
    app = create_app(
        settings,
        service=service,
        health_checks=[("renderer", lambda: (False, "soffice not found"))],
    )
    with TestClient(app) as client:
        response = client.get("/readyz")
        assert response.status_code == 503
        body = response.json()
        assert body["status"] == "not_ready"
        assert body["checks"][0]["name"] == "renderer"
        assert body["checks"][0]["ok"] is False


def test_request_id_propagated(app_client):
    response = app_client.get(
        "/healthz", headers={"X-Request-Id": "trace-123456"}
    )
    assert response.headers["x-request-id"] == "trace-123456"


def test_body_limit_middleware_blocks_chunked_body():
    """Chunked-запрос без Content-Length тоже ограничен (ASGI-счётчик байт)."""

    import asyncio

    from app.limits import BodyLimitMiddleware

    sent: list[dict] = []
    seen: list[bytes] = []

    async def inner_app(scope, receive, send):
        message = await receive()
        seen.append(message.get("body", b""))
        await send({"type": "http.response.start", "status": 200, "headers": []})
        await send({"type": "http.response.body", "body": b"ok"})

    async def send(message):
        sent.append(message)

    chunks = [b"a" * 400, b"b" * 400, b"c" * 400]
    state = {"index": 0}

    async def receive():
        if state["index"] >= len(chunks):
            return {"type": "http.request", "body": b"", "more_body": False}
        body = chunks[state["index"]]
        state["index"] += 1
        return {"type": "http.request", "body": body, "more_body": True}

    middleware = BodyLimitMiddleware(inner_app, max_bytes=512)
    asyncio.run(
        middleware({"type": "http", "method": "POST", "path": "/x", "headers": []}, receive, send)
    )

    start = next(message for message in sent if message["type"] == "http.response.start")
    assert start["status"] == 413
    body = b"".join(
        message.get("body", b"") for message in sent if message["type"] == "http.response.body"
    )
    assert b"payload_too_large" in body


def test_body_limit_middleware_passes_small_body():
    import asyncio

    from app.limits import BodyLimitMiddleware

    sent: list[dict] = []
    seen: list[bytes] = []

    async def inner_app(scope, receive, send):
        message = await receive()
        seen.append(message.get("body", b""))
        await send({"type": "http.response.start", "status": 200, "headers": []})
        await send({"type": "http.response.body", "body": b"ok"})

    async def send(message):
        sent.append(message)

    async def receive():
        return {"type": "http.request", "body": b'{"ping": true}', "more_body": False}

    middleware = BodyLimitMiddleware(inner_app, max_bytes=512)
    asyncio.run(
        middleware({"type": "http", "method": "POST", "path": "/x", "headers": []}, receive, send)
    )
    assert seen == [b'{"ping": true}']
    start = next(message for message in sent if message["type"] == "http.response.start")
    assert start["status"] == 200
