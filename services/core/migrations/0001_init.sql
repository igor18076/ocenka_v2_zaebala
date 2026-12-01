-- 0001_init.sql — базовая схема БД ocenka_core (владелец: core).
-- Все tenant-owned таблицы содержат tenant_id NOT NULL и композитные FK
-- (tenant_id, <parent_id>) — это исключает межтенантные связи на уровне БД.
-- RLS включается отдельной миграцией 0002_rls.sql (FORCE).

CREATE EXTENSION IF NOT EXISTS pgcrypto;

-- ------------------------------------------------------------------ проекты
CREATE TABLE projects (
    id                    uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id             uuid NOT NULL,
    code                  text NOT NULL,
    title                 text NOT NULL,
    status                text NOT NULL DEFAULT 'DRAFT',
    stage                 text NOT NULL DEFAULT 'draft',
    revision              integer NOT NULL DEFAULT 1,
    assignee_id           uuid,
    created_by            uuid NOT NULL,
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now(),
    archived_at           timestamptz,
    status_before_archive text,
    CONSTRAINT projects_code_len CHECK (char_length(code) BETWEEN 1 AND 40),
    CONSTRAINT projects_title_len CHECK (char_length(btrim(title)) BETWEEN 1 AND 300),
    CONSTRAINT projects_revision_pos CHECK (revision > 0),
    CONSTRAINT projects_status_chk CHECK (status IN (
        'DRAFT', 'EVIDENCE_REVIEW', 'COMPARABLE_REVIEW', 'CALCULATING',
        'CALCULATION_REVIEW', 'DRAFTING', 'VALIDATING', 'REPORT_REVIEW',
        'FINALIZING', 'FINALIZED', 'ARCHIVED')),
    CONSTRAINT projects_stage_chk CHECK (stage IN (
        'draft', 'evidence', 'comparables', 'calculation', 'drafting',
        'validation', 'report_review', 'finalizing', 'finalized', 'archived')),
    CONSTRAINT projects_tenant_code_key UNIQUE (tenant_id, code),
    CONSTRAINT projects_tenant_id_key UNIQUE (tenant_id, id)
);

CREATE INDEX projects_tenant_updated_idx ON projects (tenant_id, updated_at DESC, id DESC);
CREATE INDEX projects_tenant_status_idx ON projects (tenant_id, status, updated_at DESC);
CREATE INDEX projects_tenant_assignee_idx ON projects (tenant_id, assignee_id);

CREATE TABLE project_revisions (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL,
    project_id  uuid NOT NULL,
    revision    integer NOT NULL,
    snapshot    jsonb NOT NULL,
    reason      text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now(),
    created_by  uuid NOT NULL,
    CONSTRAINT project_revisions_revision_pos CHECK (revision > 0),
    CONSTRAINT project_revisions_project_key UNIQUE (project_id, revision),
    CONSTRAINT project_revisions_tenant_id_key UNIQUE (tenant_id, id),
    CONSTRAINT project_revisions_project_fk FOREIGN KEY (tenant_id, project_id)
        REFERENCES projects (tenant_id, id) ON DELETE RESTRICT
);

CREATE INDEX project_revisions_tenant_project_idx
    ON project_revisions (tenant_id, project_id, revision DESC);

-- --------------------------------------------------------- объекты и задание
CREATE TABLE assets (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id     uuid NOT NULL,
    project_id    uuid NOT NULL,
    kind          text NOT NULL,
    address       text NOT NULL DEFAULT '',
    region        text NOT NULL DEFAULT '',
    city          text NOT NULL DEFAULT '',
    cadastral_no  text NOT NULL DEFAULT '',
    area_m2       numeric(14, 2),
    floors        integer,
    year_built    integer,
    walls         text NOT NULL DEFAULT '',
    condition     text NOT NULL DEFAULT '',
    lat           numeric(9, 6),
    lon           numeric(9, 6),
    attributes    jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT assets_kind_chk CHECK (kind IN ('residential_house', 'apartment', 'commercial', 'land', 'other')),
    CONSTRAINT assets_area_chk CHECK (area_m2 IS NULL OR (area_m2 > 0 AND area_m2 <= 100000000)),
    CONSTRAINT assets_floors_chk CHECK (floors IS NULL OR (floors >= 0 AND floors <= 200)),
    CONSTRAINT assets_year_chk CHECK (year_built IS NULL OR (year_built >= 1800 AND year_built <= 2100)),
    CONSTRAINT assets_lat_chk CHECK (lat IS NULL OR (lat >= -90 AND lat <= 90)),
    CONSTRAINT assets_lon_chk CHECK (lon IS NULL OR (lon >= -180 AND lon <= 180)),
    CONSTRAINT assets_tenant_id_key UNIQUE (tenant_id, id),
    CONSTRAINT assets_project_fk FOREIGN KEY (tenant_id, project_id)
        REFERENCES projects (tenant_id, id) ON DELETE RESTRICT
);

