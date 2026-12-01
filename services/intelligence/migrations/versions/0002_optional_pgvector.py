"""Опциональная поддержка pgvector для гибридного поиска.

Опция, а не требование: если расширение ``vector`` недоступно в образе
PostgreSQL, миграция завершается без изменений (no-op) и сервис честно
сообщает ``lexical_only: true``. Установка расширения в БД, где оно
недоступно, не имитируется.

Revision ID: 0002_optional_pgvector
Revises: 0001_initial
Create Date: 2026-11-25
"""

from __future__ import annotations

from typing import Sequence

import sqlalchemy as sa
from alembic import op

revision: str = "0002_optional_pgvector"
down_revision: str | None = "0001_initial"
branch_labels: Sequence[str] | None = None
depends_on: Sequence[str] | None = None

EMBEDDING_DIM = 1536


def _vector_available(bind: sa.engine.Connection) -> bool:
    return bool(
        bind.execute(
            sa.text("SELECT EXISTS (SELECT 1 FROM pg_available_extensions WHERE name = 'vector')")
        ).scalar()
    )


def _extension_version(bind: sa.engine.Connection) -> tuple[int, int] | None:
    raw = bind.execute(
        sa.text("SELECT extversion FROM pg_extension WHERE extname = 'vector'")
    ).scalar()
    if not raw:
        return None
    try:
        parts = str(raw).split(".")
        return int(parts[0]), int(parts[1]) if len(parts) > 1 else 0
    except (ValueError, IndexError):
        return None


def upgrade() -> None:
    bind = op.get_bind()
    if not _vector_available(bind):
        # PostgreSQL без pgvector: гибридный поиск недоступен, поиск остаётся
        # полнотекстовым (обязательное требование выполнено).
        print("pgvector is not available: embeddings table is not created (lexical-only mode)")
        return

    op.execute("CREATE EXTENSION IF NOT EXISTS vector")
    version = _extension_version(bind)
    if version is None or version < (0, 1):
        print("pgvector extension present but unusable: embeddings table is not created")
        return

    op.execute(
        f"""
        CREATE TABLE IF NOT EXISTS knowledge_chunk_embeddings (
            chunk_id uuid NOT NULL REFERENCES knowledge_chunks(id) ON DELETE CASCADE,
            model_code text NOT NULL,
            embedding vector({EMBEDDING_DIM}) NOT NULL,
            created_at timestamptz NOT NULL DEFAULT now(),
            PRIMARY KEY (chunk_id, model_code)
        )
        """
    )
    if version >= (0, 5):
        op.execute(
            "CREATE INDEX IF NOT EXISTS knowledge_chunk_embeddings_hnsw_idx "
            "ON knowledge_chunk_embeddings USING hnsw (embedding vector_cosine_ops)"
        )
    else:
        # pgvector < 0.5 не знает HNSW: точный перебор по первичному ключу.
        print("pgvector < 0.5: HNSW index is not created (exact scan)")


def downgrade() -> None:
    bind = op.get_bind()
    if _extension_version(bind) is None:
        return
    op.execute("DROP TABLE IF EXISTS knowledge_chunk_embeddings")
