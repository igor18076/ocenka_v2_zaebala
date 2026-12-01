"""Контракты событий: минимальный валидатор JSON Schema + встроенные схемы.

Сервис не зависит от пакета ``jsonschema`` (нет в requirements), поэтому здесь
реализовано подмножество JSON Schema 2020-12, достаточное для конверта и
payload-схем ``contracts/events/*.schema.json``:

* ``type`` (строка или список), ``required``, ``properties``,
  ``additionalProperties: false``, ``items``, ``enum``, ``const``, ``pattern``,
  ``minimum``/``maximum``, ``minItems``/``maxItems``, ``minLength``/``maxLength``,
  ``format`` (uuid, date, date-time), ``$ref`` во внутренние ``$defs``.

Схемы продублированы здесь (контейнер сервиса не содержит каталог ``contracts``).
Соответствие файлу контракта проверяется тестом
``tests/test_contracts_parity.py``.
"""

from __future__ import annotations

import re
import uuid
from datetime import date, datetime, timezone
from typing import Any, Final

Uuid = {"type": "string", "format": "uuid"}
Decimal = {"type": "string", "pattern": r"^-?[0-9]+(\.[0-9]+)?$"}

PAYLOAD_SCHEMAS: Final[dict[str, dict[str, Any]]] = {
    "document.extract.requested.v1": {
        "type": "object",
        "additionalProperties": False,
        "required": ["document_id", "s3_bucket", "s3_key", "mime", "sha256"],
        "properties": {
            "document_id": Uuid,
            "s3_bucket": {"type": "string"},
            "s3_key": {"type": "string"},
            "mime": {"type": "string"},
            "sha256": {"type": "string", "pattern": "^[a-f0-9]{64}$"},
            "extract_schema": {"type": "object"},
        },
    },
    "document.extracted.v1": {
        "type": "object",
        "additionalProperties": False,
        "required": ["document_id", "status"],
        "properties": {
            "document_id": Uuid,
            "status": {"enum": ["extracted", "failed", "requires_review"]},
            "pages": {"type": "integer", "minimum": 0},
            "engine": {"enum": ["text_layer", "ocr", "llm"]},
            "text_key": {"type": "string"},
            "sha256": {"type": "string"},
            "facts": {
                "type": "array",
                "items": {
                    "type": "object",
                    "additionalProperties": False,
                    "required": ["field_key", "value_type"],
                    "properties": {
                        "field_key": {"type": "string"},
                        "value_type": {
                            "enum": ["string", "number", "money", "date", "bool", "enum"]
                        },
                        "value_text": {"type": "string"},
                        "value_num": Decimal,
                        "value_date": {"type": "string", "format": "date"},
                        "value_bool": {"type": "boolean"},
                        "unit": {"type": "string"},
                        "currency": {"type": "string"},
                        "confidence": {"type": "number", "minimum": 0, "maximum": 1},
                        "source_page": {"type": "integer"},
                        "source_fragment": {"type": "string"},
                    },
                },
            },
            "warnings": {"type": "array", "items": {"type": "string"}},
        },
    },
    "generation.requested.v1": {
        "type": "object",
        "additionalProperties": False,
        "required": ["draft_request_id", "template_code"],
        "properties": {
            "draft_request_id": Uuid,
            "template_code": {"type": "string"},
            "facts": {"type": "array", "items": {"type": "object"}},
            "calculation": {"type": "object"},
            "context": {"type": "object"},
            "allow_llm": {"type": "boolean"},
        },
    },
    "draft.generated.v1": {
        "type": "object",
        "additionalProperties": False,
        "required": ["draft_request_id", "status", "generator"],
        "properties": {
            "draft_request_id": Uuid,
            "status": {"enum": ["generated", "failed"]},
            "generator": {"enum": ["deterministic", "llm"]},
            "model_version": {"type": "string"},
            "sections": {"type": "array", "items": {"type": "object"}},
            "warnings": {"type": "array", "items": {"type": "string"}},
        },
    },
    "validation.requested.v1": {
        "type": "object",
        "additionalProperties": False,
        "required": ["validation_request_id", "draft", "calculation"],
        "properties": {
            "validation_request_id": Uuid,
            "draft": {"type": "object"},
            "calculation": {"type": "object"},
            "evidence_ids": {"type": "array", "items": Uuid},
            "template_code": {"type": "string"},
        },
    },
    "validation.completed.v1": {
        "type": "object",
        "additionalProperties": False,
        "required": ["validation_request_id", "status", "findings"],
        "properties": {
            "validation_request_id": Uuid,
            "status": {"enum": ["passed", "failed", "warnings"]},
            "findings": {
                "type": "array",
                "items": {
                    "type": "object",
                    "additionalProperties": False,
                    "required": ["code", "severity", "message"],
                    "properties": {
                        "code": {"type": "string"},
                        "severity": {"enum": ["error", "warning", "info"]},
                        "message": {"type": "string"},
                        "location": {"type": "string"},
                        "evidence_ids": {"type": "array", "items": Uuid},
                    },
                },
            },
            "rules_version": {"type": "string"},
        },
    },
    "job.failed.v1": {
        "type": "object",
        "additionalProperties": False,
        "required": ["job_id", "error_code", "error_detail"],
        "properties": {
            "job_id": Uuid,
            "failed_type": {"type": "string"},
            "error_code": {"type": "string"},
            "error_detail": {"type": "string", "maxLength": 2000},
            "retryable": {"type": "boolean"},
        },
    },
    "job.progress.v1": {
        "type": "object",
        "additionalProperties": False,
        "required": ["job_id", "percent"],
        "properties": {
            "job_id": Uuid,
            "percent": {"type": "integer", "minimum": 0, "maximum": 100},
            "message": {"type": "string"},
        },
    },
}

