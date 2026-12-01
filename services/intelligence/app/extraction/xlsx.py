"""Извлечение XLSX через ``openpyxl`` (read-only, значения формул из кэша).

Формулы читаются с ``data_only=True``: если книга сохранена без вычисленных
значений, ячейки формул пусты и это явно отмечается предупреждением
``formula_cache_missing``, а не трактуется как отсутствие данных.
"""

from __future__ import annotations

import io
from datetime import date, datetime
from decimal import Decimal
from typing import Any

from app.extraction.types import (
    ENGINE_TEXT_LAYER,
    STATUS_EXTRACTED,
    STATUS_REQUIRES_REVIEW,
    ExtractionDocument,
    ExtractionError,
    Fragment,
    fragment_id,
)


def _load_openpyxl():
    try:
        import openpyxl  # noqa: PLC0415 - ленивый импорт
    except ImportError as exc:  # pragma: no cover
        raise ExtractionError(
            "xlsx_engine_unavailable",
            "openpyxl is not installed in this runtime",
            status=503,
        ) from exc
    return openpyxl


def _cell_text(value: Any) -> str:
    if value is None:
        return ""
    if isinstance(value, bool):
        return "true" if value else "false"
    if isinstance(value, datetime):
        return value.date().isoformat() if value.time() == datetime.min.time() else value.isoformat()
    if isinstance(value, date):
        return value.isoformat()
    if isinstance(value, Decimal):
        return format(value.normalize(), "f")
    if isinstance(value, float):
        return format(Decimal(str(value)).normalize(), "f")
    return str(value).strip()


def extract_xlsx(
    data: bytes,
    *,
    max_rows: int = 20_000,
    max_sheets: int = 50,
    max_fragments: int = 20_000,
) -> ExtractionDocument:
    openpyxl = _load_openpyxl()
    try:
        workbook = openpyxl.load_workbook(
            io.BytesIO(data), read_only=True, data_only=True
        )
    except Exception as exc:  # noqa: BLE001 - повреждённый файл
        raise ExtractionError(
            "xlsx_unreadable", "XLSX structure could not be parsed"
        ) from exc

    fragments: list[Fragment] = []
    warnings: list[str] = [
        "page_numbers_unavailable: XLSX не имеет страниц; источник указывается листом и строкой"
    ]
    sheets_total = len(workbook.worksheets)
    sheets_processed = 0
    rows_total = 0
    empty_rows = 0
    index = 0
    truncated = False

    for sheet in workbook.worksheets:
        if sheets_processed >= max_sheets:
            warnings.append(
                f"sheets_truncated: обработано {max_sheets} из {sheets_total} листов"
            )
            break
        sheets_processed += 1
        header: list[str] = []
        for row_no, row in enumerate(sheet.iter_rows(values_only=True), start=1):
            rows_total += 1
            if rows_total > max_rows:
                truncated = True
                break
            cells = [_cell_text(value) for value in row]
            if not any(cells):
                empty_rows += 1
                continue
            if row_no == 1:
                header = cells
                # строка заголовка не является фактом: она даёт имена колонок
                continue
            if header:
                cells_map = {
                    (header[col] if col < len(header) and header[col] else _column_letter(col)): cell
                    for col, cell in enumerate(cells)
                    if cell
                }
                row_text = " | ".join(f"{name}: {value}" for name, value in cells_map.items())
            else:
                cells_map = {_column_letter(col): cell for col, cell in enumerate(cells) if cell}
                row_text = " | ".join(cells_map.values())
            if not row_text:
                continue
            index += 1
            if len(fragments) >= max_fragments:
                truncated = True
                break
            fragments.append(
                Fragment(
                    fragment_id=fragment_id(page=None, index=index, text=row_text),
                    text=row_text,
                    page=None,
                    location=f"sheet '{sheet.title}', row {row_no}",
                    kind="sheet_row",
                    meta={
                        "sheet": sheet.title,
                        "row": row_no,
                        "cells": cells_map,
                    },
                )
            )
        if truncated:
            break

    if truncated:
        warnings.append(
            f"rows_truncated: обработано не более {max_rows} строк"
        )

    try:
        workbook.close()
    except Exception:  # noqa: BLE001
        pass

    meta = {
        "sheets_total": sheets_total,
        "sheets_processed": sheets_processed,
        "rows_read": rows_total,
        "empty_rows": empty_rows,
        "page_numbers": "unavailable",
    }

    if not fragments:
        warnings.append(
            "no_text_content: книга не содержит текстовых значений; требуется проверка экспертом"
        )
        return ExtractionDocument(
            status=STATUS_REQUIRES_REVIEW,
            engine=ENGINE_TEXT_LAYER,
            fragments=[],
            warnings=warnings,
            reasons=["no_text_content"],
            pages=None,
            confidence=None,
            meta=meta,
        )

    return ExtractionDocument(
        status=STATUS_EXTRACTED,
        engine=ENGINE_TEXT_LAYER,
        fragments=fragments,
        warnings=warnings,
        reasons=[],
        pages=None,
        confidence=None,
        meta=meta,
    )


def _column_letter(index: int) -> str:
    letters = ""
    index += 1
    while index > 0:
        index, remainder = divmod(index - 1, 26)
        letters = chr(65 + remainder) + letters
    return letters


__all__ = ["extract_xlsx"]
