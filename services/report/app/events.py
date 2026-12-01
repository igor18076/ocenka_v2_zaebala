"""События и задания через RabbitMQ: transactional outbox, relay, потребитель.

Схема соответствует ``contracts/events/envelope.v1.schema.json`` и
``SERVICE_CONVENTIONS.md`` §7:

* exchange ``ocenka.events`` (topic) — доменные события;
* exchange ``ocenka.commands`` (direct) — команды; сервис потребляет
  ``report.commands`` с routing key ``report.requested.v1``;
* ``ocenka.dlx`` — мёртвые письма; у очереди есть ``.retry`` (TTL 30s) и ``.dlq``;
* публикация только из outbox (at-least-once), manual ack, дедупликация по
  ``message_id`` в inbox.
"""

from __future__ import annotations

import asyncio
import json
import logging
import uuid
from dataclasses import dataclass, field
from datetime import datetime, timezone
from typing import Any

import aio_pika
from aio_pika import DeliveryMode, ExchangeType, IncomingMessage, Message
from aio_pika.abc import AbstractChannel, AbstractConnection, AbstractQueue

from app.config import Settings
from app.domain import (
    JobError,
    NewArtifact,
    OutboxMessage,
    RunRecord,
)
from app.observability import OUTBOX_EVENTS, QUEUE_MESSAGES

logger = logging.getLogger("app.events")

EXCHANGE_EVENTS = "ocenka.events"
EXCHANGE_COMMANDS = "ocenka.commands"
EXCHANGE_DLX = "ocenka.dlx"
COMMANDS_QUEUE = "report.commands"
RETRY_TTL_MS = 30_000
CONSUMER_NAME = "report.commands"
MAX_PUBLISH_ATTEMPTS = 20

ROUTING_RENDER_REQUESTED = "report.requested.v1"
ROUTING_DRAFT_CREATED = "report.draft.created.v1"
ROUTING_FINALIZED = "report.finalized.v1"
ROUTING_JOB_FAILED = "job.failed.v1"

RETRY_HEADER = "x-retry-count"


class EnvelopeError(ValueError):
    """Сообщение не соответствует конверту/типу команды."""


def utc_iso(value: datetime) -> str:
    if value.tzinfo is None:
        value = value.replace(tzinfo=timezone.utc)
    return value.astimezone(timezone.utc).isoformat(timespec="seconds").replace("+00:00", "Z")


@dataclass(frozen=True, slots=True)
class Envelope:
    """Конверт события (см. contracts/events/envelope.v1.schema.json)."""

    type: str
    payload: dict[str, Any]
    tenant_id: uuid.UUID | None = None
    actor_id: uuid.UUID | None = None
    project_id: uuid.UUID | None = None
    project_revision: int | None = None
    job_id: uuid.UUID | None = None
    correlation_id: uuid.UUID | None = None
    causation_id: uuid.UUID | None = None
    idempotency_key: str | None = None
    message_id: uuid.UUID = field(default_factory=uuid.uuid4)
    occurred_at: datetime = field(default_factory=lambda: datetime.now(timezone.utc))

    def as_dict(self) -> dict[str, Any]:
        body: dict[str, Any] = {
            "schema_version": 1,
            "message_id": str(self.message_id),
            "type": self.type,
            "occurred_at": utc_iso(self.occurred_at),
            "payload": self.payload,
        }
        optional = {
            "tenant_id": self.tenant_id,
            "actor_id": self.actor_id,
            "project_id": self.project_id,
            "project_revision": self.project_revision,
            "job_id": self.job_id,
            "correlation_id": self.correlation_id,
            "causation_id": self.causation_id,
            "idempotency_key": self.idempotency_key,
        }
        for key, value in optional.items():
            if value is not None:
                body[key] = str(value) if isinstance(value, uuid.UUID) else value
        return body


# --- построение сообщений ---------------------------------------------------


