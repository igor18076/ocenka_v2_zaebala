"""Синтетические данные для unit-тестов генерации и валидации.

Все значения вымышлены; никаких реальных документов и заказчиков.
"""

from __future__ import annotations

EV_ADDRESS = "aaaaaaaa-0000-0000-0000-000000000001"
EV_AREA = "aaaaaaaa-0000-0000-0000-000000000002"
EV_CADASTRAL = "aaaaaaaa-0000-0000-0000-000000000003"
EV_CUSTOMER = "aaaaaaaa-0000-0000-0000-000000000004"
EV_UNKNOWN = "aaaaaaaa-0000-0000-0000-0000000000ff"

CALCULATION_ID = "bbbbbbbb-0000-0000-0000-000000000001"
DRAFT_REQUEST_ID = "cccccccc-0000-0000-0000-000000000001"
VALIDATION_REQUEST_ID = "dddddddd-0000-0000-0000-000000000001"

FACTS = [
    {
        "evidence_id": EV_ADDRESS,
        "field_key": "address",
        "label": "Адрес объекта",
        "value_type": "string",
        "value_text": "г. Тестовск, ул. Примерная, д. 1",
        "review_status": "approved",
    },
    {
        "evidence_id": EV_AREA,
        "field_key": "area_m2",
        "label": "Площадь, кв. м",
        "value_type": "number",
        "value_num": "214.6",
        "unit": "м2",
        "review_status": "approved",
    },
    {
        "evidence_id": EV_CADASTRAL,
        "field_key": "cadastral_no",
        "label": "Кадастровый номер",
        "value_type": "string",
        "value_text": "77:01:0000001:1",
        "review_status": "approved",
    },
    {
        "evidence_id": EV_CUSTOMER,
        "field_key": "customer",
        "label": "Заказчик",
        "value_type": "string",
        "value_text": "ООО Ромашка",
        "review_status": "proposed",
    },
]

EVIDENCE = [
    {"id": EV_ADDRESS, "review_status": "approved", "field_key": "address"},
    {"id": EV_AREA, "review_status": "approved", "field_key": "area_m2", "value_num": "214.6"},
    {"id": EV_CADASTRAL, "review_status": "approved", "field_key": "cadastral_no"},
    {"id": EV_CUSTOMER, "review_status": "proposed", "field_key": "customer"},
]

CALCULATION = {
    "calculation_id": CALCULATION_ID,
    "method_code": "comparative_real_estate",
    "method_version": 2,
    "currency": "RUB",
    "value": "23200000.00",
    "value_per_m2": "108107.18",
    "approaches": [
        {"code": "comparative", "value": "23200000.00", "weight": "100"},
    ],
    "comparables": [
        {
            "address": "г. Тестовск, ул. Примерная, д. 3",
            "price": "23000000.00",
            "area_m2": "210.0",
            "price_per_m2": "109523.81",
            "observed_at": "2026-01-15",
        },
        {
            "address": "г. Тестовск, ул. Примерная, д. 5",
            "price": "24000000.00",
            "area_m2": "220.0",
            "price_per_m2": "109090.91",
            "observed_at": "2026-02-01",
        },
    ],
}

CONTEXT = {
    "asset": {"kind": "apartment", "region": "Тестовская область"},
    "assignment": {
        "purpose": "определение рыночной стоимости",
        "value_type": "рыночная стоимость",
        "valuation_date": "2026-03-01",
        "customer": "ООО Ромашка",
    },
}

KNOWLEDGE_SOURCES = [
    {
        "source_id": "eeeeeeee-0000-0000-0000-000000000001",
        "chunk_id": "ffffffff-0000-0000-0000-000000000001",
        "title": "Методические рекомендации (синтетические)",
        "revision": 2,
        "page_from": 4,
        "score": 0.75,
    }
]


def generation_payload(**overrides):
    payload = {
        "draft_request_id": DRAFT_REQUEST_ID,
        "template_code": "valuation_report_v1",
        "facts": FACTS,
        "calculation": CALCULATION,
        "context": CONTEXT,
        "sources": KNOWLEDGE_SOURCES,
        "allow_llm": False,
    }
    payload.update(overrides)
    return payload


def validation_payload(sections, **overrides):
    payload = {
        "validation_request_id": VALIDATION_REQUEST_ID,
        "draft": {"template_code": "valuation_report_v1", "sections": sections},
        "calculation": CALCULATION,
        "evidence_ids": [EV_ADDRESS, EV_AREA, EV_CADASTRAL, EV_CUSTOMER],
        "evidence": EVIDENCE,
        "template_code": "valuation_report_v1",
        "valuation_date": "2026-03-01",
    }
    payload.update(overrides)
    return payload


__all__ = [
    "CALCULATION",
    "CALCULATION_ID",
    "CONTEXT",
    "DRAFT_REQUEST_ID",
    "EV_ADDRESS",
    "EV_AREA",
    "EV_CADASTRAL",
    "EV_CUSTOMER",
    "EV_UNKNOWN",
    "EVIDENCE",
    "FACTS",
    "KNOWLEDGE_SOURCES",
    "VALIDATION_REQUEST_ID",
    "generation_payload",
    "validation_payload",
]
