"""Детерминированное разбиение текста базы знаний на фрагменты.

Фрагменты сохраняют диапазон страниц (``page_from``/``page_to``) исходной
редакции: пользователь должен видеть, откуда взят текст. Разбиение не зависит
от случайности — одинаковый вход даёт одинаковые фрагменты и номера.
"""

from __future__ import annotations

from dataclasses import dataclass
from typing import Any, Iterable, Sequence

MAX_CHUNK_CHARS_DEFAULT = 1_200
MAX_OVERLAP_DEFAULT = 150


@dataclass(slots=True)
class Chunk:
    chunk_no: int
    content: str
    page_from: int | None = None
    page_to: int | None = None


def _split_long_text(text: str, max_chars: int, overlap: int) -> list[str]:
    """Аварийное деление очень длинного блока на части с перекрытием."""
    pieces: list[str] = []
    start = 0
    length = len(text)
    while start < length:
        end = min(start + max_chars, length)
        if end < length:
            # стараемся не рвать по середине слова
            cut = text.rfind(" ", start + int(max_chars * 0.6), end)
            if cut > start:
                end = cut
        piece = text[start:end].strip()
        if piece:
            pieces.append(piece)
        if end >= length:
            break
        start = max(end - overlap, start + 1)
    return pieces


def chunk_text(
    text: str,
    *,
    max_chars: int = MAX_CHUNK_CHARS_DEFAULT,
    overlap_chars: int = MAX_OVERLAP_DEFAULT,
) -> list[str]:
    """Делит текст на фрагменты по абзацам, ограничивая размер."""
    if max_chars <= 0:
        raise ValueError("max_chars must be positive")
    overlap = max(0, min(overlap_chars, max_chars // 2))
    paragraphs = [part.strip() for part in text.replace("\r\n", "\n").split("\n\n")]
    paragraphs = [part for part in paragraphs if part]
    if not paragraphs:
        return []

    chunks: list[str] = []
    buffer: list[str] = []
    size = 0
    for paragraph in paragraphs:
        if len(paragraph) > max_chars:
            if buffer:
                chunks.append("\n\n".join(buffer))
                buffer, size = [], 0
            chunks.extend(_split_long_text(paragraph, max_chars, overlap))
            continue
        extra = len(paragraph) + (2 if buffer else 0)
        if size + extra > max_chars and buffer:
            chunks.append("\n\n".join(buffer))
            buffer, size = [], 0
        buffer.append(paragraph)
        size += extra
    if buffer:
        chunks.append("\n\n".join(buffer))
    return [chunk for chunk in chunks if chunk.strip()]


def chunk_pages(
    pages: Iterable[tuple[int | None, str]],
    *,
    max_chars: int = MAX_CHUNK_CHARS_DEFAULT,
    overlap_chars: int = MAX_OVERLAP_DEFAULT,
) -> list[Chunk]:
    """Фрагменты по страницам с корректным ``page_from``/``page_to``."""
    chunks: list[Chunk] = []
    buffer_texts: list[str] = []
    buffer_pages: list[int] = []
    size = 0
    counter = 0

    def flush() -> None:
        nonlocal buffer_texts, buffer_pages, size, counter
        if not buffer_texts:
            return
        counter += 1
        pages_known = [page for page in buffer_pages if page is not None]
        chunks.append(
            Chunk(
                chunk_no=counter,
                content="\n\n".join(buffer_texts).strip(),
                page_from=min(pages_known) if pages_known else None,
                page_to=max(pages_known) if pages_known else None,
            )
        )
        buffer_texts, buffer_pages, size = [], [], 0

    for page, text in pages:
        if not text or not text.strip():
            continue
        if len(text) > max_chars:
            flush()
            for piece in _split_long_text(text.strip(), max_chars, overlap_chars):
                counter += 1
                chunks.append(
                    Chunk(
                        chunk_no=counter,
                        content=piece,
                        page_from=page,
                        page_to=page,
                    )
                )
            continue
        extra = len(text) + (2 if buffer_texts else 0)
        if size + extra > max_chars and buffer_texts:
            flush()
        buffer_texts.append(text.strip())
        buffer_pages.append(page) if page is not None else None
        size += extra
    flush()
    return [chunk for chunk in chunks if chunk.content]


def chunk_from_fragments(
    fragments: Sequence[dict[str, Any]],
    *,
    max_chars: int = MAX_CHUNK_CHARS_DEFAULT,
    overlap_chars: int = MAX_OVERLAP_DEFAULT,
) -> list[Chunk]:
    """Собирает фрагменты из результата извлечения (dict с ``page``/``text``)."""
    pages: list[tuple[int | None, str]] = []
    for fragment in fragments:
        text = str(fragment.get("text") or "")
        page = fragment.get("page")
        pages.append((page if isinstance(page, int) else None, text))
    return chunk_pages(pages, max_chars=max_chars, overlap_chars=overlap_chars)


__all__ = [
    "Chunk",
    "MAX_CHUNK_CHARS_DEFAULT",
    "MAX_OVERLAP_DEFAULT",
    "chunk_from_fragments",
    "chunk_pages",
    "chunk_text",
]