CREATE INDEX assets_tenant_project_idx ON assets (tenant_id, project_id, created_at, id);

CREATE TABLE assignments (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id      uuid NOT NULL,
    project_id     uuid NOT NULL,
    purpose        text NOT NULL DEFAULT '',
    value_type     text NOT NULL DEFAULT '',
    valuation_date date,
    customer       text NOT NULL DEFAULT '',
    restrictions   text NOT NULL DEFAULT '',
    basis          text NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT assignments_tenant_id_key UNIQUE (tenant_id, id),
    CONSTRAINT assignments_project_key UNIQUE (project_id),
    CONSTRAINT assignments_project_fk FOREIGN KEY (tenant_id, project_id)
        REFERENCES projects (tenant_id, id) ON DELETE RESTRICT
);

CREATE INDEX assignments_tenant_project_idx ON assignments (tenant_id, project_id);

-- ----------------------------------------------------------------- документы
CREATE TABLE documents (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id        uuid NOT NULL,
    project_id       uuid NOT NULL,
    filename         text NOT NULL,
    mime             text NOT NULL,
    size_bytes       bigint NOT NULL,
    sha256           text NOT NULL,
    kind             text NOT NULL DEFAULT 'other',
    status           text NOT NULL DEFAULT 'pending',
    rejection_reason text,
    s3_bucket        text NOT NULL,
    s3_key           text NOT NULL,
    version          integer NOT NULL DEFAULT 1,
    uploaded_by      uuid NOT NULL,
    uploaded_at      timestamptz NOT NULL DEFAULT now(),
    verified_at      timestamptz,
    CONSTRAINT documents_status_chk CHECK (status IN ('pending', 'available', 'rejected')),
    CONSTRAINT documents_size_chk CHECK (size_bytes >= 0),
    CONSTRAINT documents_sha_chk CHECK (sha256 ~ '^[a-f0-9]{64}$'),
    CONSTRAINT documents_version_pos CHECK (version > 0),
    CONSTRAINT documents_tenant_id_key UNIQUE (tenant_id, id),
    CONSTRAINT documents_dedup_key UNIQUE (project_id, sha256, kind),
    CONSTRAINT documents_project_fk FOREIGN KEY (tenant_id, project_id)
        REFERENCES projects (tenant_id, id) ON DELETE RESTRICT
);

CREATE INDEX documents_tenant_project_idx ON documents (tenant_id, project_id, uploaded_at DESC, id DESC);
CREATE INDEX documents_tenant_status_idx ON documents (tenant_id, status);

CREATE TABLE document_extractions (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL,
    document_id uuid NOT NULL,
    job_id      uuid,
    status      text NOT NULL,
    engine      text NOT NULL DEFAULT '',
    text_key    text NOT NULL DEFAULT '',
    pages       integer NOT NULL DEFAULT 0,
    warnings    jsonb NOT NULL DEFAULT '[]'::jsonb,
    created_at  timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT document_extractions_status_chk CHECK (status IN ('extracted', 'failed', 'requires_review')),
    CONSTRAINT document_extractions_tenant_id_key UNIQUE (tenant_id, id),
    CONSTRAINT document_extractions_document_fk FOREIGN KEY (tenant_id, document_id)
        REFERENCES documents (tenant_id, id) ON DELETE RESTRICT
);

CREATE INDEX document_extractions_tenant_doc_idx
    ON document_extractions (tenant_id, document_id, created_at DESC);

