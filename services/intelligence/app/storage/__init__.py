"""Объектное хранилище: S3/MinIO с ленивым boto3."""

from app.storage.s3 import (
    InMemoryStorage,
    ObjectStorageProtocol,
    S3Storage,
    StorageUnavailable,
)

__all__ = ["InMemoryStorage", "ObjectStorageProtocol", "S3Storage", "StorageUnavailable"]
