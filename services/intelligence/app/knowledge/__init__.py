"""База знаний: фрагменты, версии, правила и RAG-ретрив."""

from app.knowledge.chunking import Chunk, chunk_from_fragments, chunk_pages, chunk_text
from app.knowledge.retrieval import (
    MODE_HYBRID,
    MODE_LEXICAL,
    RetrievalFilters,
    assess_evidence,
    assign_scores,
    build_retrieval_response,
    candidate_visible,
    cosine_similarity,
    filter_candidates,
    hit_payload,
    merge_hybrid_scores,
)

__all__ = [
    "MODE_HYBRID",
    "MODE_LEXICAL",
    "Chunk",
    "RetrievalFilters",
    "assess_evidence",
    "assign_scores",
    "build_retrieval_response",
    "candidate_visible",
    "chunk_from_fragments",
    "chunk_pages",
    "chunk_text",
    "cosine_similarity",
    "filter_candidates",
    "hit_payload",
    "merge_hybrid_scores",
]
