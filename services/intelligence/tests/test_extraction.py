"""Извлечение документов: DOCX, XLSX, PDF, текст, деградация OCR."""

from __future__ import annotations

import shutil

import pytest

from app.config import Settings
from app.extraction.pipeline import ExtractionRequest, apply_structured, extract, resolve_mime
from app.extraction.types import (
    STATUS_EXTRACTED,
    STATUS_OCR_UNAVAILABLE,
    STATUS_REQUIRES_REVIEW,
    ExtractionError,
)

from fixtures import (
    SYNTHETIC_AREA,
    SYNTHETIC_CADASTRAL,
    default_docx,
    default_pdf,
    default_xlsx,
    make_docx,
    make_text_pdf,
    text_file,
)

DOCX_MIME = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
XLSX_MIME = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"


def _settings(**overrides) -> Settings:
    return Settings(**overrides)


# ---------------------------------------------------------------------- DOCX
def test_docx_extracts_cyrillic_paragraphs_and_tables(settings: Settings) -> None:
    document = extract(ExtractionRequest(data=default_docx(), mime=DOCX_MIME), settings)

    assert document.status == STATUS_EXTRACTED
    assert document.engine == "text_layer"
    assert document.pages is None  # пагинация DOCX не выдумывается
    text = document.text
    assert "Кадастровый номер" in text
    assert SYNTHETIC_CADASTRAL in text
    assert "Отчёт об оценке" in text
    assert any(fragment.kind == "table_row" for fragment in document.fragments)
    assert any("page_numbers_unavailable" in warning for warning in document.warnings)
    assert document.confidence is None


def test_docx_without_text_requires_review_not_empty_fact(settings: Settings) -> None:
    document = extract(
        ExtractionRequest(data=make_docx(["", ""]), mime=DOCX_MIME), settings
    )

    assert document.status == STATUS_REQUIRES_REVIEW
    assert document.reasons == ["no_text_content"]
    assert document.fragments == []
    assert any("no_text_content" in warning for warning in document.warnings)


def test_docx_corrupted_file_is_reported(settings: Settings) -> None:
    with pytest.raises(ExtractionError) as excinfo:
        extract(ExtractionRequest(data=b"not a docx at all", mime=DOCX_MIME), settings)
    assert excinfo.value.code == "docx_unreadable"


# ---------------------------------------------------------------------- XLSX
def test_xlsx_extracts_sheets_and_rows(settings: Settings) -> None:
    pytest.importorskip("openpyxl")
    document = extract(ExtractionRequest(data=default_xlsx(), mime=XLSX_MIME), settings)

    assert document.status == STATUS_EXTRACTED
    assert document.meta["sheets_total"] == 2
    text = document.text
    assert SYNTHETIC_CADASTRAL in text
    assert SYNTHETIC_AREA in text
    locations = " ".join(fragment.location or "" for fragment in document.fragments)
    assert "Объект" in locations and "Расчёт" in locations
    # строка заголовка не превращается в факт
    assert not any(fragment.text.startswith("Показатель: Показатель") for fragment in document.fragments)


def test_xlsx_corrupted_file_is_reported(settings: Settings) -> None:
    pytest.importorskip("openpyxl")
    with pytest.raises(ExtractionError) as excinfo:
        extract(ExtractionRequest(data=b"PK\x03\x04broken", mime=XLSX_MIME), settings)
    assert excinfo.value.code == "xlsx_unreadable"


# ----------------------------------------------------------------------- PDF
def _pdf_or_skip():
    return pytest.importorskip("pypdf", reason="pypdf не установлен в этом runtime")


def test_pdf_with_text_layer_extracts_pages(settings: Settings) -> None:
    _pdf_or_skip()
    document = extract(ExtractionRequest(data=default_pdf(), mime="application/pdf"), settings)

    assert document.status == STATUS_EXTRACTED
    assert document.engine == "text_layer"
    assert document.pages == 3
    assert "Кадастровый номер" in document.text
    assert SYNTHETIC_CADASTRAL in document.text
    pages = {fragment.page for fragment in document.fragments}
    assert pages <= {1, 2, 3} and len(pages) >= 2
    assert document.confidence is None


def test_pdf_without_text_layer_requires_review(settings: Settings) -> None:
    _pdf_or_skip()
    document = extract(
        ExtractionRequest(data=make_text_pdf([""]), mime="application/pdf"), settings
    )
    assert document.status == STATUS_REQUIRES_REVIEW
    assert "no_text_layer" in document.reasons
    assert any("no_text_layer" in warning for warning in document.warnings)


def test_pdf_corrupted_file_is_reported(settings: Settings) -> None:
    _pdf_or_skip()
    with pytest.raises(ExtractionError) as excinfo:
        extract(ExtractionRequest(data=b"%PDF-1.7 broken", mime="application/pdf"), settings)
    assert excinfo.value.code == "pdf_unreadable"


