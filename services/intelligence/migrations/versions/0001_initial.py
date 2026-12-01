"""Начальная схема БД ``ocenka_intelligence``.

Одна миграция — одно логическое изменение: создаётся полный начальный набор
таблиц (см. ``docs/architecture/DATA_OWNERSHIP.md``), полнотекстовый индекс
русской конфигурации, RLS для tenant-owned таблиц и системная запись baseline
ранжировщика.

Особенности:

* ``knowledge_chunks.content_tsv`` — генерируемая колонка
  ``to_tsvector('russian', content)`` (immutable-перегрузка с явной конфигурацией)
  и GIN-индекс по ней. Полнотекстовый поиск обязателен и не зависит от pgvector.
* RLS включается и форсируется для ``knowledge_documents``, ``knowledge_rules``,
  ``extraction_runs``, ``generation_runs``, ``validation_runs``. Системные строки
  (``tenant_id = 00000000-...``) видны всем tenant'ам, но записывать их может
  только контекст системного scope.
* ``knowledge_versions``/``knowledge_chunks`` не имеют собственного ``tenant_id``
  (по владению данными): доступ к ним всегда идёт через JOIN с
  ``knowledge_documents``, где RLS применяется. Это задокументировано в
  ``docs/architecture/INTELLIGENCE_SERVICE.md``.

Revision ID: 0001_initial
Revises:
Create Date: 2026-11-25
"""

from __future__ import annotations

from typing import Sequence

import sqlalchemy as sa
from alembic import op

from app.db.models import Base

revision: str = "0001_initial"
down_revision: str | None = None
branch_labels: Sequence[str] | None = None
depends_on: Sequence[str] | None = None

SYSTEM_TENANT = "00000000-0000-0000-0000-000000000000"

RLS_TABLES = (
    "knowledge_documents",
    "knowledge_rules",
    "extraction_runs",
    "generation_runs",
    "validation_runs",
)

BASELINE_METRICS = (
    '{"quality":"not_measured","measurement":"none",'
    '"note":"Эвристический baseline без обучения; метрики качества не измерялись.",'
    '"algorithm":"heuristic_baseline","algorithm_version":"1.0","is_ml":false}'
)


def upgrade() -> None:
    bind = op.get_bind()
    # Начальная схема создаётся из метаданных моделей: единственный источник
    # истины, без расхождения между ORM и миграцией.
    Base.metadata.create_all(bind=bind, checkfirst=True)

    # Полнотекстовый поиск: русская конфигурация, генерируемая колонка + GIN.
    op.execute(
        "ALTER TABLE knowledge_chunks "
        "ADD COLUMN IF NOT EXISTS content_tsv tsvector "
        "GENERATED ALWAYS AS (to_tsvector('russian', content)) STORED"
    )
    op.execute(
        "CREATE INDEX IF NOT EXISTS knowledge_chunks_tsv_idx "
        "ON knowledge_chunks USING GIN (content_tsv)"
    )

    # RLS: tenant-owned таблицы, системный scope виден всем.
    for table in RLS_TABLES:
        op.execute(f"ALTER TABLE {table} ENABLE ROW LEVEL SECURITY")
        op.execute(f"ALTER TABLE {table} FORCE ROW LEVEL SECURITY")
        op.execute(f"DROP POLICY IF EXISTS tenant_isolation ON {table}")
        op.execute(
            f"""
            CREATE POLICY tenant_isolation ON {table}
              USING (
                tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid
                OR tenant_id = '{SYSTEM_TENANT}'::uuid
              )
              WITH CHECK (
                tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid
                OR tenant_id = '{SYSTEM_TENANT}'::uuid
              )
            """
        )

    # Baseline-ранжировщик: системная запись реестра моделей.
    op.execute(
        sa.text(
            """
            INSERT INTO model_versions
                (code, version, kind, status, metrics, artifact_key, description)
            VALUES
                ('baseline-ranking', 1, 'ranking', 'active',
                 CAST(:metrics AS jsonb), NULL,
                 'Детерминированный эвристический baseline ранжирования аналогов. '
                 'Не является обученной моделью; качество не измерялось.')
            ON CONFLICT (code, version) DO NOTHING
            """
        ).bindparams(metrics=BASELINE_METRICS)
    )


def downgrade() -> None:
    # Forward-only политика платформы: downgrade нужен только для локальной
    # разработки и удаляет схему целиком (данные теряются).
    bind = op.get_bind()
    Base.metadata.drop_all(bind=bind, checkfirst=True)
