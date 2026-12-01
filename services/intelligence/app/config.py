"""Конфигурация сервиса: только переменные окружения, без секретов в коде.

Соглашения платформы (``docs/architecture/SERVICE_CONVENTIONS.md``):
отсутствие обязательного секрета — падение на старте, а не «тихий» дефолт.
"""

from __future__ import annotations

import os
from decimal import Decimal
from functools import lru_cache
from typing import Final

from pydantic import Field, field_validator
from pydantic_settings import BaseSettings, SettingsConfigDict

# Системный (общий) tenant scope зафиксирован конвенцией платформы.
SYSTEM_TENANT_ID: Final = "00000000-0000-0000-0000-000000000000"

DEFAULT_HTTP_PORT: Final = 8085


class StartupError(RuntimeError):
    """Обязательная настройка отсутствует или некорректна."""


class Settings(BaseSettings):
    """Настройки из окружения (compose.yaml -> services/intelligence)."""

    model_config = SettingsConfigDict(
        extra="ignore",
        case_sensitive=False,
        env_file=None,  # не читаем чужой .env из репозитория
    )

    # --- общее ---
    env: str = "dev"
    log_level: str = "info"
    http_port: int = DEFAULT_HTTP_PORT
    http_host: str = "0.0.0.0"
    max_request_bytes: int = 8 * 1024 * 1024
    request_timeout_seconds: float = 30.0

    # --- PostgreSQL ---
    database_url: str = ""
    migrate_db_url: str | None = None
    db_pool_size: int = 5
    db_max_overflow: int = 5
    db_pool_timeout_seconds: float = 5.0
    db_statement_timeout_ms: int = 15_000
    db_connect_timeout_seconds: float = 5.0

    # --- межсервисная аутентификация ---
    internal_service_token: str = ""

    # --- RabbitMQ ---
    rabbitmq_url: str = ""
    broker_enabled: bool = True
    broker_prefetch: int = 4
    broker_max_tries: int = 5
    broker_retry_ttl_ms: int = 30_000
    consumer_queue: str = "intelligence.commands"
    consumer_name: str = "intelligence"
    outbox_poll_interval_seconds: float = 1.0
    outbox_batch_size: int = 20
    outbox_max_attempts: int = 20

    # --- S3 / MinIO ---
    s3_endpoint: str = ""
    s3_region: str = "us-east-1"
    s3_access_key: str = ""
    s3_secret_key: str = ""
    s3_use_ssl: bool = False
    s3_bucket_intelligence: str = "ocenka-intelligence"
    s3_bucket_core: str = "ocenka-core"
    s3_connect_timeout_seconds: float = 5.0
    s3_read_timeout_seconds: float = 20.0
    s3_max_attempts: int = 2
    # allowlist бакетов, из которых сервису разрешено читать исходники
    s3_read_buckets: str = ""

    # --- извлечение документов ---
    max_extract_bytes: int = 25 * 1024 * 1024
    max_pdf_pages: int = 500
    max_xlsx_rows: int = 20_000
    max_xlsx_sheets: int = 50
    max_fragments: int = 20_000
    ocr_enabled: bool = False
    ocr_languages: str = "rus+eng"
    ocr_timeout_seconds: float = 60.0

    # --- база знаний / RAG ---
    knowledge_chunk_max_chars: int = 1_200
    knowledge_chunk_overlap_chars: int = 150
    knowledge_min_score: float = 0.02
    knowledge_default_limit: int = 10
    knowledge_max_limit: int = 50
    embeddings_enabled: bool = False

    # --- генерация ---
    llm_enabled: bool = False
    llm_provider: str = ""
    llm_api_key: str = ""
    llm_model: str = ""
    llm_base_url: str = ""
    llm_timeout_seconds: float = 20.0
    llm_max_output_tokens: int = 1_200
    llm_max_input_chars: int = 20_000
    llm_max_retries: int = 0

    # --- валидация ---
    validation_number_rtol: float = 0.005
    validation_number_atol: float = 1.0
    validation_rules_version: str = "rules-v1"

    # --- направления / границы ---
    max_rules_per_evaluation: int = 200
    max_sections_per_draft: int = 50

    @field_validator("log_level")
    @classmethod
    def _check_log_level(cls, value: str) -> str:
        normalized = value.strip().lower()
        allowed = {"debug", "info", "warning", "error", "critical"}
        if normalized not in allowed:
            raise ValueError(f"LOG_LEVEL must be one of {sorted(allowed)}")
        return normalized

    # ---------------------------------------------------------------- helpers
    @property
    def llm_configured(self) -> bool:
        """LLM реально доступна: флаг + ключ + модель + endpoint."""
        return bool(
            self.llm_enabled
            and self.llm_api_key
            and self.llm_model
            and self.llm_base_url
        )

    @property
    def llm_availability_reason(self) -> str | None:
        """Причина, по которой LLM не используется (None, если доступна)."""
        if not self.llm_enabled:
            return "llm_disabled"
        missing = [
            name
            for name, value in (
                ("LLM_API_KEY", self.llm_api_key),
                ("LLM_MODEL", self.llm_model),
                ("LLM_BASE_URL", self.llm_base_url),
            )
            if not value
        ]
        if missing:
            return "llm_not_configured"
        return None

    @property
    def allowed_read_buckets(self) -> frozenset[str]:
        buckets = {self.s3_bucket_intelligence, self.s3_bucket_core}
        buckets.update(
            part.strip() for part in self.s3_read_buckets.split(",") if part.strip()
        )
        return frozenset(buckets)

    @property
    def validation_number_rtol_decimal(self) -> Decimal:
        return Decimal(str(self.validation_number_rtol))

    @property
    def validation_number_atol_decimal(self) -> Decimal:
        return Decimal(str(self.validation_number_atol))

    def require_runtime(self) -> None:
        """Проверки, без которых сервис не имеет права стартовать."""
        if not self.internal_service_token:
            raise StartupError("INTERNAL_SERVICE_TOKEN is required")
        if len(self.internal_service_token) < 16:
            raise StartupError("INTERNAL_SERVICE_TOKEN must be at least 16 characters")
        if self.env != "test" and not self.database_url:
            raise StartupError("DATABASE_URL is required")

    def masked(self) -> dict[str, object]:
        """Безопасное представление настроек для логов (без секретов)."""
        return {
            "env": self.env,
            "http_port": self.http_port,
            "database_url_set": bool(self.database_url),
            "rabbitmq_url_set": bool(self.rabbitmq_url),
            "broker_enabled": self.broker_enabled,
            "s3_endpoint": self.s3_endpoint,
            "s3_bucket_intelligence": self.s3_bucket_intelligence,
            "ocr_enabled": self.ocr_enabled,
            "llm_enabled": self.llm_enabled,
            "llm_configured": self.llm_configured,
            "embeddings_enabled": self.embeddings_enabled,
        }


@lru_cache(maxsize=1)
def get_settings() -> Settings:
    """Кэшированные настройки процесса."""
    return Settings()


def reset_settings_cache() -> None:
    """Сброс кэша (используется в тестах и после чтения секретов)."""
    get_settings.cache_clear()


def env_flag(name: str, default: bool = False) -> bool:
    """Разбор булевого флага окружения в стиле платформы."""
    raw = os.environ.get(name)
    if raw is None:
        return default
    return raw.strip().lower() in {"1", "true", "yes", "on"}


def api_prefix() -> str:
    return "/internal/v1"


__all__ = [
    "DEFAULT_HTTP_PORT",
    "SYSTEM_TENANT_ID",
    "Settings",
    "StartupError",
    "api_prefix",
    "env_flag",
    "get_settings",
    "reset_settings_cache",
]