def render_requested_message(run: RunRecord) -> OutboxMessage:
    """Команда воркеру: отрендерить сохранённый запуск."""

    envelope = Envelope(
        type=ROUTING_RENDER_REQUESTED,
        tenant_id=run.tenant_id,
        actor_id=run.created_by,
        project_id=run.project_id,
        project_revision=run.revision,
        job_id=run.job_id,
        idempotency_key=run.idempotency_key,
        payload={
            "report_request_id": str(run.report_request_id or run.id),
            "report_run_id": str(run.id),
            "template_code": run.template_code,
            "format_list": list(run.formats),
            "artifact_stage": run.stage,
        },
    )
    return OutboxMessage(EXCHANGE_COMMANDS, ROUTING_RENDER_REQUESTED, envelope.as_dict())


def report_result_message(
    run: RunRecord, artifacts: list[NewArtifact], warnings: list[str]
) -> OutboxMessage:
    """Результат: report.finalized.v1 для final, report.draft.created.v1 для draft."""

    routing_key = ROUTING_FINALIZED if run.stage == "final" else ROUTING_DRAFT_CREATED
    envelope = Envelope(
        type=routing_key,
        tenant_id=run.tenant_id,
        actor_id=run.created_by,
        project_id=run.project_id,
        project_revision=run.revision,
        job_id=run.job_id,
        payload={
            "report_request_id": str(run.report_request_id or run.id),
            "status": "ready",
            "artifacts": [
                {
                    "format": artifact.format,
                    "s3_key": artifact.s3_key,
                    "sha256": artifact.sha256,
                    "size_bytes": artifact.size_bytes,
                    "mime": artifact.mime,
                    "stage": artifact.status,
                }
                for artifact in artifacts
            ],
            "template_version": run.template_version,
            "warnings": list(warnings),
        },
    )
    return OutboxMessage(EXCHANGE_EVENTS, routing_key, envelope.as_dict())


def job_failed_message(
    *,
    tenant_id: uuid.UUID,
    job_id: uuid.UUID,
    code: str,
    detail: str,
    retryable: bool,
    project_id: uuid.UUID | None = None,
    revision: int | None = None,
    failed_type: str = ROUTING_RENDER_REQUESTED,
) -> OutboxMessage:
    """Payload строго по схеме ``JobFailed`` (additionalProperties=false)."""

    envelope = Envelope(
        type=ROUTING_JOB_FAILED,
        tenant_id=tenant_id,
        project_id=project_id,
        project_revision=revision,
        job_id=job_id,
        payload={
            "job_id": str(job_id),
            "failed_type": failed_type,
            "error_code": code,
            "error_detail": detail[:2000],
            "retryable": retryable,
        },
    )
    return OutboxMessage(EXCHANGE_EVENTS, ROUTING_JOB_FAILED, envelope.as_dict())


# --- разбор входящих --------------------------------------------------------


_REQUIRED_ENVELOPE_FIELDS = ("schema_version", "message_id", "type", "occurred_at", "payload")


def decode_envelope(body: bytes) -> dict[str, Any]:
    """Проверить конверт команды ``report.requested.v1``."""

    try:
        data = json.loads(body.decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError) as exc:
        raise EnvelopeError("тело сообщения не является JSON") from exc
    if not isinstance(data, dict):
        raise EnvelopeError("конверт должен быть JSON-объектом")
    for name in _REQUIRED_ENVELOPE_FIELDS:
        if name not in data:
            raise EnvelopeError(f"в конверте отсутствует обязательное поле {name}")
    if data["schema_version"] != 1:
        raise EnvelopeError(f"неподдерживаемый schema_version={data['schema_version']!r}")
    for name in ("message_id", "job_id", "tenant_id", "project_id", "correlation_id"):
        value = data.get(name)
        if value is not None:
            try:
                uuid.UUID(str(value))
            except ValueError as exc:
                raise EnvelopeError(f"{name} должен быть UUID") from exc
    if data["type"] != ROUTING_RENDER_REQUESTED:
        raise EnvelopeError(f"неподдерживаемый тип команды {data['type']!r}")
    if not isinstance(data["payload"], dict):
        raise EnvelopeError("payload команды должен быть объектом")
    if data.get("tenant_id") is None:
        raise EnvelopeError("tenant_id обязателен для report.requested.v1")
    if data.get("project_id") is None:
        raise EnvelopeError("project_id обязателен для report.requested.v1")
    revision = data.get("project_revision")
    if not isinstance(revision, int) or revision < 1:
        raise EnvelopeError("project_revision обязателен и должен быть >= 1")
    return data