-- -------------------------------------------------------------------- факты
CREATE TABLE evidence (
    id                     uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id              uuid NOT NULL,
    project_id             uuid NOT NULL,
    code                   text NOT NULL DEFAULT '',
    field_key              text NOT NULL,
    label                  text NOT NULL DEFAULT '',
    value_type             text NOT NULL,
    value_text             text,
    value_num              numeric(20, 6),
    value_date             date,
    value_bool             boolean,
    unit                   text NOT NULL DEFAULT '',
    currency               text NOT NULL DEFAULT '',
    source_type            text NOT NULL DEFAULT 'manual',
    source_document_id     uuid,
    source_page            integer,
    source_fragment        text,
    source_observation_id  text,
    confidence             numeric(4, 3),
    review_status          text NOT NULL DEFAULT 'proposed',
    review_note            text NOT NULL DEFAULT '',
    reviewed_by            uuid,
    reviewed_at            timestamptz,
    superseded_by          uuid,
    created_at             timestamptz NOT NULL DEFAULT now(),
    created_by             uuid NOT NULL,
    CONSTRAINT evidence_field_key_chk CHECK (field_key ~ '^[a-z][a-z0-9_.]{1,63}$'),
    CONSTRAINT evidence_value_type_chk CHECK (value_type IN ('string', 'number', 'money', 'date', 'bool', 'enum')),
    CONSTRAINT evidence_source_type_chk CHECK (source_type IN ('document', 'manual', 'market', 'calculation')),
    CONSTRAINT evidence_review_status_chk CHECK (review_status IN ('proposed', 'approved', 'rejected', 'conflict')),
    CONSTRAINT evidence_confidence_chk CHECK (confidence IS NULL OR (confidence >= 0 AND confidence <= 1)),
    CONSTRAINT evidence_source_page_chk CHECK (source_page IS NULL OR source_page >= 1),
    CONSTRAINT evidence_tenant_id_key UNIQUE (tenant_id, id),
    CONSTRAINT evidence_project_fk FOREIGN KEY (tenant_id, project_id)
        REFERENCES projects (tenant_id, id) ON DELETE RESTRICT,
    CONSTRAINT evidence_document_fk FOREIGN KEY (tenant_id, source_document_id)
        REFERENCES documents (tenant_id, id) ON DELETE RESTRICT
);

CREATE INDEX evidence_tenant_project_idx ON evidence (tenant_id, project_id, created_at DESC, id DESC);
CREATE INDEX evidence_tenant_field_idx ON evidence (tenant_id, project_id, field_key);
CREATE INDEX evidence_tenant_status_idx ON evidence (tenant_id, review_status);

CREATE TABLE evidence_conflicts (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id          uuid NOT NULL,
    project_id         uuid NOT NULL,
    field_key          text NOT NULL,
    evidence_ids       uuid[] NOT NULL,
    resolution         text NOT NULL DEFAULT 'pending',
    chosen_evidence_id uuid,
    resolved_by        uuid,
    resolved_at        timestamptz,
    note               text NOT NULL DEFAULT '',
    created_at         timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT evidence_conflicts_resolution_chk CHECK (resolution IN ('pending', 'chosen')),
    CONSTRAINT evidence_conflicts_ids_len CHECK (array_length(evidence_ids, 1) BETWEEN 1 AND 16),
    CONSTRAINT evidence_conflicts_tenant_id_key UNIQUE (tenant_id, id),
    CONSTRAINT evidence_conflicts_project_fk FOREIGN KEY (tenant_id, project_id)
        REFERENCES projects (tenant_id, id) ON DELETE RESTRICT
);

CREATE UNIQUE INDEX evidence_conflicts_pending_key
    ON evidence_conflicts (project_id, field_key) WHERE resolution = 'pending';
CREATE INDEX evidence_conflicts_tenant_project_idx ON evidence_conflicts (tenant_id, project_id);

-- ------------------------------------------------------------------- аналоги
CREATE TABLE comparable_snapshots (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id        uuid NOT NULL,
    project_id       uuid NOT NULL,
    status           text NOT NULL DEFAULT 'proposed',
    rank             integer,
    score            numeric(6, 4),
    score_explanation jsonb,
    observation_id   text,
    source           text NOT NULL DEFAULT '',
    source_url       text,
    observed_at      timestamptz,
    snapshot         jsonb NOT NULL,
    selection_reason text NOT NULL DEFAULT '',
    search_id        uuid,
    approved_by      uuid,
    approved_at      timestamptz,
    created_by       uuid NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT comparable_status_chk CHECK (status IN ('proposed', 'approved', 'rejected')),
    CONSTRAINT comparable_rank_chk CHECK (rank IS NULL OR rank >= 0),
    CONSTRAINT comparable_score_chk CHECK (score IS NULL OR (score >= 0 AND score <= 1)),
    CONSTRAINT comparable_tenant_id_key UNIQUE (tenant_id, id),
    CONSTRAINT comparable_project_fk FOREIGN KEY (tenant_id, project_id)
        REFERENCES projects (tenant_id, id) ON DELETE RESTRICT
);

