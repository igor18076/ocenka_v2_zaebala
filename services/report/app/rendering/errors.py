"""Ошибки рендеринга с машинным кодом и признаком повторяемости."""

from __future__ import annotations


class RenderError(RuntimeError):
    """Рендеринг не удался. ``retryable`` влияет на retry/DLQ в потребителе."""

    def __init__(self, code: str, detail: str, *, retryable: bool = False) -> None:
        super().__init__(detail)
        self.code = code
        self.detail = detail
        self.retryable = retryable
