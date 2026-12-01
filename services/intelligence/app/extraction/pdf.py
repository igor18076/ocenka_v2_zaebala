"""Извлечение текстового слоя PDF через ``pypdf``.

OCR для PDF не выполняется: рендеринг страниц в изображение требует отдельного
движка и сознательно не реализован. PDF без текстового слоя получает
``requires_review`` с причиной ``no_text_layer`` — это не «пустой факт».
"""

from __future__ import annotations

import io

from app.extraction.types import (
    ENGINE_TEXT_LAYER,
    STATUS_EXTRACTED,
    STATUS_REQUIRES_REVIEW,
    ExtractionDocument,
    ExtractionError,
    build_page_fragments,
)


def _load_pdf_module():
    try:
        import pypdf  # noqa: PLC0415 - ленивый импорт: пакет нужен только для PDF
    except ImportError as exc:  # pragma: no cover - зависит от окружения
        raise ExtractionError(
            "pdf_engine_unavailable",
            "pypdf is not installed in this runtime",
            status=503,
        ) from exc
    return pypdf


def extract_pdf(
    data: bytes,
    *,
    max_pages: int = 500,
    max_fragments: int = 20_000,
) -> ExtractionDocument:
    pypdf = _load_pdf_module()
    try:
        reader = pypdf.PdfReader(io.BytesIO(data), strict=False)
    except Exception as exc:  # noqa: BLE001 - повреждённый файл
        raise ExtractionError(
            "pdf_unreadable", "PDF structure could not be parsed"
        ) from exc

    if getattr(reader, "is_encrypted", False):
        try:
            decrypted = reader.decrypt("")
        except Exception:  # noqa: BLE001
            decrypted = 0
        if not decrypted:
            raise ExtractionError(
                "pdf_encrypted", "encrypted PDF cannot be processed"
            )

    try:
        total_pages = len(reader.pages)
    except Exception as exc:  # noqa: BLE001
        raise ExtractionError("pdf_unreadable", "PDF page tree is broken") from exc

    warnings: list[str] = []
    page_texts: list[tuple[int, str]] = []
    limit = min(total_pages, max_pages)
    if total_pages > max_pages:
        warnings.append(
            f"pages_truncated: обработано {max_pages} из {total_pages} страниц"
        )

    for page_index in range(limit):
        try:
            raw = reader.pages[page_index].extract_text() or ""
        except Exception:  # noqa: BLE001 - отдельная битая страница не рушит документ
            warnings.append(f"page_extract_failed: страница {page_index + 1}")
            raw = ""
        page_texts.append((page_index + 1, raw))

    fragments, frag_warnings, empty_pages = build_page_fragments(
        page_texts, max_fragments=max_fragments
    )
    warnings.extend(frag_warnings)

    meta = {
        "pdf_pages_total": total_pages,
        "pdf_pages_processed": limit,
        "empty_pages": empty_pages[:50],
        "encrypted": False,
    }

    if not fragments:
        reasons = ["no_text_layer"]
        warnings.append(
            "no_text_layer: в PDF отсутствует извлекаемый текстовый слой; "
            "требуется OCR или проверка документа экспертом"
        )
        return ExtractionDocument(
            status=STATUS_REQUIRES_REVIEW,
            engine=ENGINE_TEXT_LAYER,
            fragments=[],
            warnings=warnings,
            reasons=reasons,
            pages=total_pages,
            confidence=None,
            meta=meta,
        )

    if empty_pages:
        warnings.append(
            f"pages_without_text: {len(empty_pages)} стр. без текста "
            f"(первые: {', '.join(str(p) for p in empty_pages[:10])})"
        )

    return ExtractionDocument(
        status=STATUS_EXTRACTED,
        engine=ENGINE_TEXT_LAYER,
        fragments=fragments,
        warnings=warnings,
        reasons=[],
        pages=total_pages,
        confidence=None,  # текстовый слой: вероятность не применима
        meta=meta,
    )


__all__ = ["extract_pdf"]
