"""DOCX: открывается, содержит обязательные разделы, таблицы, кириллицу, нумерацию."""

from __future__ import annotations

import copy
import io

from docx import Document

from app.rendering.docx_renderer import render_docx
from support import build_test_context, make_template_docx

REQUIRED_SECTIONS = [
    "ОТЧЁТ ОБ ОЦЕНКЕ",
    "1. Задание на оценку",
    "2. Сведения об объекте оценки",
    "3. Аналоги (сравнительный подход)",
    "4. Корректировки",
    "5. Расчёт по подходам и согласование",
    "6. Разделы отчёта",
    "7. Источники",
    "8. Проверка (протокол findings)",
    "9. Ограничения",
    "10. Приложения",
    "11. Версия отчёта, дата, ответственный",
]


def _document_text(document: Document) -> str:
    paragraphs = "\n".join(paragraph.text for paragraph in document.paragraphs)
    tables = "\n".join(
        cell.text
        for table in document.tables
        for row in table.rows
        for cell in row.cells
    )
    return f"{paragraphs}\n{tables}"


def test_docx_opens_and_contains_required_sections(draft_payload):
    data = render_docx(build_test_context(draft_payload))
    assert data[:2] == b"PK", "DOCX должен быть zip-контейнером"

    document = Document(io.BytesIO(data))
    text = _document_text(document)

    for section in REQUIRED_SECTIONS:
        assert section in text, f"отсутствует раздел: {section}"

    assert len(document.tables) >= 6, "ожидаются таблицы разделов и корректировок"
    assert "Подход" in text and "Цена/м²" in text and "Важность" in text
    # В таблицах суммы без копеек; разделитель тысяч — неразрывный пробел.
    assert "23\u00a0840\u00a0000 ₽" in text
    assert "Сравнительный подход" in text
    assert "Аналог 1" in text or "Аналог 2" in text


def test_docx_contains_appraiser_from_profile(draft_payload):
    """CORE-15: ФИО и реквизиты СРО исполнителя попадают в отчёт."""
    payload = copy.deepcopy(draft_payload)
    payload["appraiser"] = {
        "full_name": "Иванов Иван Иванович",
        "sro_registry": "СРО «Эксперт»",
        "sro_number": "0001234",
        "email": "appraiser@example.test",
    }
    document = Document(io.BytesIO(render_docx(build_test_context(payload))))
    text = _document_text(document)
    assert "Исполнитель отчёта" in text
    assert "Иванов Иван Иванович" in text
    assert "СРО «Эксперт»" in text
    assert "0001234" in text


def test_docx_without_appraiser_has_no_empty_block(draft_payload):
    """Если профиль не заполнен, блок исполнителя не печатается."""
    payload = copy.deepcopy(draft_payload)
    payload.pop("appraiser", None)
    document = Document(io.BytesIO(render_docx(build_test_context(payload))))
    assert "Исполнитель отчёта" not in _document_text(document)


def test_docx_contains_cyrillic_and_sources(draft_payload):
    document = Document(io.BytesIO(render_docx(build_test_context(draft_payload))))
    text = _document_text(document)

    cyrillic = [char for char in text if "А" <= char <= "я" or char == "ё"]
    assert len(cyrillic) > 500, "документ должен содержать кириллический текст"

    # Источники: нумерация, URL, дата наблюдения, идентификатор наблюдения.
    assert "1. Синтетическая выгрузка рынка" in text
    assert "https://example.invalid/market/obs-syn-0001" in text
    assert "obs-syn-0001" in text
    assert "дата наблюдения: 05.10.2026" in text
    assert "дата получения: 06.10.2026" in text


def test_docx_notice_for_neutral_template(draft_payload):
    document = Document(io.BytesIO(render_docx(build_test_context(draft_payload))))
    text = _document_text(document)
    assert "Требует проверки методики и оформления" in text
    assert "встроенный нейтральный шаблон" in text.lower()
    assert "ЧЕРНОВИК" in text
    assert "электронная подпись не реализована" in text.lower()


