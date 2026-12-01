"""Подключение к PostgreSQL: SQLAlchemy 2.x + psycopg 3.

RLS-контекст задаётся внутри транзакции через ``set_config('app.tenant_id', …, true)``
и не протекает между запросами пула соединений (транзакционная настройка).
"""

from __future__ import annotations

import logging
from collections.abc import Iterator
from contextlib import contextmanager

from sqlalchemy import Engine, create_engine, text
from sqlalchemy.engine import URL, make_url
from sqlalchemy.orm import Session, sessionmaker

from app.config import ConfigError, Settings

logger = logging.getLogger("app.db")

PSYCOPG_SCHEME = "postgresql+psycopg"


def normalize_db_url(raw: str) -> str:
    """Привести DSN к драйверу psycopg 3 (compose задаёт ``postgresql://``)."""

    if not raw:
        return raw
    value = raw.strip()
    if value.startswith(f"{PSYCOPG_SCHEME}://"):
        return value
    if value.startswith("postgresql://"):
        return f"{PSYCOPG_SCHEME}://{value[len('postgresql://') :]}"
    if value.startswith("postgres://"):
        return f"{PSYCOPG_SCHEME}://{value[len('postgres://') :]}"
    return value


def make_engine(settings: Settings) -> Engine:
    url: str | URL = normalize_db_url(settings.database_url)
    if not url:
        raise ConfigError("database_url не задан")
    try:
        parsed = make_url(url)
    except Exception as exc:  # pragma: no cover - защита от битого DSN
        raise ConfigError("DATABASE_URL не разобран как URL") from exc
    if parsed.get_backend_name() != "postgresql":
        raise ConfigError("поддерживается только PostgreSQL")
    return create_engine(
        parsed,
        pool_pre_ping=True,
        pool_size=max(1, settings.sql_pool_size),
        max_overflow=0,
        pool_recycle=1800,
        pool_timeout=max(1, settings.sql_pool_timeout_seconds),
        future=True,
        connect_args={
            "application_name": "ocenka-report",
            "connect_timeout": 5,
        },
    )


def make_session_factory(engine: Engine) -> sessionmaker[Session]:
    return sessionmaker(bind=engine, expire_on_commit=False, autoflush=False, future=True)


@contextmanager
def tenant_session(
    session_factory: sessionmaker[Session], tenant_id: object
) -> Iterator[Session]:
    """Сессия с tenant-контекстом RLS; коммит при успехе, откат при ошибке."""

    session = session_factory()
    try:
        session.execute(
            text("SELECT set_config('app.tenant_id', :tenant_id, true)"),
            {"tenant_id": str(tenant_id)},
        )
        yield session
        session.commit()
    except Exception:
        session.rollback()
        raise
    finally:
        session.close()


def ping(engine: Engine) -> tuple[bool, str]:
    """Проверка готовности БД для ``/readyz``."""

    try:
        with engine.connect() as conn:
            conn.execute(text("SELECT 1"))
        return True, "ok"
    except Exception as exc:  # pragma: no cover - зависит от окружения
        logger.warning("database readiness check failed", exc_info=exc)
        return False, exc.__class__.__name__
