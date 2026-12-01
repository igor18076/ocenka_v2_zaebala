"""Прикладной сервис: идемпотентность, гейт final, артефакты, события, очередь."""

from __future__ import annotations

import copy
import io
import uuid
from dataclasses import replace

import pytest

from app.domain import JobError, TemplateRecord
from app.events import (
    ROUTING_DRAFT_CREATED,
    ROUTING_FINALIZED,
    ROUTING_JOB_FAILED,
    ROUTING_RENDER_REQUESTED,
)
from app.problem import ProblemError
from app.storage import sha256_hex
from support import (
    ACTOR_ID,
    OTHER_TENANT_ID,
    PROJECT_ID,
    TENANT_ID,
    make_command,
    make_service,
    make_test_settings,
)


def _report_request_envelope(payload: dict, *, stage: str = "draft", formats=None) -> dict:
    report_request_id = str(uuid.uuid4())
    return {
        "schema_version": 1,
        "message_id": str(uuid.uuid4()),
        "type": "report.requested.v1",
        "occurred_at": "2026-11-25T10:00:00Z",
        "tenant_id": str(TENANT_ID),
        "actor_id": str(ACTOR_ID),
        "project_id": str(PROJECT_ID),
        "project_revision": 3,
        "job_id": str(uuid.uuid4()),
        "correlation_id": str(uuid.uuid4()),
        "payload": {
            "report_request_id": report_request_id,
            "template_code": "system.neutral",
            "format_list": formats or ["docx", "xlsx"],
            "artifact_stage": stage,
            "payload": payload,
        },
    }


# --- создание и идемпотентность --------------------------------------------


def test_create_run_enqueues_render_command(service, repository, draft_payload):
    run, created = service.create_report(TENANT_ID, ACTOR_ID, make_command(draft_payload))
    assert created is True
    assert run.status == "queued"
    assert run.stage == "draft"
    assert run.template_code == "system.neutral"
    assert run.template_version == 1
    assert "neutral_template_requires_review" in run.warnings

    assert len(repository.events) == 1
    event = repository.events[0]
    assert event.routing_key == ROUTING_RENDER_REQUESTED
    assert event.exchange == "ocenka.commands"
    assert event.envelope["payload"]["report_run_id"] == str(run.id)
    assert event.envelope["payload"]["artifact_stage"] == "draft"


def test_same_idempotency_key_does_not_duplicate(service, repository, draft_payload):
    first, created_first = service.create_report(
        TENANT_ID, ACTOR_ID, make_command(draft_payload, idempotency_key="key-1")
    )
    second, created_second = service.create_report(
        TENANT_ID, ACTOR_ID, make_command(draft_payload, idempotency_key="key-1")
    )
    assert created_first is True
    assert created_second is False
    assert first.id == second.id
    assert len(repository.runs) == 1
    assert len(repository.events) == 1


def test_same_report_request_id_does_not_duplicate(service, repository, draft_payload):
    request_id = uuid.uuid4()
    first, _ = service.create_report(
        TENANT_ID,
        ACTOR_ID,
        make_command(draft_payload, idempotency_key=None, report_request_id=request_id),
    )
    second, created = service.create_report(
        TENANT_ID,
        ACTOR_ID,
        make_command(draft_payload, idempotency_key=None, report_request_id=request_id),
    )
    assert created is False and second.id == first.id


def test_revision_and_project_mismatch_rejected(service, draft_payload):
    with pytest.raises(ProblemError) as info:
        service.create_report(
            TENANT_ID, ACTOR_ID, make_command(draft_payload, revision=99)
        )
    assert info.value.code == "revision_mismatch"

    command = make_command(draft_payload)
    mismatched = replace(command, project_id=uuid.uuid4())
    with pytest.raises(ProblemError) as info:
        service.create_report(TENANT_ID, ACTOR_ID, mismatched)
    assert info.value.code == "project_mismatch"


def test_unknown_format_rejected(service, draft_payload):
    with pytest.raises(ProblemError) as info:
        service.create_report(
            TENANT_ID, ACTOR_ID, make_command(draft_payload, formats=("docx", "rtf"))
        )
    assert info.value.code == "formats_invalid"


# --- гейт final -------------------------------------------------------------


def test_final_without_finalization_rejected_and_no_run(service, repository, draft_payload):
    with pytest.raises(ProblemError) as info:
        service.create_report(TENANT_ID, ACTOR_ID, make_command(draft_payload, stage="final"))
    assert info.value.code == "final_requires_approval"
    assert repository.runs == {}


def test_final_with_failed_validation_rejected(service, final_payload):
    payload = copy.deepcopy(final_payload)
    payload["validation"]["status"] = "failed"
    with pytest.raises(ProblemError) as info:
        service.create_report(TENANT_ID, ACTOR_ID, make_command(payload, stage="final"))
    assert info.value.code == "final_requires_passed_validation"


