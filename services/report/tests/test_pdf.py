"""PDF: реальная конвертация LibreOffice; при отсутствии — skip с явной причиной."""

from __future__ import annotations

import glob
import os
import tempfile

import pytest

from app.rendering import RenderError
from app.rendering.docx_renderer import render_docx
from app.rendering.pdf import PdfConverter
from support import build_test_context


def _docx_bytes(payload) -> bytes:
    return render_docx(build_test_context(payload))


@pytest.fixture(scope="module")
def converter() -> PdfConverter:
    return PdfConverter(
        soffice_bin=os.environ.get("REPORT_SOFFICE_BIN", ""),
        timeout_seconds=int(os.environ.get("REPORT_RENDER_TIMEOUT_SECONDS", "120")),
    )


def test_pdf_conversion_produces_real_pdf(converter, draft_payload):
    available, detail = converter.available()
    if not available:
        pytest.skip(f"LibreOffice недоступен: {detail}")

    data = converter.convert(_docx_bytes(draft_payload))

    assert data.startswith(b"%PDF-"), "выходной файл должен начинаться с %PDF-"
    assert len(data) > 1000, "PDF подозрительно мал"
    assert b"/Type" in data and b"Page" in data
    assert b"%%EOF" in data[-2048:]


def test_pdf_conversion_cleans_temp_directory(converter, draft_payload):
    available, detail = converter.available()
    if not available:
        pytest.skip(f"LibreOffice недоступен: {detail}")

    pattern = os.path.join(tempfile.gettempdir(), "ocenka-report-pdf-*")
    before = set(glob.glob(pattern))
    converter.convert(_docx_bytes(draft_payload))
    after = set(glob.glob(pattern))
    assert after - before == set(), "временная директория конвертации не удалена"


def test_pdf_converter_unavailable_fails_honestly(monkeypatch):
    converter = PdfConverter(soffice_bin="", timeout_seconds=5)
    monkeypatch.setattr(converter, "resolve_binary", lambda: None)
    with pytest.raises(RenderError) as info:
        converter.convert(b"PK\x03\x04 not a real docx")
    assert info.value.code == "renderer_unavailable"
    assert info.value.retryable is True


def test_pdf_converter_rejects_empty_source(monkeypatch):
    converter = PdfConverter(soffice_bin="", timeout_seconds=5)
    monkeypatch.setattr(converter, "resolve_binary", lambda: "/usr/bin/soffice")
    with pytest.raises(RenderError) as info:
        converter.convert(b"")
    assert info.value.code == "pdf_empty_source"
