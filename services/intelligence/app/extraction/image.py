"""OCR изображений (``pytesseract``) с честной деградацией.

OCR выполняется только когда ``OCR_ENABLED=true`` и в образе есть бинарник
``tesseract``. Иначе возвращается статус ``ocr_unavailable`` с причиной —
имитировать распознавание запрещено.
"""

from __future__ import annotations

import io

from app.extraction.types import (
    ENGINE_OCR,
    STATUS_EXTRACTED,
    STATUS_OCR_UNAVAILABLE,
    STATUS_REQUIRES_REVIEW,
    ExtractionDocument,
    ExtractionError,
    Fragment,
    fragment_id,
)


def _ocr_unavailable(reason: str, message: str, warnings: list[str]) -> ExtractionDocument:
    warnings.append(f"{reason}: {message}")
    return ExtractionDocument(
        status=STATUS_OCR_UNAVAILABLE,
        engine=ENGINE_OCR,
        fragments=[],
        warnings=warnings,
        reasons=[reason],
        pages=1,
        confidence=None,
        meta={"ocr": "unavailable", "reason": reason},
    )


def extract_image(
    data: bytes,
    *,
    enabled: bool,
    languages: str = "rus+eng",
    timeout: float = 60.0,
    max_fragments: int = 5_000,
) -> ExtractionDocument:
    warnings: list[str] = []

    if not enabled:
        return _ocr_unavailable(
            "ocr_disabled",
            "OCR выключен (OCR_ENABLED=false); факты нужно внести вручную "
            "или включить OCR",
            warnings,
        )

    try:
        import pytesseract  # noqa: PLC0415 - ленивый импорт
        from PIL import Image  # noqa: PLC0415
    except ImportError:
        return _ocr_unavailable(
            "ocr_dependency_missing",
            "в runtime отсутствуют pytesseract/Pillow",
            warnings,
        )

    try:
        tesseract_version = str(pytesseract.get_tesseract_version())
    except Exception:  # noqa: BLE001 - бинарник недоступен или сломан
        return _ocr_unavailable(
            "tesseract_binary_missing",
            "бинарник tesseract не найден в образе",
            warnings,
        )

    try:
        image = Image.open(io.BytesIO(data))
        image.load()
    except Exception as exc:  # noqa: BLE001 - повреждённое изображение
        raise ExtractionError(
            "image_unreadable", "image could not be decoded"
        ) from exc

    if image.mode not in ("RGB", "L"):
        image = image.convert("RGB")

    try:
        payload = pytesseract.image_to_data(
            image,
            lang=languages,
            output_type=pytesseract.Output.DICT,
            timeout=timeout,
            config="--psm 3",
        )
    except RuntimeError as exc:
        # TesseractError наследуется от RuntimeError; таймаут — тоже RuntimeError
        message = str(exc).lower()
        if "timeout" in message or "timed out" in message:
            raise ExtractionError(
                "ocr_timeout",
                "OCR exceeded the configured timeout",
                status=504,
                retryable=True,
            ) from exc
        raise ExtractionError(
            "ocr_failed", "OCR engine failed to process the image", status=422
        ) from exc
    except Exception as exc:  # noqa: BLE001
        raise ExtractionError(
            "ocr_failed", "OCR engine failed to process the image", status=422
        ) from exc

    texts = payload.get("text") or []
    confs = payload.get("conf") or []
    blocks = payload.get("block_num") or []
    pars = payload.get("par_num") or []
    lines = payload.get("line_num") or []

    grouped: dict[tuple[int, int, int], list[tuple[str, float]]] = {}
    for index, raw_text in enumerate(texts):
        word = str(raw_text).strip()
        if not word:
            continue
        try:
            confidence = float(confs[index])
        except (IndexError, TypeError, ValueError):
            confidence = -1.0
        key = (
            int(blocks[index]) if index < len(blocks) else 0,
            int(pars[index]) if index < len(pars) else 0,
            int(lines[index]) if index < len(lines) else 0,
        )
        grouped.setdefault(key, []).append((word, confidence))

    fragments: list[Fragment] = []
    line_confidences: list[float] = []
    for index, (key, words) in enumerate(sorted(grouped.items()), start=1):
        if len(fragments) >= max_fragments:
            warnings.append(
                f"fragments_truncated: обработано {max_fragments} фрагментов"
            )
            break
        line_text = " ".join(word for word, _ in words).strip()
        if not line_text:
            continue
        word_confs = [c for _, c in words if c >= 0]
        line_confidence = (
            round(sum(word_confs) / len(word_confs) / 100.0, 3) if word_confs else None
        )
        if line_confidence is not None:
            line_confidences.append(line_confidence)
        fragments.append(
            Fragment(
                fragment_id=fragment_id(page=1, index=index, text=line_text),
                text=line_text,
                page=1,
                location=f"image line {key[2] + 1}",
                kind="ocr_line",
                meta={"confidence": line_confidence} if line_confidence is not None else {},
            )
        )

    if not fragments:
        warnings.append(
            "no_text_recognized: на изображении не распознан текст; "
            "требуется проверка экспертом"
        )
        return ExtractionDocument(
            status=STATUS_REQUIRES_REVIEW,
            engine=ENGINE_OCR,
            fragments=[],
            warnings=warnings,
            reasons=["no_text_recognized"],
            pages=1,
            confidence=None,
            meta={"ocr": "tesseract", "tesseract_version": tesseract_version},
        )

    document_confidence = (
        round(sum(line_confidences) / len(line_confidences), 3)
        if line_confidences
        else None
    )
    if document_confidence is not None and document_confidence < 0.6:
        warnings.append(
            f"low_ocr_confidence: средняя уверенность {document_confidence:.2f}; "
            "результат требует экспертной проверки"
        )

    return ExtractionDocument(
        status=STATUS_EXTRACTED,
        engine=ENGINE_OCR,
        fragments=fragments,
        warnings=warnings,
        reasons=[],
        pages=1,
        confidence=document_confidence,
        meta={"ocr": "tesseract", "tesseract_version": tesseract_version},
    )


__all__ = ["extract_image"]
