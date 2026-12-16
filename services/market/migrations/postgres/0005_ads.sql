-- ADS API (ads-api.ru): хранение объявлений, версий, истории цен, проверок
-- актуальности, очереди импорта и обезличенных журналов запросов.
--
-- Это платформенные (не tenant-owned) данные: ADS-объявления общие для всех
-- арендаторов (scope=system). RLS здесь не включается намеренно. Роль
-- ocenka_market получает права через ALTER DEFAULT PRIVILEGES владельца
-- (infrastructure/postgres/init/01-databases.sh).
--
-- Идентичность объявления: (source_id, avitoid). Версия объявления: месяц
-- поля time (API хранит версии по месяцам; id и avitoid у версий одинаковы).
-- Персональные контактные данные (phone/person/contactname) в raw не пишутся.

CREATE TABLE IF NOT EXISTS ads_sources (
    source_id      int PRIMARY KEY,
    code           text NOT NULL,
    name           text NOT NULL,
    checked_actual boolean NOT NULL DEFAULT false,
    updated_at     timestamptz NOT NULL DEFAULT now()
);
INSERT INTO ads_sources (source_id, code, name, checked_actual) VALUES
    (1,  'avito',        'avito.ru',          false),
    (3,  'yandex_realty','realty.yandex.ru',  true),
    (4,  'cian',         'cian.ru',           true),
    (5,  'sob',          'sob.ru',            true),
    (6,  'youla',        'youla.io',          true),
    (10, 'moyareklama',  'moyareklama.ru',    true),
    (11, 'domclick',     'domclick.ru',       false)
ON CONFLICT (source_id) DO NOTHING;

CREATE TABLE IF NOT EXISTS ads_categories (
    category_id   int PRIMARY KEY,
    name          text NOT NULL,
    domain        text NOT NULL DEFAULT 'real_estate',
    property_type text NOT NULL DEFAULT 'other',
    updated_at    timestamptz NOT NULL DEFAULT now()
);
INSERT INTO ads_categories (category_id, name, domain, property_type) VALUES
    (1,  'Недвижимость',                 'real_estate', 'other'),
    (2,  'Квартиры',                      'real_estate', 'apartment'),
    (3,  'Комнаты',                       'real_estate', 'room'),
    (4,  'Дома, дачи, коттеджи',          'real_estate', 'house'),
    (5,  'Земельные участки',             'real_estate', 'land'),
    (6,  'Гаражи и машиноместа',          'real_estate', 'garage'),
    (7,  'Коммерческая недвижимость',     'real_estate', 'commercial'),
    (8,  'Недвижимость за рубежом',       'real_estate', 'other'),
    (21, 'Транспорт',                      'vehicle',     'vehicle'),
    (22, 'Автомобили',                     'vehicle',     'car')
ON CONFLICT (category_id) DO NOTHING;

-- Централизованный rate limiter (одна строка, FOR UPDATE в транзакции).
-- interval_seconds увеличивается при 429 и плавно снижается при успехах.
CREATE TABLE IF NOT EXISTS ads_rate_limit (
    key              text PRIMARY KEY,
    next_allowed_at  timestamptz NOT NULL DEFAULT now(),
    interval_seconds int NOT NULL DEFAULT 6,
    updated_at       timestamptz NOT NULL DEFAULT now()
);
INSERT INTO ads_rate_limit (key) VALUES ('ads-api') ON CONFLICT (key) DO NOTHING;

