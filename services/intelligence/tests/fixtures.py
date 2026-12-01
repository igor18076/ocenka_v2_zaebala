"""Синтетические фикстуры документов (только вымышленные данные).

Реальные документы клиентов в тестах запрещены. Все файлы генерируются
программно в памяти:

* DOCX — ``python-docx`` (кириллица в абзацах и таблице);
* XLSX — ``openpyxl`` (кириллица в заголовках и значениях);
* PDF — собственный минимальный writer: Type0/Identity-H + ToUnicode CMap,
  поэтому текстовый слой с кириллицей извлекается без встроенных шрифтов;
* PNG — Pillow (опционально, только для OCR-тестов).

Данные фикстур: «ООО Ромашка» (синтетический заказчик), адрес
«г. Тестовск, ул. Примерная, д. 1», кадастровый номер «77:01:0000001:1».
"""

from __future__ import annotations

import io
import zlib
from decimal import Decimal
from typing import Iterable, Sequence

SYNTHETIC_TITLE = "Отчёт об оценке (синтетическая фикстура)"
SYNTHETIC_CUSTOMER = "ООО Ромашка"
SYNTHETIC_ADDRESS = "г. Тестовск, ул. Примерная, д. 1"
SYNTHETIC_CADASTRAL = "77:01:0000001:1"
SYNTHETIC_AREA = "214,6"
SYNTHETIC_VALUE = "23200000.00"


def make_docx(
    paragraphs: Sequence[str],
    *,
    table: Sequence[Sequence[str]] | None = None,
    title_style_heading: bool = True,
) -> bytes:
    """DOCX с абзацами и (опционально) таблицей."""
    from docx import Document  # noqa: PLC0415 - тестовая зависимость

    document = Document()
    for index, text in enumerate(paragraphs):
        if index == 0 and title_style_heading:
            document.add_heading(text, level=1)
        else:
            document.add_paragraph(text)
    if table:
        rows = list(table)
        if rows:
            grid = document.add_table(rows=len(rows), cols=len(rows[0]))
            for row_index, row in enumerate(rows):
                for col_index, value in enumerate(row):
                    grid.cell(row_index, col_index).text = value
    buffer = io.BytesIO()
    document.save(buffer)
    return buffer.getvalue()


def make_xlsx(sheets: dict[str, Sequence[Sequence[object]]]) -> bytes:
    """XLSX с несколькими листами."""
    from openpyxl import Workbook  # noqa: PLC0415 - тестовая зависимость

    workbook = Workbook()
    default = workbook.active
    first = True
    for name, rows in sheets.items():
        sheet = default if first else workbook.create_sheet()
        sheet.title = name[:31]
        first = False
        for row in rows:
            sheet.append(list(row))
    buffer = io.BytesIO()
    workbook.save(buffer)
    workbook.close()
    return buffer.getvalue()


def default_docx() -> bytes:
    return make_docx(
        [
            SYNTHETIC_TITLE,
            f"Заказчик: {SYNTHETIC_CUSTOMER}",
            f"Адрес объекта: {SYNTHETIC_ADDRESS}",
            f"Кадастровый номер: {SYNTHETIC_CADASTRAL}",
            f"Площадь, кв. м: {SYNTHETIC_AREA}",
            "Дата оценки: 01.03.2026",
            "Рыночная стоимость: 23 200 000,00 руб.",
        ],
        table=[
            ["Показатель", "Значение"],
            ["Площадь, кв. м", "214,6"],
            ["Дата оценки", "01.03.2026"],
        ],
    )


def default_xlsx() -> bytes:
    return make_xlsx(
        {
            "Объект": [
                ["Показатель", "Значение"],
                ["Кадастровый номер", SYNTHETIC_CADASTRAL],
                ["Адрес", SYNTHETIC_ADDRESS],
                ["Площадь, кв. м", SYNTHETIC_AREA],
            ],
            "Расчёт": [
                ["Показатель", "Значение"],
                ["Дата оценки", "01.03.2026"],
                ["Рыночная стоимость, руб.", Decimal("23200000.00")],
            ],
        }
    )


# --------------------------------------------------------------------- PDF
def _pdf_hex_cids(text: str, cid_by_char: dict[str, int]) -> str:
    return "".join(f"{cid_by_char[char]:04X}" for char in text)


