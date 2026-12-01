"""Pydantic-схемы внутреннего API (соответствуют OpenAPI-контракту)."""

from __future__ import annotations

from typing import Any
from uuid import UUID

from pydantic import BaseModel, ConfigDict, Field


class ApiModel(BaseModel):
    model_config = ConfigDict(extra="allow", str_strip_whitespace=True)


# ---------------------------------------------------------------- извлечение
class ExtractRequest(ApiModel):
    document_id: UUID
    s3_bucket: str | None = None
    s3_key: str = Field(min_length=1, max_length=1024)
    mime: str | None = None
    sha256: str | None = Field(default=None, pattern=r"^[a-f0-9]{64}$")
    filename: str | None = Field(default=None, max_length=512)
    extract_schema: dict[str, Any] | None = None


class FragmentOut(ApiModel):
    fragment_id: str
    text: str
    kind: str = "block"
    page: int | None = None
    location: str | None = None
    meta: dict[str, Any] | None = None


class StructuredOut(ApiModel):
    status: str
    values: list[dict[str, Any]] = Field(default_factory=list)
    ambiguous: list[dict[str, Any]] = Field(default_factory=list)
    missing: list[str] = Field(default_factory=list)
    warnings: list[str] = Field(default_factory=list)
    reasons: list[str] = Field(default_factory=list)


class ExtractResponse(ApiModel):
    run_id: str | None = None
    document_id: str
    status: str
    contract_status: str | None = None
    engine: str
    pages: int | None = None
    confidence: float | None = None
    fragments: list[FragmentOut] = Field(default_factory=list)
    structured: StructuredOut | None = None
    facts: list[dict[str, Any]] = Field(default_factory=list)
    warnings: list[str] = Field(default_factory=list)
    reasons: list[str] = Field(default_factory=list)
    text_key: str | None = None
    sha256: str | None = None
    meta: dict[str, Any] | None = None


# ----------------------------------------------------------------- генерация
class FactIn(ApiModel):
    evidence_id: str | None = None
    id: str | None = None
    field_key: str
    label: str | None = None
    value_type: str = "string"
    value_text: str | None = None
    value_num: str | int | float | None = None
    value_date: str | None = None
    value_bool: bool | None = None
    unit: str | None = None
    currency: str | None = None
    review_status: str | None = None
    confidence: float | None = None


class GenerateRequest(ApiModel):
    template_code: str | None = None
    facts: list[FactIn] = Field(default_factory=list)
    calculation: dict[str, Any] = Field(default_factory=dict)
    context: dict[str, Any] = Field(default_factory=dict)
    sources: list[dict[str, Any]] = Field(default_factory=list)
    allow_llm: bool = False
    draft_request_id: UUID | None = None


class DraftSectionOut(ApiModel):
    code: str
    title: str
    body: str
    evidence_ids: list[str] = Field(default_factory=list)
    numbers: list[dict[str, Any]] = Field(default_factory=list)


class GenerateResponse(ApiModel):
    status: str
    template_code: str
    generator: str
    model_version: str | None = None
    sections: list[DraftSectionOut] = Field(default_factory=list)
    warnings: list[str] = Field(default_factory=list)
    evidence_ids: list[str] = Field(default_factory=list)
    numbers_count: int = 0
    sections_count: int = 0
    prompt_hash: str | None = None
    run_id: str | None = None


# ----------------------------------------------------------------- валидация
class ValidationRequest(ApiModel):
    validation_request_id: UUID | None = None
    draft: dict[str, Any]
    calculation: dict[str, Any] = Field(default_factory=dict)
    evidence_ids: list[UUID] | None = None
    evidence: list[dict[str, Any]] | None = None
    facts: list[dict[str, Any]] | None = None
    conflicts: list[dict[str, Any]] | None = None
    template_code: str | None = None
    valuation_date: str | None = None
    rules_version: str | None = None


class FindingOut(ApiModel):
    code: str
    severity: str
    message: str
    location: str | None = None
    evidence_ids: list[str] | None = None


class ValidationResponse(ApiModel):
    status: str
    findings: list[FindingOut] = Field(default_factory=list)
    rules_version: str
    blocks_finalization: bool = False
    template_code: str | None = None
    summary: dict[str, Any] = Field(default_factory=dict)
    checks: list[str] = Field(default_factory=list)
    tolerances: dict[str, Any] = Field(default_factory=dict)
    rules_warnings: list[str] = Field(default_factory=list)
    run_id: str | None = None


# --------------------------------------------------------------- база знаний
class RetrievalRequest(ApiModel):
    query: str = Field(min_length=1, max_length=2_000)
    limit: int | None = Field(default=None, ge=1, le=50)
    valuation_date: str | None = None
    jurisdiction: str | None = Field(default=None, max_length=64)
    kinds: list[str] | None = None
    allowed_document_ids: list[UUID] | None = None
    min_score: float | None = Field(default=None, ge=0.0, le=1.0)
    query_embedding: list[float] | None = None


class HitOut(ApiModel):
    source_id: str
    document_id: str
    chunk_id: str
    version_id: str
    revision: int | None = None
    title: str | None = None
    kind: str | None = None
    jurisdiction: str | None = None
    scope: str | None = None
    content: str | None = None
    score: float | None = None
    score_kind: str | None = None
    raw_score: float | None = None
    semantic_score: float | None = None
    page_from: int | None = None
    page_to: int | None = None
    effective_from: str | None = None
    effective_to: str | None = None


