"""Интеграционные тесты брокера: outbox relay и потребитель команд.

Запуск (нужны RabbitMQ, PostgreSQL с применёнными миграциями и aio-pika):

```powershell
$env:INTELLIGENCE_IT = "1"
$env:INTELLIGENCE_IT_DATABASE_URL = "postgresql://ocenka_intelligence:PASSWORD@127.0.0.1:5432/ocenka_intelligence"
$env:INTELLIGENCE_IT_BROKER = "1"
$env:RABBITMQ_URL = "amqp://ocenka:PASSWORD@127.0.0.1:5672/"
pytest tests/integration/intelligence_broker_test.py -m integration
```

Без окружения тесты пропускаются. Моки брокера не используются: проверяется
реальная публикация с publisher confirms, DLQ-объявления и запись результата
в PostgreSQL.
"""

from __future__ import annotations

import asyncio
import os
import sys
import uuid
from pathlib import Path

import pytest

SERVICE_ROOT = Path(__file__).resolve().parents[2] / "services" / "intelligence"
if str(SERVICE_ROOT) not in sys.path:
    sys.path.insert(0, str(SERVICE_ROOT))

pytestmark = pytest.mark.integration

IT_URL = os.environ.get("INTELLIGENCE_IT_DATABASE_URL")
RABBITMQ_URL = os.environ.get("RABBITMQ_URL")


def _available() -> bool:
    if os.environ.get("INTELLIGENCE_IT") != "1" or os.environ.get("INTELLIGENCE_IT_BROKER") != "1":
        return False
    if not IT_URL or not RABBITMQ_URL:
        return False
    try:
        import aio_pika  # noqa: F401
        import psycopg
    except ImportError:
        return False
    try:
        with psycopg.connect(IT_URL, connect_timeout=2) as connection:
            with connection.cursor() as cursor:
                cursor.execute("SELECT to_regclass('public.outbox') IS NOT NULL")
                if not cursor.fetchone()[0]:
                    return False
        return True
    except Exception:  # noqa: BLE001
        return False


requires_broker = pytest.mark.skipif(
    not _available(),
    reason=(
        "integration: нужны INTELLIGENCE_IT=1, INTELLIGENCE_IT_BROKER=1, "
        "INTELLIGENCE_IT_DATABASE_URL, RABBITMQ_URL, aio-pika и применённые миграции"
    ),
)

if IT_URL:
    os.environ["DATABASE_URL"] = IT_URL

from sqlalchemy import text as sql_text  # noqa: E402

from app.broker.consumer import CommandConsumer  # noqa: E402
from app.broker.envelope import (  # noqa: E402
    COMMANDS_EXCHANGE,
    EVENTS_EXCHANGE,
    TYPE_EXTRACT_REQUESTED,
)
from app.broker.handlers import CommandHandlers  # noqa: E402
from app.broker.outbox import OutboxRelay  # noqa: E402
from app.broker.publisher import Broker  # noqa: E402
from app.config import Settings, reset_settings_cache  # noqa: E402
from app.contracts import build_envelope  # noqa: E402
from app.db import repository as repo  # noqa: E402
from app.db.session import raw_session, tenant_session  # noqa: E402
from app.storage.s3 import InMemoryStorage  # noqa: E402


def _settings() -> Settings:
    reset_settings_cache()
    return Settings(
        env="test",
        internal_service_token="integration-token-0123456789",
        database_url=IT_URL or "",
        rabbitmq_url=RABBITMQ_URL or "",
        consumer_queue="intelligence.commands.it",
        consumer_name="intelligence-it",
        outbox_poll_interval_seconds=0.2,
    )


