"""Ограничение размера тела запроса на уровне ASGI.

`Content-Length` проверяется до чтения (``app/api._check_body_size``), а этот
middleware буферизует тело до лимита и отвечает Problem Details 413, если лимит
превышен (chunked-запрос без ``Content-Length`` не обходит ограничение).

Тело (не больше лимита) затем отдаётся приложению одним сообщением; память
ограничена ``REPORT_MAX_REQUEST_BYTES``.
"""

from __future__ import annotations

from starlette.types import ASGIApp, Message, Receive, Scope, Send

from app.observability import current_request_id


class BodyLimitMiddleware:
    def __init__(self, app: ASGIApp, *, max_bytes: int) -> None:
        self.app = app
        self.max_bytes = max(1, int(max_bytes))

    async def __call__(self, scope: Scope, receive: Receive, send: Send) -> None:
        if scope["type"] != "http":
            await self.app(scope, receive, send)
            return

        body = bytearray()
        while True:
            message = await receive()
            if message["type"] == "http.disconnect":
                return
            if message["type"] != "http.request":
                continue
            body.extend(message.get("body") or b"")
            if len(body) > self.max_bytes:
                await self._reject(scope, receive, send)
                return
            if not message.get("more_body", False):
                break

        delivered = False
        buffered = bytes(body)

        async def replay() -> Message:
            nonlocal delivered
            if not delivered:
                delivered = True
                return {"type": "http.request", "body": buffered, "more_body": False}
            return await receive()

        await self.app(scope, replay, send)

    async def _reject(self, scope: Scope, receive: Receive, send: Send) -> None:
        from fastapi.responses import JSONResponse

        response = JSONResponse(
            status_code=413,
            content={
                "type": "https://ocenka.local/problems/payload_too_large",
                "title": "Снимок слишком велик",
                "status": 413,
                "code": "payload_too_large",
                "trace_id": current_request_id(),
                "detail": f"предел {self.max_bytes} байт",
            },
            media_type="application/problem+json",
        )
        await response(scope, receive, send)
