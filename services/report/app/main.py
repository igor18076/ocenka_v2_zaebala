"""Сборка ASGI-приложения Report Service.

* ``/healthz`` — живость процесса;
* ``/readyz`` — готовность: PostgreSQL, S3, LibreOffice (и брокер при включённом
  потребителе);
* ``/metrics`` — Prometheus (только внутренняя сеть);
* graceful shutdown: потребитель и relay останавливаются, соединения закрываются.
"""

from __future__ import annotations

import asyncio
import logging
from collections.abc import Callable
from contextlib import asynccontextmanager

from fastapi import FastAPI
from fastapi.responses import JSONResponse, Response

from app import __version__
from app.api import router as internal_router
from app.auth import Authenticator
from app.config import SERVICE_NAME, Settings
from app.db import make_engine, make_session_factory, ping
from app.events import CommandConsumer, OutboxRelay
from app.limits import BodyLimitMiddleware
from app.observability import RequestContextMiddleware, configure_logging, metrics_payload
from app.problem import install_problem_handlers
from app.rendering.pdf import PdfConverter
from app.repository import SqlRepository
from app.service import ReportService
from app.storage import S3Storage

logger = logging.getLogger("app.main")

HealthCheck = tuple[str, Callable[[], tuple[bool, str]]]


def create_app(
    settings: Settings | None = None,
    *,
    service: ReportService | None = None,
    health_checks: list[HealthCheck] | None = None,
) -> FastAPI:
    """Создать приложение.

    ``service``/``health_checks`` позволяют подменить инфраструктуру в тестах:
    БД, S3 и брокер тогда не инициализируются.
    """

    resolved = settings or Settings.load()
    configure_logging(resolved.log_level)

    @asynccontextmanager
    async def lifespan(application: FastAPI):
        # uvicorn настраивает свои логи после импорта приложения, поэтому
        # JSON-логи включаются ещё раз на старте lifespan.
        configure_logging(resolved.log_level)
        if service is not None:
            application.state.service = service
            application.state.health_checks = list(health_checks or [])
            yield
            return

        resolved.validate(require_database=True)
        engine = make_engine(resolved)
        session_factory = make_session_factory(engine)
        repository = SqlRepository(session_factory)
        storage = S3Storage(resolved)
        converter = PdfConverter(
            soffice_bin=resolved.soffice_bin,
            timeout_seconds=resolved.render_timeout_seconds,
        )
        report_service = ReportService(
            repository=repository,
            storage=storage,
            converter=converter,
            settings=resolved,
        )
        application.state.service = report_service
        application.state.repository = repository
        application.state.engine = engine
        application.state.health_checks = (
            list(health_checks)
            if health_checks is not None
            else [
                ("database", lambda: ping(engine)),
                ("storage", storage.healthcheck),
                ("renderer", converter.available),
            ]
        )

        tasks: list[asyncio.Task] = []
        consumer: CommandConsumer | None = None
        relay: OutboxRelay | None = None
        try:
            if resolved.commands_enabled:
                consumer = CommandConsumer(resolved, report_service)
                tasks.append(asyncio.create_task(consumer.run(), name="report-consumer"))
            if resolved.outbox_relay_enabled and resolved.rabbitmq_url:
                relay = OutboxRelay(repository, resolved)
                tasks.append(asyncio.create_task(relay.run(), name="report-outbox-relay"))
            application.state.consumer = consumer
            application.state.relay = relay
            logger.info(
                "report service started",
                extra={"event": "service_start"},
            )
            yield
        finally:
            if consumer is not None:
                try:
                    await consumer.stop()
                except Exception:  # pragma: no cover
                    logger.debug("consumer stop failed", exc_info=True)
            if relay is not None:
                relay.stop()
            for task in tasks:
                task.cancel()
            if tasks:
                await asyncio.gather(*tasks, return_exceptions=True)
            engine.dispose()
            logger.info("report service stopped", extra={"event": "service_stop"})

    app = FastAPI(
        title="Ocenka Report Service",
        version=__version__,
        description="Шаблоны, DOCX/PDF/XLSX, метаданные артефактов отчёта об оценке.",
        docs_url=None,
        redoc_url=None,
        openapi_url=None,
        lifespan=lifespan,
    )
    app.state.settings = resolved
    app.state.authenticator = Authenticator(resolved)
    app.state.service = service
    app.state.health_checks = list(health_checks or [])

    app.add_middleware(BodyLimitMiddleware, max_bytes=resolved.max_request_bytes)
    app.add_middleware(RequestContextMiddleware)
    install_problem_handlers(app)
    app.include_router(internal_router)

    @app.get("/healthz", tags=["ops"], summary="Живость процесса")
    def healthz() -> dict[str, str]:
        return {"status": "ok", "service": SERVICE_NAME, "version": __version__}

    @app.get("/readyz", tags=["ops"], summary="Готовность: БД, S3, конвертер")
    async def readyz() -> JSONResponse:
        checks = []
        healthy = True
        for name, check in getattr(app.state, "health_checks", []):
            try:
                passed, detail = await asyncio.to_thread(check)
            except Exception as exc:  # pragma: no cover - защита от падения проверки
                passed, detail = False, exc.__class__.__name__
            healthy = healthy and passed
            checks.append({"name": name, "ok": passed, "detail": str(detail)[:200]})
        return JSONResponse(
            status_code=200 if healthy else 503,
            content={
                "status": "ready" if healthy else "not_ready",
                "service": SERVICE_NAME,
                "checks": checks,
            },
        )

    @app.get("/metrics", tags=["ops"], include_in_schema=False)
    def metrics() -> Response:
        body, content_type = metrics_payload()
        return Response(content=body, media_type=content_type)

    return app


app = create_app()