-- Состояние импорта: paused, pause_reason, worker_heartbeat и т.п.
CREATE TABLE IF NOT EXISTS ads_state (
    key        text PRIMARY KEY,
    value      text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO ads_state (key, value) VALUES
    ('paused', 'false'),
    ('pause_reason', '')
ON CONFLICT (key) DO NOTHING;

-- Обезличенные журналы запросов: без user/token и полных URL.
CREATE TABLE IF NOT EXISTS ads_api_requests (
    id            bigserial PRIMARY KEY,
    requested_at  timestamptz NOT NULL DEFAULT now(),
    method        text NOT NULL,
    params        jsonb NOT NULL DEFAULT '{}'::jsonb,
    http_status   int NOT NULL DEFAULT 0,
    api_code      int NOT NULL DEFAULT 0,
    duration_ms   int NOT NULL DEFAULT 0,
    rows          int NOT NULL DEFAULT 0,
    outcome       text NOT NULL,
    error         text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS ads_api_requests_time_idx ON ads_api_requests (requested_at DESC);
CREATE INDEX IF NOT EXISTS ads_api_requests_outcome_idx ON ads_api_requests (outcome, requested_at DESC);

-- Задания импорта (историческая, инкрементальная загрузка, проверка актуальности).
CREATE TABLE IF NOT EXISTS ads_import_jobs (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    kind             text NOT NULL CHECK (kind IN ('historical', 'incremental', 'checkfeed')),
    status           text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'done', 'failed', 'cancelled')),
    params           jsonb NOT NULL DEFAULT '{}'::jsonb,
    date_from        timestamptz NOT NULL,
    date_to          timestamptz NOT NULL,
    categories       int[] NOT NULL DEFAULT '{}',
    sources          int[] NOT NULL DEFAULT '{}',
    region           text NOT NULL DEFAULT '',
    intervals_total  int NOT NULL DEFAULT 0,
    intervals_done   int NOT NULL DEFAULT 0,
    intervals_failed int NOT NULL DEFAULT 0,
    rows_loaded      bigint NOT NULL DEFAULT 0,
    rows_new         bigint NOT NULL DEFAULT 0,
    rows_updated     bigint NOT NULL DEFAULT 0,
    rows_skipped     bigint NOT NULL DEFAULT 0,
    error            text NOT NULL DEFAULT '',
    created_at       timestamptz NOT NULL DEFAULT now(),
    started_at       timestamptz,
    finished_at      timestamptz,
    updated_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS ads_import_jobs_kind_idx ON ads_import_jobs (kind, status, created_at DESC);

-- Интервалы загрузки. Статус split — интервал разбит на дочерние (по времени
-- или измерению), сам по себе он не считается выполненным. Конечные статусы:
-- done | failed | incomplete | cancelled; split — делегирование.
CREATE TABLE IF NOT EXISTS ads_import_intervals (
    id            bigserial PRIMARY KEY,
    job_id        uuid REFERENCES ads_import_jobs (id) ON DELETE CASCADE,
    kind          text NOT NULL CHECK (kind IN ('historical', 'incremental', 'checkfeed')),
    category_id   int,
    source_id     int,
    region        text NOT NULL DEFAULT '',
    date_from     timestamptz NOT NULL,
    date_to       timestamptz NOT NULL,
    status        text NOT NULL DEFAULT 'pending' CHECK (status IN
                      ('pending', 'running', 'done', 'failed', 'incomplete', 'split', 'cancelled')),
    attempts      int NOT NULL DEFAULT 0,
    rows_received bigint NOT NULL DEFAULT 0,
    rows_new      bigint NOT NULL DEFAULT 0,
    rows_updated  bigint NOT NULL DEFAULT 0,
    rows_skipped  bigint NOT NULL DEFAULT 0,
    last_error    text NOT NULL DEFAULT '',
    not_before    timestamptz NOT NULL DEFAULT now(),
    lease_until   timestamptz,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    CHECK (date_to > date_from)
);
CREATE INDEX IF NOT EXISTS ads_import_intervals_queue_idx
    ON ads_import_intervals (status, not_before, id);
CREATE INDEX IF NOT EXISTS ads_import_intervals_job_idx ON ads_import_intervals (job_id, status);
-- Один активный интервал на (kind, category, source, region, период).
CREATE UNIQUE INDEX IF NOT EXISTS ads_import_intervals_active_uniq
    ON ads_import_intervals (kind, COALESCE(category_id, 0), COALESCE(source_id, 0), region, date_from, date_to)
    WHERE status IN ('pending', 'running');

-- Позиции последней успешной загрузки:
--   incremental              — глобальный курсор инкрементальной загрузки;
--   checkfeed:<source_id>    — курсор фида проверок актуальности.
CREATE TABLE IF NOT EXISTS ads_cursors (
    key        text PRIMARY KEY,
    cursor_at  timestamptz NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- Объявления: стабильная идентичность (source_id, avitoid).
CREATE TABLE IF NOT EXISTS ads_listings (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    source_id           int NOT NULL,
    avitoid             text NOT NULL,
    first_seen_at       timestamptz NOT NULL DEFAULT now(),
    last_seen_at        timestamptz NOT NULL DEFAULT now(),
    last_check_at       timestamptz,
    is_actual           boolean,
    current_version_id  uuid,
    current_price       numeric(18, 2),
    current_price_per_m2 numeric(18, 2),
    current_area_m2     numeric(14, 2),
    current_region      text NOT NULL DEFAULT '',
    current_city        text NOT NULL DEFAULT '',
    current_property_type text NOT NULL DEFAULT 'unknown',
    current_deal_type   text NOT NULL DEFAULT 'unknown',
    current_observed_at timestamptz,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    UNIQUE (source_id, avitoid)
);
CREATE INDEX IF NOT EXISTS ads_listings_added_idx ON ads_listings (first_seen_at DESC);
CREATE INDEX IF NOT EXISTS ads_listings_city_idx ON ads_listings (current_city, current_property_type, current_deal_type, current_area_m2);
CREATE INDEX IF NOT EXISTS ads_listings_current_version_idx ON ads_listings (current_version_id);

-- Версии объявления (одна версия на месяц).
CREATE TABLE IF NOT EXISTS ads_versions (
    id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    listing_id           uuid NOT NULL REFERENCES ads_listings (id) ON DELETE CASCADE,
    source_id            int NOT NULL,
    avitoid              text NOT NULL,
    provider_id          text NOT NULL DEFAULT '',
    version_month        date NOT NULL,
    observed_at          timestamptz NOT NULL,
    api_time             text NOT NULL DEFAULT '',
    source_created_at    timestamptz,
    source_updated_at    timestamptz,
    category_id          int,
    cat1_id              int,
    cat2_id              int,
    property_type        text NOT NULL DEFAULT 'unknown',
    deal_type            text NOT NULL DEFAULT 'unknown',
    price_kind           text NOT NULL DEFAULT 'offer',
    price                numeric(18, 2),
    currency             text NOT NULL DEFAULT 'RUB',
    price_metric         text NOT NULL DEFAULT '',
    price_per_m2         numeric(18, 2),
    area_m2              numeric(14, 2),
    rooms                int,
    floor                int,
    floors_total         int,
    year_built           int,
    title                text NOT NULL DEFAULT '',
    description          text NOT NULL DEFAULT '',
    url                  text NOT NULL DEFAULT '',
    region               text NOT NULL DEFAULT '',
    city                 text NOT NULL DEFAULT '',
    district             text NOT NULL DEFAULT '',
    address              text NOT NULL DEFAULT '',
    metro                text NOT NULL DEFAULT '',
    lat                  double precision,
    lon                  double precision,
    person_type_id       int,
    api_is_actual        int,
    raw                  jsonb NOT NULL DEFAULT '{}'::jsonb,
    normalized           jsonb NOT NULL DEFAULT '{}'::jsonb,
    raw_sha256           text NOT NULL DEFAULT '',
    quality_score        int NOT NULL DEFAULT 0,
    quality_flags        text[] NOT NULL DEFAULT '{}',
    normalized_at        timestamptz NOT NULL DEFAULT now(),
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    UNIQUE (source_id, avitoid, version_month)
);
CREATE INDEX IF NOT EXISTS ads_versions_observed_idx ON ads_versions (observed_at DESC);
CREATE INDEX IF NOT EXISTS ads_versions_created_idx ON ads_versions (created_at DESC);
CREATE INDEX IF NOT EXISTS ads_versions_city_idx ON ads_versions (city, property_type, deal_type, version_month DESC);
CREATE INDEX IF NOT EXISTS ads_versions_source_idx ON ads_versions (source_id, version_month DESC);
CREATE INDEX IF NOT EXISTS ads_versions_category_idx ON ads_versions (category_id, version_month DESC);

-- История цен: запись на каждую версию (цена и цена за м²).
CREATE TABLE IF NOT EXISTS ads_price_history (
    id           bigserial PRIMARY KEY,
    listing_id   uuid NOT NULL REFERENCES ads_listings (id) ON DELETE CASCADE,
    version_id   uuid NOT NULL REFERENCES ads_versions (id) ON DELETE CASCADE,
    price        numeric(18, 2),
    price_per_m2 numeric(18, 2),
    currency     text NOT NULL DEFAULT 'RUB',
    observed_at  timestamptz NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS ads_price_history_listing_idx ON ads_price_history (listing_id, observed_at DESC, price);
CREATE INDEX IF NOT EXISTS ads_price_history_version_idx ON ads_price_history (version_id);

-- Результаты проверки актуальности. Отсутствие записи = проверка не проводилась
-- (не означает снятие с публикации).
CREATE TABLE IF NOT EXISTS ads_actual_checks (
    id          bigserial PRIMARY KEY,
    source_id   int NOT NULL,
    avitoid     text NOT NULL,
    provider_id text NOT NULL DEFAULT '',
    is_actual   boolean NOT NULL,
    checked_at  timestamptz NOT NULL,
    api_time    text NOT NULL DEFAULT '',
    url         text NOT NULL DEFAULT '',
    listing_id  uuid REFERENCES ads_listings (id) ON DELETE SET NULL,
    raw         jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (source_id, avitoid, checked_at)
);
CREATE INDEX IF NOT EXISTS ads_actual_checks_listing_idx ON ads_actual_checks (listing_id, checked_at DESC);
CREATE INDEX IF NOT EXISTS ads_actual_checks_time_idx ON ads_actual_checks (checked_at DESC);

-- Справочник параметров категории (id параметра -> название), заполняется
-- методом /main/apigetparams; нужен для нормализации без жёсткой привязки
-- только к кодам квартир.
CREATE TABLE IF NOT EXISTS ads_param_defs (
    category_id int NOT NULL,
    param_code  text NOT NULL,
    param_name  text NOT NULL DEFAULT '',
    updated_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (category_id, param_code)
);