# --- брокер -----------------------------------------------------------------


async def declare_topology(channel: AbstractChannel) -> None:
    """Объявить exchange/очереди совместимо с ``libs/go/evt``."""

    await channel.declare_exchange(EXCHANGE_EVENTS, ExchangeType.TOPIC, durable=True)
    await channel.declare_exchange(EXCHANGE_COMMANDS, ExchangeType.DIRECT, durable=True)
    await channel.declare_exchange(EXCHANGE_DLX, ExchangeType.DIRECT, durable=True)

    dlq_name = f"{COMMANDS_QUEUE}.dlq"
    retry_name = f"{COMMANDS_QUEUE}.retry"

    dlq = await channel.declare_queue(dlq_name, durable=True)
    await dlq.bind(EXCHANGE_DLX, routing_key=dlq_name)

    await channel.declare_queue(
        retry_name,
        durable=True,
        arguments={
            "x-message-ttl": RETRY_TTL_MS,
            "x-dead-letter-exchange": "",
            "x-dead-letter-routing-key": COMMANDS_QUEUE,
        },
    )

    queue = await channel.declare_queue(
        COMMANDS_QUEUE,
        durable=True,
        arguments={
            "x-dead-letter-exchange": EXCHANGE_DLX,
            "x-dead-letter-routing-key": dlq_name,
        },
    )
    await queue.bind(EXCHANGE_COMMANDS, routing_key=ROUTING_RENDER_REQUESTED)


class Broker:
    """Публикация событий с publisher confirms."""

    def __init__(self, url: str) -> None:
        self._url = url
        self._connection: AbstractConnection | None = None
        self._channel: AbstractChannel | None = None

    @property
    def connected(self) -> bool:
        return (
            self._connection is not None
            and not self._connection.is_closed
            and self._channel is not None
            and not self._channel.is_closed
        )

    async def connect(self) -> None:
        self._connection = await aio_pika.connect_robust(
            self._url, timeout=15, heartbeat=10
        )
        self._channel = await self._connection.channel(publisher_confirms=True)
        await declare_topology(self._channel)

    async def ensure_connected(self) -> None:
        if self.connected:
            return
        await self.close()
        await self.connect()

    async def publish(self, exchange: str, routing_key: str, envelope: dict[str, Any]) -> None:
        if not self.connected or self._channel is None:
            raise EnvelopeError("соединение с брокером не установлено")
        message = Message(
            body=json.dumps(envelope, ensure_ascii=False).encode("utf-8"),
            content_type="application/json",
            delivery_mode=DeliveryMode.PERSISTENT,
            message_id=str(envelope.get("message_id", "")),
            type=str(envelope.get("type", "")),
            timestamp=datetime.now(timezone.utc),
            headers={
                "x-tenant-id": envelope.get("tenant_id", ""),
                "x-envelope": envelope.get("type", ""),
                "x-schema-ver": 1,
            },
        )
        exchange_object = await self._channel.get_exchange(exchange)
        await exchange_object.publish(message, routing_key=routing_key, mandatory=True)

    async def close(self) -> None:
        for closable in (self._channel, self._connection):
            try:
                if closable is not None:
                    await closable.close()
            except Exception:  # pragma: no cover - закрытие не должно падать
                logger.debug("broker close error", exc_info=True)
        self._channel = None
        self._connection = None


# --- relay ------------------------------------------------------------------


