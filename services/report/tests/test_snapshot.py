"""Схема зафиксированного снимка и правила допуска стадии ``final``."""

from __future__ import annotations

import copy
from decimal import Decimal

import pytest

from app.problem import ProblemError
from app.snapshot import Snapshot, assert_stage_allowed, compute_input_hash, validate_snapshot
from support import load_snapshot


def test_draft_snapshot_valid(draft_payload):
    snapshot = validate_snapshot(draft_payload)
    assert isinstance(snapshot, Snapshot)
    assert snapshot.project.revision == 3
    assert snapshot.calculation.value == Decimal("23840000.00")
    assert len(snapshot.comparables) == 4
    assert snapshot.finalization is None
    assert snapshot.validation is not None and snapshot.validation.status == "passed"


def test_money_with_comma_and_spaces(draft_payload):
    payload = copy.deepcopy(draft_payload)
    payload["calculation"]["value"] = "23 840 000,00"
    payload["asset"]["area_m2"] = "214,60"
    snapshot = validate_snapshot(payload)
    assert snapshot.calculation.value == Decimal("23840000.00")
    assert snapshot.asset.area_m2 == Decimal("214.60")


def test_invalid_money_returns_field_error(draft_payload):
    payload = copy.deepcopy(draft_payload)
    payload["calculation"]["value"] = "много денег"
    with pytest.raises(ProblemError) as info:
        validate_snapshot(payload)
    problem = info.value
    assert problem.status == 422
    assert problem.code == "snapshot_invalid"
    fields = {item["field"] for item in problem.field_errors}
    assert any(field.endswith("calculation.value") for field in fields)


def test_missing_required_block(draft_payload):
    payload = copy.deepcopy(draft_payload)
    del payload["project"]
    with pytest.raises(ProblemError) as info:
        validate_snapshot(payload)
    assert any(item["field"].endswith("project") for item in info.value.field_errors)


def test_url_must_be_http(draft_payload):
    payload = copy.deepcopy(draft_payload)
    payload["comparables"][0]["source_url"] = "file:///etc/passwd"
    with pytest.raises(ProblemError):
        validate_snapshot(payload)


def test_payload_must_be_object():
    with pytest.raises(ProblemError) as info:
        validate_snapshot(["not", "an", "object"])
    assert info.value.code == "snapshot_invalid"


def test_input_hash_is_stable_and_order_independent(draft_payload):
    first = compute_input_hash(draft_payload)
    second = compute_input_hash(copy.deepcopy(draft_payload))
    assert first == second
    assert len(first) == 64
    changed = copy.deepcopy(draft_payload)
    changed["project"]["title"] = "Другое название"
    assert compute_input_hash(changed) != first


def test_final_allowed_with_full_attributes(final_payload):
    snapshot = validate_snapshot(final_payload)
    assert assert_stage_allowed(snapshot, "final") == []


def test_final_rejected_without_finalization(draft_payload):
    snapshot = validate_snapshot(draft_payload)
    with pytest.raises(ProblemError) as info:
        assert_stage_allowed(snapshot, "final")
    assert info.value.code == "final_requires_approval"


def test_final_rejected_without_validation(final_payload):
    payload = copy.deepcopy(final_payload)
    payload["validation"] = None
    with pytest.raises(ProblemError) as info:
        assert_stage_allowed(validate_snapshot(payload), "final")
    assert info.value.code == "final_requires_passed_validation"


def test_final_rejected_when_validation_failed(final_payload):
    payload = copy.deepcopy(final_payload)
    payload["validation"]["status"] = "failed"
    with pytest.raises(ProblemError) as info:
        assert_stage_allowed(validate_snapshot(payload), "final")
    assert info.value.code == "final_requires_passed_validation"


def test_final_rejected_when_validation_id_differs(final_payload):
    payload = copy.deepcopy(final_payload)
    payload["finalization"]["validation_id"] = "99999999-9999-4999-8999-999999999999"
    with pytest.raises(ProblemError) as info:
        assert_stage_allowed(validate_snapshot(payload), "final")
    assert info.value.code == "final_validation_mismatch"


def test_final_rejected_for_other_revision(final_payload):
    payload = copy.deepcopy(final_payload)
    payload["finalization"]["approved_revision"] = 2
    with pytest.raises(ProblemError) as info:
        assert_stage_allowed(validate_snapshot(payload), "final")
    assert info.value.code == "final_revision_mismatch"


def test_final_rejected_for_unapproved_draft(final_payload):
    payload = copy.deepcopy(final_payload)
    payload["draft"]["status"] = "draft"
    with pytest.raises(ProblemError) as info:
        assert_stage_allowed(validate_snapshot(payload), "final")
    assert info.value.code == "final_requires_approved_draft"


def test_final_rejected_on_blocking_findings(final_payload):
    payload = copy.deepcopy(final_payload)
    payload["validation"]["findings"].append(
        {"code": "VAL-500", "severity": "error", "message": "Числа не совпадают с расчётом"}
    )
    with pytest.raises(ProblemError) as info:
        assert_stage_allowed(validate_snapshot(payload), "final")
    assert info.value.code == "final_has_blocking_findings"


def test_final_rejected_without_calculation_value(final_payload):
    payload = copy.deepcopy(final_payload)
    payload["calculation"]["value"] = None
    with pytest.raises(ProblemError) as info:
        assert_stage_allowed(validate_snapshot(payload), "final")
    assert info.value.code == "final_requires_calculation"


def test_draft_rejected_when_claims_finalization(final_payload):
    with pytest.raises(ProblemError) as info:
        assert_stage_allowed(validate_snapshot(final_payload), "draft")
    assert info.value.code == "stage_mismatch"


def test_unknown_stage_rejected(draft_payload):
    with pytest.raises(ProblemError) as info:
        assert_stage_allowed(validate_snapshot(draft_payload), "signed")
    assert info.value.code == "stage_invalid"
