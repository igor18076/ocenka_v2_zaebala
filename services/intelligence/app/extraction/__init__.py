"""Извлечение документов: PDF, DOCX, XLSX, изображения (OCR), текст."""

from app.extraction.pipeline import (
    IMAGE_MIMES,
    MIME_DOCX,
    MIME_PDF,
    MIME_XLSX,
    SUPPORTED_MIMES,
    ExtractionRequest,
    apply_structured,
    combine_status,
    extract,
    resolve_mime,
)
from app.extraction.structured import (
    StructuredExtraction,
    StructuredValue,
    extract_structured,
)
from app.extraction.types import (
    ENGINE_OCR,
    ENGINE_TEXT_LAYER,
    STATUS_EXTRACTED,
    STATUS_FAILED,
    STATUS_OCR_UNAVAILABLE,
    STATUS_REQUIRES_REVIEW,
    ExtractionDocument,
    ExtractionError,
    Fragment,
    fragment_id,
)

__all__ = [
    "ENGINE_OCR",
    "ENGINE_TEXT_LAYER",
    "IMAGE_MIMES",
    "MIME_DOCX",
    "MIME_PDF",
    "MIME_XLSX",
    "STATUS_EXTRACTED",
    "STATUS_FAILED",
    "STATUS_OCR_UNAVAILABLE",
    "STATUS_REQUIRES_REVIEW",
    "SUPPORTED_MIMES",
    "ExtractionDocument",
    "ExtractionError",
    "ExtractionRequest",
    "Fragment",
    "StructuredExtraction",
    "StructuredValue",
    "apply_structured",
    "combine_status",
    "extract",
    "extract_structured",
    "fragment_id",
    "resolve_mime",
]
