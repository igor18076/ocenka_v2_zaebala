"""RAG-ретрив: видимость, фильтры по правам/периоду/юрисдикции, оценка.

Фильтрация вынесена в чистые функции, чтобы её можно было проверить unit-тестами
без БД. SQL-выборка (``repository.lexical_search``) применяет те же фильтры
дополнительно — это защита в глубину, а не единственная проверка.

Важно: ``score`` — относительная лексическая релевантность (0..1 относительно
лучшего совпадения в выдаче), а не калиброванная вероятность. Это документировано
в ответе полем ``score_kind``.
"""

from __future__ import annotations

import math
import uuid
from dataclasses import dataclass, field
from datetime import date
from typing import Any, Iterable, Sequence

from app.db.models import SYSTEM_TENANT

SCORE_KIND = "relative_lexical_relevance"
MODE_LEXICAL = "lexical"
MODE_HYBRID = "hybrid"

EXCLUSION_REASONS = (
    "foreign_tenant",
    "not_published",
    "not_approved",
    "out_of_period",
    "other_jurisdiction",
    "kind_not_allowed",
    "document_not_allowed",
    "below_min_score",
)


@dataclass(slots=True)
class RetrievalFilters:
    tenant_id: uuid.UUID
    valuation_date: date | None = None
    jurisdiction: str | None = None
    kinds: tuple[str, ...] | None = None
    allowed_document_ids: tuple[uuid.UUID, ...] | None = None
    limit: int = 10
    min_score: float = 0.02
    include_drafts: bool = False
    allowed_scopes: tuple[str, ...] = ("system", "tenant")

    def describe(self) -> dict[str, Any]:
        return {
            "valuation_date": self.valuation_date.isoformat() if self.valuation_date else None,
            "jurisdiction": self.jurisdiction,
            "kinds": list(self.kinds) if self.kinds else None,
            "limit": self.limit,
            "min_score": self.min_score,
            "allowed_scopes": list(self.allowed_scopes),
        }


def _as_uuid(value: Any) -> uuid.UUID | None:
    if isinstance(value, uuid.UUID):
        return value
    if isinstance(value, str):
        try:
            return uuid.UUID(value)
        except ValueError:
            return None
    return None


def _as_date(value: Any) -> date | None:
    if isinstance(value, date):
        return value
    if isinstance(value, str) and value:
        try:
            return date.fromisoformat(value[:10])
        except ValueError:
            return None
    return None


def candidate_visible(candidate: dict[str, Any], filters: RetrievalFilters) -> tuple[bool, str | None]:
    """Проверяет один кандидат: (видим, причина исключения)."""
    tenant_id = _as_uuid(candidate.get("tenant_id"))
    if tenant_id is None:
        return False, "foreign_tenant"
    if tenant_id != filters.tenant_id and tenant_id != SYSTEM_TENANT:
        return False, "foreign_tenant"

    scope = str(candidate.get("scope") or "")
    if scope and scope not in filters.allowed_scopes:
        return False, "foreign_tenant"

    status = str(candidate.get("status") or candidate.get("document_status") or "")
    if status and status != "published" and not filters.include_drafts:
        return False, "not_published"

    approval = str(candidate.get("approval_status") or "")
    if approval and approval != "approved" and not filters.include_drafts:
        return False, "not_approved"

    if filters.allowed_document_ids is not None:
        document_id = _as_uuid(candidate.get("document_id"))
        if document_id not in filters.allowed_document_ids:
            return False, "document_not_allowed"

    if filters.kinds:
        kind = str(candidate.get("kind") or "")
        if kind not in filters.kinds:
            return False, "kind_not_allowed"

    if filters.jurisdiction:
        jurisdiction = candidate.get("jurisdiction")
        if jurisdiction and str(jurisdiction).casefold() != filters.jurisdiction.casefold():
            return False, "other_jurisdiction"

    if filters.valuation_date is not None:
        effective_from = _as_date(candidate.get("effective_from"))
        effective_to = _as_date(candidate.get("effective_to"))
        if effective_from is not None and effective_from > filters.valuation_date:
            return False, "out_of_period"
        if effective_to is not None and effective_to < filters.valuation_date:
            return False, "out_of_period"

    return True, None


def filter_candidates(
    candidates: Iterable[dict[str, Any]], filters: RetrievalFilters
) -> tuple[list[dict[str, Any]], dict[str, int]]:
    """Возвращает видимые кандидаты и счётчики исключений по причинам."""
    kept: list[dict[str, Any]] = []
    excluded: dict[str, int] = {}
    for candidate in candidates:
        visible, reason = candidate_visible(candidate, filters)
        if visible:
            kept.append(candidate)
        else:
            excluded[reason or "other"] = excluded.get(reason or "other", 0) + 1
    return kept, excluded


