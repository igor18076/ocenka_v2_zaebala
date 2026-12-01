"""Конфигурация Report Service.

Правила (см. ``docs/architecture/SERVICE_CONVENTIONS.md``):

* все значения читаются только из env, секретов в коде нет;
* отсутствие обязательного секрета — ошибка старта (fail fast), а не тихая
  деградация;
* конфигурация неизменяема после создания.

Сервис поддерживает оба имени DSN, встречающихся в репозитории:
``DATABASE_URL`` (compose) и ``DB_URL`` (соглашения сервисов).
"""

from __future__ import annotations

import os
from dataclasses import dataclass
from typing import Mapping

SERVICE_NAME = "report"
DEFAULT_HTTP_PORT = 8086
# Системный scope (общие шаблоны) — фиксированный UUID, а не NULL.
SYSTEM_TENANT_ID = "00000000-0000-0000-0000-000000000000"
BUILTIN_TEMPLATE_CODE = "system.neutral"
BUILTIN_TEMPLATE_S3_KEY = "builtin:neutral"

_MIN_TOKEN_LENGTH = 8


class ConfigError(RuntimeError):
    """Некорректная или неполная конфигурация."""


def _first(env: Mapping[str, str], *names: str, default: str | None = None) -> str | None:
    for name in names:
        raw = env.get(name)
        if raw is not None and raw.strip() != "":
            return raw.strip()
    return default


def _as_bool(raw: str | None, *, default: bool) -> bool:
    if raw is None:
        return default
    value = raw.strip().lower()
    if value in {"1", "true", "yes", "on"}:
        return True
    if value in {"0", "false", "no", "off"}:
        return False
    raise ConfigError(f"ожидалось логическое значение, получено {raw!r}")


def _as_int(raw: str | None, *, default: int) -> int:
    if raw is None:
        return default
    try:
        return int(raw)
    except ValueError as exc:  # pragma: no cover - защита от опечаток в env
        raise ConfigError(f"ожидалось целое значение, получено {raw!r}") from exc


def _as_float(raw: str | None, *, default: float) -> float:
    if raw is None:
        return default
    try:
        return float(raw)
    except ValueError as exc:  # pragma: no cover
        raise ConfigError(f"ожидалось число, получено {raw!r}") from exc


