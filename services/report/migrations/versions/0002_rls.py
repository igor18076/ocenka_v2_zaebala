"""RLS для tenant-owned таблиц и неизменяемость версий шаблонов.

Политика:
* ``report_runs``/``artifacts`` — только строки текущего tenant;
* ``templates`` — свои tenant-шаблоны и системные (``tenant_id = 0…0``,
  ``scope='system'``); создавать системные строки может только системный
  контекст (``app.tenant_id = 0…0``);
* ``template_versions`` — доступны, если доступен их шаблон;
* версии шаблонов неизменяемы: UPDATE/DELETE запрещены триггером.

Revision ID: 0002_rls
Revises: 0001_initial
Create Date: 2026-11-25
"""

from __future__ import annotations

from alembic import op

revision = "0002_rls"
down_revision = "0001_initial"
branch_labels = None
depends_on = None

SYSTEM_TENANT = "00000000-0000-0000-0000-000000000000"


def upgrade() -> None:
    for table in ("report_runs", "artifacts"):
        op.execute(f"ALTER TABLE {table} ENABLE ROW LEVEL SECURITY")
        op.execute(f"ALTER TABLE {table} FORCE ROW LEVEL SECURITY")
        op.execute(
            f"""
            CREATE POLICY tenant_isolation ON {table}
              USING (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid)
              WITH CHECK (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid)
            """
        )

    op.execute("ALTER TABLE templates ENABLE ROW LEVEL SECURITY")
    op.execute("ALTER TABLE templates FORCE ROW LEVEL SECURITY")
    op.execute(
        f"""
        CREATE POLICY tenant_isolation ON templates
          USING (
            (scope = 'tenant'
              AND tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid)
            OR (scope = 'system' AND tenant_id = '{SYSTEM_TENANT}'::uuid)
          )
          WITH CHECK (
            (scope = 'tenant'
              AND tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid)
            OR (
              scope = 'system'
              AND tenant_id = '{SYSTEM_TENANT}'::uuid
              AND nullif(current_setting('app.tenant_id', true), '')::uuid
                  = '{SYSTEM_TENANT}'::uuid
            )
          )
        """
    )

    op.execute("ALTER TABLE template_versions ENABLE ROW LEVEL SECURITY")
    op.execute("ALTER TABLE template_versions FORCE ROW LEVEL SECURITY")
    op.execute(
        """
        CREATE POLICY tenant_isolation ON template_versions
          USING (
            EXISTS (SELECT 1 FROM templates t WHERE t.id = template_versions.template_id)
          )
          WITH CHECK (
            EXISTS (SELECT 1 FROM templates t WHERE t.id = template_versions.template_id)
          )
        """
    )

    op.execute(
        """
        CREATE OR REPLACE FUNCTION report_template_versions_immutable()
        RETURNS trigger
        LANGUAGE plpgsql
        AS $$
        BEGIN
          RAISE EXCEPTION
            'template_versions immutable: % forbidden for version id % (template %)',
            TG_OP, OLD.id, OLD.template_id
            USING ERRCODE = 'restrict_violation';
        END;
        $$
        """
    )
    op.execute(
        """
        CREATE TRIGGER trg_template_versions_immutable
        BEFORE UPDATE OR DELETE ON template_versions
        FOR EACH ROW EXECUTE FUNCTION report_template_versions_immutable()
        """
    )


def downgrade() -> None:
    raise RuntimeError(
        "forward-only: откат выполняется исправляющей миграцией, а не downgrade (см. REPORT_SERVICE.md)"
    )