class OutboxRelay:
    """Публикует неотправленные события outbox и помечает доставленные."""

    def __init__(self, repository, settings: Settings) -> None:
        self._repository = repository
        self._settings = settings
        self._broker = Broker(settings.rabbitmq_url)
        self._stopping = asyncio.Event()

    async def run(self) -> None:
        logger.info("outbox relay started", extra={"event": "outbox_relay_start"})
        while not self._stopping.is_set():
            try:
                await self._broker.ensure_connected()
                events = await asyncio.to_thread(self._repository.pending_events, 50)
                for event in events:
                    if event.attempts >= MAX_PUBLISH_ATTEMPTS:
                        logger.error(
                            "outbox event exceeded publish attempts",
                            extra={
                                "event": "outbox_publish_giveup",
                                "message_id": str(event.id),
                                "routing_key": event.routing_key,
                            },
                        )
                        continue
                    try:
                        await self._broker.publish(
                            event.exchange, event.routing_key, event.envelope
                        )
                    except Exception as exc:
                        OUTBOX_EVENTS.labels("failed").inc()
                        await asyncio.to_thread(
                            self._repository.mark_event_failed, event.id, str(exc)
                        )
                        logger.warning(
                            "outbox publish failed",
                            extra={
                                "event": "outbox_publish_failed",
                                "message_id": str(event.id),
                                "error_code": exc.__class__.__name__,
                            },
                        )
                        continue
                    OUTBOX_EVENTS.labels("published").inc()
                    await asyncio.to_thread(self._repository.mark_event_published, event.id)
            except asyncio.CancelledError:
                raise
            except Exception as exc:  # pragma: no cover - зависит от брокера
                logger.warning(
                    "outbox relay iteration failed",
                    extra={"event": "outbox_relay_error", "error_code": exc.__class__.__name__},
                )
            await self._sleep(self._settings.outbox_poll_seconds)
        await self._broker.close()
        logger.info("outbox relay stopped", extra={"event": "outbox_relay_stop"})

    async def _sleep(self, seconds: float) -> None:
        try:
            await asyncio.wait_for(self._stopping.wait(), timeout=max(0.05, seconds))
        except asyncio.TimeoutError:
            return

    def stop(self) -> None:
        self._stopping.set()


# --- потребитель команд -----------------------------------------------------


