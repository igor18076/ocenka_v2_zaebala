"""Шаблон valuation_report_v1, версия 2 — DOCX-шаблон вместо встроенного neutral.

Версия 1 (0004) была зарегистрирована как `builtin:neutral` и рендерилась
встроенным нейтральным рендерером с предупреждениями `neutral_template_used` /
`neutral_template_requires_review`. Версия 2 — реальный DOCX-шаблон
(инфраструктурный файл `infrastructure/report/templates/valuation_report_v1_v2.docx`,
загружен в S3/MinIO по ключу `templates/valuation_report_v1/v2.docx`):
титульный лист, общие сведения, методические основания, маркер `{{REPORT_BODY}}`
(в него report-сервис вставляет сгенерированные разделы), подписи.

Статус остаётся `requires_review`: шаблон является проектом и подлежит
методической проверке/утверждению; сервис выставляет предупреждение
`template_requires_review`. Электронная подпись не применяется.

Порядок применения: файл шаблона должен быть загружен в bucket
`S3_BUCKET_REPORT` (ocenka-report) по ключу выше до запуска миграции;
SHA-256 ниже должен совпадать с файлом. Для нового окружения см.
`docs/runbooks/REPORT_TEMPLATES.md`.

Revision ID: 0005_valuation_template_v2
Revises: 0004_valuation_template
Create Date: 2026-12-17
"""

from __future__ import annotations

from alembic import op

revision = "0005_valuation_template_v2"
down_revision = "0004_valuation_template"
branch_labels = None
depends_on = None

SYSTEM_TENANT = "00000000-0000-0000-0000-000000000000"
TEMPLATE_ID = "00000000-0000-0000-0000-0000000000ac"
VERSION_ID = "00000000-0000-0000-0000-0000000000ae"
S3_KEY = "templates/valuation_report_v1/v2.docx"
SHA256 = "7674e9c58a44839ca2a14ccb1ba80ffe24a5b80af286e2621251a4f702b4f618"
TEMPLATE_NAME = "Шаблон отчёта об оценке v1 (DOCX, требует методической проверки)"


def upgrade() -> None:
    op.execute(f"SELECT set_config('app.tenant_id', '{SYSTEM_TENANT}', true)")
    op.execute(
        f"""
        UPDATE templates
        SET name = '{TEMPLATE_NAME}'
        WHERE id = '{TEMPLATE_ID}'::uuid
        """
    )
    op.execute(
        f"""
        INSERT INTO template_versions (id, template_id, version, s3_key, sha256, status)
        VALUES (
            '{VERSION_ID}'::uuid,
            '{TEMPLATE_ID}'::uuid,
            2,
            '{S3_KEY}',
            '{SHA256}',
            'requires_review'
        )
        ON CONFLICT (id) DO NOTHING
        """
    )


def downgrade() -> None:
    raise RuntimeError(
        "forward-only: откат выполняется исправляющей миграцией, а не downgrade "
        "(см. REPORT_SERVICE.md)"
    )