CREATE UNIQUE INDEX comparable_project_observation_key
    ON comparable_snapshots (project_id, observation_id) WHERE observation_id IS NOT NULL;
CREATE INDEX comparable_tenant_project_idx
    ON comparable_snapshots (tenant_id, project_id, status, rank, created_at);

-- -------------------------------------------------------------------- расчёт
CREATE TABLE calculations (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id        uuid NOT NULL,
    project_id       uuid NOT NULL,
    revision         integer NOT NULL,
    calculation_id   uuid,
    method_code      text NOT NULL,
    method_version   integer NOT NULL DEFAULT 1,
    input_hash       text NOT NULL,
    request_input    jsonb NOT NULL,
    result           jsonb,
    warnings         jsonb NOT NULL DEFAULT '[]'::jsonb,
    status           text NOT NULL DEFAULT 'pending',
    error_code       text,
    job_id           uuid,
    created_by       uuid NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    approved_by      uuid,
    approved_at      timestamptz,
    CONSTRAINT calculations_status_chk CHECK (status IN ('pending', 'computed', 'approved', 'superseded', 'failed')),
    CONSTRAINT calculations_revision_pos CHECK (revision > 0),
    CONSTRAINT calculations_input_hash_chk CHECK (input_hash ~ '^[a-f0-9]{64}$'),
    CONSTRAINT calculations_tenant_id_key UNIQUE (tenant_id, id),
    CONSTRAINT calculations_project_fk FOREIGN KEY (tenant_id, project_id)
        REFERENCES projects (tenant_id, id) ON DELETE RESTRICT
);

CREATE INDEX calculations_tenant_project_idx
    ON calculations (tenant_id, project_id, created_at DESC, id DESC);

-- ------------------------------------------------------------------ черновики
CREATE TABLE drafts (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id     uuid NOT NULL,
    project_id    uuid NOT NULL,
    revision      integer NOT NULL,
    status        text NOT NULL DEFAULT 'draft',
    sections      jsonb NOT NULL DEFAULT '[]'::jsonb,
    evidence_refs uuid[] NOT NULL DEFAULT '{}',
    generator     text NOT NULL DEFAULT 'deterministic',
    model_version text,
    template_code text NOT NULL DEFAULT '',
    job_id        uuid,
    edit_reason   text NOT NULL DEFAULT '',
    created_by    uuid NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT drafts_status_chk CHECK (status IN ('draft', 'approved', 'superseded')),
    CONSTRAINT drafts_generator_chk CHECK (generator IN ('deterministic', 'llm')),
    CONSTRAINT drafts_revision_pos CHECK (revision > 0),
    CONSTRAINT drafts_tenant_id_key UNIQUE (tenant_id, id),
    CONSTRAINT drafts_project_fk FOREIGN KEY (tenant_id, project_id)
        REFERENCES projects (tenant_id, id) ON DELETE RESTRICT
);

CREATE INDEX drafts_tenant_project_idx ON drafts (tenant_id, project_id, revision DESC, created_at DESC);

-- -------------------------------------------------------------------- проверка
CREATE TABLE validations (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id     uuid NOT NULL,
    project_id    uuid NOT NULL,
    revision      integer NOT NULL,
    draft_id      uuid,
    calculation_id uuid,
    status        text NOT NULL DEFAULT 'pending',
    protocol      jsonb NOT NULL DEFAULT '{}'::jsonb,
    rules_version text NOT NULL DEFAULT '',
    job_id        uuid,
    created_by    uuid NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT validations_status_chk CHECK (status IN ('pending', 'passed', 'failed', 'warnings')),
    CONSTRAINT validations_revision_pos CHECK (revision > 0),
    CONSTRAINT validations_tenant_id_key UNIQUE (tenant_id, id),
    CONSTRAINT validations_project_fk FOREIGN KEY (tenant_id, project_id)
        REFERENCES projects (tenant_id, id) ON DELETE RESTRICT,
    CONSTRAINT validations_draft_fk FOREIGN KEY (tenant_id, draft_id)
        REFERENCES drafts (tenant_id, id) ON DELETE RESTRICT
);