class CommandConsumer:
    """Потребитель ``report.commands`` с manual ack, retry и DLQ."""

    def __init__(self, settings: Settings, service) -> None:
        self._settings = settings
        self._service = service
        self._stopping = asyncio.Event()
        self._connection: AbstractConnection | None = None
        self._channel: AbstractChannel | None = None
        self._queue: AbstractQueue | None = None

    @property
    def connected(self) -> bool:
        return (
            self._connection is not None
            and not self._connection.is_closed
            and self._channel is not None
            and not self._channel.is_closed
        )

    async def run(self) -> None:
        while not self._stopping.is_set():
            try:
                await self._consume_session()
            except asyncio.CancelledError:
                raise
            except Exception as exc:  # pragma: no cover - зависит от брокера
                logger.warning(
                    "consumer session failed, reconnecting",
                    extra={"event": "consumer_reconnect", "error_code": exc.__class__.__name__},
                )
                try:
                    await asyncio.wait_for(self._stopping.wait(), timeout=5)
                except asyncio.TimeoutError:
                    continue
        logger.info("command consumer stopped", extra={"event": "consumer_stop"})

    async def _consume_session(self) -> None:
        connection = await aio_pika.connect_robust(
            self._settings.rabbitmq_url, timeout=15, heartbeat=10
        )
        self._connection = connection
        try:
            channel = await connection.channel()
            self._channel = channel
            await declare_topology(channel)
            await channel.set_qos(prefetch_count=self._settings.consumer_prefetch)
            queue = await channel.declare_queue(
                COMMANDS_QUEUE,
                durable=True,
                arguments={
                    "x-dead-letter-exchange": EXCHANGE_DLX,
                    "x-dead-letter-routing-key": f"{COMMANDS_QUEUE}.dlq",
                },
            )
            self._queue = queue
            await queue.consume(self._handle_message, no_ack=False)
            logger.info("command consumer started", extra={"event": "consumer_start"})
            while not self._stopping.is_set():
                if connection.is_closed:
                    break
                try:
                    await asyncio.wait_for(self._stopping.wait(), timeout=5)
                except asyncio.TimeoutError:
                    continue
        finally:
            self._queue = None
            self._channel = None
            self._connection = None
            try:
                await connection.close()
            except Exception:  # pragma: no cover
                logger.debug("connection close failed", exc_info=True)

    async def _handle_message(self, message: IncomingMessage) -> None:
        try:
            envelope = decode_envelope(message.body)
        except EnvelopeError as exc:
            QUEUE_MESSAGES.labels("unknown", "rejected").inc()
            logger.error(
                "invalid command message, rejecting to dlq",
                extra={"event": "command_invalid", "error_code": "envelope_invalid"},
            )
            await message.reject(requeue=False)
            return

        message_id = uuid.UUID(str(envelope["message_id"]))
        try:
            if await asyncio.to_thread(self._service.message_seen, message_id):
                QUEUE_MESSAGES.labels(envelope["type"], "duplicate").inc()
                await message.ack()
                return
            await asyncio.to_thread(self._service.handle_command, envelope)
        except JobError as exc:
            attempts = _attempts(message.headers)
            if exc.retryable and attempts + 1 < self._settings.max_delivery_attempts:
                QUEUE_MESSAGES.labels(envelope["type"], "retry").inc()
                await asyncio.to_thread(self._service.defer_command, envelope, exc)
                try:
                    await self._republish_retry(message, attempts + 1, exc.detail)
                except Exception:  # pragma: no cover - брокер недоступен
                    logger.warning(
                        "retry publish failed, nacking for redelivery",
                        extra={"event": "retry_publish_failed"},
                    )
                    await message.nack(requeue=True)
                    return
                await message.ack()
                return
            QUEUE_MESSAGES.labels(envelope["type"], "failed").inc()
            await asyncio.to_thread(self._service.fail_command, envelope, exc)
            await message.ack()
            return
        except Exception as exc:  # непредвиденная ошибка: job.failed + DLQ
            QUEUE_MESSAGES.labels(envelope["type"], "error").inc()
            logger.exception(
                "unexpected command handling error", extra={"event": "command_error"}
            )
            await asyncio.to_thread(
                self._service.fail_command,
                envelope,
                JobError("render_failed", str(exc)[:500], retryable=False),
            )
            await message.reject(requeue=False)
            return
        else:
            QUEUE_MESSAGES.labels(envelope["type"], "ok").inc()
            await asyncio.to_thread(self._service.mark_message_seen, message_id)
            await message.ack()

    async def _republish_retry(
        self, message: IncomingMessage, attempt: int, detail: str
    ) -> None:
        if self._channel is None:
            raise RuntimeError("channel is not available")
        retry_message = Message(
            body=message.body,
            content_type="application/json",
            delivery_mode=DeliveryMode.PERSISTENT,
            message_id=message.message_id,
            type=message.type,
            timestamp=datetime.now(timezone.utc),
            headers={
                **(message.headers or {}),
                RETRY_HEADER: attempt,
                "x-last-error": detail[:500],
            },
        )
        await self._channel.default_exchange.publish(
            retry_message, routing_key=f"{COMMANDS_QUEUE}.retry"
        )

    async def stop(self) -> None:
        self._stopping.set()
        queue, connection = self._queue, self._connection
        if queue is not None:
            try:
                await queue.cancel()
            except Exception:  # pragma: no cover
                logger.debug("queue cancel failed", exc_info=True)
        if connection is not None:
            try:
                await connection.close()
            except Exception:  # pragma: no cover
                logger.debug("connection close failed", exc_info=True)


def _attempts(headers: dict[str, Any] | None) -> int:
    if not headers:
        return 0
    raw = headers.get(RETRY_HEADER, headers.get(RETRY_HEADER.encode(), 0))
    try:
        return int(raw)
    except (TypeError, ValueError):
        return 0
