"""Межсервисная аутентификация внутренних маршрутов ``/internal/v1``.

Модель доверия (``SERVICE_CONVENTIONS.md`` §4): core проверяет пользовательскую
сессию и передаёт внутренним сервисам подписанный служебный токен и контекст:
``X-Actor-Id``, ``X-Tenant-Id``, ``X-Roles``, ``X-Permissions``,
``X-Request-Id``, ``X-Caller-Service``. ``X-Tenant-Id`` из интернета не
принимается: наружу опубликован только core/Caddy.
"""

from __future__ import annotations

import hmac
import uuid
from dataclasses import dataclass, field

from fastapi import Request

from app.config import Settings
from app.observability import REQUEST_ID_HEADER, current_request_id
from app.problem import ProblemError, forbidden, unauthorized

TENANT_HEADER = "X-Tenant-Id"
ACTOR_HEADER = "X-Actor-Id"
ROLES_HEADER = "X-Roles"
PERMISSIONS_HEADER = "X-Permissions"
CALLER_HEADER = "X-Caller-Service"


@dataclass(frozen=True, slots=True)
class Principal:
    """Проверенный контекст внутреннего вызова."""

    tenant_id: uuid.UUID | None
    actor_id: uuid.UUID | None
    permissions: tuple[str, ...] = field(default_factory=tuple)
    roles: tuple[str, ...] = field(default_factory=tuple)
    request_id: str = ""
    caller: str | None = None

    def has(self, permission: str) -> bool:
        return permission in self.permissions or "*" in self.permissions


class Authenticator:
    """Проверка служебного Bearer-токена и разбор заголовков контекста."""

    def __init__(self, settings: Settings) -> None:
        self._token = settings.internal_service_token

    def authenticate(self, request: Request) -> Principal:
        header = request.headers.get("Authorization", "")
        if not header.startswith("Bearer "):
            raise unauthorized("missing_service_token", "требуется заголовок Authorization: Bearer")
        presented = header[len("Bearer ") :].strip()
        if not presented or not hmac.compare_digest(presented, self._token):
            raise unauthorized("invalid_service_token", "служебный токен неверен")

        tenant_id = _uuid_header(request, TENANT_HEADER, allow_empty=True)
        actor_id = _uuid_header(request, ACTOR_HEADER, allow_empty=True)
        request_id = request.headers.get(REQUEST_ID_HEADER, "").strip() or current_request_id()
        return Principal(
            tenant_id=tenant_id,
            actor_id=actor_id,
            permissions=_csv_header(request, PERMISSIONS_HEADER),
            roles=_csv_header(request, ROLES_HEADER),
            request_id=request_id,
            caller=(request.headers.get(CALLER_HEADER) or "").strip() or None,
        )


def _uuid_header(request: Request, name: str, *, allow_empty: bool) -> uuid.UUID | None:
    raw = (request.headers.get(name) or "").strip()
    if not raw:
        if allow_empty:
            return None
        raise ProblemError(400, "invalid_context", "Некорректный контекст", f"{name} обязателен")
    try:
        return uuid.UUID(raw)
    except ValueError as exc:
        raise ProblemError(
            400, "invalid_context", "Некорректный контекст", f"{name} должен быть UUID"
        ) from exc


def _csv_header(request: Request, name: str) -> tuple[str, ...]:
    raw = request.headers.get(name, "")
    return tuple(part.strip() for part in raw.split(",") if part.strip())


def require_tenant(principal: Principal) -> uuid.UUID:
    if principal.tenant_id is None:
        raise forbidden("tenant_required", "tenant-контекст обязателен для операции с отчётом")
    return principal.tenant_id


def require_permission(principal: Principal, permission: str) -> None:
    if not principal.has(permission):
        raise forbidden("permission_denied", f"нет разрешения {permission}")