@requires_broker
def test_outbox_relay_publishes_to_broker() -> None:
    async def scenario() -> None:
        settings = _settings()
        broker = Broker(settings)
        assert await broker.start(), "broker is not reachable"
        channel = await broker.new_channel()
        try:
            queue = await channel.declare_queue(
                "intelligence.it.events", durable=True, auto_delete=True
            )
            events = await channel.get_exchange(EVENTS_EXCHANGE)
            await queue.bind(events, routing_key="job.progress.v1")

            tenant = uuid.uuid4()
            envelope = build_envelope(
                "job.progress.v1",
                {"job_id": str(uuid.uuid4()), "percent": 50},
                tenant_id=tenant,
            )
            async with tenant_session(tenant, settings) as session:
                await repo.enqueue_outbox(
                    session,
                    envelope=envelope,
                    exchange=EVENTS_EXCHANGE,
                    routing_key="job.progress.v1",
                )

            relay = OutboxRelay(broker=broker, settings=settings)
            published = await relay.drain_once()
            assert published >= 1

            import aio_pika  # noqa: PLC0415

            message = await asyncio.wait_for(queue.get(timeout=5), timeout=10)
            async with message.process(requeue=False):
                import json

                body = json.loads(message.body)
                assert body["message_id"] == envelope["message_id"]
                assert body["type"] == "job.progress.v1"

            async with raw_session(settings) as session:
                await session.execute(
                    sql_text("DELETE FROM outbox WHERE tenant_id = :tenant"),
                    {"tenant": str(tenant)},
                )
            await channel.queue_delete("intelligence.it.events")
        finally:
            await broker.close()

    asyncio.run(scenario())


@requires_broker
def test_consumer_processes_extract_command_and_writes_result() -> None:
    async def scenario() -> None:
        settings = _settings()
        broker = Broker(settings)
        assert await broker.start(), "broker is not reachable"
        storage = InMemoryStorage()

        # синтетический DOCX кладём в хранилище под ключом команды
        from pathlib import Path
        import sys

        service_root = Path(__file__).resolve().parents[2] / "services" / "intelligence"
        tests_dir = service_root / "tests"
        for path in (str(service_root), str(tests_dir)):
            if path not in sys.path:
                sys.path.insert(0, path)
        from fixtures import default_docx  # noqa: PLC0415

        document_id = uuid.uuid4()
        job_id = uuid.uuid4()
        tenant = uuid.uuid4()
        key = f"documents/{document_id}.docx"
        await storage.put_bytes(key, default_docx(), "application/octet-stream")

        handlers = CommandHandlers(storage=storage, settings=settings)
        consumer = CommandConsumer(broker=broker, handlers=handlers, settings=settings)
        assert await consumer.start(), "consumer did not start"
        channel = await broker.new_channel()
        try:
            envelope = build_envelope(
                TYPE_EXTRACT_REQUESTED,
                {
                    "document_id": str(document_id),
                    "s3_bucket": settings.s3_bucket_core,
                    "s3_key": key,
                    "mime": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
                    "sha256": "0" * 64,
                },
                tenant_id=tenant,
                job_id=job_id,
            )
            commands = await channel.get_exchange(COMMANDS_EXCHANGE)
            import aio_pika  # noqa: PLC0415

            await commands.publish(
                aio_pika.Message(
                    body=__import__("json").dumps(envelope).encode("utf-8"),
                    content_type="application/json",
                    delivery_mode=aio_pika.DeliveryMode.PERSISTENT,
                    message_id=envelope["message_id"],
                ),
                routing_key=TYPE_EXTRACT_REQUESTED,
            )

            awaited = None
            for _ in range(50):
                await asyncio.sleep(0.2)
                async with raw_session(settings) as session:
                    awaited = await session.scalar(
                        sql_text(
                            "SELECT count(*) FROM outbox WHERE tenant_id = :tenant "
                            "AND type = 'document.extracted.v1'"
                        ),
                        {"tenant": str(tenant)},
                    )
                if awaited:
                    break
            assert awaited, "document.extracted.v1 was not enqueued"

            async with raw_session(settings) as session:
                run_status = await session.scalar(
                    sql_text(
                        "SELECT status FROM extraction_runs WHERE document_id = :doc "
                        "ORDER BY created_at DESC LIMIT 1"
                    ),
                    {"doc": str(document_id)},
                )
            assert run_status in ("extracted", "requires_review")
        finally:
            await consumer.stop()
            await broker.close()
            async with raw_session(settings) as session:
                await session.execute(
                    sql_text("DELETE FROM extraction_runs WHERE tenant_id = :tenant"),
                    {"tenant": str(tenant)},
                )
                await session.execute(
                    sql_text("DELETE FROM outbox WHERE tenant_id = :tenant"),
                    {"tenant": str(tenant)},
                )
                await session.execute(
                    sql_text("DELETE FROM inbox WHERE consumer = :consumer"),
                    {"consumer": settings.consumer_name},
                )

    asyncio.run(scenario())
