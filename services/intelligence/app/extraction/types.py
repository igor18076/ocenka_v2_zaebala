"""Типы результата извлечения документов.

Ключевое правило: отсутствие текстового слоя/распознавания не превращается в
«пустой подтверждённый факт». Такой результат получает статус
``requires_review`` (или ``ocr_unavailable``) и явную причину в ``reasons``.
"""

from __future__ import annotations

import hashlib
import re
from dataclasses import dataclass, field
from typing import Any, Final

STATUS_EXTRACTED: Final = "extracted"
STATUS_REQUIRES_REVIEW: Final = "requires_review"
STATUS_FAILED: Final = "failed"
STATUS_OCR_UNAVAILABLE: Final = "ocr_unavailable"

STATUSES: Final = frozenset(
    {STATUS_EXTRACTED, STATUS_REQUIRES_REVIEW, STATUS_FAILED, STATUS_OCR_UNAVAILABLE}
)

# Статусы, допустимые контрактом DocumentExtracted (events/messages.v1).
CONTRACT_STATUS: Final = {
    STATUS_EXTRACTED: "extracted",
    STATUS_REQUIRES_REVIEW: "requires_review",
    STATUS_FAILED: "failed",
    STATUS_OCR_UNAVAILABLE: "requires_review",
}

ENGINE_TEXT_LAYER: Final = "text_layer"
ENGINE_OCR: Final = "ocr"
ENGINE_LLM: Final = "llm"

MAX_FRAGMENT_CHARS: Final = 4_000


class ExtractionError(Exception):
    """Техническая ошибка извлечения с безопасным кодом для API/событий."""

    def __init__(
        self,
        code: str,
        message: str,
        *,
        status: int = 422,
        retryable: bool = False,
    ) -> None:
        super().__init__(message)
        self.code = code
        self.message = message
        self.status = status
        self.retryable = retryable


def fragment_id(*, page: int | None, index: int, text: str) -> str:
    """Детерминированный идентификатор фрагмента (стабилен между прогонами)."""
    digest = hashlib.sha256()
    digest.update(f"{page if page is not None else '-'}|{index}|".encode("utf-8"))
    digest.update(text.strip().encode("utf-8"))
    return "frag_" + digest.hexdigest()[:24]


@dataclass(slots=True)
class Fragment:
    fragment_id: str
    text: str
    page: int | None = None
    location: str | None = None
    kind: str = "paragraph"
    meta: dict[str, Any] = field(default_factory=dict)

    def to_payload(self) -> dict[str, Any]:
        payload: dict[str, Any] = {
            "fragment_id": self.fragment_id,
            "text": self.text,
            "kind": self.kind,
            "page": self.page,
        }
        if self.location:
            payload["location"] = self.location
        if self.meta:
            payload["meta"] = self.meta
        return payload


@dataclass(slots=True)
class ExtractionDocument:
    status: str
    engine: str
    fragments: list[Fragment]
    warnings: list[str] = field(default_factory=list)
    reasons: list[str] = field(default_factory=list)
    pages: int | None = None
    confidence: float | None = None
    meta: dict[str, Any] = field(default_factory=dict)

    @property
    def text(self) -> str:
        return "\n\n".join(frag.text for frag in self.fragments if frag.text)

    @property
    def contract_status(self) -> str:
        return CONTRACT_STATUS.get(self.status, "requires_review")

    def fragments_payload(self, limit: int = 2_000) -> list[dict[str, Any]]:
        return [frag.to_payload() for frag in self.fragments[:limit]]

    def to_result(self, *, text_key: str | None = None, sha256: str | None = None) -> dict[str, Any]:
        result: dict[str, Any] = {
            "status": self.status,
            "engine": self.engine,
            "pages": self.pages,
            "confidence": self.confidence,
            "warnings": list(self.warnings),
            "reasons": list(self.reasons),
            "fragments": self.fragments_payload(),
        }
        if text_key:
            result["text_key"] = text_key
        if sha256:
            result["sha256"] = sha256
        if self.meta:
            result["meta"] = self.meta
        return result


def normalize_whitespace(text: str) -> str:
    text = text.replace("\r\n", "\n").replace("\r", "\n")
    text = re.sub(r"[ \t\u00a0]+$", "", text, flags=re.MULTILINE)
    return text.strip()


def split_text_blocks(text: str, max_chars: int = MAX_FRAGMENT_CHARS) -> list[str]:
    """Делит текст на блоки по пустым строкам, длинные блоки — по строкам."""
    normalized = normalize_whitespace(text)
    if not normalized:
        return []
    blocks = [block.strip() for block in re.split(r"\n\s*\n+", normalized) if block.strip()]
    out: list[str] = []
    for block in blocks:
        if len(block) <= max_chars:
            out.append(block)
            continue
        buffer: list[str] = []
        size = 0
        for line in block.splitlines():
            if size + len(line) + 1 > max_chars and buffer:
                out.append("\n".join(buffer).strip())
                buffer, size = [], 0
            buffer.append(line)
            size += len(line) + 1
        if buffer:
            out.append("\n".join(buffer).strip())
    return [item for item in out if item]


def build_page_fragments(
    page_texts: list[tuple[int, str]],
    *,
    max_fragments: int,
) -> tuple[list[Fragment], list[str], list[int]]:
    """Фрагменты из текстов страниц: (fragments, warnings, empty_pages)."""
    fragments: list[Fragment] = []
    warnings: list[str] = []
    empty_pages: list[int] = []
    index = 0
    for page_no, raw_text in page_texts:
        blocks = split_text_blocks(raw_text)
        if not blocks:
            empty_pages.append(page_no)
            continue
        for block_no, block in enumerate(blocks):
            index += 1
            if len(fragments) >= max_fragments:
                warnings.append(
                    f"fragments_truncated: обработано {max_fragments} фрагментов, остальное пропущено"
                )
                return fragments, warnings, empty_pages
            fragments.append(
                Fragment(
                    fragment_id=fragment_id(page=page_no, index=index, text=block),
                    text=block,
                    page=page_no,
                    location=f"page {page_no}, block {block_no + 1}",
                    kind="block",
                )
            )
    return fragments, warnings, empty_pages


__all__ = [
    "CONTRACT_STATUS",
    "ENGINE_LLM",
    "ENGINE_OCR",
    "ENGINE_TEXT_LAYER",
    "ExtractionDocument",
    "ExtractionError",
    "Fragment",
    "MAX_FRAGMENT_CHARS",
    "STATUSES",
    "STATUS_EXTRACTED",
    "STATUS_FAILED",
    "STATUS_OCR_UNAVAILABLE",
    "STATUS_REQUIRES_REVIEW",
    "build_page_fragments",
    "fragment_id",
    "normalize_whitespace",
    "split_text_blocks",
]