def test_draft_claiming_finalization_rejected(service, final_payload):
    with pytest.raises(ProblemError) as info:
        service.create_report(TENANT_ID, ACTOR_ID, make_command(final_payload, stage="draft"))
    assert info.value.code == "stage_mismatch"


# --- рендеринг и артефакты --------------------------------------------------


def test_render_draft_produces_docx_and_xlsx(service, repository, storage, draft_payload):
    run, _ = service.create_report(TENANT_ID, ACTOR_ID, make_command(draft_payload))
    rendered, artifacts = service.render(TENANT_ID, run.id)

    assert rendered.status == "ready"
    assert rendered.finished_at is not None
    assert [artifact.format for artifact in artifacts] == ["docx", "xlsx"]
    for artifact in artifacts:
        key = artifact.s3_key
        assert key.startswith(
            f"{TENANT_ID}/projects/{PROJECT_ID}/revisions/3/reports/{run.id}/"
        ), "ключ артефакта шардируется по tenant/project/revision"
        data, content_type = storage.objects[key]
        assert artifact.sha256 == sha256_hex(data)
        assert artifact.size_bytes == len(data)
        assert artifact.size_bytes > 0
        assert artifact.mime == content_type
        assert artifact.status == "draft"
    docx_bytes = storage.objects[artifacts[0].s3_key][0]
    assert docx_bytes[:2] == b"PK"

    result_events = [event for event in repository.events if event.routing_key == ROUTING_DRAFT_CREATED]
    assert len(result_events) == 1
    payload = result_events[0].envelope["payload"]
    assert payload["status"] == "ready"
    assert {item["format"] for item in payload["artifacts"]} == {"docx", "xlsx"}
    assert all(item["stage"] == "draft" for item in payload["artifacts"])
    assert payload["template_version"] == 1


def test_render_is_idempotent(service, repository, storage, draft_payload):
    run, _ = service.create_report(TENANT_ID, ACTOR_ID, make_command(draft_payload))
    _, first = service.render(TENANT_ID, run.id)
    _, second = service.render(TENANT_ID, run.id)

    assert {item.format for item in first} == {item.format for item in second}
    assert repository.calls["complete_run"] == 1
    assert len(storage.objects) == 2


def test_render_final_artifacts_are_final(service, repository, final_payload):
    run, _ = service.create_report(
        TENANT_ID, ACTOR_ID, make_command(final_payload, stage="final", formats=("docx",))
    )
    rendered, artifacts = service.render(TENANT_ID, run.id)

    assert rendered.stage == "final"
    assert [artifact.status for artifact in artifacts] == ["final"]
    final_events = [event for event in repository.events if event.routing_key == ROUTING_FINALIZED]
    assert len(final_events) == 1
    assert final_events[0].envelope["payload"]["artifacts"][0]["stage"] == "final"


def test_pdf_without_renderer_fails_and_never_fakes_pdf(
    repository, storage, draft_payload
):
    service = make_service(repository=repository, storage=storage, settings=make_test_settings())
    run, _ = service.create_report(
        TENANT_ID, ACTOR_ID, make_command(draft_payload, formats=("pdf",))
    )

    with pytest.raises(JobError) as info:
        service.render(TENANT_ID, run.id)

    assert info.value.code == "renderer_unavailable"
    assert info.value.retryable is True
    failed = repository.get_run(TENANT_ID, run.id)
    assert failed is not None and failed.status == "failed"
    assert repository.artifacts.get(run.id, []) == []
    assert storage.objects == {}
    assert any(event.routing_key == ROUTING_JOB_FAILED for event in repository.events)


def test_storage_failure_marks_run_failed(service, repository, storage, draft_payload):
    storage.fail_put = True
    run, _ = service.create_report(TENANT_ID, ACTOR_ID, make_command(draft_payload))
    with pytest.raises(JobError) as info:
        service.render(TENANT_ID, run.id)
    assert info.value.code == "storage_put_failed"
    failed = repository.get_run(TENANT_ID, run.id)
    assert failed is not None and failed.status == "failed"


def test_open_artifact_streams_bytes(service, storage, draft_payload):
    run, _ = service.create_report(TENANT_ID, ACTOR_ID, make_command(draft_payload))
    service.render(TENANT_ID, run.id)

    run_record, artifact, stream = service.open_artifact(TENANT_ID, run.id, "docx")
    data = b"".join(stream)
    assert run_record.id == run.id
    assert data == storage.objects[artifact.s3_key][0]
    assert artifact.sha256 == sha256_hex(data)


def test_open_artifact_before_render(service, draft_payload):
    run, _ = service.create_report(TENANT_ID, ACTOR_ID, make_command(draft_payload))
    with pytest.raises(ProblemError) as info:
        service.open_artifact(TENANT_ID, run.id, "docx")
    assert info.value.code == "artifact_not_ready"


def test_open_artifact_other_tenant_not_found(service, draft_payload):
    run, _ = service.create_report(TENANT_ID, ACTOR_ID, make_command(draft_payload))
    service.render(TENANT_ID, run.id)
    with pytest.raises(ProblemError) as info:
        service.open_artifact(OTHER_TENANT_ID, run.id, "docx")
    assert info.value.code == "report_not_found"


