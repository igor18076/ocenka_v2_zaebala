"""Абстракция объектного хранилища (S3/MinIO).

Импорт ``boto3`` ленивый: HTTP-часть сервиса и unit-тесты работают без пакета,
а отсутствие хранилища честно отражается в ``/readyz`` и предупреждениях
операций, а не имитируется.
"""

from __future__ import annotations

import asyncio
import hashlib
from typing import Any, Protocol

from app.config import Settings, get_settings
from app.extraction.types import ExtractionError
from app.obs.logging import get_logger

log = get_logger(__name__)


class StorageUnavailable(RuntimeError):
    """Объектное хранилище недоступно (нет пакета/конфигурации/сети)."""


class ObjectStorageProtocol(Protocol):
    async def put_bytes(self, key: str, data: bytes, content_type: str = "application/octet-stream") -> str: ...

    async def put_text(self, key: str, text: str) -> str: ...

    async def get_bytes(self, bucket: str, key: str, max_bytes: int) -> bytes: ...

    async def ping(self) -> bool: ...


class S3Storage:
    """Тонкая обёртка над boto3 с таймаутами и allowlist бакетов."""

    def __init__(self, settings: Settings | None = None) -> None:
        self._settings = settings or get_settings()
        self._client: Any = None

    # ------------------------------------------------------------- клиент
    def _require_config(self) -> None:
        cfg = self._settings
        if not cfg.s3_endpoint or not cfg.s3_access_key or not cfg.s3_secret_key:
            raise StorageUnavailable("S3 is not configured")

    def client(self) -> Any:
        if self._client is not None:
            return self._client
        self._require_config()
        try:
            import boto3  # noqa: PLC0415 - ленивый импорт
            from botocore.config import Config  # noqa: PLC0415
        except ImportError as exc:  # pragma: no cover - зависит от окружения
            raise StorageUnavailable("boto3 is not installed") from exc
        cfg = self._settings
        self._client = boto3.client(
            "s3",
            endpoint_url=cfg.s3_endpoint,
            region_name=cfg.s3_region,
            aws_access_key_id=cfg.s3_access_key,
            aws_secret_access_key=cfg.s3_secret_key,
            use_ssl=cfg.s3_use_ssl,
            config=Config(
                connect_timeout=cfg.s3_connect_timeout_seconds,
                read_timeout=cfg.s3_read_timeout_seconds,
                retries={"max_attempts": cfg.s3_max_attempts, "mode": "standard"},
                signature_version="s3v4",
            ),
        )
        return self._client

    # ------------------------------------------------------------- запись
    async def put_bytes(
        self, key: str, data: bytes, content_type: str = "application/octet-stream"
    ) -> str:
        client = self.client()
        bucket = self._settings.s3_bucket_intelligence

        def _put() -> None:
            client.put_object(
                Bucket=bucket,
                Key=key,
                Body=data,
                ContentType=content_type,
                Metadata={"sha256": hashlib.sha256(data).hexdigest()},
            )

        try:
            await asyncio.to_thread(_put)
        except Exception as exc:  # noqa: BLE001 - внешняя система
            raise StorageUnavailable("failed to write object") from exc
        return key

    async def put_text(self, key: str, text: str) -> str:
        return await self.put_bytes(
            key, text.encode("utf-8"), content_type="text/plain; charset=utf-8"
        )

    # ------------------------------------------------------------- чтение
    async def get_bytes(self, bucket: str, key: str, max_bytes: int) -> bytes:
        if bucket not in self._settings.allowed_read_buckets:
            raise StorageUnavailable("bucket is not allowed for reading")
        client = self.client()

        def _get() -> bytes:
            head = client.head_object(Bucket=bucket, Key=key)
            size = int(head.get("ContentLength") or 0)
            if size > max_bytes:
                raise ExtractionError(
                    "document_too_large",
                    f"object size {size} exceeds limit {max_bytes}",
                    status=413,
                )
            response = client.get_object(Bucket=bucket, Key=key)
            body = response["Body"]
            try:
                data = body.read(max_bytes + 1)
            finally:
                body.close()
            if len(data) > max_bytes:
                raise ExtractionError(
                    "document_too_large",
                    f"object exceeds limit {max_bytes}",
                    status=413,
                )
            return data

        try:
            return await asyncio.to_thread(_get)
        except ExtractionError:
            raise
        except Exception as exc:  # noqa: BLE001 - внешняя система
            raise StorageUnavailable("failed to read object") from exc

    async def ping(self) -> bool:
        try:
            client = self.client()

            def _head() -> None:
                client.head_bucket(Bucket=self._settings.s3_bucket_intelligence)

            await asyncio.to_thread(_head)
            return True
        except Exception:  # noqa: BLE001 - готовность не должна падать
            return False

    # --------------------------------------------------------------- ключи
    def extracted_text_key(self, *, tenant_id: str, document_id: str, sha256: str) -> str:
        return f"extracted/{tenant_id}/{document_id}/{sha256 or 'unknown'}.txt"

    def knowledge_text_key(
        self, *, tenant_id: str, document_id: str, version: int
    ) -> str:
        return f"knowledge/{tenant_id}/{document_id}/v{version}.txt"


class InMemoryStorage:
    """Тестовое хранилище с тем же интерфейсом (не используется в runtime)."""

    def __init__(self, *, fail: bool = False) -> None:
        self.objects: dict[tuple[str, str], bytes] = {}
        self._fail = fail

    async def put_bytes(
        self, key: str, data: bytes, content_type: str = "application/octet-stream"
    ) -> str:
        if self._fail:
            raise StorageUnavailable("in-memory storage disabled")
        self.objects[("", key)] = data
        return key

    async def put_text(self, key: str, text: str) -> str:
        return await self.put_bytes(key, text.encode("utf-8"))

    async def get_bytes(self, bucket: str, key: str, max_bytes: int) -> bytes:
        if self._fail:
            raise StorageUnavailable("in-memory storage disabled")
        data = self.objects.get((bucket, key)) or self.objects.get(("", key))
        if data is None:
            raise StorageUnavailable("object not found")
        return data

    async def ping(self) -> bool:
        return not self._fail


__all__ = [
    "InMemoryStorage",
    "ObjectStorageProtocol",
    "S3Storage",
    "StorageUnavailable",
]
