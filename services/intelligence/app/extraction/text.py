"""Извлечение обычного текста (txt/md/csv) как опорный формат.

Полезен для проверки сквозного сценария без OCR/LLM и для синтетических
фикстур. Кодировка определяется явно: UTF-8, затем cp1251; догадка фиксируется
предупреждением.
"""

from __future__ import annotations

from app.extraction.types import (
    ENGINE_TEXT_LAYER,
    STATUS_EXTRACTED,
    STATUS_REQUIRES_REVIEW,
    ExtractionDocument,
    Fragment,
    build_page_fragments,
)

SUPPORTED_TEXT_MIMES = frozenset(
    {
        "text/plain",
        "text/markdown",
        "text/csv",
        "text/tab-separated-values",
        "application/json",
    }
)


def decode_text(data: bytes) -> tuple[str, str, list[str]]:
    """(текст, использованная кодировка, предупреждения)."""
    warnings: list[str] = []
    for encoding in ("utf-8-sig", "utf-8"):
        try:
            return data.decode(encoding), encoding, warnings
        except UnicodeDecodeError:
            continue
    warnings.append(
        "encoding_guessed: UTF-8 не подтверждён, использована cp1251; "
        "проверьте кодировку исходника"
    )
    return data.decode("cp1251", errors="replace"), "cp1251", warnings


def extract_text(data: bytes, *, max_fragments: int = 20_000) -> ExtractionDocument:
    text, encoding, warnings = decode_text(data)
    fragments, frag_warnings, _empty = build_page_fragments(
        [(1, text)], max_fragments=max_fragments
    )
    warnings.extend(frag_warnings)
    if not fragments:
        warnings.append(
            "no_text_content: файл не содержит текста; требуется проверка экспертом"
        )
        return ExtractionDocument(
            status=STATUS_REQUIRES_REVIEW,
            engine=ENGINE_TEXT_LAYER,
            fragments=[],
            warnings=warnings,
            reasons=["no_text_content"],
            pages=1,
            confidence=None,
            meta={"encoding": encoding},
        )
    for fragment in fragments:
        fragment.page = None
        fragment.kind = "text_block"
        fragment.location = f"фрагмент {fragment.fragment_id}"
    return ExtractionDocument(
        status=STATUS_EXTRACTED,
        engine=ENGINE_TEXT_LAYER,
        fragments=fragments,
        warnings=warnings,
        reasons=[],
        pages=1,
        confidence=None,
        meta={"encoding": encoding},
    )


__all__ = ["SUPPORTED_TEXT_MIMES", "decode_text", "extract_text"]
