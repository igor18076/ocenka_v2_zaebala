"""Детерминированная генерация текста и LLM-адаптер."""

from app.generation.deterministic import (
    ApprovedFact,
    GeneratedSection,
    GenerationResult,
    collect_calculation_numbers,
    generate_deterministic,
    prepare_facts,
)
from app.generation.llm import (
    LLMResponseError,
    LLMResult,
    LLMUnavailable,
    availability_reason,
    generate_sections_llm,
    guard_sections,
    is_available,
    sanitize_source_text,
)
from app.generation.service import generate
from app.generation.templates import (
    DEFAULT_TEMPLATE_CODE,
    TEMPLATES,
    SectionSpec,
    TemplateSpec,
    get_template,
    required_sections,
    template_codes,
)

__all__ = [
    "DEFAULT_TEMPLATE_CODE",
    "LLMResponseError",
    "LLMResult",
    "LLMUnavailable",
    "TEMPLATES",
    "ApprovedFact",
    "GeneratedSection",
    "GenerationResult",
    "SectionSpec",
    "TemplateSpec",
    "availability_reason",
    "collect_calculation_numbers",
    "generate",
    "generate_deterministic",
    "generate_sections_llm",
    "get_template",
    "guard_sections",
    "is_available",
    "prepare_facts",
    "required_sections",
    "sanitize_source_text",
    "template_codes",
]