# --- шаблоны ----------------------------------------------------------------


def _template_record(*, code: str = "org.custom", s3_key: str, sha256: str) -> TemplateRecord:
    return TemplateRecord(
        id=uuid.uuid4(),
        tenant_id=TENANT_ID,
        scope="tenant",
        code=code,
        name="Шаблон организации (тест)",
        kind="docx",
        status="active",
        version_id=uuid.uuid4(),
        version=2,
        version_status="verified",
        sha256=sha256,
        s3_key=s3_key,
    )


def test_organization_template_is_used(service, repository, storage, draft_payload, tmp_path):
    from docx import Document

    from support import make_template_docx

    template_path = make_template_docx(tmp_path / "org-template.docx")
    template_bytes = template_path.read_bytes()
    record = _template_record(s3_key="templates/custom/v2.docx", sha256=sha256_hex(template_bytes))
    repository.templates.append(record)
    storage.objects[record.s3_key] = (
        template_bytes,
        "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
    )

    run, _ = service.create_report(
        TENANT_ID, ACTOR_ID, make_command(draft_payload, template_code="org.custom", formats=("docx",))
    )
    assert run.template_code == "org.custom"
    assert run.template_version == 2
    rendered, artifacts = service.render(TENANT_ID, run.id)

    document = Document(io.BytesIO(storage.objects[artifacts[0].s3_key][0]))
    text = "\n".join(paragraph.text for paragraph in document.paragraphs)
    assert "Шаблон организации (синтетический)" in text
    assert "SYN-0001" in text
    assert rendered.status == "ready"


def test_template_checksum_mismatch_fails(service, repository, storage, draft_payload):
    record = _template_record(s3_key="templates/custom/v2.docx", sha256="0" * 64)
    repository.templates.append(record)
    storage.objects[record.s3_key] = (b"PK not a docx", "application/msword")

    run, _ = service.create_report(
        TENANT_ID, ACTOR_ID, make_command(draft_payload, template_code="org.custom")
    )
    with pytest.raises(JobError) as info:
        service.render(TENANT_ID, run.id)
    assert info.value.code == "template_checksum_mismatch"
    assert repository.get_run(TENANT_ID, run.id).status == "failed"


def test_missing_template_falls_back_to_neutral(service, draft_payload):
    run, _ = service.create_report(
        TENANT_ID,
        ACTOR_ID,
        make_command(draft_payload, template_code="tenant.absent", formats=("docx",)),
    )
    assert run.template_code == "system.neutral"
    assert "template_not_found:tenant.absent" in run.warnings
    assert "neutral_template_used" in run.warnings


# --- очередь ----------------------------------------------------------------


def test_handle_command_creates_and_renders(service, repository, draft_payload):
    envelope = _report_request_envelope(draft_payload)
    service.handle_command(envelope)

    request_id = uuid.UUID(envelope["payload"]["report_request_id"])
    run = repository.get_run_by_request(TENANT_ID, request_id)
    assert run is not None
    assert run.status == "ready"
    assert run.report_request_id == request_id
    assert {artifact.format for artifact in repository.list_artifacts(TENANT_ID, run.id)} == {
        "docx",
        "xlsx",
    }


def test_handle_command_is_repeatable(service, repository, draft_payload):
    envelope = _report_request_envelope(draft_payload)
    service.handle_command(envelope)
    runs_after_first = len(repository.runs)
    complete_after_first = repository.calls["complete_run"]

    service.handle_command(envelope)
    assert len(repository.runs) == runs_after_first
    assert repository.calls["complete_run"] == complete_after_first


def test_handle_command_without_snapshot_fails(service, repository):
    envelope = _report_request_envelope({"ignored": True})
    envelope["payload"].pop("payload")
    with pytest.raises(JobError) as info:
        service.handle_command(envelope)
    assert info.value.code == "missing_snapshot"

    service.fail_command(envelope, info.value)
    failed = [event for event in repository.events if event.routing_key == ROUTING_JOB_FAILED]
    assert len(failed) == 1
    assert failed[0].envelope["payload"]["error_code"] == "missing_snapshot"


def test_defer_command_returns_run_to_queue(service, repository, draft_payload):
    envelope = _report_request_envelope(draft_payload)
    service.handle_command(envelope)
    run = next(iter(repository.runs.values()))
    repository.runs[run.id] = replace(run, status="rendering")
    error = JobError(
        "renderer_unavailable",
        "нет LibreOffice",
        retryable=True,
        tenant_id=TENANT_ID,
        run_id=run.id,
    )

    service.defer_command(envelope, error)
    assert repository.get_run(TENANT_ID, run.id).status == "queued"


def test_mark_message_seen_deduplicates(service, repository):
    message_id = uuid.uuid4()
    assert service.message_seen(message_id) is False
    service.mark_message_seen(message_id)
    assert service.message_seen(message_id) is True
