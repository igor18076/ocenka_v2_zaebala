"""RFC 9457 Problem Details для внутреннего API.

Формат ошибок (см. ``SERVICE_CONVENTIONS.md`` §2): поля ``type``, ``title``,
``status``, ``detail``, ``code``, ``trace_id``, ``field_errors``. Stack trace и
служебные детали наружу не попадают.
"""

from __future__ import annotations

import logging
from dataclasses import dataclass, field
from typing import Any

from fastapi import FastAPI, Request
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse

PROBLEM_BASE_URI = "https://ocenka.local/problems/"
PROBLEM_CONTENT_TYPE = "application/problem+json"

logger = logging.getLogger("app.problem")

FieldError = dict[str, str]


@dataclass
class ProblemError(Exception):
    """Прикладная ошибка, сериализуемая как Problem Details."""

    status: int
    code: str
    title: str
    detail: str = ""
    field_errors: list[FieldError] = field(default_factory=list)
    headers: dict[str, str] | None = None

    def __post_init__(self) -> None:
        Exception.__init__(self, self.detail or self.title)

    def to_problem(self, trace_id: str) -> dict[str, Any]:
        body: dict[str, Any] = {
            "type": f"{PROBLEM_BASE_URI}{self.code}",
            "title": self.title,
            "status": self.status,
            "code": self.code,
            "trace_id": trace_id,
        }
        if self.detail:
            body["detail"] = self.detail
        if self.field_errors:
            body["field_errors"] = self.field_errors
        return body


# --- распространённые ошибки -------------------------------------------------


def unauthorized(code: str = "unauthorized", detail: str = "требуется служебный токен") -> ProblemError:
    return ProblemError(401, code, "Не авторизовано", detail)


def forbidden(code: str = "permission_denied", detail: str = "доступ запрещён") -> ProblemError:
    return ProblemError(403, code, "Доступ запрещён", detail)


def not_found(code: str, detail: str) -> ProblemError:
    return ProblemError(404, code, "Не найдено", detail)


def conflict(code: str, detail: str) -> ProblemError:
    return ProblemError(409, code, "Конфликт состояния", detail)


def unprocessable(
    code: str, detail: str, field_errors: list[FieldError] | None = None
) -> ProblemError:
    return ProblemError(422, code, "Данные не приняты", detail, field_errors or [])


def bad_request(code: str, detail: str) -> ProblemError:
    return ProblemError(400, code, "Некорректный запрос", detail)


def unavailable(code: str, detail: str) -> ProblemError:
    return ProblemError(503, code, "Сервис временно недоступен", detail)


def install_problem_handlers(app: FastAPI) -> None:
    """Зарегистрировать обработчики ошибок (без stack trace в ответе)."""

    from app.observability import current_request_id

    @app.exception_handler(ProblemError)
    async def _problem_handler(_: Request, exc: ProblemError) -> JSONResponse:
        return JSONResponse(
            status_code=exc.status,
            content=exc.to_problem(current_request_id()),
            media_type=PROBLEM_CONTENT_TYPE,
            headers=exc.headers,
        )

    @app.exception_handler(RequestValidationError)
    async def _validation_handler(_: Request, exc: RequestValidationError) -> JSONResponse:
        field_errors: list[FieldError] = []
        for item in exc.errors():
            location = [str(part) for part in item.get("loc", ())]
            # Первый элемент loc — источник ("body", "query", "path").
            if location and location[0] in {"body", "query", "path", "header"}:
                location = location[1:]
            field_errors.append(
                {
                    "field": ".".join(location) or "body",
                    "code": str(item.get("type", "invalid")),
                    "message": str(item.get("msg", "некорректное значение")),
                }
            )
        problem = ProblemError(
            422,
            "validation_failed",
            "Данные не приняты",
            "Запрос не прошёл проверку схемы",
            field_errors,
        )
        return JSONResponse(
            status_code=422,
            content=problem.to_problem(current_request_id()),
            media_type=PROBLEM_CONTENT_TYPE,
        )

    @app.exception_handler(Exception)
    async def _unhandled(_: Request, exc: Exception) -> JSONResponse:  # pragma: no cover
        logger.exception("unhandled error", exc_info=exc)
        problem = ProblemError(500, "internal_error", "Внутренняя ошибка", "Обратитесь к журналу по trace_id")
        return JSONResponse(
            status_code=500,
            content=problem.to_problem(current_request_id()),
            media_type=PROBLEM_CONTENT_TYPE,
        )