CREATE INDEX validations_tenant_project_idx
    ON validations (tenant_id, project_id, created_at DESC, id DESC);

-- ---------------------------------------------------------------------review
CREATE TABLE reviews (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id    uuid NOT NULL,
    project_id   uuid NOT NULL,
    revision     integer NOT NULL,
    subject_type text NOT NULL,
    subject_id   uuid NOT NULL,
    decision     text NOT NULL,
    comment      text NOT NULL DEFAULT '',
    reviewer_id  uuid NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT reviews_subject_type_chk CHECK (subject_type IN ('evidence', 'comparable', 'calculation', 'draft', 'report')),
    CONSTRAINT reviews_decision_chk CHECK (decision IN ('approved', 'rejected')),
    CONSTRAINT reviews_revision_pos CHECK (revision > 0),
    CONSTRAINT reviews_tenant_id_key UNIQUE (tenant_id, id),
    CONSTRAINT reviews_project_fk FOREIGN KEY (tenant_id, project_id)
        REFERENCES projects (tenant_id, id) ON DELETE RESTRICT
);

CREATE INDEX reviews_tenant_project_idx ON reviews (tenant_id, project_id, created_at DESC, id DESC);

-- -------------------------------------------------------------------- отчёты
CREATE TABLE reports (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id        uuid NOT NULL,
    project_id       uuid NOT NULL,
    revision         integer NOT NULL,
    status           text NOT NULL DEFAULT 'queued',
    stage            text NOT NULL DEFAULT 'draft',
    template_code    text NOT NULL DEFAULT '',
    template_version integer,
    input_hash       text NOT NULL DEFAULT '',
    job_id           uuid,
    warnings         jsonb NOT NULL DEFAULT '[]'::jsonb,
    created_by       uuid NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    finished_at      timestamptz,
    CONSTRAINT reports_status_chk CHECK (status IN ('queued', 'rendering', 'ready', 'failed')),
    CONSTRAINT reports_stage_chk CHECK (stage IN ('draft', 'final')),
    CONSTRAINT reports_revision_pos CHECK (revision > 0),
    CONSTRAINT reports_tenant_id_key UNIQUE (tenant_id, id),
    CONSTRAINT reports_project_fk FOREIGN KEY (tenant_id, project_id)
        REFERENCES projects (tenant_id, id) ON DELETE RESTRICT
);

CREATE INDEX reports_tenant_project_idx ON reports (tenant_id, project_id, created_at DESC, id DESC);

CREATE TABLE report_artifacts (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id   uuid NOT NULL,
    report_id   uuid NOT NULL,
    project_id  uuid NOT NULL,
    revision    integer NOT NULL,
    format      text NOT NULL,
    s3_bucket   text NOT NULL DEFAULT '',
    s3_key      text NOT NULL,
    mime        text NOT NULL,
    size_bytes  bigint NOT NULL,
    sha256      text NOT NULL,
    stage       text NOT NULL DEFAULT 'draft',
    created_at  timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT report_artifacts_format_chk CHECK (format IN ('docx', 'pdf', 'xlsx')),
    CONSTRAINT report_artifacts_stage_chk CHECK (stage IN ('draft', 'final')),
    CONSTRAINT report_artifacts_size_chk CHECK (size_bytes >= 0),
    CONSTRAINT report_artifacts_sha_chk CHECK (sha256 ~ '^[a-f0-9]{64}$'),
    CONSTRAINT report_artifacts_report_key UNIQUE (report_id, format),
    CONSTRAINT report_artifacts_tenant_id_key UNIQUE (tenant_id, id),
    CONSTRAINT report_artifacts_report_fk FOREIGN KEY (tenant_id, report_id)
        REFERENCES reports (tenant_id, id) ON DELETE RESTRICT
);

CREATE INDEX report_artifacts_tenant_project_idx ON report_artifacts (tenant_id, project_id, created_at DESC);