@dataclass(frozen=True, slots=True)
class Settings:
    """Настройки сервиса. Значения по умолчанию — только безопасные/dev."""

    env: str = "dev"
    log_level: str = "info"
    http_port: int = DEFAULT_HTTP_PORT
    internal_service_token: str = ""
    database_url: str = ""
    rabbitmq_url: str = ""
    s3_endpoint: str = ""
    s3_region: str = "us-east-1"
    s3_access_key: str = ""
    s3_secret_key: str = ""
    s3_bucket: str = "ocenka-report"
    s3_use_ssl: bool = False
    s3_path_style: bool = True
    render_timeout_seconds: int = 120
    soffice_bin: str = ""
    consumer_enabled: bool = True
    outbox_relay_enabled: bool = True
    outbox_poll_seconds: float = 0.5
    consumer_prefetch: int = 4
    max_delivery_attempts: int = 5
    sql_pool_size: int = 5
    sql_pool_timeout_seconds: int = 10
    stale_render_seconds: int = 600
    max_request_bytes: int = 8 * 1024 * 1024
    s3_connect_timeout_seconds: int = 5
    s3_read_timeout_seconds: int = 30

    @property
    def is_dev(self) -> bool:
        return self.env.strip().lower() in {"dev", "local", "test"}

    @property
    def commands_enabled(self) -> bool:
        return self.consumer_enabled and bool(self.rabbitmq_url)

    def validate(self, *, require_database: bool = True, require_broker: bool = False) -> None:
        """Проверить обязательные значения. Ошибка — падение на старте."""

        if not self.internal_service_token:
            raise ConfigError(
                "INTERNAL_SERVICE_TOKEN обязателен: внутренние маршруты не могут быть без аутентификации"
            )
        if len(self.internal_service_token) < _MIN_TOKEN_LENGTH:
            raise ConfigError("INTERNAL_SERVICE_TOKEN слишком короткий")
        if require_database and not self.database_url:
            raise ConfigError("DATABASE_URL (или DB_URL) обязателен")
        if require_broker and not self.rabbitmq_url:
            raise ConfigError("RABBITMQ_URL обязателен при включённом потребителе команд")
        if self.consumer_enabled and not self.rabbitmq_url:
            raise ConfigError(
                "REPORT_CONSUMER_ENABLED=true требует RABBITMQ_URL; "
                "отключите потребитель явно (REPORT_CONSUMER_ENABLED=false)"
            )
        if not self.s3_bucket:
            raise ConfigError("S3_BUCKET_REPORT обязателен")
        if self.render_timeout_seconds <= 0 or self.render_timeout_seconds > 3600:
            raise ConfigError("REPORT_RENDER_TIMEOUT_SECONDS должен быть в диапазоне 1..3600")
        if self.max_request_bytes <= 0:
            raise ConfigError("REPORT_MAX_REQUEST_BYTES должен быть положительным")
        if self.consumer_prefetch <= 0:
            raise ConfigError("REPORT_CONSUMER_PREFETCH должен быть положительным")

    @classmethod
    def load(cls, env: Mapping[str, str] | None = None) -> "Settings":
        """Собрать настройки из окружения (без обращения к БД/сети)."""

        source: Mapping[str, str] = os.environ if env is None else env
        return cls(
            env=_first(source, "ENV", default="dev") or "dev",
            log_level=(_first(source, "LOG_LEVEL", default="info") or "info").lower(),
            http_port=_as_int(_first(source, "HTTP_PORT"), default=DEFAULT_HTTP_PORT),
            internal_service_token=_first(source, "INTERNAL_SERVICE_TOKEN", default="") or "",
            database_url=_first(source, "DATABASE_URL", "DB_URL", default="") or "",
            rabbitmq_url=_first(source, "RABBITMQ_URL", default="") or "",
            s3_endpoint=_first(source, "S3_ENDPOINT", default="") or "",
            s3_region=_first(source, "S3_REGION", default="us-east-1") or "us-east-1",
            s3_access_key=_first(source, "S3_ACCESS_KEY", default="") or "",
            s3_secret_key=_first(source, "S3_SECRET_KEY", default="") or "",
            s3_bucket=_first(source, "S3_BUCKET_REPORT", default="ocenka-report") or "ocenka-report",
            s3_use_ssl=_as_bool(_first(source, "S3_USE_SSL"), default=False),
            s3_path_style=_as_bool(_first(source, "S3_PATH_STYLE"), default=True),
            render_timeout_seconds=_as_int(
                _first(source, "REPORT_RENDER_TIMEOUT_SECONDS"), default=120
            ),
            soffice_bin=_first(source, "REPORT_SOFFICE_BIN", default="") or "",
            consumer_enabled=_as_bool(_first(source, "REPORT_CONSUMER_ENABLED"), default=True),
            outbox_relay_enabled=_as_bool(
                _first(source, "REPORT_OUTBOX_RELAY_ENABLED"), default=True
            ),
            outbox_poll_seconds=_as_float(
                _first(source, "REPORT_OUTBOX_POLL_SECONDS"), default=0.5
            ),
            consumer_prefetch=_as_int(_first(source, "REPORT_CONSUMER_PREFETCH"), default=4),
            max_delivery_attempts=_as_int(
                _first(source, "REPORT_MAX_DELIVERY_ATTEMPTS"), default=5
            ),
            sql_pool_size=_as_int(_first(source, "REPORT_SQL_POOL_SIZE"), default=5),
            sql_pool_timeout_seconds=_as_int(
                _first(source, "REPORT_SQL_POOL_TIMEOUT_SECONDS"), default=10
            ),
            stale_render_seconds=_as_int(
                _first(source, "REPORT_STALE_RENDER_SECONDS"), default=600
            ),
            max_request_bytes=_as_int(
                _first(source, "REPORT_MAX_REQUEST_BYTES"), default=8 * 1024 * 1024
            ),
        )


def system_tenant_id() -> str:
    """Строковое значение системного scope (для миграций и запросов)."""

    return SYSTEM_TENANT_ID
