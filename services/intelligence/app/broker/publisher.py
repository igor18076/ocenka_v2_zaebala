"""Публикация в RabbitMQ через aio-pika (publisher confirms, persistent).

Импорт ``aio_pika`` ленивый: HTTP-часть сервиса и unit-тесты работают без
брокера, а ``/readyz`` честно сообщает о недоступности брокера.
"""

from __future__ import annotations

import asyncio
import json
from typing import Any

from app.broker.envelope import (
    COMMANDS_EXCHANGE,
    DLX_EXCHANGE,
    EVENTS_EXCHANGE,
)
from app.config import Settings, get_settings
from app.obs.logging import get_logger

log = get_logger(__name__)

EXCHANGE_TYPES: dict[str, str] = {
    EVENTS_EXCHANGE: "topic",
    COMMANDS_EXCHANGE: "direct",
    DLX_EXCHANGE: "direct",
}


class BrokerUnavailable(RuntimeError):
    """Брокер недоступен: публикация откладывается (outbox не теряет событие)."""


class Broker:
    """Единственное соединение публикации + объявления обменников/очередей."""

    def __init__(self, settings: Settings | None = None) -> None:
        self._settings = settings or get_settings()
        self._connection: Any = None
        self._channel: Any = None
        self._lock = asyncio.Lock()
        self._last_error: str | None = None

    @property
    def healthy(self) -> bool:
        return bool(self._connection is not None and not getattr(self._connection, "is_closed", True))

    @property
    def last_error(self) -> str | None:
        return self._last_error

    @property
    def connection(self) -> Any:
        return self._connection

    async def new_channel(self, *, prefetch: int = 0) -> Any:
        """Отдельный канал потребителя (QoS задаётся на канал)."""
        if self._connection is None:
            raise BrokerUnavailable("connection is not opened")
        channel = await self._connection.channel()
        if prefetch > 0:
            await channel.set_qos(prefetch_count=prefetch)
        return channel

    async def ensure(self) -> bool:
        """Гарантирует живое соединение И живой канал публикации.

        После перезапуска брокера соединение может считаться открытым, а канал —
        закрытым; в этом случае обычный ``start`` не переподключается, и
        потребитель навсегда остаётся без канала.
        """
        channel_ok = self._channel is not None and not getattr(self._channel, "is_closed", False)
        if self.healthy and channel_ok:
            return True
        await self.close()
        return await self.start()

    async def start(self) -> bool:
        if not self._settings.rabbitmq_url:
            self._last_error = "rabbitmq_url_not_configured"
            return False
        try:
            import aio_pika  # noqa: PLC0415 - ленивый импорт
        except ImportError:
            self._last_error = "aio_pika_not_installed"
            log.error("aio-pika is not installed; broker disabled")
            return False
        try:
            self._connection = await aio_pika.connect_robust(
                self._settings.rabbitmq_url, timeout=10
            )
            self._channel = await self._connection.channel(publisher_confirms=True)
            await self._declare_exchanges()
            self._last_error = None
            log.info("broker connected")
            return True
        except Exception as exc:  # noqa: BLE001 - внешняя система
            self._last_error = type(exc).__name__
            log.error("broker connection failed", extra={"error_type": type(exc).__name__})
            self._connection = None
            self._channel = None
            return False

    async def _declare_exchanges(self) -> None:
        import aio_pika  # noqa: PLC0415

        assert self._channel is not None
        for name, kind in EXCHANGE_TYPES.items():
            exchange_type = (
                aio_pika.ExchangeType.TOPIC if kind == "topic" else aio_pika.ExchangeType.DIRECT
            )
            await self._channel.declare_exchange(
                name, exchange_type, durable=True, auto_delete=False
            )

    async def declare_queues(self, *, queue: str, retry_ttl_ms: int) -> None:
        """Объявляет очередь, retry-очередь и DLQ (идемпотентно)."""
        import aio_pika  # noqa: PLC0415

        if self._channel is None:
            raise BrokerUnavailable("channel is not opened")
        dlq_name = f"{queue}.dlq"
        retry_name = f"{queue}.retry"

        dlq = await self._channel.declare_queue(dlq_name, durable=True, auto_delete=False)
        dlx = await self._channel.get_exchange(DLX_EXCHANGE)
        await dlq.bind(dlx, routing_key=dlq_name)

        await self._channel.declare_queue(
            retry_name,
            durable=True,
            auto_delete=False,
            arguments={
                "x-message-ttl": int(retry_ttl_ms),
                "x-dead-letter-exchange": "",
                "x-dead-letter-routing-key": queue,
            },
        )
        main = await self._channel.declare_queue(
            queue,
            durable=True,
            auto_delete=False,
            arguments={
                "x-dead-letter-exchange": DLX_EXCHANGE,
                "x-dead-letter-routing-key": dlq_name,
            },
        )
        commands = await self._channel.get_exchange(COMMANDS_EXCHANGE)
        for routing_key in (
            "document.extract.requested.v1",
            "generation.requested.v1",
            "validation.requested.v1",
        ):
            await main.bind(commands, routing_key=routing_key)

    async def publish(self, *, exchange: str, routing_key: str, envelope: dict[str, Any]) -> None:
        import aio_pika  # noqa: PLC0415

        if self._channel is None:
            raise BrokerUnavailable("channel is not opened")
        target = await self._channel.get_exchange(exchange)
        message = aio_pika.Message(
            body=json.dumps(envelope, ensure_ascii=False).encode("utf-8"),
            content_type="application/json",
            delivery_mode=aio_pika.DeliveryMode.PERSISTENT,
            message_id=str(envelope.get("message_id") or ""),
            type=str(envelope.get("type") or ""),
            headers={
                "x-envelope": str(envelope.get("type") or ""),
                "x-tenant-id": str(envelope.get("tenant_id") or ""),
                "x-schema-ver": int(envelope.get("schema_version") or 1),
            },
        )
        try:
            await target.publish(message, routing_key=routing_key, timeout=10)
        except Exception as exc:  # noqa: BLE001 - внешняя система
            self._last_error = type(exc).__name__
            raise BrokerUnavailable("publish failed") from exc

    async def close(self) -> None:
        if self._channel is not None:
            try:
                await self._channel.close()
            except Exception:  # noqa: BLE001
                pass
        if self._connection is not None:
            try:
                await self._connection.close()
            except Exception:  # noqa: BLE001
                pass
        self._channel = None
        self._connection = None


__all__ = ["Broker", "BrokerUnavailable", "EXCHANGE_TYPES"]
