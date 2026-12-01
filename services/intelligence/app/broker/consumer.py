"""Потребитель очереди ``intelligence.commands``.

Ручной ack, prefetch, ограниченные повторы через ``<queue>.retry`` с TTL и
DLQ ``<queue>.dlq``. Дедупликация — по ``message_id`` в таблице inbox; ack
только после сохранения результата (прогон + outbox в одной транзакции).
"""

from __future__ import annotations

import asyncio
import json
import uuid
from typing import Any

from app.broker.envelope import COMMAND_TYPES, DEFAULT_QUEUE
from app.broker.handlers import (
    CommandHandlers,
    PermanentCommandError,
    RetryableCommandError,
    already_processed,
)
from app.broker.publisher import Broker, BrokerUnavailable
from app.config import Settings, get_settings
from app.contracts import ContractError, validate_envelope
from app.obs import metrics
from app.obs.logging import get_logger

log = get_logger(__name__)

RETRY_HEADER = "x-retry-count"


class CommandConsumer:
    def __init__(
        self,
        *,
        broker: Broker,
        handlers: CommandHandlers,
        settings: Settings | None = None,
    ) -> None:
        self._broker = broker
        self._handlers = handlers
        self._settings = settings or get_settings()
        self._queue = self._settings.consumer_queue or DEFAULT_QUEUE
        self._channel: Any = None
        self._consumer_tag: str | None = None
        self._queue_object: Any = None
        self._stopping = False

    @property
    def running(self) -> bool:
        return self._consumer_tag is not None and not self._stopping

    async def start(self) -> bool:
        try:
            import aio_pika  # noqa: F401,PLC0415 - проверка наличия пакета
        except ImportError:
            log.error("aio-pika is not installed; consumer disabled")
            return False
        if not await self._broker.ensure():
            log.error("broker is not connected; consumer disabled")
            return False
        try:
            await self._broker.declare_queues(
                queue=self._queue, retry_ttl_ms=self._settings.broker_retry_ttl_ms
            )
            self._channel = await self._broker.new_channel(
                prefetch=self._settings.broker_prefetch
            )
            self._queue_object = await self._channel.get_queue(self._queue)
            self._consumer_tag = await self._queue_object.consume(self._on_message)
            log.info("consumer started", extra={"queue": self._queue})
            return True
        except Exception as exc:  # noqa: BLE001 - внешняя система
            log.error("consumer start failed", extra={"error_type": type(exc).__name__})
            self._channel = None
            self._consumer_tag = None
            self._queue_object = None
            return False

    async def ensure_running(self) -> None:
        """Самовосстановление потребителя после перезапуска брокера.

        aio_pika переподключается сам, но если брокер потерял данные (пересоздан
        контейнер), очереди и привязки исчезают: без переобъявления топологии
        consumer молча перестаёт получать команды. Watchdog в main.py вызывает
        этот метод и пересоздаёт очередь/потребителя.
        """
        if self._stopping:
            return
        channel_closed = self._channel is None or getattr(self._channel, "is_closed", False)
        if not channel_closed and self._consumer_tag:
            return
        log.warning("consumer channel is down; re-declaring topology and re-subscribing")
        try:
            await self.stop()
        except Exception as exc:  # noqa: BLE001 - канал уже мёртв
            log.warning("consumer stop before restart failed", extra={"error_type": type(exc).__name__})
        if not await self.start():
            log.error("consumer restart failed; will retry")

    async def stop(self) -> None:
        self._stopping = True
        if self._queue_object is not None and self._consumer_tag:
            try:
                await self._queue_object.cancel(self._consumer_tag)
            except Exception:  # noqa: BLE001 - канал закроется ниже
                pass
        if self._channel is not None:
            try:
                await self._channel.close()
            except Exception:  # noqa: BLE001
                pass
        self._channel = None
        self._consumer_tag = None
        self._queue_object = None
        self._stopping = False

    # ---------------------------------------------------------------- handle
    async def _on_message(self, message: Any) -> None:
        headers = dict(message.headers or {})
        try:
            retry_count = int(headers.get(RETRY_HEADER) or 0)
        except (TypeError, ValueError):
            retry_count = 0

        try:
            envelope = json.loads(message.body)
        except (ValueError, TypeError):
            log.error("invalid message body, sending to dlq")
            metrics.CONSUMER_MESSAGES.labels(type="unknown", result="invalid").inc()
            await message.nack(requeue=False)
            return

        try:
            validate_envelope(envelope)
        except ContractError as exc:
            log.error("message violates contract, sending to dlq", extra={"reason": str(exc)[:200]})
            metrics.CONSUMER_MESSAGES.labels(type=str(envelope.get("type") or "unknown"), result="contract").inc()
            await message.nack(requeue=False)
            return

        event_type = str(envelope.get("type") or "")
        if event_type not in COMMAND_TYPES:
            log.warning("unexpected command type", extra={"event_type": event_type})
            metrics.CONSUMER_MESSAGES.labels(type=event_type, result="unsupported").inc()
            await message.nack(requeue=False)
            return

        try:
            message_id = uuid.UUID(str(envelope["message_id"]))
        except (KeyError, ValueError):
            await message.nack(requeue=False)
            return

        if await already_processed(message_id, self._settings):
            metrics.CONSUMER_MESSAGES.labels(type=event_type, result="duplicate").inc()
            await message.ack()
            return

        try:
            result_ref = await self._handlers.handle(envelope)
        except PermanentCommandError as exc:
            log.warning(
                "command failed permanently",
                extra={"event_type": event_type, "code": exc.code},
            )
            try:
                await self._handlers.persist_failure(envelope, exc)
            finally:
                metrics.CONSUMER_MESSAGES.labels(type=event_type, result="failed").inc()
                await message.ack()
            return
        except RetryableCommandError as exc:
            await self._schedule_retry(message, event_type, retry_count, str(exc))
            return
        except Exception as exc:  # noqa: BLE001 - неизвестная ошибка = временная
            log.error(
                "command crashed",
                extra={"event_type": event_type, "error_type": type(exc).__name__},
            )
            await self._schedule_retry(message, event_type, retry_count, type(exc).__name__)
            return

        metrics.CONSUMER_MESSAGES.labels(type=event_type, result="processed").inc()
        await message.ack()
        log.info("command processed", extra={"event_type": event_type, "result_ref": result_ref})

    async def _schedule_retry(
        self, message: Any, event_type: str, retry_count: int, detail: str
    ) -> None:
        max_tries = max(1, int(self._settings.broker_max_tries))
        if retry_count + 1 >= max_tries:
            log.error(
                "command failed permanently, moving to dlq",
                extra={"event_type": event_type, "attempt": retry_count + 1},
            )
            metrics.CONSUMER_MESSAGES.labels(type=event_type, result="dlq").inc()
            await message.nack(requeue=False)
            return
        if self._channel is None:
            await message.nack(requeue=True)
            return
        try:
            import aio_pika  # noqa: PLC0415

            await self._channel.default_exchange.publish(
                aio_pika.Message(
                    body=message.body,
                    content_type="application/json",
                    delivery_mode=aio_pika.DeliveryMode.PERSISTENT,
                    message_id=str(message.message_id or ""),
                    type=event_type,
                    timestamp=message.timestamp or None,
                    headers={
                        **{k: v for k, v in (message.headers or {}).items() if k != RETRY_HEADER},
                        RETRY_HEADER: retry_count + 1,
                        "x-last-error": str(detail)[:500],
                    },
                ),
                routing_key=f"{self._queue}.retry",
            )
        except BrokerUnavailable:
            await message.nack(requeue=True)
            return
        except Exception as exc:  # noqa: BLE001
            log.error("retry publish failed", extra={"error_type": type(exc).__name__})
            await message.nack(requeue=True)
            return
        metrics.CONSUMER_MESSAGES.labels(type=event_type, result="retry").inc()
        await message.ack()

    async def wait_until_stopped(self) -> None:
        while not self._stopping:
            await asyncio.sleep(0.5)


__all__ = ["CommandConsumer"]