def _to_unicode_cmap(cid_by_char: dict[str, int]) -> bytes:
    items = sorted((cid, char) for char, cid in cid_by_char.items())
    blocks: list[str] = []
    chunk_size = 100
    for start in range(0, len(items), chunk_size):
        chunk = items[start : start + chunk_size]
        lines = ["begincmap"]
        lines.append(
            "/CIDSystemInfo << /Registry (Adobe) /Ordering (UCS) /Supplement 0 >> def"
        )
        lines.append("/CMapName /Adobe-Identity-UCS def")
        lines.append("/CMapType 2 def")
        lines.append("1 begincodespacerange")
        lines.append("<0000> <FFFF>")
        lines.append("endcodespacerange")
        lines.append(f"{len(chunk)} beginbfchar")
        for cid, char in chunk:
            codepoint = ord(char)
            if codepoint <= 0xFFFF:
                target = f"{codepoint:04X}"
            else:  # вне BMP — UTF-16BE суррогатная пара
                value = codepoint - 0x10000
                high = 0xD800 + (value >> 10)
                low = 0xDC00 + (value & 0x3FF)
                target = f"{high:04X}{low:04X}"
            lines.append(f"<{cid:04X}> <{target}>")
        lines.append("endbfchar")
        lines.append("endcmap")
        blocks.append("\n".join(lines))
    return "\n".join(
        [
            "/CIDInit /ProcSet findresource begin",
            "12 dict begin",
            *blocks,
            "CMapName currentdict /CMap defineresource pop",
            "end",
            "end",
        ]
    ).encode("ascii")


def make_text_pdf(pages: Sequence[str], *, compressed: bool = False) -> bytes:
    """Валидный PDF с текстовым слоем (кириллица через ToUnicode CMap)."""
    if not pages:
        pages = [""]
    charset = sorted({char for page in pages for char in page if not char.isspace()})
    # пробел тоже нужен как CID
    if " " in {char for page in pages for char in page}:
        charset = sorted(set(charset) | {" "})
    cid_by_char = {char: index + 1 for index, char in enumerate(charset)}

    cmap = _to_unicode_cmap(cid_by_char)

    objects: list[bytes] = []

    def add(body: bytes) -> int:
        objects.append(body)
        return len(objects)

    # 1 — Catalog, 2 — Pages; заполняются позже
    objects.append(b"")
    objects.append(b"")
    font_type0_no = add(b"")
    cid_font_no = add(b"")
    descriptor_no = add(b"")
    cmap_no = add(b"@@CMAP@@")

    page_numbers: list[int] = []
    for page_text in pages:
        lines = page_text.split("\n") or [""]
        stream_lines = ["BT", "/F1 12 Tf", "16 TL", "50 800 Td"]
        first = True
        for line in lines:
            hex_text = _pdf_hex_cids(line, cid_by_char)
            if first:
                stream_lines.append(f"<{hex_text}> Tj")
                first = False
            else:
                stream_lines.append("T*")
                stream_lines.append(f"<{hex_text}> Tj")
        stream_lines.append("ET")
        raw_stream = "\n".join(stream_lines).encode("ascii")
        if compressed:
            payload = zlib.compress(raw_stream)
            content_no = add(
                b"<< /Length %d /Filter /FlateDecode >>\nstream\n" % len(payload)
                + payload
                + b"\nendstream"
            )
        else:
            content_no = add(
                b"<< /Length %d >>\nstream\n" % len(raw_stream)
                + raw_stream
                + b"\nendstream"
            )
        page_no = add(
            (
                f"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] "
                f"/Resources << /Font << /F1 {font_type0_no} 0 R >> >> "
                f"/Contents {content_no} 0 R >>"
            ).encode("ascii")
        )
        page_numbers.append(page_no)

    kids = " ".join(f"{number} 0 R" for number in page_numbers)
    objects[0] = b"<< /Type /Catalog /Pages 2 0 R >>"
    objects[1] = f"<< /Type /Pages /Kids [{kids}] /Count {len(page_numbers)} >>".encode(
        "ascii"
    )
    objects[font_type0_no - 1] = (
        f"<< /Type /Font /Subtype /Type0 /BaseFont /OcenkaSans /Encoding /Identity-H "
        f"/DescendantFonts [{cid_font_no} 0 R] /ToUnicode {cmap_no} 0 R >>"
    ).encode("ascii")
    objects[cid_font_no - 1] = (
        f"<< /Type /Font /Subtype /CIDFontType2 /BaseFont /OcenkaSans "
        f"/CIDSystemInfo << /Registry (Adobe) /Ordering (Identity) /Supplement 0 >> "
        f"/FontDescriptor {descriptor_no} 0 R /DW 1000 /W [] >>"
    ).encode("ascii")
    objects[descriptor_no - 1] = (
        b"<< /Type /FontDescriptor /FontName /OcenkaSans /Flags 4 "
        b"/FontBBox [0 0 1000 1000] /ItalicAngle 0 /Ascent 1000 /Descent 0 "
        b"/CapHeight 700 /StemV 80 >>"
    )
    objects[cmap_no - 1] = (
        b"<< /Length %d >>\nstream\n" % len(cmap) + cmap + b"\nendstream"
    )

    out = bytearray(b"%PDF-1.7\n%\xe2\xe3\xcf\xd3\n")
    offsets: list[int] = []
    for index, body in enumerate(objects, start=1):
        offsets.append(len(out))
        out += f"{index} 0 obj\n".encode("ascii") + body + b"\nendobj\n"

    xref_offset = len(out)
    out += f"xref\n0 {len(objects) + 1}\n".encode("ascii")
    out += b"0000000000 65535 f \n"
    for offset in offsets:
        out += f"{offset:010d} 00000 n \n".encode("ascii")
    out += (
        f"trailer\n<< /Size {len(objects) + 1} /Root 1 0 R >>\nstartxref\n"
        f"{xref_offset}\n%%EOF\n"
    ).encode("ascii")
    return bytes(out)


