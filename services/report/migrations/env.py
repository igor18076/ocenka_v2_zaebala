"""Alembic-окружение Report Service.

DSN берётся из ``MIGRATE_DB_URL`` (роль-владелец схемы) или, как запасной
вариант, ``DATABASE_URL``/``DB_URL``. Миграции запускаются отдельной командой
(``alembic upgrade head``), а не приложением.
"""

from __future__ import annotations

import os
from logging.config import fileConfig

from alembic import context
from sqlalchemy import create_engine, pool

from app.db import normalize_db_url
from app.models import Base

config = context.config
if config.config_file_name is not None:
    fileConfig(config.config_file_name)

target_metadata = Base.metadata


def _database_url() -> str:
    raw = (
        os.environ.get("MIGRATE_DB_URL")
        or os.environ.get("DATABASE_URL")
        or os.environ.get("DB_URL")
        or ""
    ).strip()
    if not raw:
        raise RuntimeError(
            "для миграций задайте MIGRATE_DB_URL (роль-владелец) или DATABASE_URL"
        )
    return normalize_db_url(raw)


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
    engine = create_engine(_database_url(), poolclass=pool.NullPool, future=True)
    with engine.connect() as connection:
        context.configure(
            connection=connection,
            target_metadata=target_metadata,
            compare_type=True,
            transaction_per_migration=True,
        )
        with context.begin_transaction():
            context.run_migrations()
    engine.dispose()


if context.is_offline_mode():
    run_migrations_offline()
else:
    run_migrations_online()
