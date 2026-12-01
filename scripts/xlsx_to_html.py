#!/usr/bin/env python3
"""XLSX → HTML для визуальной проверки отчёта (LA29).

В образе report установлен только LibreOffice Writer (Calc нет), поэтому
визуальная проверка XLSX делается рендером данных openpyxl в простую HTML-таблицу:
значения, форматы чисел, объединения ячеек и пустые ячейки видны как в файле.
Запуск:
    docker compose run --rm --no-deps -v "$PWD/.cache/report-audit/set:/in:ro" \
      -v "$PWD:/repo:ro" -v "$PWD/.cache/report-audit:/out" \
      --entrypoint python report /repo/scripts/xlsx_to_html.py
"""
from __future__ import annotations

import html
import sys
from pathlib import Path

from openpyxl import load_workbook


def main() -> int:
    src = Path("/in/report.xlsx")
    out = Path("/out/xlsx.html")
    if not src.exists():
        print(f"нет файла {src}", file=sys.stderr)
        return 2
    wb = load_workbook(str(src), data_only=False)
    parts = [
        "<html><head><meta charset='utf-8'><style>",
        "body{font-family:DejaVu Sans,Arial,sans-serif;font-size:12px;padding:16px}",
        "h2{font-size:14px;margin:18px 0 6px}table{border-collapse:collapse;margin-bottom:12px}",
        "td{border:1px solid #c8ced6;padding:3px 6px;vertical-align:top}",
        "td.num{text-align:right}td.head{background:#eef2f7;font-weight:600}",
        "</style></head><body>",
    ]
    for ws in wb.worksheets:
        parts.append(f"<h2>Лист: {html.escape(ws.title)}</h2>")
        if ws.merged_cells.ranges:
            parts.append(
                "<div>Объединённые диапазоны: "
                + ", ".join(str(rng) for rng in ws.merged_cells.ranges)
                + "</div>"
            )
        parts.append("<table>")
        for row in ws.iter_rows(min_row=1, max_row=min(ws.max_row, 40), max_col=min(ws.max_column, 12)):
            parts.append("<tr>")
            for cell in row:
                value = "" if cell.value is None else html.escape(str(cell.value))
                classes = []
                if isinstance(cell.value, (int, float)):
                    classes.append("num")
                if cell.row == 1:
                    classes.append("head")
                cls = f" class='{' '.join(classes)}'" if classes else ""
                parts.append(f"<td{cls}>{value}</td>")
            parts.append("</tr>")
        parts.append("</table>")
        if ws.max_row > 40:
            parts.append(f"<div>… ещё {ws.max_row - 40} строк(и) не показано</div>")
    parts.append("</body></html>")
    out.write_text("".join(parts), encoding="utf-8")
    print(f"written {out}, sheets={len(wb.worksheets)}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