def test_pdf_fixture_structure_is_valid() -> None:
    """Структурная проверка синтетического PDF без pypdf: xref → объекты."""
    data = default_pdf()
    assert data.startswith(b"%PDF-1.7")
    assert data.rstrip().endswith(b"%%EOF")
    startxref = data.rsplit(b"startxref", 1)[1].split()[0]
    offset = int(startxref)
    assert data[offset : offset + 4] == b"xref"
    xref_block = data[offset:].split(b"trailer")[0]
    lines = [line for line in xref_block.splitlines()[2:] if line.strip()]
    checked = 0
    for line in lines:
        parts = line.split()
        if len(parts) < 3 or parts[2] == b"f":  # свободная запись таблицы
            continue
        entry_offset = int(parts[0])
        header = data[entry_offset : entry_offset + 20]
        assert header.split(b" ")[0].isdigit(), header
        assert b"obj" in header
        checked += 1
    assert checked >= 4


# --------------------------------------------------------------------- текст
def test_text_extraction_utf8(settings: Settings) -> None:
    document = extract(ExtractionRequest(data=text_file(), mime="text/plain"), settings)
    assert document.status == STATUS_EXTRACTED
    assert SYNTHETIC_CADASTRAL in document.text
    assert document.meta["encoding"] in ("utf-8", "utf-8-sig")


def test_text_extraction_cp1251_fallback(settings: Settings) -> None:
    payload = "Кадастровый номер: 77:01:0000001:1".encode("cp1251")
    document = extract(ExtractionRequest(data=payload, mime="text/plain"), settings)
    assert document.status == STATUS_EXTRACTED
    assert "Кадастровый номер" in document.text
    assert any("encoding_guessed" in warning for warning in document.warnings)


# ------------------------------------------------------------------- pipeline
@pytest.mark.parametrize(
    ("mime", "filename"),
    [
        ("application/msword", "old.doc"),
        ("application/vnd.ms-excel", "old.xls"),
    ],
)
def test_legacy_office_formats_rejected(settings: Settings, mime: str, filename: str) -> None:
    with pytest.raises(ExtractionError) as excinfo:
        resolve_mime(mime, filename)
    assert excinfo.value.code == "unsupported_legacy_format"


def test_unsupported_mime_rejected(settings: Settings) -> None:
    with pytest.raises(ExtractionError) as excinfo:
        extract(ExtractionRequest(data=b"data", mime="application/x-executable"), settings)
    assert excinfo.value.code == "unsupported_mime"


def test_generic_mime_resolved_by_extension(settings: Settings) -> None:
    document = extract(
        ExtractionRequest(data=default_docx(), mime="application/octet-stream", filename="scan.docx"),
        settings,
    )
    assert document.status == STATUS_EXTRACTED


def test_empty_document_rejected(settings: Settings) -> None:
    with pytest.raises(ExtractionError) as excinfo:
        extract(ExtractionRequest(data=b"", mime="application/pdf"), settings)
    assert excinfo.value.code == "empty_document"


def test_document_size_limit(settings: Settings) -> None:
    small = _settings(max_extract_bytes=10)
    with pytest.raises(ExtractionError) as excinfo:
        extract(ExtractionRequest(data=default_docx(), mime=DOCX_MIME), small)
    assert excinfo.value.code == "document_too_large"
    assert excinfo.value.status == 413


def test_image_without_ocr_reports_ocr_unavailable(settings: Settings) -> None:
    document = extract(
        ExtractionRequest(data=b"\x89PNG\r\n\x1a\nfake", mime="image/png"),
        _settings(ocr_enabled=False),
    )
    assert document.status == STATUS_OCR_UNAVAILABLE
    assert document.reasons == ["ocr_disabled"]
    assert document.confidence is None
    assert document.contract_status == "requires_review"


def test_image_with_tesseract_recognizes_russian(settings: Settings) -> None:
    """OCR реально распознаёт русский текст, когда он включён.

    Тест работает только там, где есть бинарник tesseract и языковые пакеты
    (образ intelligence); иначе помечается skip, а не притворяется успехом.
    """
    if shutil.which("tesseract") is None:
        pytest.skip("tesseract не установлен в этом окружении")
    from tests.fixtures import make_image  # noqa: PLC0415

    document = extract(
        ExtractionRequest(data=make_image("Рыночная стоимость"), mime="image/png"),
        _settings(ocr_enabled=True, ocr_languages="rus+eng"),
    )
    assert document.status == STATUS_EXTRACTED, document.reasons
    text = (document.text or "").lower()
    assert "стоимость" in text or "рыночная" in text, text[:200]
    assert document.engine in {"ocr", "tesseract", "tesseract-ocr"}, document.engine


def test_structured_status_never_downgrades_extraction(settings: Settings) -> None:
    document = extract(ExtractionRequest(data=default_docx(), mime=DOCX_MIME), settings)
    schema = {
        "type": "object",
        "properties": {"unknown_field": {"type": "string", "description": "Нет такого поля"}},
        "required": ["unknown_field"],
    }
    structured = apply_structured(document, schema)
    assert structured is not None
    assert document.status == STATUS_REQUIRES_REVIEW
    assert "missing_required" in document.reasons
