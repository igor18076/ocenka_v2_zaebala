"""Сервис генерации: детерминированный шаблон + опциональная LLM.

Контракт ответа — надмножество ``draft.generated.v1``: HTTP-ответ содержит
``template_code``/``evidence_ids``/``prompt_hash``, а событие публикует только
поля, разрешённые схемой.
"""

from __future__ import annotations

from typing import Any

from app.config import Settings, get_settings
from app.generation.deterministic import generate_deterministic
from app.generation.llm import (
    LLMResponseError,
    LLMUnavailable,
    availability_reason,
    generate_sections_llm,
)
from app.generation.templates import DEFAULT_TEMPLATE_CODE, TEMPLATES, get_template
from app.obs.logging import get_logger
from app.problem import unprocessable

log = get_logger(__name__)

MAX_FACTS = 5_000


async def generate(
    payload: dict[str, Any],
    *,
    settings: Settings | None = None,
) -> dict[str, Any]:
    cfg = settings or get_settings()
    template_code = str(payload.get("template_code") or DEFAULT_TEMPLATE_CODE)
    # core может передать плейсхолдер "default": используем штатный шаблон.
    if template_code in ("default", "none", "null"):
        template_code = DEFAULT_TEMPLATE_CODE
    template = get_template(template_code)
    if template is None:
        raise unprocessable(
            "unknown_template",
            f"template_code '{template_code}' is not registered",
            field_errors=[
                {
                    "field": "template_code",
                    "code": "unknown_template",
                    "message": f"known: {sorted(TEMPLATES)}",
                }
            ],
        )

    facts = payload.get("facts")
    facts = facts if isinstance(facts, list) else []
    if len(facts) > MAX_FACTS:
        raise unprocessable(
            "too_many_facts", f"facts must not exceed {MAX_FACTS} items"
        )
    calculation = payload.get("calculation") if isinstance(payload.get("calculation"), dict) else {}
    context = payload.get("context") if isinstance(payload.get("context"), dict) else {}
    sources = payload.get("sources") if isinstance(payload.get("sources"), list) else []

    result = generate_deterministic(
        template_code=template_code,
        facts=facts,
        calculation=calculation,
        context=context,
        sources=sources,
    )
    warnings = list(result.warnings)
    generator = "deterministic"
    model_version: str | None = None
    prompt_digest: str | None = None
    sections = [section.to_payload() for section in result.sections]

    if len(sections) > cfg.max_sections_per_draft:
        raise unprocessable(
            "too_many_sections",
            f"template produces more than {cfg.max_sections_per_draft} sections",
        )

    allow_llm = bool(payload.get("allow_llm"))
    if allow_llm:
        reason = availability_reason(cfg)
        if reason is not None:
            warnings.append(f"llm_requested_but_unavailable:{reason}")
        else:
            approved_facts = [
                fact
                for fact in facts
                if isinstance(fact, dict) and str(fact.get("review_status") or "") == "approved"
            ]
            allowed_evidence = [
                str(fact.get("evidence_id") or fact.get("id"))
                for fact in approved_facts
                if fact.get("evidence_id") or fact.get("id")
            ]
            try:
                llm_result = await generate_sections_llm(
                    template=template,
                    facts=approved_facts,
                    calculation=calculation,
                    sources=sources,
                    allowed_evidence_ids=allowed_evidence,
                    settings=cfg,
                )
            except LLMUnavailable as exc:
                warnings.append(f"llm_fallback_to_deterministic:{exc.reason}")
                log.warning("llm unavailable, deterministic used", extra={"reason": exc.reason})
            except LLMResponseError as exc:
                warnings.append(f"llm_output_rejected:{exc.reason}")
                log.warning("llm output rejected", extra={"reason": exc.reason})
            else:
                sections = llm_result.sections
                generator = "llm"
                model_version = llm_result.model_version
                prompt_digest = llm_result.prompt_hash
                warnings.extend(llm_result.warnings)

    response: dict[str, Any] = {
        "status": "generated",
        "template_code": template.code,
        "generator": generator,
        "model_version": model_version,
        "sections": sections,
        "warnings": list(dict.fromkeys(warnings)),
        "evidence_ids": _collect_evidence_ids(sections),
        "numbers_count": sum(len(section.get("numbers") or []) for section in sections),
        "sections_count": len(sections),
    }
    if prompt_digest:
        response["prompt_hash"] = prompt_digest
    return response


def _collect_evidence_ids(sections: list[dict[str, Any]]) -> list[str]:
    collected: list[str] = []
    for section in sections:
        for evidence_id in section.get("evidence_ids") or []:
            value = str(evidence_id)
            if value not in collected:
                collected.append(value)
    return collected


__all__ = ["MAX_FACTS", "generate"]
