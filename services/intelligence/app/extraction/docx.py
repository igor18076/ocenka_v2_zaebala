"""Извлечение DOCX через ``python-docx``.

DOCX не содержит устойчивой пагинации, поэтому номер страницы не выдумывается:
``page`` остаётся ``None``, а местоположение задаётся абзацем/таблицей. Это
ограничение формата, а не ошибка извлечения.
"""

from __future__ import annotations

import io
from typing import Any

from app.extraction.types import (
    ENGINE_TEXT_LAYER,
    STATUS_EXTRACTED,
    STATUS_REQUIRES_REVIEW,
    ExtractionDocument,
    ExtractionError,
    Fragment,
    fragment_id,
)


def _load_docx_module():
    try:
        import docx  # noqa: PLC0415 - ленивый импорт
    except ImportError as exc:  # pragma: no cover
        raise ExtractionError(
            "docx_engine_unavailable",
            "python-docx is not installed in this runtime",
            status=503,
        ) from exc
    return docx


def _iter_blocks(document: Any):
    """Абзацы и таблицы в порядке документа."""
    try:
        yield from document.iter_inner_content()
        return
    except AttributeError:
        pass
    for paragraph in document.paragraphs:
        yield paragraph
    for table in document.tables:
        yield table


def extract_docx(data: bytes, *, max_fragments: int = 20_000) -> ExtractionDocument:
    docx = _load_docx_module()
    try:
        document = docx.Document(io.BytesIO(data))
    except Exception as exc:  # noqa: BLE001 - повреждённый файл
        raise ExtractionError(
            "docx_unreadable", "DOCX structure could not be parsed"
        ) from exc

    from docx.table import Table  # noqa: PLC0415 - импорт после проверки пакета
    from docx.text.paragraph import Paragraph

    fragments: list[Fragment] = []
    warnings: list[str] = [
        "page_numbers_unavailable: DOCX не содержит устойчивой пагинации; "
        "источник указывается абзацем/таблицей"
    ]
    table_count = 0
    paragraph_count = 0
    index = 0
    truncated = False

    for block in _iter_blocks(document):
        if isinstance(block, Table):
            table_count += 1
            for row_no, row in enumerate(block.rows, start=1):
                cells = [cell.text.strip() for cell in row.cells]
                row_text = " | ".join(cell for cell in cells if cell)
                if not row_text:
                    continue
                index += 1
                if len(fragments) >= max_fragments:
                    truncated = True
                    break
                fragments.append(
                    Fragment(
                        fragment_id=fragment_id(
                            page=None, index=index, text=row_text
                        ),
                        text=row_text,
                        page=None,
                        location=f"table {table_count}, row {row_no}",
                        kind="table_row",
                        meta={"table": table_count, "row": row_no},
                    )
                )
            if truncated:
                break
            continue
        if isinstance(block, Paragraph):
            text = block.text.strip()
            if not text:
                continue
            paragraph_count += 1
            index += 1
            if len(fragments) >= max_fragments:
                truncated = True
                break
            style = None
            try:
                style = block.style.name if block.style is not None else None
            except Exception:  # noqa: BLE001 - стиль может отсутствовать
                style = None
            fragments.append(
                Fragment(
                    fragment_id=fragment_id(page=None, index=index, text=text),
                    text=text,
                    page=None,
                    location=f"paragraph {paragraph_count}",
                    kind="paragraph",
                    meta={"style": style} if style else {},
                )
            )

    if truncated:
        warnings.append(
            f"fragments_truncated: обработано {max_fragments} фрагментов, остальное пропущено"
        )

    meta = {
        "paragraphs": paragraph_count,
        "tables": table_count,
        "page_numbers": "unavailable",
    }

    if not fragments:
        warnings.append(
            "no_text_content: документ не содержит текста (пустой или только изображения); "
            "требуется проверка экспертом"
        )
        return ExtractionDocument(
            status=STATUS_REQUIRES_REVIEW,
            engine=ENGINE_TEXT_LAYER,
            fragments=[],
            warnings=warnings,
            reasons=["no_text_content"],
            pages=None,
            confidence=None,
            meta=meta,
        )

    return ExtractionDocument(
        status=STATUS_EXTRACTED,
        engine=ENGINE_TEXT_LAYER,
        fragments=fragments,
        warnings=warnings,
        reasons=[],
        pages=None,
        confidence=None,
        meta=meta,
    )


__all__ = ["extract_docx"]
