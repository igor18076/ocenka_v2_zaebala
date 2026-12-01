"""Хранение артефактов и шаблонов в S3-совместимом хранилище (MinIO).

Ключи формируются из UUID (tenant/project/revision/report/format), а не из
пользовательских имён. Для каждого объекта проверяется размер после загрузки,
SHA-256 фиксируется в БД и в ответах API.
"""

from __future__ import annotations

import base64
import hashlib
import logging
import re
import unicodedata
import uuid
from collections.abc import Iterator
from typing import Protocol
from urllib.parse import quote

from app.config import Settings

logger = logging.getLogger("app.storage")

_CHUNK_SIZE = 256 * 1024


class StorageError(RuntimeError):
    """Ошибка объектного хранилища (сеть, права, отсутствующий объект)."""

    def __init__(self, code: str, detail: str) -> None:
        super().__init__(detail)
        self.code = code
        self.detail = detail


class ObjectStorage(Protocol):
    """Минимальный интерфейс хранилища, достаточный сервису."""

    def put_bytes(self, key: str, data: bytes, content_type: str) -> None: ...

    def get_bytes(self, key: str) -> bytes: ...

    def open_stream(self, key: str) -> Iterator[bytes]: ...

    def healthcheck(self) -> tuple[bool, str]: ...


def artifact_key(
    tenant_id: uuid.UUID,
    project_id: uuid.UUID,
    revision: int,
    report_id: uuid.UUID,
    artifact_format: str,
) -> str:
    """Детерминированный ключ артефакта: шардирование tenant/project/revision."""

    if artifact_format not in {"docx", "pdf", "xlsx"}:
        raise ValueError(f"unsupported artifact format {artifact_format!r}")
    return (
        f"{tenant_id}/projects/{project_id}/revisions/{int(revision)}"
        f"/reports/{report_id}/{report_id}.{artifact_format}"
    )


def sha256_hex(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def content_disposition(filename: str) -> str:
    """RFC 6266/5987: ASCII-fallback + UTF-8 имя (кириллица сохраняется)."""

    cleaned = re.sub(r"[\x00-\x1f\x7f\"\\;]", "_", filename).strip() or "report"
    fallback = unicodedata.normalize("NFKD", cleaned).encode("ascii", "ignore").decode("ascii")
    fallback = re.sub(r"[^A-Za-z0-9._-]+", "-", fallback).strip("-") or "report"
    return f"attachment; filename=\"{fallback}\"; filename*=UTF-8''{quote(cleaned, safe='')}"


class S3Storage:
    """boto3-клиент S3/MinIO. Клиент создаётся лениво, с таймаутами."""

    def __init__(self, settings: Settings) -> None:
        self._settings = settings
        self._client = None

    def _client_or_create(self):
        if self._client is None:
            import boto3
            from botocore.config import Config

            self._client = boto3.client(
                "s3",
                endpoint_url=self._settings.s3_endpoint or None,
                region_name=self._settings.s3_region,
                aws_access_key_id=self._settings.s3_access_key or None,
                aws_secret_access_key=self._settings.s3_secret_key or None,
                use_ssl=self._settings.s3_use_ssl,
                config=Config(
                    signature_version="s3v4",
                    s3={"addressing_style": "path" if self._settings.s3_path_style else "auto"},
                    connect_timeout=self._settings.s3_connect_timeout_seconds,
                    read_timeout=self._settings.s3_read_timeout_seconds,
                    retries={"max_attempts": 3, "mode": "standard"},
                ),
            )
        return self._client

    @property
    def bucket(self) -> str:
        return self._settings.s3_bucket

    def put_bytes(self, key: str, data: bytes, content_type: str) -> None:
        client = self._client_or_create()
        try:
            client.put_object(
                Bucket=self.bucket,
                Key=key,
                Body=data,
                ContentType=content_type,
                Metadata={"sha256": sha256_hex(data)},
            )
            head = client.head_object(Bucket=self.bucket, Key=key)
        except Exception as exc:  # pragma: no cover - требует реального S3
            raise StorageError("storage_put_failed", f"не удалось сохранить {key}: {exc.__class__.__name__}") from exc
        stored_size = int(head.get("ContentLength", -1))
        if stored_size != len(data):
            raise StorageError(
                "storage_size_mismatch",
                f"размер объекта {key} после загрузки {stored_size} != {len(data)}",
            )

    def get_bytes(self, key: str) -> bytes:
        client = self._client_or_create()
        try:
            response = client.get_object(Bucket=self.bucket, Key=key)
            body = response["Body"].read()
        except Exception as exc:  # pragma: no cover
            raise StorageError("storage_get_failed", f"не удалось прочитать {key}: {exc.__class__.__name__}") from exc
        expected = (response.get("Metadata") or {}).get("sha256")
        if expected and sha256_hex(body) != expected:
            raise StorageError("storage_checksum_mismatch", f"SHA-256 объекта {key} не совпал")
        return body

    def open_stream(self, key: str) -> Iterator[bytes]:
        client = self._client_or_create()
        try:
            response = client.get_object(Bucket=self.bucket, Key=key)
        except Exception as exc:  # pragma: no cover
            raise StorageError("storage_get_failed", f"не удалось прочитать {key}: {exc.__class__.__name__}") from exc
        body = response["Body"]
        try:
            for chunk in body.iter_chunks(_CHUNK_SIZE):
                if chunk:
                    yield chunk
        finally:
            body.close()

    def healthcheck(self) -> tuple[bool, str]:
        client = self._client_or_create()
        try:
            client.head_bucket(Bucket=self.bucket)
            return True, "ok"
        except Exception as exc:  # pragma: no cover
            logger.warning("s3 readiness check failed: %s", exc.__class__.__name__)
            return False, exc.__class__.__name__


def checksum_sha256_b64(data: bytes) -> str:
    """SHA-256 в base64 (формат заголовка S3 ``x-amz-checksum-sha256``)."""

    return base64.b64encode(hashlib.sha256(data).digest()).decode("ascii")
