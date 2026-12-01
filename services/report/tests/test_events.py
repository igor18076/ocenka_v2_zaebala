"""Конверт событий и payload-схемы результатов (contracts/events)."""

from __future__ import annotations

import json
import uuid
from datetime import datetime, timezone

import pytest

from app.domain import JobError, NewArtifact, RunRecord
from app.events import (
    ROUTING_DRAFT_CREATED,
    ROUTING_FINALIZED,
    ROUTING_JOB_FAILED,
    EnvelopeError,
    decode_envelope,
    job_failed_message,
    report_result_message,
)
from support import PROJECT_ID, TENANT_ID


def _run(**overrides) -> RunRecord:
    base = dict(
        id=uuid.UUID("dddddddd-dddd-4ddd-8ddd-dddddddddddd"),
        tenant_id=TENANT_ID,
        project_id=PROJECT_ID,
        revision=3,
        status="ready",
        stage="draft",
        formats=("docx", "xlsx"),
        template_code="system.neutral",
        template_version=1,
        template_version_id=None,
        input_hash="b" * 64,
        snapshot={},
        warnings=[],
        job_id=uuid.UUID("eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"),
        report_request_id=uuid.UUID("ffffffff-ffff-4fff-8fff-ffffffffffff"),
        created_at=datetime(2026, 11, 25, tzinfo=timezone.utc),
    )
    base.update(overrides)
    return RunRecord(**base)


def _artifacts() -> list[NewArtifact]:
    return [
        NewArtifact(
            format="docx",
            mime="application/vnd.openxmlformats-officedocument.wordprocessingml.document",
            s3_key="tenant/projects/p/revisions/3/reports/r/r.docx",
            sha256="c" * 64,
            size_bytes=1234,
            status="draft",
        )
    ]


def test_draft_result_uses_draft_routing_key():
    message = report_result_message(_run(), _artifacts(), ["w"])
    assert message.routing_key == ROUTING_DRAFT_CREATED
    assert message.exchange == "ocenka.events"
    payload = message.envelope["payload"]
    assert payload["status"] == "ready"
    assert payload["artifacts"][0]["format"] == "docx"
    assert payload["artifacts"][0]["stage"] == "draft"
    assert payload["warnings"] == ["w"]


def test_final_result_uses_finalized_routing_key():
    message = report_result_message(_run(stage="final"), _artifacts(), [])
    assert message.routing_key == ROUTING_FINALIZED


def test_failed_payload_matches_contract_fields():
    message = job_failed_message(
        tenant_id=TENANT_ID,
        job_id=uuid.uuid4(),
        code="renderer_unavailable",
        detail="нет LibreOffice",
        retryable=True,
    )
    assert message.routing_key == ROUTING_JOB_FAILED
    payload = message.envelope["payload"]
    assert set(payload) == {
        "job_id",
        "failed_type",
        "error_code",
        "error_detail",
        "retryable",
    }
    assert payload["retryable"] is True


def test_envelope_serializes_optional_fields():
    message = job_failed_message(
        tenant_id=TENANT_ID, job_id=uuid.uuid4(), code="x", detail="y", retryable=False
    )
    envelope = message.envelope
    assert envelope["schema_version"] == 1
    assert envelope["type"] == ROUTING_JOB_FAILED
    assert envelope["occurred_at"].endswith("Z")
    uuid.UUID(envelope["message_id"])
    assert "project_id" not in envelope


def _valid_envelope() -> dict:
    return {
        "schema_version": 1,
        "message_id": str(uuid.uuid4()),
        "type": "report.requested.v1",
        "occurred_at": "2026-11-25T10:00:00Z",
        "tenant_id": str(TENANT_ID),
        "project_id": str(PROJECT_ID),
        "project_revision": 3,
        "payload": {"report_request_id": str(uuid.uuid4()), "format_list": ["docx"]},
    }


def test_decode_envelope_accepts_valid_message():
    data = _valid_envelope()
    decoded = decode_envelope(json.dumps(data).encode("utf-8"))
    assert decoded["message_id"] == data["message_id"]


@pytest.mark.parametrize(
    "mutator",
    [
        lambda data: data.update({"schema_version": 2}),
        lambda data: data.update({"type": "valuation.requested.v1"}),
        lambda data: data.pop("tenant_id"),
        lambda data: data.update({"tenant_id": "not-a-uuid"}),
        lambda data: data.update({"project_revision": 0}),
        lambda data: data.pop("payload"),
    ],
)
def test_decode_envelope_rejects_invalid(mutator):
    data = _valid_envelope()
    mutator(data)
    with pytest.raises(EnvelopeError):
        decode_envelope(json.dumps(data).encode("utf-8"))


def test_decode_envelope_rejects_non_json():
    with pytest.raises(EnvelopeError):
        decode_envelope(b"not json")


def test_job_error_carries_context():
    run = _run()
    error = JobError(
        "renderer_unavailable",
        "нет LibreOffice",
        retryable=True,
        tenant_id=TENANT_ID,
        run_id=run.id,
    )
    assert error.retryable is True
    assert error.run_id == run.id
