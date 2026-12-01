"""Подключение к PostgreSQL, пул и tenant-контекст RLS.

Контекст ``app.tenant_id`` задаётся transaction-local (``set_config(..., true)``),
поэтому не «протекает» между запросами даже при переиспользовании соединений
пула. Все запросы к tenant-owned таблицам выполняются только внутри
``tenant_session`` / ``system_session``.
"""

from __future__ import annotations

import asyncio
import uuid
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager, suppress
from typing import Final

from sqlalchemy import text
from sqlalchemy.ext.asyncio import (
    AsyncEngine,
    AsyncSession,
    async_sessionmaker,
    create_async_engine,
)

from app.config import Settings, get_settings
from app.db.models import SYSTEM_TENANT
from app.obs.logging import get_logger

log = get_logger(__name__)

_engine: AsyncEngine | None = None
_sessionmaker: async_sessionmaker[AsyncSession] | None = None
_engine_dsn: str | None = None

RLS_TENANT_SETTING: Final = "app.tenant_id"


def normalize_dsn(dsn: str) -> str:
    """Приводит DSN к драйверу psycopg (SQLAlchemy async)."""
    if not dsn:
        raise ValueError("empty DSN")
    if dsn.startswith("postgresql+psycopg://"):
        return dsn
    if dsn.startswith("postgresql://"):
        return "postgresql+psycopg://" + dsn[len("postgresql://") :]
    if dsn.startswith("postgres://"):
        return "postgresql+psycopg://" + dsn[len("postgres://") :]
    if dsn.startswith("postgresql+asyncpg://"):
        return "postgresql+psycopg://" + dsn[len("postgresql+asyncpg://") :]
    raise ValueError("unsupported DSN scheme; expected postgresql://")


def get_engine(settings: Settings | None = None) -> AsyncEngine:
    global _engine, _sessionmaker, _engine_dsn
    cfg = settings or get_settings()
    dsn = normalize_dsn(cfg.database_url)
    if _engine is not None and _engine_dsn == dsn:
        return _engine
    if _engine is not None:
        # DSN изменился (например, в тестах) — старый пул закрываем.
        with suppress(Exception):
            asyncio.get_event_loop().create_task(_engine.dispose())
    connect_args = {
        "connect_timeout": int(cfg.db_connect_timeout_seconds),
        "options": f"-c statement_timeout={int(cfg.db_statement_timeout_ms)}",
        "application_name": "ocenka-intelligence",
    }
    _engine = create_async_engine(
        dsn,
        pool_size=cfg.db_pool_size,
        max_overflow=cfg.db_max_overflow,
        pool_timeout=cfg.db_pool_timeout_seconds,
        pool_pre_ping=True,
        connect_args=connect_args,
        future=True,
    )
    _sessionmaker = async_sessionmaker(_engine, expire_on_commit=False)
    _engine_dsn = dsn
    return _engine


def get_sessionmaker(settings: Settings | None = None) -> async_sessionmaker[AsyncSession]:
    if _sessionmaker is None:
        get_engine(settings)
    assert _sessionmaker is not None
    return _sessionmaker


async def dispose_engine() -> None:
    global _engine, _sessionmaker, _engine_dsn
    if _engine is not None:
        await _engine.dispose()
    _engine = None
    _sessionmaker = None
    _engine_dsn = None


async def _apply_tenant(session: AsyncSession, tenant_id: uuid.UUID) -> None:
    await session.execute(
        text("SELECT set_config(:name, :value, true)"),
        {"name": RLS_TENANT_SETTING, "value": str(tenant_id)},
    )


@asynccontextmanager
async def tenant_session(
    tenant_id: uuid.UUID, settings: Settings | None = None
) -> AsyncIterator[AsyncSession]:
    """Транзакция с RLS-контекстом конкретного tenant.

    Коммит происходит при успешном выходе из блока; исключение откатывает
    транзакцию. Все записи доменного изменения и outbox попадают в одну
    транзакцию (Transactional Outbox).
    """
    maker = get_sessionmaker(settings)
    async with maker() as session:
        async with session.begin():
            await _apply_tenant(session, tenant_id)
            yield session


@asynccontextmanager
async def system_session(settings: Settings | None = None) -> AsyncIterator[AsyncSession]:
    """Транзакция в системном scope (общие документы/политики).

    Используется только для операций, разрешённых ролью ``platform_admin``,
    и для служебных задач (relay outbox), не затрагивающих tenant-данные.
    """
    maker = get_sessionmaker(settings)
    async with maker() as session:
        async with session.begin():
            await _apply_tenant(session, SYSTEM_TENANT)
            yield session


@asynccontextmanager
async def raw_session(settings: Settings | None = None) -> AsyncIterator[AsyncSession]:
    """Транзакция без RLS-контекста (inbox/outbox/реестр моделей)."""
    maker = get_sessionmaker(settings)
    async with maker() as session:
        async with session.begin():
            yield session


async def database_ready(settings: Settings | None = None, timeout: float = 2.0) -> tuple[bool, str | None]:
    """Проверка готовности БД для ``/readyz``."""
    cfg = settings or get_settings()
    if not cfg.database_url:
        return False, "database_url_not_configured"
    try:
        async with asyncio.timeout(timeout):
            engine = get_engine(cfg)
            async with engine.connect() as conn:
                await conn.execute(text("SELECT 1"))
        return True, None
    except Exception as exc:  # noqa: BLE001 - готовность не должна падать
        return False, type(exc).__name__


__all__ = [
    "RLS_TENANT_SETTING",
    "database_ready",
    "dispose_engine",
    "get_engine",
    "get_sessionmaker",
    "normalize_dsn",
    "raw_session",
    "system_session",
    "tenant_session",
]
