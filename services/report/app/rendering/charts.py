"""Диаграммы для DOCX без внешних зависимостей.

Образ report собирается офлайн и не содержит matplotlib/Pillow, поэтому PNG
формируется напрямую: zlib-сжатие строк + CRC32 (стандартный минимальный
кодировщик PNG). Этого достаточно для столбчатой диаграммы «результаты подходов»,
которая вставляется в отчёт как изображение.

Текст на диаграмме — только цифры (битовая матрица 5×7): подписи подходов и
расшифровка цветов вынесены в подпись под рисунком и в таблицу подходов, где
названия и суммы уже приведены словами.
"""
from __future__ import annotations

import struct
import zlib
from pathlib import Path
from typing import Iterable, Sequence

WIDTH = 900
HEIGHT = 320
MARGIN_LEFT = 60
MARGIN_RIGHT = 30
MARGIN_TOP = 30
MARGIN_BOTTOM = 60

BACKGROUND = (255, 255, 255)
AXIS = (0x33, 0x3F, 0x4C)
GRID = (0xD8, 0xDE, 0xE6)
BAR_COLORS = [
    (0x1F, 0x6F, 0xB2),
    (0x2E, 0x9E, 0x63),
    (0xC9, 0x7B, 0x1E),
    (0x7A, 0x4E, 0xA8),
    (0xB0, 0x3A, 0x5B),
]

# 5×7 битовая матрица цифр и символов, используемых в подписях значений.
_GLYPHS: dict[str, tuple[str, ...]] = {
    "0": ("01110", "10001", "10011", "10101", "11001", "10001", "01110"),
    "1": ("00100", "01100", "00100", "00100", "00100", "00100", "01110"),
    "2": ("01110", "10001", "00001", "00010", "00100", "01000", "11111"),
    "3": ("11110", "00001", "00001", "01110", "00001", "00001", "11110"),
    "4": ("00010", "00110", "01010", "10010", "11111", "00010", "00010"),
    "5": ("11111", "10000", "11110", "00001", "00001", "10001", "01110"),
    "6": ("00110", "01000", "10000", "11110", "10001", "10001", "01110"),
    "7": ("11111", "00001", "00010", "00100", "01000", "01000", "01000"),
    "8": ("01110", "10001", "10001", "01110", "10001", "10001", "01110"),
    "9": ("01110", "10001", "10001", "01111", "00001", "00010", "01100"),
    " ": ("00000",) * 7,
    ",": ("00000", "00000", "00000", "00000", "00110", "00100", "01000"),
    ".": ("00000", "00000", "00000", "00000", "00000", "01100", "01100"),
    "₽": ("11110", "10001", "10001", "11110", "10000", "10000", "10000"),
    "−": ("00000", "00000", "00000", "11111", "00000", "00000", "00000"),
    "%": ("11001", "11010", "00100", "01000", "10110", "00110", "00000"),
    "м": ("00000", "00000", "11110", "01001", "01001", "01011", "01010"),
    "л": ("00000", "00000", "01111", "01001", "01001", "01001", "10011"),
    "н": ("00000", "00000", "10001", "10001", "11111", "10001", "10001"),
}


