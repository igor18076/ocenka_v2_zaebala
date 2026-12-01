"""Метрики Prometheus с честной деградацией.

Если ``prometheus_client`` не установлен (например, в ограниченной среде),
сервис продолжает работать, а ``/metrics`` отвечает 501 с кодом
``metrics_unavailable``. Молчаливая подмена метрик пустым набором запрещена.
"""

from __future__ import annotations

from typing import Any, Final

from app.obs.logging import get_logger

log = get_logger(__name__)

try:  # pragma: no cover - зависит от окружения
    from prometheus_client import (
        CONTENT_TYPE_LATEST,
        CollectorRegistry,
        Counter,
        Gauge,
        Histogram,
        generate_latest,
    )

    PROMETHEUS_AVAILABLE = True
except Exception:  # noqa: BLE001 - отсутствие пакета не должно ронять сервис
    PROMETHEUS_AVAILABLE = False
    CONTENT_TYPE_LATEST = "text/plain; version=0.0.4; charset=utf-8"


class _Noop:
    """Заглушка метрики: методы есть, состояния нет."""

    def labels(self, *_args: Any, **_kwargs: Any) -> "_Noop":
        return self

    def inc(self, *_args: Any, **_kwargs: Any) -> None:
        return None

    def observe(self, *_args: Any, **_kwargs: Any) -> None:
        return None

    def set(self, *_args: Any, **_kwargs: Any) -> None:
        return None


if PROMETHEUS_AVAILABLE:  # pragma: no cover - в тестах пакета может не быть
    REGISTRY = CollectorRegistry(auto_describe=True)
    HTTP_REQUESTS = Counter(
        "intelligence_http_requests_total",
        "HTTP-запросы внутреннего API",
        ("method", "route", "status"),
        registry=REGISTRY,
    )
    HTTP_DURATION = Histogram(
        "intelligence_http_request_duration_seconds",
        "Длительность HTTP-запросов",
        ("method", "route"),
        registry=REGISTRY,
        buckets=(0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0, 10.0, 30.0),
    )
    EXTRACTIONS = Counter(
        "intelligence_extractions_total",
        "Извлечения документов по статусу",
        ("status", "engine"),
        registry=REGISTRY,
    )
    GENERATIONS = Counter(
        "intelligence_generations_total",
        "Генерации черновиков",
        ("generator", "status"),
        registry=REGISTRY,
    )
    VALIDATIONS = Counter(
        "intelligence_validations_total",
        "Проверки черновиков",
        ("status",),
        registry=REGISTRY,
    )
    RETRIEVALS = Counter(
        "intelligence_retrievals_total",
        "RAG-ретривы",
        ("result", "mode"),
        registry=REGISTRY,
    )
    CONSUMER_MESSAGES = Counter(
        "intelligence_consumer_messages_total",
        "Обработанные сообщения брокера",
        ("type", "result"),
        registry=REGISTRY,
    )
    OUTBOX_PUBLISHED = Counter(
        "intelligence_outbox_published_total",
        "Опубликованные события outbox",
        ("type", "result"),
        registry=REGISTRY,
    )
    READY = Gauge(
        "intelligence_ready",
        "Готовность сервиса (1/0)",
        registry=REGISTRY,
    )
else:  # pragma: no cover
    REGISTRY = None
    HTTP_REQUESTS = HTTP_DURATION = _Noop()
    EXTRACTIONS = GENERATIONS = VALIDATIONS = _Noop()
    RETRIEVALS = CONSUMER_MESSAGES = OUTBOX_PUBLISHED = _Noop()
    READY = _Noop()


def observe_request(method: str, route: str, status: int, duration: float) -> None:
    HTTP_REQUESTS.labels(method=method, route=route, status=str(status)).inc()
    HTTP_DURATION.labels(method=method, route=route).observe(duration)


def metrics_payload() -> tuple[bytes, str] | None:
    """Тело и content-type метрик либо ``None``, если пакет недоступен."""
    if not PROMETHEUS_AVAILABLE or REGISTRY is None:  # pragma: no cover
        return None
    return generate_latest(REGISTRY), CONTENT_TYPE_LATEST


def mark_ready(value: bool) -> None:
    READY.set(1 if value else 0)


def prometheus_available() -> bool:
    return PROMETHEUS_AVAILABLE


__all__ = [
    "CONSUMER_MESSAGES",
    "EXTRACTIONS",
    "GENERATIONS",
    "OUTBOX_PUBLISHED",
    "PROMETHEUS_AVAILABLE",
    "RETRIEVALS",
    "VALIDATIONS",
    "mark_ready",
    "metrics_payload",
    "observe_request",
    "prometheus_available",
]
