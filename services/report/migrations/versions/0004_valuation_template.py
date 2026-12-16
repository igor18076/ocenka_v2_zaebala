"""Системный шаблон valuation_report_v1 (встроенный рендерер, требует проверки).

Core запрашивает `template_code="valuation_report_v1"`, но в БД был только
`system.neutral`: отчёт падал в fallback с warnings `template_not_found` и
`neutral_template_used`. Регистрируем ожидаемый код как системный шаблон,
обслуживаемый встроенным нейтральным DOCX-рендерером (`builtin:neutral`).
Версия остаётся `requires_review`: методика/оформление шаблона ещё требуют
проверки, и рендерер явно проставляет эту пометку.

Revision ID: 0004_valuation_template
Revises: 0003_system_templates
Create Date: 2026-12-16
"""

from __future__ import annotations

import hashlib

from alembic import op

revision = "0004_valuation_template"
down_revision = "0003_system_templates"
branch_labels = None
depends_on = None

SYSTEM_TENANT = "00000000-0000-0000-0000-000000000000"
TEMPLATE_ID = "00000000-0000-0000-0000-0000000000ac"
VERSION_ID = "00000000-0000-0000-0000-0000000000ad"
BUILTIN_KEY = "builtin:neutral"
TEMPLATE_CODE = "valuation_report_v1"


def upgrade() -> None:
    digest = hashlib.sha256(BUILTIN_KEY.encode("utf-8")).hexdigest()
    op.execute(f"SELECT set_config('app.tenant_id', '{SYSTEM_TENANT}', true)")
    op.execute(
        f"""
        INSERT INTO templates (id, tenant_id, scope, code, name, kind, status)
        VALUES (
            '{TEMPLATE_ID}'::uuid,
            '{SYSTEM_TENANT}'::uuid,
            'system',
            '{TEMPLATE_CODE}',
            'Шаблон отчёта об оценке v1 (встроенный рендерер, требует проверки)',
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