ENVELOPE_SCHEMA: Final[dict[str, Any]] = {
    "type": "object",
    "additionalProperties": False,
    "required": ["schema_version", "message_id", "type", "occurred_at", "payload"],
    "properties": {
        "schema_version": {"const": 1},
        "message_id": {"type": "string", "format": "uuid"},
        "type": {
            "type": "string",
            "pattern": r"^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*\.v1$",
        },
        "occurred_at": {"type": "string", "format": "date-time"},
        "tenant_id": {"type": "string", "format": "uuid"},
        "actor_id": {"type": "string", "format": "uuid"},
        "project_id": {"type": "string", "format": "uuid"},
        "project_revision": {"type": "integer", "minimum": 1},
        "job_id": {"type": "string", "format": "uuid"},
        "correlation_id": {"type": "string", "format": "uuid"},
        "causation_id": {"type": "string", "format": "uuid"},
        "idempotency_key": {"type": "string", "maxLength": 200},
        "payload": {"type": "object"},
    },
}

DEFS: Final[dict[str, Any]] = {"Uuid": Uuid, "Decimal": Decimal}


class ContractError(ValueError):
    """Нарушение контракта события."""

    def __init__(self, message: str, errors: list[str] | None = None) -> None:
        super().__init__(message)
        self.errors = errors or [message]


def _type_matches(instance: Any, expected: str) -> bool:
    if expected == "object":
        return isinstance(instance, dict)
    if expected == "array":
        return isinstance(instance, list)
    if expected == "string":
        return isinstance(instance, str)
    if expected == "integer":
        return isinstance(instance, int) and not isinstance(instance, bool)
    if expected == "number":
        return isinstance(instance, (int, float)) and not isinstance(instance, bool)
    if expected == "boolean":
        return isinstance(instance, bool)
    if expected == "null":
        return instance is None
    return False


def _validate_format(value: str, fmt: str, path: str, errors: list[str]) -> None:
    try:
        if fmt == "uuid":
            uuid.UUID(value)
        elif fmt == "date":
            date.fromisoformat(value)
        elif fmt == "date-time":
            datetime.fromisoformat(value.replace("Z", "+00:00"))
    except (ValueError, TypeError):
        errors.append(f"{path}: value {value!r} does not match format {fmt}")


