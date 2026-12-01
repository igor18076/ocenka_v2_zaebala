"""Наблюдаемость: JSON-логи, request id, метрики Prometheus.

Логи — JSON в stdout с полями ``time``, ``level``, ``msg``, ``service``,
``request_id``. Содержимое документов, токены и ПДн в логи не попадают.
"""

from __future__ import annotations

import json
import logging
import sys
import time
import uuid
from contextvars import ContextVar
from datetime import datetime, timezone
from typing import Any

from fastapi import Request, Response
from prometheus_client import CONTENT_TYPE_LATEST, Counter, Histogram, generate_latest
from starlette.middleware.base import BaseHTTPMiddleware, RequestResponseEndpoint

from app.config import SERVICE_NAME

REQUEST_ID_HEADER = "X-Request-Id"
_request_id: ContextVar[str] = ContextVar("report_request_id", default="")

# --- метрики ----------------------------------------------------------------

RENDERS = Counter(
    "report_render_total",
    "Результаты рендеринга артефактов",
    ["format", "stage", "result"],
)
RENDER_SECONDS = Histogram(
    "report_render_duration_seconds",
    "Длительность рендеринга одного артефакта",
    ["format", "stage"],
    buckets=(0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0, 10.0, 30.0, 60.0, 120.0),
)
ARTIFACT_BYTES = Histogram(
    "report_artifact_bytes",
    "Размер сформированного артефакта в байтах",
    ["format"],
    buckets=(1024, 16 * 1024, 128 * 1024, 1024 * 1024, 8 * 1024 * 1024),
)
HTTP_REQUESTS = Counter(
    "report_http_requests_total",
    "HTTP-запросы к сервису",
    ["method", "route", "status"],
)
HTTP_SECONDS = Histogram(
    "report_http_request_duration_seconds",
    "Длительность HTTP-запроса",
    ["method", "route"],
    buckets=(0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0),
)
QUEUE_MESSAGES = Counter(
    "report_queue_messages_total",
    "Обработанные сообщения очереди",
    ["type", "result"],
)
OUTBOX_EVENTS = Counter(
    "report_outbox_events_total",
    "События outbox",
    ["result"],
)
SERVICE_ERRORS = Counter(
    "report_errors_total",
    "Прикладные ошибки по кодам",
    ["code"],
)


def current_request_id() -> str:
    """Текущий request id (или пустая строка вне запроса)."""

    return _request_id.get()


def set_request_id(value: str) -> None:
    _request_id.set(value)


class JsonFormatter(logging.Formatter):
    """Одна JSON-строка на запись журнала."""

    EXTRA_FIELDS = (
        "event",
        "report_id",
        "tenant_id",
        "project_id",
        "format",
        "stage",
        "duration_ms",
        "status_code",
        "error_code",
        "attempt",
        "job_id",
        "message_id",
        "routing_key",
    )

    def format(self, record: logging.LogRecord) -> str:
        payload: dict[str, Any] = {
            "time": datetime.now(timezone.utc).isoformat(timespec="milliseconds").replace("+00:00", "Z"),
            "level": record.levelname.lower(),
            "msg": record.getMessage(),
            "service": SERVICE_NAME,
            "logger": record.name,
        }
        request_id = _request_id.get()
        if request_id:
            payload["request_id"] = request_id
        for field in self.EXTRA_FIELDS:
            value = getattr(record, field, None)
            if value is not None:
                payload[field] = value
        if record.exc_info:
            # Только тип и последний кадр: без содержимого документов и секретов.
            payload["error"] = self.formatException(record.exc_info)[-2000:]
        return json.dumps(payload, ensure_ascii=False, default=str)


def configure_logging(level: str = "info") -> None:
    """Настроить JSON-логи для сервиса и uvicorn."""

    handler = logging.StreamHandler(stream=sys.stdout)
    handler.setFormatter(JsonFormatter())

    root = logging.getLogger()
    root.handlers = [handler]
    root.setLevel(level.upper())

    for name in ("uvicorn", "uvicorn.error", "uvicorn.access", "app"):
        logger = logging.getLogger(name)
        logger.handlers = [handler]
        logger.propagate = False
        logger.setLevel(level.upper())
    # Доступ логируется своим middleware в структурированном виде.
    logging.getLogger("uvicorn.access").disabled = True


def metrics_payload() -> tuple[bytes, str]:
    return generate_latest(), CONTENT_TYPE_LATEST


class RequestContextMiddleware(BaseHTTPMiddleware):
    """Request id + структурный лог доступа + метрики HTTP."""

    async def dispatch(self, request: Request, call_next: RequestResponseEndpoint) -> Response:
        incoming = request.headers.get(REQUEST_ID_HEADER, "").strip()
        request_id = incoming if incoming and len(incoming) <= 128 else str(uuid.uuid4())
        token = _request_id.set(request_id)
        started = time.perf_counter()
        status_code = 500
        try:
            response = await call_next(request)
            status_code = response.status_code
            response.headers[REQUEST_ID_HEADER] = request_id
            return response
        finally:
            duration_ms = round((time.perf_counter() - started) * 1000, 2)
            route = request.scope.get("route")
            route_path = getattr(route, "path", request.url.path)
            HTTP_REQUESTS.labels(request.method, route_path, str(status_code)).inc()
            HTTP_SECONDS.labels(request.method, route_path).observe(duration_ms / 1000)
            logging.getLogger("app.access").info(
                "request",
                extra={
                    "event": "http_request",
                    "status_code": status_code,
                    "duration_ms": duration_ms,
                },
            )
            _request_id.reset(token)
