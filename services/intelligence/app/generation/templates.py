"""Реестр шаблонов разделов черновика.

Шаблон — это упорядоченный набор разделов с признаками обязательности и
требования к доказательствам. Один и тот же реестр используют генерация
(какие разделы создавать) и валидация (какие разделы обязательны).
"""

from __future__ import annotations

from dataclasses import dataclass, field

DEFAULT_TEMPLATE_CODE = "valuation_report_v1"
RULES_VERSION = "rules-v1"


@dataclass(frozen=True, slots=True)
class SectionSpec:
    code: str
    title: str
    required: bool = True
    requires_evidence: bool = False
    description: str = ""


@dataclass(frozen=True, slots=True)
class TemplateSpec:
    code: str
    name: str
    version: int
    description: str = ""
    sections: tuple[SectionSpec, ...] = field(default_factory=tuple)

    def required_codes(self) -> tuple[str, ...]:
        return tuple(section.code for section in self.sections if section.required)

    def section(self, code: str) -> SectionSpec | None:
        return next((item for item in self.sections if item.code == code), None)


VALUATION_REPORT_V1 = TemplateSpec(
    code="valuation_report_v1",
    name="Отчёт об оценке (полный набор разделов)",
    version=1,
    description=(
        "Детерминированный шаблон разделов из утверждённых фактов и расчёта. "
        "Ссылки на evidence_ids обязательны для разделов об объекте и источниках."
    ),
    sections=(
        SectionSpec(
            code="object_and_assignment",
            title="1. Объект оценки и задание на оценку",
            required=True,
            requires_evidence=True,
            description="Идентификация объекта, адрес, площадь, дата оценки, цель.",
        ),
        SectionSpec(
            code="facts",
            title="2. Утверждённые факты",
            required=True,
            requires_evidence=True,
            description="Перечень утверждённых фактов со ссылками на evidence_ids.",
        ),
        SectionSpec(
            code="comparables",
            title="3. Аналоги и рыночные данные",
            required=False,
            requires_evidence=False,
            description="Утверждённые аналоги из расчёта (только пересказ значений).",
        ),
        SectionSpec(
            code="calculation",
            title="4. Расчёт стоимости",
            required=True,
            requires_evidence=False,
            description="Подходы, веса и итоговая величина из расчёта valuation.",
        ),
        SectionSpec(
            code="conclusion",
            title="5. Вывод",
            required=True,
            requires_evidence=False,
            description="Итоговая величина и валюта; без собственных вычислений.",
        ),
        SectionSpec(
            code="sources",
            title="6. Источники",
            required=True,
            requires_evidence=True,
            description="Идентификаторы фактов и фрагменты базы знаний.",
        ),
        SectionSpec(
            code="limitations",
            title="7. Ограничения и допущения",
            required=False,
            requires_evidence=False,
            description="Технические ограничения подготовки текста.",
        ),
    ),
)

VALUATION_SUMMARY_V1 = TemplateSpec(
    code="valuation_summary_v1",
    name="Краткая справка о стоимости",
    version=1,
    description="Сокращённый шаблон: объект, расчёт, вывод.",
    sections=(
        SectionSpec(
            code="object_and_assignment",
            title="1. Объект оценки и задание на оценку",
            required=True,
            requires_evidence=True,
        ),
        SectionSpec(
            code="calculation",
            title="2. Расчёт стоимости",
            required=True,
            requires_evidence=False,
        ),
        SectionSpec(
            code="conclusion",
            title="3. Вывод",
            required=True,
            requires_evidence=False,
        ),
    ),
)

TEMPLATES: dict[str, TemplateSpec] = {
    VALUATION_REPORT_V1.code: VALUATION_REPORT_V1,
    VALUATION_SUMMARY_V1.code: VALUATION_SUMMARY_V1,
}


def get_template(code: str | None) -> TemplateSpec | None:
    if not code:
        return TEMPLATES.get(DEFAULT_TEMPLATE_CODE)
    return TEMPLATES.get(code)


def template_codes() -> tuple[str, ...]:
    return tuple(TEMPLATES.keys())


def required_sections(code: str | None) -> tuple[str, ...]:
    template = get_template(code)
    if template is None:
        return ()
    return template.required_codes()


def known_section_codes(code: str | None) -> tuple[str, ...]:
    template = get_template(code)
    if template is None:
        return ()
    return tuple(section.code for section in template.sections)


__all__ = [
    "DEFAULT_TEMPLATE_CODE",
    "RULES_VERSION",
    "SectionSpec",
    "TEMPLATES",
    "TemplateSpec",
    "VALUATION_REPORT_V1",
    "VALUATION_SUMMARY_V1",
    "get_template",
    "known_section_codes",
    "required_sections",
    "template_codes",
]
