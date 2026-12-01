#!/usr/bin/env python3
"""Программная проверка артефактов отчёта (DOCX/PDF/XLSX) для LA29.

Запускается в контейнере report (там есть python-docx и openpyxl):
    docker compose run --rm --no-deps \
      -v "$PWD/backups/s3/audit:/work:ro" -v "$PWD/.cache/report-audit:/out" \
      --entrypoint python report /out/report-audit.py

Проверяет: структуру DOCX (заголовки, таблицы, кириллица, переносы страниц,
изображения), PDF (сигнатура, число страниц, наличие шрифтов/xref), XLSX (листы,
заполненность, числовые форматы, формулы). Результат — JSON + текстовые дампы,
по которым затем делается визуальная проверка.
"""
from __future__ import annotations

import json
import re
import sys
import zipfile
from pathlib import Path

WORK = Path("/work")
OUT = Path("/out")
OUT.mkdir(parents=True, exist_ok=True)

result: dict[str, object] = {"files": {}, "checks": [], "failures": 0}


def check(name: str, ok: bool, detail: str = "") -> None:
    result["checks"].append({"name": name, "ok": ok, "detail": detail})
    if not ok:
        result["failures"] = int(result["failures"]) + 1
    print(("PASS  " if ok else "FAIL  ") + name + (f" — {detail}" if detail else ""))


def audit_docx(path: Path) -> None:
    from docx import Document  # noqa: PLC0415

    doc = Document(str(path))
    paras = [p.text.strip() for p in doc.paragraphs if p.text.strip()]
    headings = [p.text.strip() for p in doc.paragraphs if p.style and p.style.name.startswith("Heading")]
    tables = doc.tables
    table_cells = sum(len(t.rows) * len(t.columns) for t in tables)
    cyrillic = any(re.search(r"[А-Яа-яЁё]", p) for p in paras)
    money = [p for p in paras if "₽" in p or "руб" in p.lower()]
    with zipfile.ZipFile(path) as zf:
        names = zf.namelist()
        document_xml = zf.read("word/document.xml").decode("utf-8", "ignore")
    page_breaks = document_xml.count('w:type="page"')
    images = [n for n in names if n.startswith("word/media/")]
    result["files"]["docx"] = {
        "paragraphs": len(paras),
        "headings": len(headings),
        "tables": len(tables),
        "table_cells": table_cells,
        "images": len(images),
        "page_breaks": page_breaks,
        "headings_sample": headings[:10],
        "money_paragraphs": money[:5],
    }
    (OUT / "docx-text.txt").write_text("\n".join(paras), encoding="utf-8")
    check("DOCX: файл читается python-docx", True)
    check("DOCX: есть заголовки разделов", len(headings) >= 3, f"headings={len(headings)}")
    check("DOCX: текст на кириллице", cyrillic)
    check("DOCX: есть таблицы", len(tables) >= 1, f"tables={len(tables)}")
    check("DOCX: таблицы заполнены", table_cells >= 10, f"cells={table_cells}")
    check("DOCX: есть денежные значения", len(money) >= 1, f"money_paragraphs={len(money)}")
    check("DOCX: есть переносы страниц", page_breaks >= 1, f"page_breaks={page_breaks}")
    check("DOCX: есть изображения (графики)", len(images) >= 1, f"images={len(images)}")


def audit_pdf(path: Path) -> None:
    raw = path.read_bytes()
    latin = raw.decode("latin-1")
    pages = len(re.findall(r"/Type\s*/Page(?![s])", latin))
    result["files"]["pdf"] = {
        "bytes": len(raw),
        "pages": pages,
        "has_xref": "xref" in latin,
        "has_eof": latin.rstrip().endswith("%%EOF"),
        "has_fonts": "/Font" in latin,
        "flate_streams": latin.count("FlateDecode"),
    }
    check("PDF: сигнатура %PDF", raw[:5] == b"%PDF-")
    check("PDF: страницы найдены", pages >= 2, f"pages={pages}")
    check("PDF: xref и EOF корректны", ("xref" in latin) and latin.rstrip().endswith("%%EOF"))
    check("PDF: встроенные шрифты", "/Font" in latin)
    check("PDF: размер не нулевой", len(raw) > 10000, f"bytes={len(raw)}")


def audit_xlsx(path: Path) -> None:
    from openpyxl import load_workbook  # noqa: PLC0415

    wb = load_workbook(str(path), data_only=False)
    sheets = []
    formulas = 0
    nonempty = 0
    number_formats = set()
    for ws in wb.worksheets:
        cells = 0
        for row in ws.iter_rows():
            for cell in row:
                if cell.value is None:
                    continue
                nonempty += 1
                cells += 1
                if isinstance(cell.value, str) and cell.value.startswith("="):
                    formulas += 1
                if cell.number_format and cell.number_format != "General":
                    number_formats.add(cell.number_format)
        sheets.append({"title": ws.title, "rows": ws.max_row, "cols": ws.max_column, "cells": cells})
    result["files"]["xlsx"] = {
        "sheets": sheets,
        "nonempty_cells": nonempty,
        "formulas": formulas,
        "number_formats": sorted(number_formats)[:10],
    }
    check("XLSX: листы есть", len(sheets) >= 1, f"sheets={len(sheets)}")
    check("XLSX: данные заполнены", nonempty >= 20, f"cells={nonempty}")
    check("XLSX: числовые форматы заданы", len(number_formats) >= 1, f"formats={len(number_formats)}")


def main() -> int:
    docx = WORK / "report.docx"
    pdf = WORK / "report.pdf"
    xlsx = WORK / "report.xlsx"
    for path, fn in ((docx, audit_docx), (pdf, audit_pdf), (xlsx, audit_xlsx)):
        if not path.exists():
            check(f"{path.name}: файл присутствует", False)
            continue
        try:
            fn(path)
        except Exception as exc:  # noqa: BLE001 - артефакт может быть повреждён
            check(f"{path.name}: разбор без ошибок", False, f"{type(exc).__name__}: {exc}")
    (OUT / "report-audit.json").write_text(json.dumps(result, ensure_ascii=False, indent=2), encoding="utf-8")
    print(f"\nИтого: {len(result['checks'])} проверок, {result['failures']} провалено")
    return 0 if result["failures"] == 0 else 1


if __name__ == "__main__":
    sys.exit(main())
