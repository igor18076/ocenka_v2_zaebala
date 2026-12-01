"""Точка входа FastAPI: lifespan, middleware, health/ready/metrics."""

from __future__ import annotations

import asyncio
import time
import uuid
from contextlib import asynccontextmanager
from typing import Any, AsyncIterator

from fastapi import FastAPI, Request
from fastapi.responses import JSONResponse, Response
from sqlalchemy.exc import SQLAlchemyError

from app import SERVICE_NAME, SERVICE_VERSION
from app.api import router
from app.broker.consumer import CommandConsumer
from app.broker.handlers import CommandHandlers
from app.broker.outbox import OutboxRelay
from app.broker.publisher import Broker
from app.config import Settings, StartupError, get_settings
from app.db.session import database_ready, dispose_engine
from app.obs import metrics
from app.obs.logging import (
    configure_logging,
    get_logger,
    reset_request_id,
    set_request_id,
)
from app.problem import install_problem_handlers, problem_response
from app.storage.s3 import S3Storage

log = get_logger(__name__)


@asynccontextmanager
async def lifespan(app: FastAPI) -> AsyncIterator[None]:
    settings: Settings = getattr(app.state, "settings", None) or get_settings()
    configure_logging(settings.log_level)
    try:
        settings.require_runtime()
    except StartupError as exc:
        log.critical("startup validation failed", extra={"reason": str(exc)})
        raise

    app.state.settings = settings
    app.state.storage = S3Storage(settings)
    app.state.broker = Broker(settings)
    app.state.handlers = CommandHandlers(storage=app.state.storage, settings=settings)
    app.state.consumer = CommandConsumer(
        broker=app.state.broker, handlers=app.state.handlers, settings=settings
    )
    app.state.relay = OutboxRelay(broker=app.state.broker, settings=settings)

    broker_started = False
    watchdog: asyncio.Task | None = None
    if settings.broker_enabled and settings.rabbitmq_url:
        broker_started = await app.state.broker.start()
        if broker_started:
            await app.state.relay.start()
            consumer_started = await app.state.consumer.start()
            if not consumer_started:
                log.error("consumer did not start; commands will not be processed")

            async def _consumer_watchdog() -> None:
                # Пересоздание RabbitMQ теряет очереди; потребитель обязан
                # восстановить топологию и подписку сам, без рестарта сервиса.
                while True:
                    await asyncio.sleep(10)
                    try:
                        await app.state.consumer.ensure_running()
                    except Exception as exc:  # noqa: BLE001 - внешняя система
                        log.warning("consumer watchdog failed", extra={"error_type": type(exc).__name__})

            watchdog = asyncio.create_task(_consumer_watchdog())
    else:
        log.warning("broker disabled or RABBITMQ_URL not set; consumer is off")

    log.info("intelligence service started", extra={**settings.masked(), "broker_started": broker_started})
    try:
        yield
    finally:
        log.info("intelligence service stopping")
        if watchdog is not None:
            watchdog.cancel()
            try:
                await watchdog
            except (asyncio.CancelledError, Exception):  # noqa: BLE001
                pass
        try:
            await app.state.consumer.stop()
        except Exception:  # noqa: BLE001
            log.warning("consumer stop failed")
        try:
            await app.state.relay.stop()
        except Exception:  # noqa: BLE001
            log.warning("outbox relay stop failed")
        try:
            await app.state.broker.close()
        except Exception:  # noqa: BLE001
            log.warning("broker close failed")
        await dispose_engine()
        log.info("intelligence service stopped")