-- ---------------------------------------------------------------------задания
CREATE TABLE jobs (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id        uuid NOT NULL,
    project_id       uuid,
    type             text NOT NULL,
    status           text NOT NULL DEFAULT 'queued',
    progress         integer NOT NULL DEFAULT 0,
    input_revision   integer NOT NULL DEFAULT 0,
    result_ref       text,
    error_code       text,
    error_detail     text,
    attempts         integer NOT NULL DEFAULT 0,
    correlation_id   uuid,
    request_type     text NOT NULL DEFAULT '',
    request_payload  jsonb,
    request_subject  uuid,
    created_by       uuid NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    finished_at      timestamptz,
    CONSTRAINT jobs_status_chk CHECK (status IN ('queued', 'running', 'succeeded', 'failed', 'cancel_requested', 'cancelled')),
    CONSTRAINT jobs_progress_chk CHECK (progress >= 0 AND progress <= 100),
    CONSTRAINT jobs_attempts_chk CHECK (attempts >= 0),
    CONSTRAINT jobs_tenant_id_key UNIQUE (tenant_id, id)
);

CREATE INDEX jobs_tenant_project_idx ON jobs (tenant_id, project_id, created_at DESC, id DESC);
CREATE INDEX jobs_tenant_status_idx ON jobs (tenant_id, status, created_at);
CREATE INDEX jobs_type_idx ON jobs (type, status);

CREATE TABLE job_events (
    id         bigserial PRIMARY KEY,
    tenant_id  uuid NOT NULL,
    job_id     uuid NOT NULL,
    status     text NOT NULL,
    message    text NOT NULL DEFAULT '',
    progress   integer NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT job_events_progress_chk CHECK (progress >= 0 AND progress <= 100)
);

CREATE INDEX job_events_tenant_job_idx ON job_events (tenant_id, job_id, id DESC);

-- --------------------------------------------------------- идемпотентность
CREATE TABLE idempotency_keys (
    scope           text NOT NULL,
    idempotency_key text NOT NULL,
    tenant_id       uuid NOT NULL,
    request_hash    text NOT NULL,
    status_code     integer NOT NULL DEFAULT 0,
    response        jsonb,
    created_at      timestamptz NOT NULL DEFAULT now(),
    expires_at      timestamptz NOT NULL DEFAULT now() + interval '24 hours',
    PRIMARY KEY (scope, idempotency_key)
);

CREATE INDEX idempotency_keys_expires_idx ON idempotency_keys (expires_at);

-- ---------------------------------------------------------------- аудит/уведомления
CREATE TABLE audit_events (
    id             bigserial PRIMARY KEY,
    tenant_id      uuid NOT NULL,
    actor_id       uuid,
    project_id     uuid,
    action         text NOT NULL,
    target_type    text NOT NULL DEFAULT '',
    target_id      text NOT NULL DEFAULT '',
    result         text NOT NULL DEFAULT 'success',
    correlation_id uuid,
    request_id     text NOT NULL DEFAULT '',
    ip             inet,
    metadata       jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at     timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX audit_events_tenant_created_idx ON audit_events (tenant_id, created_at DESC, id DESC);
CREATE INDEX audit_events_tenant_project_idx ON audit_events (tenant_id, project_id, created_at DESC);
CREATE INDEX audit_events_tenant_action_idx ON audit_events (tenant_id, action, created_at DESC);

CREATE TABLE notifications (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id  uuid NOT NULL,
    user_id    uuid NOT NULL,
    type       text NOT NULL,
    title      text NOT NULL,
    body       text NOT NULL DEFAULT '',
    project_id uuid,
    job_id     uuid,
    read_at    timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT notifications_tenant_id_key UNIQUE (tenant_id, id)
);

CREATE INDEX notifications_tenant_user_idx
    ON notifications (tenant_id, user_id, created_at DESC, id DESC);

-- ------------------------------------------------------- outbox / inbox
CREATE TABLE outbox (
    id           uuid PRIMARY KEY,
    tenant_id    uuid,
    exchange     text NOT NULL,
    routing_key  text NOT NULL,
    envelope     jsonb NOT NULL,
    attempts     integer NOT NULL DEFAULT 0,
    last_error   text,
    created_at   timestamptz NOT NULL DEFAULT now(),
    published_at timestamptz
);

CREATE INDEX outbox_unpublished_idx ON outbox (created_at) WHERE published_at IS NULL;

CREATE TABLE inbox (
    message_id   uuid PRIMARY KEY,
    consumer     text NOT NULL,
    processed_at timestamptz NOT NULL DEFAULT now()
);