def test_docx_final_without_builtin_notice(final_payload):
    context = build_test_context(final_payload, stage="final", template_is_builtin=False)
    document = Document(io.BytesIO(render_docx(context)))
    text = _document_text(document)
    assert "Требует проверки методики и оформления" not in text
    assert "ЧЕРНОВИК" not in text
    assert "Финальный" in text


def test_docx_footer_has_page_numbers(draft_payload):
    document = Document(io.BytesIO(render_docx(build_test_context(draft_payload))))
    footer_xml = document.sections[0].footer.paragraphs[0]._p.xml
    assert "PAGE" in footer_xml
    assert "NUMPAGES" in footer_xml
    footer_text = "".join(paragraph.text for paragraph in document.sections[0].footer.paragraphs)
    assert "стр." in footer_text
    assert "SYN-0001" in footer_text


def test_docx_uses_organization_template(draft_payload, tmp_path):
    template_path = make_template_docx(tmp_path / "template.docx")
    template_bytes = template_path.read_bytes()
    context = build_test_context(draft_payload, template_is_builtin=False)

    data = render_docx(context, template_bytes)
    document = Document(io.BytesIO(data))
    text = _document_text(document)

    assert "Шаблон организации (синтетический)" in text
    assert "{{project.code}}" not in text
    assert "{{REPORT_BODY}}" not in text
    assert "Маркер вставки тела" not in text
    assert "SYN-0001" in text
    assert "1. Задание на оценку" in text
    assert "7. Источники" in text


def test_docx_without_comparables(draft_payload):
    payload = copy.deepcopy(draft_payload)
    payload["comparables"] = []
    payload["sources"] = []
    document = Document(io.BytesIO(render_docx(build_test_context(payload))))
    text = _document_text(document)
    assert "Аналоги не представлены" in text
    assert "Источники не переданы" in text


def test_docx_control_characters_are_sanitized(draft_payload):
    payload = copy.deepcopy(draft_payload)
    payload["project"]["title"] = "Оценка\x07 объекта\x01 (синтетика)"
    payload["draft"]["sections"][0]["body"] = "Текст\x0bраздела\x0cс управляющими символами"
    data = render_docx(build_test_context(payload))
    document = Document(io.BytesIO(data))
    text = _document_text(document)
    assert "Оценка объекта" in text
    assert "\x07" not in text and "\x0b" not in text

def test_rent_table_for_income_calculation(draft_payload):
    """REP-06: доходный расчёт даёт таблицу аренды (Таблица 6) с PGI/NOI/стоимостью."""
    payload = copy.deepcopy(draft_payload)
    payload["calculation"]["method_code"] = "income.real_estate.v1"
    payload["calculation"]["inputs"] = {
        "income.area_m2": "200",
        "income.rent_per_m2_month": "1500",
        "income.vacancy_pct": "10",
        "income.opex_pct": "20",
        "income.cap_rate_pct": "12",
        "income.rent_analogs": [
            {"address": "ул. Лесная, 1", "rent_per_m2_month": "1500", "weight": "1", "source": "Синтетика"},
        ],
    }

    data = render_docx(build_test_context(payload))
    document = Document(io.BytesIO(data))
    # fmt_money разделяет тысячи неразрывным пробелом — нормализуем для проверок.
    text = _document_text(document).replace("\u00A0", " ")

    assert "Таблица 6. Аренда и доходный подход" in text
    assert "Потенциальный валовой доход (PGI)" in text
    assert "Чистый операционный доход (NOI)" in text
    # PGI = 200 × 1500 × 12 = 3 600 000; EGI = 3 240 000; NOI = 2 592 000;
    # C = 2 592 000 / 0.12 = 21 600 000.
    assert "3 600 000,00 ₽" in text
    assert "2 592 000,00 ₽" in text
    assert "21 600 000,00 ₽" in text
    assert "Арендные аналоги (справочно)" in text
    assert "ул. Лесная, 1" in text


def test_rent_table_absent_for_comparative(draft_payload):
    """Сравнительный расчёт не содержит таблицы аренды."""
    data = render_docx(build_test_context(draft_payload))
    text = _document_text(Document(io.BytesIO(data)))
    assert "Таблица 6. Аренда и доходный подход" not in text
