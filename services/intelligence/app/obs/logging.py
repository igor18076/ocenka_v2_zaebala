"""JSON-логи с request_id.

Формат полей — по конвенции платформы: ``time``, ``level``, ``msg``, ``service``,
``request_id``. Содержимое документов, токены и персональные данные в логи не
попадают: логируем только идентификаторы, коды и счётчики.
"""

from __future__ import annotations

import contextvars
import json
import logging
import sys
from datetime import UTC, datetime
from typing import Any, Final

from app import SERVICE_NAME

SERVICE: Final = SERVICE_NAME

request_id_var: contextvars.ContextVar[str | None] = contextvars.ContextVar(
    "ocenka_request_id", default=None
)
tenant_id_var: contextvars.ContextVar[str | None] = contextvars.ContextVar(
    "ocenka_tenant_id", default=None
)

# Поля, которые нельзя писать в логи ни при каких условиях.
_FORBIDDEN_FIELDS: Final = frozenset(
    {
        "document_text",
        "text",
        "content",
        "body",
        "prompt",
        "api_key",
        "authorization",
        "password",
        "token",
        "secret",
        "raw_message",
    }
)

_RESERVED_ATTRS: Final = frozenset(
    {
        "args",
        "asctime",
        "created",
        "exc_info",
        "exc_text",
        "filename",
        "funcName",
        "levelname",
        "levelno",
        "lineno",
        "module",
        "msecs",
        "message",
        "msg",
        "name",
        "pathname",
        "process",
        "processName",
        "relativeCreated",
        "stack_info",
        "thread",
        "threadName",
    }
)


def current_request_id() -> str | None:
    return request_id_var.get()


def set_request_id(value: str | None) -> contextvars.Token[str | None]:
    return request_id_var.set(value)


def reset_request_id(token: contextvars.Token[str | None]) -> None:
    request_id_var.reset(token)


class JsonFormatter(logging.Formatter):
    """Минималистичный JSON-форматтер без чувствительных полей."""

    def __init__(self, service: str = SERVICE) -> None:
        super().__init__()
        self._service = service

    def format(self, record: logging.LogRecord) -> str:
        payload: dict[str, Any] = {
            "time": datetime.fromtimestamp(record.created, tz=UTC).isoformat(
                timespec="milliseconds"
            ),
            "level": record.levelname.lower(),
            "msg": record.getMessage(),
            "service": self._service,
            "logger": record.name,
        }
        request_id = request_id_var.get()
        if request_id:
            payload["request_id"] = request_id
        tenant_id = tenant_id_var.get()
        if tenant_id:
            payload["tenant_id"] = tenant_id

        for key, value in record.__dict__.items():
            if key in _RESERVED_ATTRS or key.startswith("_"):
                continue
            if key in _FORBIDDEN_FIELDS:
                payload[key] = "[redacted]"
                continue
            if isinstance(value, (str, int, float, bool)) or value is None:
                payload[key] = value
            elif isinstance(value, (list, tuple)) and all(
                isinstance(item, (str, int, float, bool)) for item in value
            ):
                payload[key] = list(value)

        if record.exc_info:
            payload["error"] = self.formatException(record.exc_info)

        return json.dumps(payload, ensure_ascii=False, separators=(",", ":"))


def configure_logging(level: str = "info") -> None:
    """Идемпотентная настройка корневого логгера."""
    root = logging.getLogger()
    numeric = getattr(logging, level.upper(), logging.INFO)
    root.setLevel(numeric)

    for handler in list(root.handlers):
        root.removeHandler(handler)

    handler = logging.StreamHandler(stream=sys.stdout)
    handler.setFormatter(JsonFormatter())
    handler.setLevel(numeric)
    root.addHandler(handler)

    # uvicorn не должен дублировать access-логи в собственном формате.
    for noisy in ("uvicorn", "uvicorn.error", "uvicorn.access", "aio_pika", "botocore"):
        logging.getLogger(noisy).handlers = []
        logging.getLogger(noisy).propagate = True
    logging.getLogger("botocore").setLevel(logging.WARNING)
    logging.getLogger("aiormq").setLevel(logging.WARNING)


def get_logger(name: str) -> logging.Logger:
    return logging.getLogger(name)


__all__ = [
    "JsonFormatter",
    "configure_logging",
    "current_request_id",
    "get_logger",
    "request_id_var",
    "reset_request_id",
    "set_request_id",
    "tenant_id_var",
]
