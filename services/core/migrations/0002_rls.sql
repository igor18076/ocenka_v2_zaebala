-- 0002_rls.sql — RLS с FORCE для всех tenant-owned таблиц ocenka_core.
-- Контекст задаётся приложением: set_config('app.tenant_id', $1, true) внутри
-- транзакции (libs/go/pgdb.Tenant). Системный scope — не NULL, а
-- 00000000-0000-0000-0000-000000000000.
-- Служебные таблицы без tenant-владения (outbox, inbox, idempotency_keys,
-- schema_migrations, job_events пишется в tenant-контексте, но проверяется
-- через jobs) не изолируются RLS, чтобы relay/consumer могли работать.

DO $$
DECLARE
    t text;
    tables text[] := ARRAY[
        'projects', 'project_revisions', 'assets', 'assignments', 'documents',
        'document_extractions', 'evidence', 'evidence_conflicts',
        'comparable_snapshots', 'calculations', 'drafts', 'validations',
        'reviews', 'reports', 'report_artifacts', 'jobs', 'job_events',
        'audit_events', 'notifications'
    ];
BEGIN
    FOREACH t IN ARRAY tables LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
        EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
        EXECUTE format(
            'CREATE POLICY tenant_isolation ON %I '
            'USING (tenant_id = nullif(current_setting(''app.tenant_id'', true), '''')::uuid) '
            'WITH CHECK (tenant_id = nullif(current_setting(''app.tenant_id'', true), '''')::uuid)',
            t);
    END LOOP;
END $$;