def create_app(settings: Settings | None = None) -> FastAPI:
    app = FastAPI(
        title="Ocenka Intelligence Service",
        version=SERVICE_VERSION,
        description=(
            "Извлечение документов, база знаний с версиями, детерминированная "
            "генерация, валидация, реестр моделей. Внутренний API."
        ),
        openapi_url="/internal/openapi.json",
        docs_url=None,
        redoc_url=None,
        lifespan=lifespan,
    )

    app.include_router(router)
    install_problem_handlers(app)

    if settings is not None:
        # используются тестами: значения подставляются до запуска lifespan
        app.state.settings = settings

    @app.middleware("http")
    async def request_context(request: Request, call_next: Any) -> Response:
        request_id = request.headers.get("x-request-id") or str(uuid.uuid4())
        token = set_request_id(request_id)
        cfg: Settings = getattr(request.app.state, "settings", None) or get_settings()
        started = time.perf_counter()
        route_label = request.url.path
        try:
            declared_length = request.headers.get("content-length")
            if (
                declared_length
                and declared_length.isdigit()
                and int(declared_length) > cfg.max_request_bytes
            ):
                metrics.observe_request(request.method, route_label, 413, 0.0)
                reset_request_id(token)
                return problem_response(
                    status=413,
                    code="payload_too_large",
                    title="Payload Too Large",
                    detail=f"request body exceeds {cfg.max_request_bytes} bytes",
                )
            response = await call_next(request)
        except Exception:
            reset_request_id(token)
            raise

        duration = time.perf_counter() - started
        route = request.scope.get("route")
        if route is not None and getattr(route, "path", None):
            route_label = route.path
        metrics.observe_request(request.method, route_label, response.status_code, duration)
        response.headers["X-Request-Id"] = request_id
        log.info(
            "http request",
            extra={
                "method": request.method,
                "route": route_label,
                "status": response.status_code,
                "duration_ms": round(duration * 1000, 2),
            },
        )
        reset_request_id(token)
        return response

    @app.exception_handler(SQLAlchemyError)
    async def _handle_db_error(_: Request, exc: SQLAlchemyError) -> JSONResponse:
        log.error("database error", extra={"error_type": type(exc).__name__})
        return problem_response(
            status=503,
            code="database_unavailable",
            title="Service Unavailable",
            detail="database operation failed; see logs by trace_id",
        )

    @app.get("/healthz", tags=["ops"], summary="Живость процесса")
    async def healthz() -> dict[str, Any]:
        return {"status": "ok", "service": SERVICE_NAME, "version": SERVICE_VERSION}

    @app.get("/readyz", tags=["ops"], summary="Готовность: БД, брокер")
    async def readyz(request: Request) -> Response:
        cfg: Settings = getattr(request.app.state, "settings", None) or get_settings()
        checks: list[dict[str, Any]] = []

        db_ok, db_reason = await database_ready(cfg, timeout=2.0)
        checks.append({"name": "database", "ready": db_ok, "reason": db_reason})

        broker = getattr(request.app.state, "broker", None)
        broker_ok = bool(broker is not None and broker.healthy)
        broker_reason = None
        if not cfg.rabbitmq_url:
            broker_reason = "rabbitmq_url_not_configured"
        elif not cfg.broker_enabled:
            broker_reason = "broker_disabled"
        elif not broker_ok:
            broker_reason = getattr(broker, "last_error", None) if broker is not None else "broker_not_started"
        checks.append({"name": "broker", "ready": broker_ok, "reason": broker_reason})

        storage = getattr(request.app.state, "storage", None)
        if cfg.s3_endpoint:
            storage_ok = bool(storage is not None and await storage.ping())
            checks.append(
                {
                    "name": "object_storage",
                    "ready": storage_ok,
                    "reason": None if storage_ok else "s3_unavailable",
                }
            )

        ready = db_ok and broker_ok
        metrics.mark_ready(ready)
        status_code = 200 if ready else 503
        return JSONResponse(
            status_code=status_code,
            content={
                "status": "ready" if ready else "not_ready",
                "service": SERVICE_NAME,
                "version": SERVICE_VERSION,
                "checks": checks,
            },
        )

    @app.get("/metrics", tags=["ops"], summary="Метрики Prometheus")
    async def prometheus_metrics() -> Response:
        payload = metrics.metrics_payload()
        if payload is None:
            return JSONResponse(
                status_code=501,
                content={
                    "type": "https://ocenka.local/problems/metrics_unavailable",
                    "title": "Not Implemented",
                    "status": 501,
                    "code": "metrics_unavailable",
                    "detail": "prometheus_client is not installed in this runtime",
                },
                media_type="application/problem+json",
            )
        body, content_type = payload
        return Response(content=body, media_type=content_type)

    return app


app = create_app()


__all__ = ["app", "create_app", "lifespan"]
