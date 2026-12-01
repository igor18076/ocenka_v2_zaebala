"""Имена обменников, очередей и типов событий Intelligence Service.

Соглашения платформы: ``ocenka.events`` (topic) — доменные события,
``ocenka.commands`` (direct) — команды, ``ocenka.dlx`` — мёртвые письма.
Очередь сервиса — ``intelligence.commands`` + ``.retry`` + ``.dlq``.
"""

from __future__ import annotations

from typing import Final

EVENTS_EXCHANGE: Final = "ocenka.events"
COMMANDS_EXCHANGE: Final = "ocenka.commands"
DLX_EXCHANGE: Final = "ocenka.dlx"

DEFAULT_QUEUE: Final = "intelligence.commands"

TYPE_EXTRACT_REQUESTED: Final = "document.extract.requested.v1"
TYPE_DOCUMENT_EXTRACTED: Final = "document.extracted.v1"
TYPE_GENERATION_REQUESTED: Final = "generation.requested.v1"
TYPE_DRAFT_GENERATED: Final = "draft.generated.v1"
TYPE_VALIDATION_REQUESTED: Final = "validation.requested.v1"
TYPE_VALIDATION_COMPLETED: Final = "validation.completed.v1"
TYPE_JOB_FAILED: Final = "job.failed.v1"
TYPE_JOB_PROGRESS: Final = "job.progress.v1"

COMMAND_TYPES: Final = (
    TYPE_EXTRACT_REQUESTED,
    TYPE_GENERATION_REQUESTED,
    TYPE_VALIDATION_REQUESTED,
)

RESULT_FOR_COMMAND: Final = {
    TYPE_EXTRACT_REQUESTED: TYPE_DOCUMENT_EXTRACTED,
    TYPE_GENERATION_REQUESTED: TYPE_DRAFT_GENERATED,
    TYPE_VALIDATION_REQUESTED: TYPE_VALIDATION_COMPLETED,
}


def queue_specs(queue: str) -> dict[str, object]:
    """Описание объявлений очередей (durable, DLQ, retry с TTL)."""
    return {
        "queue": queue,
        "retry": f"{queue}.retry",
        "dlq": f"{queue}.dlq",
        "bindings": list(COMMAND_TYPES),
        "exchange": COMMANDS_EXCHANGE,
    }


__all__ = [
    "COMMANDS_EXCHANGE",
    "COMMAND_TYPES",
    "DEFAULT_QUEUE",
    "DLX_EXCHANGE",
    "EVENTS_EXCHANGE",
    "RESULT_FOR_COMMAND",
    "TYPE_DOCUMENT_EXTRACTED",
    "TYPE_DRAFT_GENERATED",
    "TYPE_EXTRACT_REQUESTED",
    "TYPE_GENERATION_REQUESTED",
    "TYPE_JOB_FAILED",
    "TYPE_JOB_PROGRESS",
    "TYPE_VALIDATION_COMPLETED",
    "TYPE_VALIDATION_REQUESTED",
    "queue_specs",
]
