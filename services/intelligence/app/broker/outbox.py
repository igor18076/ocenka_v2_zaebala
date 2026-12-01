"""Relay Transactional Outbox: публикация сохранённых событий.

Доменное изменение и строка outbox пишутся в одной транзакции, relay
публикует событие и помечает строку опубликованной только после подтверждения
брокера. At-least-once: повторная публикация возможна, потребители
дедуплицируют по ``message_id``.
"""

from __future__ import annotations

import asyncio
from typing import Any

from app.broker.publisher import Broker, BrokerUnavailable
from app.config import Settings, get_settings
from app.contracts import ContractError, validate_envelope
from app.db import repository as repo
from app.db.session import raw_session
from app.obs.logging import get_logger
from app.obs import metrics

log = get_logger(__name__)


class OutboxRelay:
    def __init__(self, *, broker: Broker, settings: Settings | None = None) -> None:
        self._broker = broker
        self._settings = settings or get_settings()
        self._stop = asyncio.Event()
        self._task: asyncio.Task[None] | None = None

    async def start(self) -> None:
        if self._task is not None:
            return
        self._stop.clear()
        self._task = asyncio.create_task(self._loop(), name="intelligence-outbox-relay")

    async def stop(self) -> None:
        self._stop.set()
        if self._task is not None:
            try:
                await asyncio.wait_for(self._task, timeout=5)
            except (asyncio.TimeoutError, asyncio.CancelledError):
                self._task.cancel()
            self._task = None

    async def drain_once(self) -> int:
        """Публикует одну порцию событий. Возвращает число опубликованных."""
        if not self._broker.healthy:
            await self._broker.start()
            if not self._broker.healthy:
                return 0

        published = 0
        async with raw_session(self._settings) as session:
            batch = await repo.claim_outbox_batch(
                session,
                self._settings.outbox_batch_size,
                max_attempts=self._settings.outbox_max_attempts,
            )
            for row in batch:
                envelope: dict[str, Any] = row.payload if isinstance(row.payload, dict) else {}
                try:
                    validate_envelope(envelope)
                except ContractError as exc:
                    await repo.mark_outbox_failed(session, row.message_id, f"contract: {exc}")
                    metrics.OUTBOX_PUBLISHED.labels(type=row.type, result="contract_error").inc()
                    log.error(
                        "outbox row violates event contract",
                        extra={"message_id": str(row.message_id), "type": row.type},
                    )
                    continue
                try:
                    await self._broker.publish(
                        exchange=row.exchange,
                        routing_key=row.routing_key,
                        envelope=envelope,
                    )
                except BrokerUnavailable:
                    await repo.mark_outbox_failed(session, row.message_id, "broker_unavailable")
                    metrics.OUTBOX_PUBLISHED.labels(type=row.type, result="broker_error").inc()
                    break
                await repo.mark_outbox_published(session, row.message_id)
                published += 1
                metrics.OUTBOX_PUBLISHED.labels(type=row.type, result="published").inc()
        return published

    async def _loop(self) -> None:
        interval = max(0.2, float(self._settings.outbox_poll_interval_seconds))
        while not self._stop.is_set():
            try:
                published = await self.drain_once()
            except asyncio.CancelledError:
                raise
            except Exception as exc:  # noqa: BLE001 - relay не должен падать навсегда
                log.error("outbox relay iteration failed", extra={"error_type": type(exc).__name__})
                published = 0
            delay = 0.05 if published else interval
            try:
                await asyncio.wait_for(self._stop.wait(), timeout=delay)
            except asyncio.TimeoutError:
                continue


__all__ = ["OutboxRelay"]
