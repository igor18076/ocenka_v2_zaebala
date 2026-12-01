"""Начальная схема ocenka_report: templates, template_versions, report_runs, artifacts, inbox, outbox.

Revision ID: 0001_initial
Revises:
Create Date: 2026-11-25
"""

from __future__ import annotations

from alembic import op

revision = "0001_initial"
down_revision = None
branch_labels = None
depends_on = None


def upgrade() -> None:
    op.execute(
        """
        CREATE TABLE templates (
            id uuid PRIMARY KEY,
            tenant_id uuid NOT NULL,
            scope varchar(16) NOT NULL,
            code varchar(128) NOT NULL,
            name varchar(256) NOT NULL,
            kind varchar(8) NOT NULL,
            status varchar(16) NOT NULL DEFAULT 'active',
            created_at timestamptz NOT NULL DEFAULT now(),
            CONSTRAINT uq_templates_tenant_code UNIQUE (tenant_id, code),
            CONSTRAINT ck_templates_scope CHECK (scope IN ('system','tenant')),
            CONSTRAINT ck_templates_kind CHECK (kind IN ('docx','xlsx')),
            CONSTRAINT ck_templates_status CHECK (status IN ('draft','active','archived'))
        )
        """
    )
    op.execute("CREATE INDEX ix_templates_tenant_status ON templates (tenant_id, status)")

    op.execute(
        """
        CREATE TABLE template_versions (
            id uuid PRIMARY KEY,
            template_id uuid NOT NULL REFERENCES templates (id) ON DELETE RESTRICT,
            version integer NOT NULL,
            s3_key text NOT NULL,
            sha256 varchar(64) NOT NULL,
            status varchar(24) NOT NULL DEFAULT 'requires_review',
            created_by uuid,
            created_at timestamptz NOT NULL DEFAULT now(),
            CONSTRAINT uq_template_versions_template_version UNIQUE (template_id, version),
            CONSTRAINT ck_template_versions_version CHECK (version >= 1),
            CONSTRAINT ck_template_versions_sha256 CHECK (sha256 ~ '^[a-f0-9]{64}$'),
            CONSTRAINT ck_template_versions_status CHECK (status IN ('requires_review','verified','deprecated'))
        )
        """
    )

    op.execute(
        """
        CREATE TABLE report_runs (
            id uuid PRIMARY KEY,
            tenant_id uuid NOT NULL,
            project_id uuid NOT NULL,
            revision integer NOT NULL,
            job_id uuid,
            status varchar(16) NOT NULL DEFAULT 'queued',
            stage varchar(8) NOT NULL DEFAULT 'draft',
            formats jsonb NOT NULL,
            template_code varchar(128),
            template_version integer,
            template_version_id uuid REFERENCES template_versions (id) ON DELETE RESTRICT,
            input_hash varchar(64) NOT NULL,
            input_snapshot jsonb NOT NULL,
            warnings jsonb NOT NULL DEFAULT '[]'::jsonb,
            error_code varchar(64),
            error_detail text,
            report_request_id uuid,
            idempotency_key varchar(200),
            created_by uuid,
            created_at timestamptz NOT NULL DEFAULT now(),
            render_started_at timestamptz,
            finished_at timestamptz,
            CONSTRAINT ck_report_runs_status CHECK (status IN ('queued','rendering','ready','failed')),
            CONSTRAINT ck_report_runs_stage CHECK (stage IN ('draft','final')),
            CONSTRAINT ck_report_runs_revision CHECK (revision >= 1),
            CONSTRAINT ck_report_runs_input_hash CHECK (input_hash ~ '^[a-f0-9]{64}$'),
            CONSTRAINT uq_report_runs_request UNIQUE (report_request_id)
        )
        """
    )
    op.execute(
        "CREATE UNIQUE INDEX uq_report_runs_idempotency ON report_runs (tenant_id, idempotency_key) "
        "WHERE idempotency_key IS NOT NULL"
    )
    op.execute(
        "CREATE INDEX ix_report_runs_tenant_project ON report_runs (tenant_id, project_id, revision)"
    )
    op.execute("CREATE INDEX ix_report_runs_status_created ON report_runs (status, created_at)")

    op.execute(
        """
        CREATE TABLE artifacts (
            id uuid PRIMARY KEY,
            tenant_id uuid NOT NULL,
            report_run_id uuid NOT NULL REFERENCES report_runs (id) ON DELETE RESTRICT,
            project_id uuid NOT NULL,
            revision integer NOT NULL,
            format varchar(8) NOT NULL,
            s3_key text NOT NULL,
            mime varchar(160) NOT NULL,
            size_bytes bigint NOT NULL,
            sha256 varchar(64) NOT NULL,
            status varchar(8) NOT NULL,
            created_at timestamptz NOT NULL DEFAULT now(),
            CONSTRAINT uq_artifacts_run_format UNIQUE (report_run_id, format),
            CONSTRAINT ck_artifacts_format CHECK (format IN ('docx','pdf','xlsx')),
            CONSTRAINT ck_artifacts_status CHECK (status IN ('draft','final')),
            CONSTRAINT ck_artifacts_size CHECK (size_bytes > 0),
            CONSTRAINT ck_artifacts_sha256 CHECK (sha256 ~ '^[a-f0-9]{64}$')
        )
        """
    )
    op.execute(
        "CREATE INDEX ix_artifacts_tenant_project ON artifacts (tenant_id, project_id, revision)"
    )

    op.execute(
        """
        CREATE TABLE inbox (
            message_id uuid PRIMARY KEY,
            consumer varchar(64) NOT NULL,
            processed_at timestamptz NOT NULL DEFAULT now()
        )
        """
    )

    op.execute(
        """
        CREATE TABLE outbox (
            id uuid PRIMARY KEY,
            tenant_id uuid,
            exchange varchar(64) NOT NULL,
            routing_key varchar(128) NOT NULL,
            envelope jsonb NOT NULL,
            attempts integer NOT NULL DEFAULT 0,
            last_error text,
            created_at timestamptz NOT NULL DEFAULT now(),
            published_at timestamptz
        )
        """
    )
    op.execute(
        "CREATE INDEX ix_outbox_pending ON outbox (created_at) WHERE published_at IS NULL"
    )


def downgrade() -> None:
    raise RuntimeError(
        "forward-only: откат выполняется исправляющей миграцией, а не downgrade (см. REPORT_SERVICE.md)"
    )
