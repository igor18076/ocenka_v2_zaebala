"""Alembic environment для ``ocenka_intelligence``.

Отдельный DSN для миграций — ``MIGRATE_DB_URL`` (роль ``ocenka_intelligence_owner``),
fallback — ``DATABASE_URL``. Миграции forward-only: исправление описывается новой
миграцией, downgrade не используется на проде (см. runbook).
"""

from __future__ import annotations

import os
import sys
from logging.config import fileConfig
from pathlib import Path

from alembic import context
from sqlalchemy import engine_from_config, pool

SERVICE_ROOT = Path(__file__).resolve().parents[1]
if str(SERVICE_ROOT) not in sys.path:
    sys.path.insert(0, str(SERVICE_ROOT))

from app.db.models import Base  # noqa: E402  (после настройки sys.path)

config = context.config

if config.config_file_name is not None:
    try:
        fileConfig(config.config_file_name, disable_existing_loggers=False)
    except Exception:  # noqa: BLE001 - конфигурация логов не должна ломать миграцию
        pass

target_metadata = Base.metadata


_PSYCOPG_SCHEME = "postgresql+psycopg"


def _normalize_db_url(raw: str) -> str:
    """Привести DSN к драйверу psycopg 3: compose задаёт ``postgresql://``,
    а SQLAlchemy по умолчанию выбирает psycopg2, которого в образе нет."""
    value = raw.strip()
    if value.startswith(f"{_PSYCOPG_SCHEME}://"):
        return value
    if value.startswith("postgresql://"):
        return f"{_PSYCOPG_SCHEME}://{value[len('postgresql://'):]}"
    if value.startswith("postgres://"):
        return f"{_PSYCOPG_SCHEME}://{value[len('postgres://'):]}"
    return value


def _database_url() -> str:
    url = config.get_main_option("sqlalchemy.url") or ""
    if url:
        return _normalize_db_url(url.replace("%%", "%"))
    for name in ("MIGRATE_DB_URL", "DATABASE_URL"):
        value = os.environ.get(name)
        if value:
            return _normalize_db_url(value)
    raise RuntimeError("MIGRATE_DB_URL or DATABASE_URL must be set for migrations")


def run_migrations_offline() -> None:
    context.configure(
        url=_database_url(),
        target_metadata=target_metadata,
        literal_binds=True,
        compare_type=True,
        dialect_opts={"paramstyle": "named"},
    )
    with context.begin_transaction():
        context.run_migrations()


def run_migrations_online() -> None:
    section = config.get_section(config.config_ini_section) or {}
    section["sqlalchemy.url"] = _database_url()
    connectable = engine_from_config(
        section,
        prefix="sqlalchemy.",
        poolclass=pool.NullPool,
        future=True,
    )
    with connectable.connect() as connection:
        context.configure(
            connection=connection,
            target_metadata=target_metadata,
            compare_type=True,
            include_schemas=False,
        )
        with context.begin_transaction():
            context.run_migrations()


if context.is_offline_mode():
    run_migrations_offline()
else:
    run_migrations_online()