class Canvas:
    """Минимальный RGB-холст с записью в PNG (filter type 0 для каждой строки)."""

    def __init__(self, width: int, height: int) -> None:
        self.width = width
        self.height = height
        self.pixels = [[BACKGROUND for _ in range(width)] for _ in range(height)]

    def rect(self, x: int, y: int, w: int, h: int, color: tuple[int, int, int]) -> None:
        x0 = max(0, x)
        y0 = max(0, y)
        x1 = min(self.width, x + w)
        y1 = min(self.height, y + h)
        for row in range(y0, y1):
            line = self.pixels[row]
            for col in range(x0, x1):
                line[col] = color

    def hline(self, x: int, y: int, w: int, color: tuple[int, int, int], thickness: int = 1) -> None:
        self.rect(x, y, w, thickness, color)

    def vline(self, x: int, y: int, h: int, color: tuple[int, int, int], thickness: int = 1) -> None:
        self.rect(x, y, thickness, h, color)

    def text(self, x: int, y: int, value: str, color: tuple[int, int, int], scale: int = 2) -> None:
        """Рисует строку битовым шрифтом 5×7 (только символы из _GLYPHS)."""
        cursor = x
        for char in value:
            glyph = _GLYPHS.get(char)
            if glyph is None:
                cursor += 6 * scale
                continue
            for row_index, row in enumerate(glyph):
                for col_index, bit in enumerate(row):
                    if bit == "1":
                        self.rect(cursor + col_index * scale, y + row_index * scale, scale, scale, color)
            cursor += 6 * scale

    def png_bytes(self) -> bytes:
        raw = bytearray()
        for row in self.pixels:
            raw.append(0)  # filter type 0
            for pixel in row:
                raw.extend(pixel)
        compressed = zlib.compress(bytes(raw), 6)

        def chunk(tag: bytes, payload: bytes) -> bytes:
            return (
                struct.pack(">I", len(payload))
                + tag
                + payload
                + struct.pack(">I", zlib.crc32(tag + payload) & 0xFFFFFFFF)
            )

        header = struct.pack(">IIBBBBB", self.width, self.height, 8, 2, 0, 0, 0)
        return b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", header) + chunk(b"IDAT", compressed) + chunk(b"IEND", b"")


def format_compact(value: float) -> str:
    """Компактная подпись значения: 26.3 млн → '26.3 м₽'."""
    if value >= 1_000_000_000:
        return f"{value / 1_000_000_000:.1f}млрд₽"
    if value >= 1_000_000:
        return f"{value / 1_000_000:.1f}м₽"
    if value >= 1_000:
        return f"{value / 1_000:.0f}т₽"
    return f"{value:.0f}₽"


def bar_chart_png(bars: Sequence[tuple[str, float]], path: Path) -> Path:
    """Столбчатая диаграмма значений (например, подходы к оценке).

    bars — пары (подпись, значение); подписи не рисуются на холсте (кириллица
    вне битового шрифта), их расшифровывает подпись под рисунком.
    """
    canvas = Canvas(WIDTH, HEIGHT)
    plot_width = WIDTH - MARGIN_LEFT - MARGIN_RIGHT
    plot_height = HEIGHT - MARGIN_TOP - MARGIN_BOTTOM
    baseline = MARGIN_TOP + plot_height

    canvas.hline(MARGIN_LEFT, baseline, plot_width, AXIS, 2)
    canvas.vline(MARGIN_LEFT, MARGIN_TOP, plot_height, AXIS, 2)

    values = [abs(float(value)) for _, value in bars] or [0.0]
    peak = max(values) if max(values) > 0 else 1.0
    # Верхняя граница с запасом 10%, округлённая до «красивого» шага.
    top = peak * 1.1
    step = 10 ** (len(str(int(top))) - 1)
    top = ((int(top) + step - 1) // step) * step or 1

    # Горизонтальная сетка: 4 линии.
    for index in range(1, 5):
        y = baseline - int(plot_height * index / 4)
        canvas.hline(MARGIN_LEFT + 2, y, plot_width - 2, GRID, 1)
        canvas.text(MARGIN_LEFT - 52, y - 6, format_compact(top * index / 4), AXIS, 1)

    count = len(bars)
    slot = plot_width // max(count, 1)
    bar_width = max(30, min(120, int(slot * 0.5)))
    for index, (_, value) in enumerate(bars):
        magnitude = abs(float(value))
        height = int(plot_height * magnitude / top) if top else 0
        x = MARGIN_LEFT + slot * index + (slot - bar_width) // 2
        color = BAR_COLORS[index % len(BAR_COLORS)]
        canvas.rect(x, baseline - height, bar_width, height, color)
        label = format_compact(magnitude)
        canvas.text(x + 4, baseline - height - 18, label, color, 1)

    path.write_bytes(canvas.png_bytes())
    return path


def chart_bytes(bars: Iterable[tuple[str, float]]) -> bytes:
    """PNG в памяти (для тестов и вставки без временных файлов)."""
    import tempfile

    bars = list(bars)
    with tempfile.NamedTemporaryFile(suffix=".png", delete=True) as tmp:
        bar_chart_png(bars, Path(tmp.name))
        return Path(tmp.name).read_bytes()
