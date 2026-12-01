"""База знаний: чанкование и фильтрация RAG по правам/периоду/юрисдикции."""

from __future__ import annotations

import uuid
from datetime import date

from app.db.models import SYSTEM_TENANT
from app.knowledge.chunking import chunk_from_fragments, chunk_pages, chunk_text
from app.knowledge.retrieval import (
    RetrievalFilters,
    assess_evidence,
    assign_scores,
    build_retrieval_response,
    candidate_visible,
    cosine_similarity,
    filter_candidates,
    merge_hybrid_scores,
)

TENANT = uuid.UUID("11111111-1111-1111-1111-111111111111")
DOC = uuid.UUID("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
CHUNK = uuid.UUID("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")
VERSION = uuid.UUID("cccccccc-cccc-cccc-cccc-cccccccccccc")


def _candidate(**overrides):
    base = {
        "chunk_id": str(CHUNK),
        "chunk_no": 1,
        "content": "Федеральный стандарт оценки",
        "page_from": 3,
        "page_to": 4,
        "version_id": str(VERSION),
        "version": 2,
        "approval_status": "approved",
        "effective_from": date(2025, 1, 1),
        "effective_to": None,
        "document_id": str(DOC),
        "title": "ФСО (синтетический)",
        "kind": "normative",
        "status": "published",
        "jurisdiction": "RU",
        "scope": "system",
        "tenant_id": str(SYSTEM_TENANT),
        "raw_score": 0.5,
    }
    base.update(overrides)
    return base


def _filters(**overrides) -> RetrievalFilters:
    base = {"tenant_id": TENANT, "valuation_date": date(2026, 3, 1), "jurisdiction": "RU"}
    base.update(overrides)
    return RetrievalFilters(**base)


# ------------------------------------------------------------------ chunking
def test_chunk_text_is_deterministic_and_bounded() -> None:
    text = "\n\n".join(f"Абзац {index} " + "текст " * 40 for index in range(12))
    first = chunk_text(text, max_chars=400, overlap_chars=50)
    second = chunk_text(text, max_chars=400, overlap_chars=50)
    assert first == second
    assert len(first) > 1
    assert all(len(chunk) <= 400 for chunk in first)
    assert len(set(first)) == len(first)  # без пустых дублей


def test_chunk_text_handles_huge_paragraph() -> None:
    text = "слово " * 5_000
    chunks = chunk_text(text, max_chars=300, overlap_chars=30)
    assert chunks
    assert all(len(chunk) <= 300 for chunk in chunks)
    assert "".join(chunks).count("слово") >= 4_000


def test_chunk_text_empty() -> None:
    assert chunk_text("") == []
    assert chunk_text("\n\n   \n") == []


def test_chunk_pages_tracks_page_range() -> None:
    chunks = chunk_pages(
        [(1, "Страница один"), (2, "Страница два"), (3, "Страница три")],
        max_chars=20,
        overlap_chars=5,
    )
    assert len(chunks) == 3
    assert [chunk.chunk_no for chunk in chunks] == [1, 2, 3]
    assert chunks[0].page_from == 1 and chunks[0].page_to == 1
    assert chunks[2].page_from == 3


def test_chunk_from_fragments_keeps_pages() -> None:
    chunks = chunk_from_fragments(
        [
            {"text": "первый блок", "page": 5},
            {"text": "второй блок", "page": None},
        ],
        max_chars=1_000,
    )
    assert len(chunks) == 1
    assert chunks[0].page_from == 5
    assert chunks[0].page_to == 5


# ------------------------------------------------------------------ видимость
def test_visible_own_and_system_tenant() -> None:
    filters = _filters()
    visible, reason = candidate_visible(_candidate(), filters)
    assert visible and reason is None

    visible, reason = candidate_visible(
        _candidate(tenant_id=str(TENANT), scope="tenant", document_id=str(uuid.uuid4())), filters
    )
    assert visible and reason is None


def test_foreign_tenant_is_never_visible() -> None:
    filters = _filters()
    foreign = _candidate(
        tenant_id="22222222-2222-2222-2222-222222222222", scope="tenant"
    )
    visible, reason = candidate_visible(foreign, filters)
    assert not visible
    assert reason == "foreign_tenant"


def test_unpublished_or_unapproved_is_filtered() -> None:
    filters = _filters()
    assert candidate_visible(_candidate(status="draft"), filters) == (False, "not_published")
    assert candidate_visible(_candidate(approval_status="pending"), filters) == (
        False,
        "not_approved",
    )


def test_period_filter_uses_valuation_date() -> None:
    filters = _filters(valuation_date=date(2024, 6, 1))
    expired = _candidate(effective_from=date(2025, 1, 1))
    assert candidate_visible(expired, filters) == (False, "out_of_period")

    future_unknown = _candidate(effective_from=None, effective_to=None)
    assert candidate_visible(future_unknown, filters)[0] is True


def test_other_jurisdiction_and_kind() -> None:
    filters = _filters()
    assert candidate_visible(_candidate(jurisdiction="KZ"), filters) == (
        False,
        "other_jurisdiction",
    )
    filters_kz = _filters(jurisdiction="KZ")
    assert candidate_visible(_candidate(jurisdiction=None), filters_kz)[0] is True

    kinds_filter = _filters(kinds=("methodology",))
    assert candidate_visible(_candidate(), kinds_filter) == (False, "kind_not_allowed")


def test_allowed_document_ids_is_strict_allowlist() -> None:
    filters = _filters(allowed_document_ids=())
    assert candidate_visible(_candidate(), filters) == (False, "document_not_allowed")
    filters_ok = _filters(allowed_document_ids=(DOC,))
    assert candidate_visible(_candidate(), filters_ok)[0] is True


def test_filter_candidates_counts_reasons() -> None:
    candidates = [
        _candidate(),
        _candidate(tenant_id="22222222-2222-2222-2222-222222222222", scope="tenant"),
        _candidate(status="archived"),
    ]
    kept, excluded = filter_candidates(candidates, _filters())
    assert len(kept) == 1
    assert excluded["foreign_tenant"] == 1
    assert excluded["not_published"] == 1


# --------------------------------------------------------------------- score
def test_assign_scores_normalizes_to_best() -> None:
    scored = assign_scores(
        [_candidate(raw_score=0.25), _candidate(raw_score=0.5, chunk_id=str(uuid.uuid4()))]
    )
    assert scored[0]["score"] == 1.0
    assert scored[1]["score"] == 0.5
    assert scored[0]["score_kind"] == "relative_lexical_relevance"


def test_assess_evidence() -> None:
    assert assess_evidence([], min_score=0.1) == (False, "no_results")
    assert assess_evidence([{"score": 0.01}], min_score=0.1) == (False, "low_relevance")
    assert assess_evidence([{"score": 0.5}], min_score=0.1) == (True, None)


def test_retrieval_response_reports_insufficient_evidence() -> None:
    response = build_retrieval_response(
        query="оценка",
        filters=_filters(),
        hits=[],
        excluded={"foreign_tenant": 2},
        lexical_only=True,
        embeddings_reason="embeddings_disabled",
    )
    assert response["insufficient_evidence"] is True
    assert response["reason"] == "no_results"
    assert response["lexical_only"] is True
    assert response["mode"] == "lexical"
    assert response["excluded"]["foreign_tenant"] == 2


def test_hit_payload_exposes_source_page_revision_score() -> None:
    scored = assign_scores([_candidate()])
    response = build_retrieval_response(
        query="оценка", filters=_filters(), hits=scored, excluded={}, lexical_only=True
    )
    hit = response["hits"][0]
    assert hit["source_id"] == str(DOC)
    assert hit["chunk_id"] == str(CHUNK)
    assert hit["page_from"] == 3
    assert hit["revision"] == 2
    assert hit["score"] == 1.0


# -------------------------------------------------------------------- hybrid
def test_cosine_similarity_and_hybrid_merge() -> None:
    assert cosine_similarity([1.0, 0.0], [1.0, 0.0]) == 1.0
    assert cosine_similarity([1.0, 0.0], [0.0, 1.0]) == 0.0
    assert cosine_similarity([], []) == 0.0

    lexical = assign_scores([_candidate()])
    merged = merge_hybrid_scores(
        lexical, {str(CHUNK): [1.0, 0.0]}, [1.0, 0.0], lexical_weight=0.5
    )
    assert merged[0]["score"] == 1.0
    assert merged[0]["semantic_score"] == 1.0
    assert merged[0]["score_kind"] == "hybrid_relevance"


def test_hybrid_without_query_embedding_keeps_lexical() -> None:
    lexical = assign_scores([_candidate()])
    merged = merge_hybrid_scores(lexical, {}, None)
    assert merged == lexical
