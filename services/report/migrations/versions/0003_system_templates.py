"""Системный нейтральный шаблон отчёта (встроенный, требует проверки).

Строка ``templates`` со ``scope='system'`` и версия ``template_versions`` с
``s3_key='builtin:neutral'``: рендерер формирует такой шаблон в коде и обязан
проставить явную пометку «Требует проверки методики и оформления».

Revision ID: 0003_system_templates
Revises: 0002_rls
Create Date: 2026-11-25
"""

from __future__ import annotations

import hashlib

from alembic import op

revision = "0003_system_templates"
down_revision = "0002_rls"
branch_labels = None
depends_on = None

SYSTEM_TENANT = "00000000-0000-0000-0000-000000000000"
TEMPLATE_ID = "00000000-0000-0000-0000-0000000000aa"
VERSION_ID = "00000000-0000-0000-0000-0000000000ab"
BUILTIN_KEY = "builtin:neutral"


def upgrade() -> None:
    digest = hashlib.sha256(BUILTIN_KEY.encode("utf-8")).hexdigest()
    # RLS включён с FORCE: системная строка создаётся в системном контексте.
    op.execute(f"SELECT set_config('app.tenant_id', '{SYSTEM_TENANT}', true)")
    op.execute(
        f"""
        INSERT INTO templates (id, tenant_id, scope, code, name, kind, status)
        VALUES (
            '{TEMPLATE_ID}'::uuid,
            '{SYSTEM_TENANT}'::uuid,
            'system',
            'system.neutral',
            'Встроенный нейтральный шаблон отчёта (требует проверки)',
            'docx',
            'active'
        )
        ON CONFLICT (id) DO NOTHING
        """
    )
    op.execute(
        f"""
        INSERT INTO template_versions (id, template_id, version, s3_key, sha256, status)
        VALUES (
            '{VERSION_ID}'::uuid,
            '{TEMPLATE_ID}'::uuid,
            1,
            '{BUILTIN_KEY}',
            '{digest}',
            'requires_review'
        )
        ON CONFLICT (id) DO NOTHING
        """
    )


def downgrade() -> None:
    raise RuntimeError(
        "forward-only: откат выполняется исправляющей миграцией, а не downgrade (см. REPORT_SERVICE.md)"
    )
