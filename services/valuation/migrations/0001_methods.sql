-- 0001_methods.sql — каталог методик и их версий (системные данные, без RLS).
--
-- methods — стабильные коды методик; method_versions — неизменяемые версии со
-- спецификацией и контрольной суммой. Версия, однажды записанная, не меняется:
-- изменение формулы требует новой версии, иначе уже выпущенные расчёты нельзя
-- воспроизвести (см. docs/architecture/VALUATION_METHODS.md).

CREATE TABLE IF NOT EXISTS methods (
    code       text PRIMARY KEY,
    name       text NOT NULL,
    domain     text NOT NULL CHECK (domain IN ('real_estate')),
    approach   text NOT NULL CHECK (approach IN ('comparative', 'income', 'cost', 'combined')),
    status     text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'deprecated')),
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS method_versions (
    id             uuid PRIMARY KEY,
    method_code    text NOT NULL REFERENCES methods (code) ON DELETE RESTRICT,
    version        integer NOT NULL CHECK (version > 0),
    spec           jsonb NOT NULL,
    source_note    text NOT NULL,
    checksum       text NOT NULL CHECK (checksum ~ '^[a-f0-9]{64}$'),
    effective_from timestamptz NOT NULL DEFAULT now(),
    created_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (method_code, version)
);

CREATE INDEX IF NOT EXISTS method_versions_code_idx ON method_versions (method_code, version DESC);

COMMENT ON TABLE methods IS 'Каталог методик расчёта. Системные данные, доступны всем тенантам только на чтение.';
COMMENT ON TABLE method_versions IS 'Неизменяемые версии методик: spec + checksum. Изменение spec = новая версия.';
COMMENT ON COLUMN method_versions.checksum IS 'sha256 канонического JSON поля spec; сверяется при старте (migrate).';
