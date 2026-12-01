"""Ключи S3 и заголовок Content-Disposition (кириллица, RFC 6266)."""

from __future__ import annotations

import hashlib
import uuid

import pytest

from app.storage import artifact_key, checksum_sha256_b64, content_disposition, sha256_hex


def test_artifact_key_shards_by_tenant_project_revision():
    tenant = uuid.UUID("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")
    project = uuid.UUID("11111111-1111-4111-8111-111111111111")
    report = uuid.UUID("dddddddd-dddd-4ddd-8ddd-dddddddddddd")
    key = artifact_key(tenant, project, 7, report, "pdf")
    assert key == f"{tenant}/projects/{project}/revisions/7/reports/{report}/{report}.pdf"
    assert key.startswith(str(tenant))


def test_artifact_key_rejects_unknown_format():
    with pytest.raises(ValueError):
        artifact_key(uuid.uuid4(), uuid.uuid4(), 1, uuid.uuid4(), "rtf")


def test_content_disposition_keeps_cyrillic():
    header = content_disposition("отчёт 1.docx")
    assert header.startswith('attachment; filename="')
    assert "filename*=UTF-8''" in header
    assert "%D0%BE" in header  # «о» в percent-encoding


def test_content_disposition_strips_unsafe_characters():
    header = content_disposition('bad"name;\r\n.docx')
    assert "\r" not in header
    assert "\n" not in header
    assert ";.docx" not in header


def test_sha256_hex_known_value():
    assert sha256_hex(b"ocenka") == hashlib.sha256(b"ocenka").hexdigest()
    assert len(sha256_hex(b"")) == 64


def test_checksum_base64_is_short():
    encoded = checksum_sha256_b64(b"ocenka")
    assert len(encoded) == 44
    assert encoded.endswith("=")