def assign_scores(candidates: Sequence[dict[str, Any]]) -> list[dict[str, Any]]:
    """Нормализует лексическую оценку относительно лучшего совпадения."""
    raw_scores = [float(item.get("raw_score") or 0.0) for item in candidates]
    best = max(raw_scores) if raw_scores else 0.0
    scored: list[dict[str, Any]] = []
    for candidate, raw in zip(candidates, raw_scores, strict=False):
        score = 0.0 if best <= 0 else min(1.0, raw / best)
        enriched = dict(candidate)
        enriched["score"] = round(score, 4)
        enriched["raw_score"] = round(raw, 6)
        enriched["score_kind"] = SCORE_KIND
        scored.append(enriched)
    scored.sort(key=lambda item: (-item["score"], str(item.get("document_id")), int(item.get("chunk_no") or 0)))
    return scored


def cosine_similarity(left: Sequence[float], right: Sequence[float]) -> float:
    if not left or not right or len(left) != len(right):
        return 0.0
    dot = sum(a * b for a, b in zip(left, right, strict=False))
    norm_left = math.sqrt(sum(a * a for a in left))
    norm_right = math.sqrt(sum(b * b for b in right))
    if norm_left == 0 or norm_right == 0:
        return 0.0
    return max(0.0, min(1.0, dot / (norm_left * norm_right)))


def merge_hybrid_scores(
    lexical: Sequence[dict[str, Any]],
    vectors: dict[str, Sequence[float]],
    query_embedding: Sequence[float] | None,
    *,
    lexical_weight: float = 0.5,
) -> list[dict[str, Any]]:
    """Смешивает лексическую оценку с косинусной (если есть векторы)."""
    if not query_embedding:
        return list(lexical)
    weight = min(max(lexical_weight, 0.0), 1.0)
    merged: list[dict[str, Any]] = []
    for candidate in lexical:
        vector = vectors.get(str(candidate.get("chunk_id")))
        semantic = cosine_similarity(query_embedding, vector) if vector else 0.0
        combined = round(weight * float(candidate.get("score") or 0.0) + (1 - weight) * semantic, 4)
        enriched = dict(candidate)
        enriched["score"] = combined
        enriched["semantic_score"] = round(semantic, 4)
        enriched["score_kind"] = "hybrid_relevance"
        merged.append(enriched)
    merged.sort(key=lambda item: (-item["score"], str(item.get("document_id")), int(item.get("chunk_no") or 0)))
    return merged


def hit_payload(candidate: dict[str, Any]) -> dict[str, Any]:
    """Плоское представление найденного фрагмента для ответа API/события."""
    page_from = candidate.get("page_from")
    page_to = candidate.get("page_to")
    payload: dict[str, Any] = {
        "source_id": str(candidate.get("document_id")),
        "document_id": str(candidate.get("document_id")),
        "chunk_id": str(candidate.get("chunk_id")),
        "version_id": str(candidate.get("version_id")),
        "revision": candidate.get("version"),
        "title": candidate.get("title"),
        "kind": candidate.get("kind"),
        "jurisdiction": candidate.get("jurisdiction"),
        "scope": candidate.get("scope"),
        "content": candidate.get("content"),
        "score": candidate.get("score"),
        "score_kind": candidate.get("score_kind", SCORE_KIND),
        "raw_score": candidate.get("raw_score"),
        "page_from": page_from,
        "page_to": page_to,
        "effective_from": _iso(candidate.get("effective_from")),
        "effective_to": _iso(candidate.get("effective_to")),
    }
    if candidate.get("semantic_score") is not None:
        payload["semantic_score"] = candidate["semantic_score"]
    return payload


def _iso(value: Any) -> str | None:
    if value is None:
        return None
    if isinstance(value, date):
        return value.isoformat()
    return str(value)


def assess_evidence(
    hits: Sequence[dict[str, Any]], *, min_score: float
) -> tuple[bool, str | None]:
    """Достаточно ли контекста: (достаточно, причина недостатка)."""
    if not hits:
        return False, "no_results"
    best = max(float(hit.get("score") or 0.0) for hit in hits)
    if best < min_score:
        return False, "low_relevance"
    return True, None


def build_retrieval_response(
    *,
    query: str,
    filters: RetrievalFilters,
    hits: Sequence[dict[str, Any]],
    excluded: dict[str, int],
    lexical_only: bool,
    embeddings_reason: str | None = None,
) -> dict[str, Any]:
    sufficient, reason = assess_evidence(hits, min_score=filters.min_score)
    return {
        "query": query,
        "mode": MODE_LEXICAL if lexical_only else MODE_HYBRID,
        "lexical_only": lexical_only,
        "embeddings_reason": embeddings_reason,
        "insufficient_evidence": not sufficient,
        "reason": reason,
        "hits": [hit_payload(hit) for hit in hits],
        "filters": filters.describe(),
        "excluded": excluded,
        "hits_count": len(hits),
    }


__all__ = [
    "EXCLUSION_REASONS",
    "MODE_HYBRID",
    "MODE_LEXICAL",
    "SCORE_KIND",
    "RetrievalFilters",
    "assess_evidence",
    "assign_scores",
    "build_retrieval_response",
    "candidate_visible",
    "cosine_similarity",
    "filter_candidates",
    "hit_payload",
    "merge_hybrid_scores",
]
