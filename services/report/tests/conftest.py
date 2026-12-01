"""Общие фикстуры unit-тестов Report Service.

Запуск: ``cd services/report && python -m pytest -q``.
Тесты не требуют PostgreSQL/S3/RabbitMQ (для них есть ``tests/integration``).
"""

from __future__ import annotations

import sys
from pathlib import Path

import pytest

SERVICE_ROOT = Path(__file__).resolve().parents[1]
if str(SERVICE_ROOT) not in sys.path:
    sys.path.insert(0, str(SERVICE_ROOT))

from fakes import FakeRepository, FakeStorage  # noqa: E402
from support import (  # noqa: E402
    TENANT_ID,
    load_snapshot,
    make_command,
    make_service,
    make_test_settings,
)


@pytest.fixture()
def draft_payload() -> dict:
    return load_snapshot("snapshot_draft.json")


@pytest.fixture()
def final_payload() -> dict:
    return load_snapshot("snapshot_final.json")


@pytest.fixture()
def settings():
    return make_test_settings()


@pytest.fixture()
def repository() -> FakeRepository:
    return FakeRepository()


@pytest.fixture()
def storage() -> FakeStorage:
    return FakeStorage()


@pytest.fixture()
def service(repository, storage, settings):
    return make_service(repository=repository, storage=storage, settings=settings)


@pytest.fixture()
def draft_command(draft_payload):
    return make_command(draft_payload)


__all__ = [
    "draft_payload",
    "final_payload",
    "settings",
    "repository",
    "storage",
    "service",
    "draft_command",
    "TENANT_ID",
]
