"""Внутренняя аутентификация: служебный токен + контекст core.

Соглашения платформы: ``Authorization: Bearer $INTERNAL_SERVICE_TOKEN`` и
заголовки ``X-Actor-Id``, ``X-Tenant-Id``, ``X-Roles``, ``X-Permissions``,
``X-Request-Id``, ``X-Caller-Service``. ``X-Tenant-Id`` из интернета не
принимается никогда — сервис опубликован только во внутренней сети, а
доверенным источником tenant-контекста является core.
"""

from __future__ import annotations

import hmac
import uuid
from dataclasses import dataclass, field
from typing import Final

from fastapi import Request

from app.config import Settings, get_settings
from app.obs.logging import get_logger, tenant_id_var
from app.problem import bad_request, forbidden, unauthorized

log = get_logger(__name__)

# Права, которые проверяет сервис (см. SERVICE_CONVENTIONS.md §4).
PERM_DOCUMENT_WRITE: Final = "document.write"
PERM_DRAFT_WRITE: Final = "draft.write"
PERM_VALIDATION_RUN: Final = "validation.run"
PERM_KNOWLEDGE_MANAGE: Final = "knowledge.manage"
PERM_PLATFORM_ADMIN: Final = "platform.admin"

MAX_HEADER_LEN: Final = 4096
SYSTEM_SCOPE_ROLES: Final = frozenset({"platform_admin"})


@dataclass(frozen=True, slots=True)
class Principal:
    """Проверенный контекст исполнителя внутреннего вызова."""

    tenant_id: uuid.UUID
    actor_id: uuid.UUID | None = None
    roles: tuple[str, ...] = ()
    permissions: tuple[str, ...] = ()
    request_id: str | None = None
    caller: str | None = None
    raw_tenant: str | None = None
    cache: dict[str, object] = field(default_factory=dict, repr=False, compare=False)

    def has(self, permission: str) -> bool:
        return permission in self.permissions or "*" in self.permissions

    def has_role(self, role: str) -> bool:
        return role in self.roles

    @property
    def can_write_system_scope(self) -> bool:
        return bool(SYSTEM_SCOPE_ROLES.intersection(self.roles)) or self.has(
            PERM_PLATFORM_ADMIN
        )

    def require(self, permission: str) -> None:
        if not self.has(permission):
            raise forbidden(
                "permission_denied",
                f"permission denied: {permission}",
            )


def _split_csv(raw: str | None) -> tuple[str, ...]:
    if not raw:
        return ()
    return tuple(part.strip() for part in raw.split(",") if part.strip())


def _parse_uuid(raw: str, field_name: str) -> uuid.UUID:
    if len(raw) > MAX_HEADER_LEN:
        raise bad_request("header_too_long", f"{field_name} is too long")
    try:
        return uuid.UUID(raw)
    except (ValueError, AttributeError, TypeError) as exc:
        raise bad_request(
            "invalid_header",
            f"{field_name} must be a UUID",
            field_errors=[
                {"field": field_name, "code": "invalid_uuid", "message": "must be a UUID"}
            ],
        ) from exc


def authenticate(request: Request, settings: Settings | None = None) -> Principal:
    """Проверяет служебный токен и разбирает контекст исполнителя.

    Вызывается как зависимость FastAPI; исключения конвертируются в Problem.
    """
    cfg = settings or get_settings()

    header = request.headers.get("authorization") or ""
    if not header.lower().startswith("bearer "):
        raise unauthorized("missing_service_token", "service token required")
    presented = header[7:].strip()
    if not presented:
        raise unauthorized("missing_service_token", "service token required")
    if not hmac.compare_digest(presented, cfg.internal_service_token):
        log.warning("internal token rejected", extra={"caller": request.headers.get("x-caller-service")})
        raise unauthorized("invalid_service_token", "invalid service token")

    raw_tenant = request.headers.get("x-tenant-id")
    if not raw_tenant:
        raise forbidden("tenant_required", "X-Tenant-Id is required")
    tenant_id = _parse_uuid(raw_tenant, "X-Tenant-Id")

    raw_actor = request.headers.get("x-actor-id")
    actor_id = _parse_uuid(raw_actor, "X-Actor-Id") if raw_actor else None

    principal = Principal(
        tenant_id=tenant_id,
        actor_id=actor_id,
        roles=_split_csv(request.headers.get("x-roles")),
        permissions=_split_csv(request.headers.get("x-permissions")),
        request_id=request.headers.get("x-request-id"),
        caller=request.headers.get("x-caller-service"),
        raw_tenant=raw_tenant,
    )
    tenant_id_var.set(str(tenant_id))
    return principal


async def principal_dependency(request: Request) -> Principal:
    """FastAPI-зависимость: контекст исполнителя для /internal/v1."""
    return authenticate(request)


__all__ = [
    "PERM_DOCUMENT_WRITE",
    "PERM_DRAFT_WRITE",
    "PERM_KNOWLEDGE_MANAGE",
    "PERM_PLATFORM_ADMIN",
    "PERM_VALIDATION_RUN",
    "Principal",
    "authenticate",
    "principal_dependency",
]
