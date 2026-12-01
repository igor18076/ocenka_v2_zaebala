"""RFC 9457 Problem Details — единый формат ошибок платформы.

Поля: ``type``, ``title``, ``status``, ``detail``, ``code``, ``trace_id``,
``field_errors[{field,code,message}]``. Stack trace и секреты не выдаются.
"""

from __future__ import annotations

from typing import Any, Final

from fastapi import FastAPI, Request
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse
from starlette.exceptions import HTTPException as StarletteHTTPException

from app.obs.logging import current_request_id, get_logger

log = get_logger(__name__)

PROBLEM_CONTENT_TYPE: Final = "application/problem+json"


class ProblemError(Exception):
    """Доменная ошибка, которая превращается в Problem Details."""

    def __init__(
        self,
        status: int,
        code: str,
        title: str,
        detail: str,
        *,
        field_errors: list[dict[str, str]] | None = None,
        headers: dict[str, str] | None = None,
    ) -> None:
        super().__init__(detail)
        self.status = status
        self.code = code
        self.title = title
        self.detail = detail
        self.field_errors = field_errors or []
        self.headers = headers or {}


def problem_response(
    *,
    status: int,
    code: str,
    title: str,
    detail: str,
    trace_id: str | None = None,
    field_errors: list[dict[str, str]] | None = None,
    headers: dict[str, str] | None = None,
) -> JSONResponse:
    body: dict[str, Any] = {
        "type": f"https://ocenka.local/problems/{code}",
        "title": title,
        "status": status,
        "detail": detail,
        "code": code,
    }
    request_id = trace_id or current_request_id()
    if request_id:
        body["trace_id"] = request_id
    if field_errors:
        body["field_errors"] = field_errors
    return JSONResponse(
        status_code=status,
        content=body,
        media_type=PROBLEM_CONTENT_TYPE,
        headers=headers or None,
    )


def bad_request(code: str, detail: str, **kwargs: Any) -> ProblemError:
    return ProblemError(400, code, "Bad Request", detail, **kwargs)


def unauthorized(code: str, detail: str) -> ProblemError:
    return ProblemError(
        401,
        code,
        "Unauthorized",
        detail,
        headers={"WWW-Authenticate": "Bearer"},
    )


def forbidden(code: str, detail: str) -> ProblemError:
    return ProblemError(403, code, "Forbidden", detail)


def not_found(code: str, detail: str) -> ProblemError:
    return ProblemError(404, code, "Not Found", detail)


def conflict(code: str, detail: str) -> ProblemError:
    return ProblemError(409, code, "Conflict", detail)


def unprocessable(
    code: str, detail: str, *, field_errors: list[dict[str, str]] | None = None
) -> ProblemError:
    return ProblemError(
        422, code, "Unprocessable Entity", detail, field_errors=field_errors
    )


def too_large(code: str, detail: str) -> ProblemError:
    return ProblemError(413, code, "Payload Too Large", detail)


def unavailable(code: str, detail: str) -> ProblemError:
    return ProblemError(503, code, "Service Unavailable", detail)


def internal(code: str, detail: str) -> ProblemError:
    return ProblemError(500, code, "Internal Server Error", detail)


def install_problem_handlers(app: FastAPI) -> None:
    """Регистрирует обработчики, не пропускающие stack trace наружу."""

    @app.exception_handler(ProblemError)
    async def _handle_problem(_: Request, exc: ProblemError) -> JSONResponse:
        return problem_response(
            status=exc.status,
            code=exc.code,
            title=exc.title,
            detail=exc.detail,
            field_errors=exc.field_errors,
            headers=exc.headers,
        )

    @app.exception_handler(RequestValidationError)
    async def _handle_validation(
        _: Request, exc: RequestValidationError
    ) -> JSONResponse:
        field_errors = []
        for err in exc.errors():
            location = ".".join(
                str(part) for part in err.get("loc", ()) if part not in ("body", "query")
            )
            field_errors.append(
                {
                    "field": location or "body",
                    "code": str(err.get("type", "invalid")),
                    "message": str(err.get("msg", "invalid value")),
                }
            )
        return problem_response(
            status=422,
            code="request_validation_failed",
            title="Unprocessable Entity",
            detail="Request body does not match the contract",
            field_errors=field_errors,
        )

    @app.exception_handler(StarletteHTTPException)
    async def _handle_http(_: Request, exc: StarletteHTTPException) -> JSONResponse:
        code = {
            401: "unauthorized",
            403: "forbidden",
            404: "not_found",
            405: "method_not_allowed",
            413: "payload_too_large",
            415: "unsupported_media_type",
            429: "rate_limited",
        }.get(exc.status_code, "http_error")
        return problem_response(
            status=exc.status_code,
            code=code,
            title=str(exc.detail) if exc.detail else "Error",
            detail=str(exc.detail) if exc.detail else "request failed",
        )

    @app.exception_handler(Exception)
    async def _handle_unexpected(_: Request, exc: Exception) -> JSONResponse:
        log.error("unhandled error", extra={"error_type": type(exc).__name__})
        return problem_response(
            status=500,
            code="internal_error",
            title="Internal Server Error",
            detail="Internal error; see service logs by trace_id",
        )


__all__ = [
    "PROBLEM_CONTENT_TYPE",
    "ProblemError",
    "bad_request",
    "conflict",
    "forbidden",
    "install_problem_handlers",
    "internal",
    "not_found",
    "problem_response",
    "too_large",
    "unauthorized",
    "unavailable",
    "unprocessable",
]