def validate_instance(
    instance: Any,
    schema: dict[str, Any],
    *,
    path: str = "$",
    defs: dict[str, Any] | None = None,
) -> list[str]:
    """Возвращает список нарушений (пустой = валидно)."""
    errors: list[str] = []
    defs = defs or DEFS

    ref = schema.get("$ref")
    if isinstance(ref, str):
        name = ref.rsplit("/", 1)[-1]
        target = defs.get(name)
        if target is None:
            errors.append(f"{path}: unresolved $ref {ref}")
            return errors
        return validate_instance(instance, target, path=path, defs=defs)

    if "const" in schema and instance != schema["const"]:
        errors.append(f"{path}: must equal {schema['const']!r}")

    expected_type = schema.get("type")
    if expected_type is not None:
        types = expected_type if isinstance(expected_type, list) else [expected_type]
        if not any(_type_matches(instance, t) for t in types):
            errors.append(f"{path}: expected type {expected_type}, got {type(instance).__name__}")
            return errors

    if "enum" in schema and instance not in schema["enum"]:
        errors.append(f"{path}: value {instance!r} not in {schema['enum']}")

    if isinstance(instance, str):
        pattern = schema.get("pattern")
        if pattern and re.fullmatch(pattern, instance) is None:
            errors.append(f"{path}: value {instance!r} does not match pattern")
        min_len = schema.get("minLength")
        if min_len is not None and len(instance) < min_len:
            errors.append(f"{path}: shorter than minLength {min_len}")
        max_len = schema.get("maxLength")
        if max_len is not None and len(instance) > max_len:
            errors.append(f"{path}: longer than maxLength {max_len}")
        fmt = schema.get("format")
        if fmt:
            _validate_format(instance, fmt, path, errors)

    if isinstance(instance, (int, float)) and not isinstance(instance, bool):
        minimum = schema.get("minimum")
        if minimum is not None and instance < minimum:
            errors.append(f"{path}: less than minimum {minimum}")
        maximum = schema.get("maximum")
        if maximum is not None and instance > maximum:
            errors.append(f"{path}: greater than maximum {maximum}")

    if isinstance(instance, list):
        min_items = schema.get("minItems")
        if min_items is not None and len(instance) < min_items:
            errors.append(f"{path}: fewer than minItems {min_items}")
        max_items = schema.get("maxItems")
        if max_items is not None and len(instance) > max_items:
            errors.append(f"{path}: more than maxItems {max_items}")
        items = schema.get("items")
        if items:
            for index, item in enumerate(instance):
                errors.extend(
                    validate_instance(item, items, path=f"{path}[{index}]", defs=defs)
                )

    if isinstance(instance, dict):
        required = schema.get("required") or []
        for name in required:
            if name not in instance:
                errors.append(f"{path}: missing required property {name}")
        properties = schema.get("properties") or {}
        additional = schema.get("additionalProperties", True)
        for name, value in instance.items():
            if name in properties:
                errors.extend(
                    validate_instance(
                        value, properties[name], path=f"{path}.{name}", defs=defs
                    )
                )
            elif additional is False:
                errors.append(f"{path}: unexpected property {name}")
            elif isinstance(additional, dict):
                errors.extend(
                    validate_instance(value, additional, path=f"{path}.{name}", defs=defs)
                )
    return errors


def validate_payload(event_type: str, payload: dict[str, Any]) -> None:
    """Проверяет payload по схеме своего типа события."""
    schema = PAYLOAD_SCHEMAS.get(event_type)
    if schema is None:
        raise ContractError(f"unsupported event type: {event_type}")
    if not isinstance(payload, dict):
        raise ContractError("payload must be an object")
    errors = validate_instance(payload, schema, path="$.payload")
    if errors:
        raise ContractError(f"payload for {event_type} violates contract", errors)


def validate_envelope(envelope: dict[str, Any]) -> None:
    """Проверяет конверт и payload вложенного события."""
    if not isinstance(envelope, dict):
        raise ContractError("envelope must be an object")
    errors = validate_instance(envelope, ENVELOPE_SCHEMA, path="$")
    if errors:
        raise ContractError("envelope violates contract", errors)
    validate_payload(str(envelope["type"]), envelope["payload"])


def build_envelope(
    event_type: str,
    payload: dict[str, Any],
    *,
    tenant_id: str | uuid.UUID | None = None,
    actor_id: str | uuid.UUID | None = None,
    project_id: str | uuid.UUID | None = None,
    project_revision: int | None = None,
    job_id: str | uuid.UUID | None = None,
    correlation_id: str | uuid.UUID | None = None,
    causation_id: str | uuid.UUID | None = None,
    idempotency_key: str | None = None,
    message_id: str | uuid.UUID | None = None,
    occurred_at: datetime | None = None,
) -> dict[str, Any]:
    """Собирает и валидирует конверт события."""
    envelope: dict[str, Any] = {
        "schema_version": 1,
        "message_id": str(message_id or uuid.uuid4()),
        "type": event_type,
        "occurred_at": (occurred_at or datetime.now(tz=timezone.utc))
        .isoformat(timespec="milliseconds")
        .replace("+00:00", "Z"),
        "payload": payload,
    }
    optional = {
        "tenant_id": tenant_id,
        "actor_id": actor_id,
        "project_id": project_id,
        "project_revision": project_revision,
        "job_id": job_id,
        "correlation_id": correlation_id,
        "causation_id": causation_id,
        "idempotency_key": idempotency_key,
    }
    for key, value in optional.items():
        if value is None:
            continue
        envelope[key] = int(value) if key == "project_revision" else str(value)
    validate_envelope(envelope)
    return envelope


__all__ = [
    "DEFS",
    "ENVELOPE_SCHEMA",
    "PAYLOAD_SCHEMAS",
    "ContractError",
    "build_envelope",
    "validate_envelope",
    "validate_instance",
    "validate_payload",
]