class RetrievalResponse(ApiModel):
    query: str
    mode: str
    lexical_only: bool
    embeddings_reason: str | None = None
    insufficient_evidence: bool
    reason: str | None = None
    hits: list[HitOut] = Field(default_factory=list)
    filters: dict[str, Any] = Field(default_factory=dict)
    excluded: dict[str, int] = Field(default_factory=dict)
    hits_count: int = 0


class KnowledgeFragmentIn(ApiModel):
    text: str = Field(min_length=1)
    page: int | None = None


class KnowledgeDocumentCreate(ApiModel):
    title: str = Field(min_length=1, max_length=500)
    kind: str
    scope: str = "tenant"
    jurisdiction: str | None = Field(default=None, max_length=64)
    status: str = "draft"
    description: str | None = Field(default=None, max_length=2_000)
    text: str | None = None
    fragments: list[KnowledgeFragmentIn] | None = None
    effective_from: str | None = None
    effective_to: str | None = None
    approval_status: str = "pending"
    notes: str | None = Field(default=None, max_length=2_000)
    sha256: str | None = Field(default=None, pattern=r"^[a-f0-9]{64}$")


class KnowledgeVersionCreate(ApiModel):
    text: str | None = None
    fragments: list[KnowledgeFragmentIn] | None = None
    effective_from: str | None = None
    effective_to: str | None = None
    approval_status: str = "pending"
    notes: str | None = Field(default=None, max_length=2_000)
    sha256: str | None = Field(default=None, pattern=r"^[a-f0-9]{64}$")


class KnowledgeDocumentOut(ApiModel):
    id: str
    title: str
    kind: str
    jurisdiction: str | None = None
    scope: str
    status: str
    description: str | None = None
    latest_version: int | None = None
    approval_status: str | None = None
    created_at: str | None = None
    updated_at: str | None = None
    versions: list[dict[str, Any]] | None = None


class KnowledgeDocumentList(ApiModel):
    items: list[KnowledgeDocumentOut] = Field(default_factory=list)
    total: int = 0
    next_offset: int | None = None


class KnowledgeVersionOut(ApiModel):
    id: str
    version: int
    effective_from: str | None = None
    effective_to: str | None = None
    approval_status: str
    sha256: str | None = None
    text_key: str | None = None
    page_count: int | None = None
    notes: str | None = None
    created_at: str | None = None
    chunks: int | None = None
    warnings: list[str] | None = None


class RuleCreate(ApiModel):
    code: str = Field(min_length=1, max_length=120)
    version: int | None = Field(default=None, ge=1)
    title: str | None = Field(default=None, max_length=500)
    description: str | None = Field(default=None, max_length=2_000)
    severity: str
    scope: str = "tenant"
    condition: dict[str, Any]
    approval_status: str = "pending"
    effective_from: str | None = None
    effective_to: str | None = None
    document_id: UUID | None = None


class RuleOut(ApiModel):
    id: str
    code: str
    version: int
    severity: str
    title: str
    description: str | None = None
    scope: str
    condition: dict[str, Any]
    approved: bool
    approval_status: str
    effective_from: str | None = None
    effective_to: str | None = None
    document_id: str | None = None


class RuleList(ApiModel):
    items: list[RuleOut] = Field(default_factory=list)
    total: int = 0


# -------------------------------------------------------------------- модели
class ModelOut(ApiModel):
    id: str | None = None
    code: str
    version: int
    kind: str
    status: str
    metrics: dict[str, Any] = Field(default_factory=dict)
    artifact_key: str | None = None
    description: str | None = None
    created_at: str | None = None
    registered_in_db: bool = True
    inference_available: bool = False


class ModelList(ApiModel):
    items: list[ModelOut] = Field(default_factory=list)
    total: int = 0


class ModelRegisterRequest(ApiModel):
    code: str = Field(min_length=1, max_length=120)
    version: int | None = Field(default=None, ge=1)
    kind: str
    status: str = "registered"
    metrics: dict[str, Any] = Field(default_factory=dict)
    artifact_key: str | None = Field(default=None, max_length=1024)
    description: str | None = Field(default=None, max_length=2_000)


class InferenceRequest(ApiModel):
    kind: str = "ranking"
    model_code: str | None = None
    model_version: int | None = Field(default=None, ge=1)
    items: list[dict[str, Any]] = Field(min_length=1, max_length=500)
    reference: dict[str, Any] | None = None
    weights: dict[str, float] | None = None
    valuation_date: str | None = None
    limit: int | None = Field(default=None, ge=1, le=500)


class InferenceItemOut(ApiModel):
    item_id: str
    score: float
    rank: int | None = None
    explanation: dict[str, Any] = Field(default_factory=dict)


class InferenceResponse(ApiModel):
    model_code: str
    model_version: int
    kind: str
    algorithm: str
    algorithm_version: str
    is_ml: bool
    quality: str
    metrics: dict[str, Any] = Field(default_factory=dict)
    reference: dict[str, Any] = Field(default_factory=dict)
    items: list[InferenceItemOut] = Field(default_factory=list)
    items_count: int = 0
    note: str | None = None


__all__ = [
    "DraftSectionOut",
    "ExtractRequest",
    "ExtractResponse",
    "FactIn",
    "FindingOut",
    "GenerateRequest",
    "GenerateResponse",
    "HitOut",
    "InferenceRequest",
    "InferenceResponse",
    "KnowledgeDocumentCreate",
    "KnowledgeDocumentList",
    "KnowledgeDocumentOut",
    "KnowledgeVersionCreate",
    "KnowledgeVersionOut",
    "ModelList",
    "ModelRegisterRequest",
    "RetrievalRequest",
    "RetrievalResponse",
    "RuleCreate",
    "RuleList",
    "RuleOut",
    "ValidationRequest",
    "ValidationResponse",
]