def default_pdf() -> bytes:
    return make_text_pdf(
        [
            f"{SYNTHETIC_TITLE}\nЗаказчик: {SYNTHETIC_CUSTOMER}",
            f"Адрес объекта: {SYNTHETIC_ADDRESS}\n"
            f"Кадастровый номер: {SYNTHETIC_CADASTRAL}\n"
            f"Площадь, кв. м: {SYNTHETIC_AREA}\n"
            "Дата оценки: 01.03.2026",
            f"Рыночная стоимость: {SYNTHETIC_VALUE} руб.",
        ]
    )


def make_image(text: str, *, width: int = 900, height: int = 220, font_path: str | None = None) -> bytes:
    """PNG с крупным текстом для OCR-теста (требует Pillow)."""
    from PIL import Image, ImageDraw, ImageFont  # noqa: PLC0415 - опционально

    image = Image.new("RGB", (width, height), "white")
    draw = ImageDraw.Draw(image)
    try:
        font = ImageFont.truetype(font_path, 64) if font_path else ImageFont.truetype(
            "DejaVuSans.ttf", 64
        )
    except Exception:  # noqa: BLE001 - нет шрифта: используем встроенный
        font = ImageFont.load_default()
    draw.text((20, 60), text, fill="black", font=font)
    buffer = io.BytesIO()
    image.save(buffer, format="PNG")
    return buffer.getvalue()


def docx_with_facts() -> bytes:
    """DOCX, из которого структурированное извлечение даёт однозначные факты."""
    return make_docx(
        [
            "Свидетельство о праве (синтетическая фикстура)",
            f"Кадастровый номер: {SYNTHETIC_CADASTRAL}",
            f"Площадь, кв. м: {SYNTHETIC_AREA}",
            "Дата оценки: 01.03.2026",
        ]
    )


def docx_with_ambiguous_area() -> bytes:
    """DOCX с двумя разными значениями площади — неоднозначность."""
    return make_docx(
        [
            "Выписка (синтетическая фикстура)",
            "Площадь, кв. м: 214,6",
            "Уточнение: площадь, кв. м: 218,3",
        ]
    )


def text_file() -> bytes:
    return (
        "Синтетический текстовый документ\n"
        f"Кадастровый номер: {SYNTHETIC_CADASTRAL}\n"
        f"Площадь, кв. м: {SYNTHETIC_AREA}\n"
    ).encode("utf-8")


def iter_fixtures() -> Iterable[tuple[str, bytes, str]]:
    """(имя, содержимое, mime) для интеграционных прогонов."""
    yield ("synthetic.docx", default_docx(), "application/vnd.openxmlformats-officedocument.wordprocessingml.document")
    yield ("synthetic.xlsx", default_xlsx(), "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
    yield ("synthetic.pdf", default_pdf(), "application/pdf")
    yield ("synthetic.txt", text_file(), "text/plain")


__all__ = [
    "SYNTHETIC_ADDRESS",
    "SYNTHETIC_AREA",
    "SYNTHETIC_CADASTRAL",
    "SYNTHETIC_CUSTOMER",
    "SYNTHETIC_TITLE",
    "SYNTHETIC_VALUE",
    "default_docx",
    "default_pdf",
    "default_xlsx",
    "docx_with_ambiguous_area",
    "docx_with_facts",
    "iter_fixtures",
    "make_docx",
    "make_image",
    "make_text_pdf",
    "make_xlsx",
    "text_file",
]
