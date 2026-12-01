"""Общие фикстуры unit-тестов Intelligence Service.

Тесты не обращаются к реальной инфраструктуре: БД/брокер/S3 заменяются
пропусками (integration-маркер) или in-memory реализациями.
"""

from __future__ import annotations

import os
import sys
from pathlib import Path

import pytest

SERVICE_ROOT = Path(__file__).resolve().parents[1]
TESTS_ROOT = Path(__file__).resolve().parent
REPO_ROOT = SERVICE_ROOT.parents[1]

for path in (str(SERVICE_ROOT), str(TESTS_ROOT)):
    if path not in sys.path:
        sys.path.insert(0, path)

os.environ.setdefault("ENV", "test")
os.environ.setdefault("LOG_LEVEL", "warning")
os.environ.setdefault("INTERNAL_SERVICE_TOKEN", "test-internal-service-token")
os.environ.setdefault("BROKER_ENABLED", "false")
os.environ.setdefault(
    "DATABASE_URL", "postgresql://ocenka_intelligence:test@127.0.0.1:5432/ocenka_intelligence_test"
)
os.environ.setdefault("S3_BUCKET_INTELLIGENCE", "ocenka-intelligence")
os.environ.setdefault("S3_BUCKET_CORE", "ocenka-core")

from app.config import Settings, reset_settings_cache  # noqa: E402

reset_settings_cache()


@pytest.fixture(scope="session")
def settings() -> Settings:
    return Settings()


@pytest.fixture()
def tenant_id():
    import uuid

    return uuid.UUID("11111111-1111-1111-1111-111111111111")


@pytest.fixture()
def other_tenant_id():
    import uuid

    return uuid.UUID("22222222-2222-2222-2222-222222222222")


@pytest.fixture()
def system_tenant():
    from app.db.models import SYSTEM_TENANT

    return SYSTEM_TENANT


def pytest_configure(config: pytest.Config) -> None:
    config.addinivalue_line(
        "markers", "integration: требует реальную инфраструктуру"
    )


def has_database() -> bool:
    """Есть ли доступный PostgreSQL для integration-тестов."""
    url = os.environ.get("INTELLIGENCE_IT_DATABASE_URL") or os.environ.get("DATABASE_URL")
    if not url:
        return False
    if os.environ.get("INTELLIGENCE_IT") != "1":
        return False
    try:
        import psycopg
    except ImportError:
        return False
    try:
        with psycopg.connect(url, connect_timeout=2) as connection:
            with connection.cursor() as cursor:
                cursor.execute("SELECT 1")
                cursor.fetchone()
        return True
    except Exception:  # noqa: BLE001 - недоступная БД = пропуск
        return False


requires_database = pytest.mark.skipif(
    not has_database(), reason="integration: PostgreSQL недоступен (INTELLIGENCE_IT=1 не задан)"
)
