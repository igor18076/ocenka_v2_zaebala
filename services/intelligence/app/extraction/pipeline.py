"""Диспетчер извлечения: MIME/расширение → парсер → структурированное извлечение."""

from __future__ import annotations

from dataclasses import dataclass
from pathlib import PurePosixPath

from app.config import Settings, get_settings
from app.extraction.docx import extract_docx
from app.extraction.image import extract_image
from app.extraction.pdf import extract_pdf
from app.extraction.structured import StructuredExtraction, extract_structured
from app.extraction.text import SUPPORTED_TEXT_MIMES, extract_text
from app.extraction.types import (
    STATUS_EXTRACTED,
    STATUS_REQUIRES_REVIEW,
    ExtractionDocument,
    ExtractionError,
)
from app.extraction.xlsx import extract_xlsx

MIME_PDF = "application/pdf"
MIME_DOCX = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
MIME_XLSX = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
MIME_LEGACY_DOC = "application/msword"
MIME_LEGACY_XLS = "application/vnd.ms-excel"

IMAGE_MIMES = frozenset(
    {
        "image/png",
        "image/jpeg",
        "image/jpg",
        "image/tiff",
        "image/webp",
        "image/bmp",
        "image/gif",
    }
)

EXTENSION_MAP = {
    ".pdf": MIME_PDF,
    ".docx": MIME_DOCX,
    ".xlsx": MIME_XLSX,
    ".png": "image/png",
    ".jpg": "image/jpeg",
    ".jpeg": "image/jpeg",
    ".tif": "image/tiff",
    ".tiff": "image/tiff",
    ".webp": "image/webp",
    ".bmp": "image/bmp",
    ".gif": "image/gif",
    ".txt": "text/plain",
    ".md": "text/markdown",
    ".csv": "text/csv",
    ".tsv": "text/tab-separated-values",
    ".json": "application/json",
}

SUPPORTED_MIMES = frozenset(
    {MIME_PDF, MIME_DOCX, MIME_XLSX, *IMAGE_MIMES, *SUPPORTED_TEXT_MIMES}
)


@dataclass(slots=True)
class ExtractionRequest:
    data: bytes
    mime: str
    filename: str | None = None


def resolve_mime(mime: str | None, filename: str | None) -> str:
    """Уточняет MIME по расширению, если тип generic/пустой."""
    normalized = (mime or "").split(";")[0].strip().lower()
    if normalized in SUPPORTED_MIMES:
        return normalized
    if filename:
        suffix = PurePosixPath(filename.replace("\\", "/")).suffix.lower()
        mapped = EXTENSION_MAP.get(suffix)
        if mapped:
            return mapped
    if normalized in (MIME_LEGACY_DOC, MIME_LEGACY_XLS):
        raise ExtractionError(
            "unsupported_legacy_format",
            "legacy .doc/.xls не поддерживаются: требуется PDF/DOCX/XLSX",
        )
    if normalized in ("", "application/octet-stream"):
        raise ExtractionError(
            "unsupported_mime",
            "тип файла не определён; поддерживаются PDF, DOCX, XLSX, изображения и текст",
        )
    raise ExtractionError(
        "unsupported_mime",
        f"тип {normalized} не поддерживается",
    )


def extract(req: ExtractionRequest, settings: Settings | None = None) -> ExtractionDocument:
    cfg = settings or get_settings()
    if not req.data:
        raise ExtractionError("empty_document", "document body is empty", status=422)
    if len(req.data) > cfg.max_extract_bytes:
        raise ExtractionError(
            "document_too_large",
            f"document exceeds {cfg.max_extract_bytes} bytes",
            status=413,
        )

    mime = resolve_mime(req.mime, req.filename)

    if mime == MIME_PDF:
        return extract_pdf(
            req.data, max_pages=cfg.max_pdf_pages, max_fragments=cfg.max_fragments
        )
    if mime == MIME_DOCX:
        return extract_docx(req.data, max_fragments=cfg.max_fragments)
    if mime == MIME_XLSX:
        return extract_xlsx(
            req.data,
            max_rows=cfg.max_xlsx_rows,
            max_sheets=cfg.max_xlsx_sheets,
            max_fragments=cfg.max_fragments,
        )
    if mime in IMAGE_MIMES:
        return extract_image(
            req.data,
            enabled=cfg.ocr_enabled,
            languages=cfg.ocr_languages,
            timeout=cfg.ocr_timeout_seconds,
            max_fragments=min(cfg.max_fragments, 5_000),
        )
    if mime in SUPPORTED_TEXT_MIMES:
        return extract_text(req.data, max_fragments=cfg.max_fragments)
    raise ExtractionError("unsupported_mime", f"тип {mime} не поддерживается")


def apply_structured(
    document: ExtractionDocument, schema: dict | None
) -> StructuredExtraction | None:
    """Структурированное извлечение и объединение статусов.

    Если текстовый слой не извлечён, структурированное извлечение не имеет
    смысла: возвращается ``None``, а статус документа остаётся прежним.
    """
    if not schema or document.status != STATUS_EXTRACTED:
        return None
    structured = extract_structured(document, schema)
    if structured.status == STATUS_REQUIRES_REVIEW:
        document.status = STATUS_REQUIRES_REVIEW
        for reason in structured.reasons:
            if reason not in document.reasons:
                document.reasons.append(reason)
    for warning in structured.warnings:
        document.warnings.append(warning)
    return structured


def combine_status(extraction_status: str, structured_status: str | None) -> str:
    """Итоговый статус: ``requires_review`` сильнее ``extracted``."""
    if structured_status == STATUS_REQUIRES_REVIEW:
        return STATUS_REQUIRES_REVIEW
    return extraction_status


__all__ = [
    "EXTENSION_MAP",
    "IMAGE_MIMES",
    "MIME_DOCX",
    "MIME_PDF",
    "MIME_XLSX",
    "SUPPORTED_MIMES",
    "ExtractionRequest",
    "apply_structured",
    "combine_status",
    "extract",
    "resolve_mime",
]
