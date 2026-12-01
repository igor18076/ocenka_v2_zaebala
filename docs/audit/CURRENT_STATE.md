# CURRENT_STATE — фактический baseline приложения «Оценка PRO v2»

> Инвентаризация выполнена только чтением кода и read-only запросами к SQLite.
> Ни один файл вне `docs/audit/` не изменялся. Все утверждения ниже подтверждены
> кодом; ссылки даны в формате `путь:строка` (нумерация строк — как в файлах репозитория).

Дата снятия среза: **2026-11-25**, локальное время ~22:06 (+08:00).
Дерево в это время менялось параллельной работой: в 22:04 был заменён `compose.yaml`
(см. §1.2). Все остальные цитируемые файлы на момент составления документа имели mtime
не позже 21:16, т.е. соответствуют прочитанному содержимому.

---

## 1. Git baseline

| Параметр | Значение |
|---|---|
| `git rev-parse HEAD` | `9f545c17c864aa1fbec88dccc595a1ce7d980cc5` |
| Сообщение коммита | `rabota` |
| Ветка на момент аудита | `refactor/six-service-platform` |
| `main` | тот же SHA `9f545c1`, `[origin/main: behind 3]` |
| Состояние дерева | **dirty**: 23 изменённых файла + untracked-пути (список ниже) |

Ветка `refactor/six-service-platform` была создана и переключена уже **в процессе** работы
(`git reflog` → `9f545c1 HEAD@{0}: checkout: moving from main to refactor/six-service-platform`).
То есть SHA один и тот же, отличается только имя ветки. Ничего не откатывалось и не коммитилось.

### 1.1. Незакоммиченные изменения (чужие, не трогались)

`git diff --stat` на 22:03 (23 файла, +816 / −311):

```
 .gitignore                                  |   1 +
 backend/scripts/seed.js                     |  22 +-
 backend/scripts/smoke.js                    |  19 ++
 backend/server.js                           | 333 ++++++++++++++++++------
 compose.yaml                                |   3 +-
 readme.md                                   |  14 +-
 styles.css                                  | 285 ++++++++++++++++++++++
 ui_kits/ocenka-app-v2/AnalogsScreenV2.jsx   |  77 +-----
 ui_kits/ocenka-app-v2/AnalyticsScreen.jsx   |  25 +--
 ui_kits/ocenka-app-v2/CalcScreenV2.jsx      |  33 +--
 ui_kits/ocenka-app-v2/DashboardScreenV2.jsx |   6 +-
 ui_kits/ocenka-app-v2/FsoScreenV2.jsx       |   6 +-
 ui_kits/ocenka-app-v2/MiscScreensV2.jsx     |  27 +--
 ui_kits/ocenka-app-v2/ObjectScreenV2.jsx    |  39 +---
 ui_kits/ocenka-app-v2/OnboardingV2.jsx      |  16 +-
 ui_kits/ocenka-app-v2/ReportScreenV2.jsx    |  48 ++--
 ui_kits/ocenka-app-v2/RequestsScreenV2.jsx  |  28 +--
 ui_kits/ocenka-app-v2/SidebarV2.jsx         |   7 +-
 ui_kits/ocenka-app-v2/TopbarV2.jsx          |  10 +-
 ui_kits/ocenka-app-v2/_shared.jsx           |  68 +++++-
 ui_kits/ocenka-app-v2/index-bundle-src.html |  29 ++-
 ui_kits/ocenka-app-v2/index.html            |  29 ++-
 ui_kits/ocenka-app/README.md                |   2 +-
```

Содержательно (по диффу `backend/server.js`): добавлены rate limit логина, TTL сессий,
`readPositiveIntegerEnv`, CSP-заголовки, `serializeForScript`, безопасный разбор cookies,
`migrateDatabase`, нормализация клиентов (`inn`, `legal_address`), каталог `contentTypes`,
санитайзинг статики. То есть в рабочем дереве лежит **незакоммиченный security-рефакторинг
backend**, который уже является частью фактического baseline.

Отдельно про `compose.yaml`: в коммите `9f545c1` он содержит **захардкоженный**
`OCENKA_SEED_PASSWORD: ocenka123`; незакоммиченная правка (+3/−1) заменила его на
`${OCENKA_SEED_PASSWORD:?Set OCENKA_SEED_PASSWORD in .env before first start}`.
Именно эта, «рабочая», версия сохранена в `legacy/compose.legacy.yaml`.

Untracked-пути (не наши, созданы параллельной работой):

```
 .env.example
 docs/                       (docs/audit/SOURCE_SCHEMA.md — чужой документ)
 infrastructure/             (clickhouse/, postgres/ — заготовки целевой инфраструктуры)
 legacy/                     (.env.legacy.example, compose.legacy.yaml)
 "чего я хочу/"              (Текстовый документ.txt, 42 КБ)
```

Важно: `.env.example` **не в индексе**, хотя `readme.md:21` предлагает `cp .env.example .env`,
а legacy-версия `compose.yaml` (та, что была в рабочем дереве до 22:04, теперь
`legacy/compose.legacy.yaml:12`) требовала `OCENKA_SEED_PASSWORD` через `${...:?}`.

### 1.2. Живая миграция дерева во время аудита

В 22:04 `compose.yaml` был **заменён** параллельной работой: было 683 Б (одно-контейнерное
приложение «Оценка PRO v2»), стало 16 146 Б — стек из шести сервисов
(`core`, `control`, `market`, `valuation`, `intelligence`, `report`) плюс инфраструктура
(`postgres`/PostGIS, `clickhouse`, `minio`, `rabbitmq`, `dex`, `caddy`-edge).
Файл продолжает меняться (на 22:14 — уже 16 554 Б), поэтому дальше важны не размеры,
а перечисленные ниже свойства.

Факты о новом `compose.yaml`:
- сборка сервисов ссылается на **несуществующие** файлы `services/<name>/Dockerfile`
  (`compose.yaml:166-168`, `:195-197`, `:237-239`, `:281-283`, `:305-307`, `:339-341`),
  каталога `services/` в дереве нет (проверено в 22:10) → `docker compose build` в текущем
  состоянии не выполнится;
- наружу публикуется только edge на `:8080`, остальные порты — на `127.0.0.1`;
- прежняя одно-контейнерная конфигурация сохранена как `legacy/compose.legacy.yaml`
  (её заголовок прямо ссылается на этот документ);
- корневой `Dockerfile` (425 Б, mtime 00:49) остался от legacy-приложения и новым
  `compose.yaml` не используется.

Вывод для baseline: **запускаемым** остаётся legacy-вариант
(`npm start` локально или `docker compose -f legacy/compose.legacy.yaml up`),
а корневой `compose.yaml` — заготовка целевой архитектуры, а не рабочая конфигурация.

---

## 2. Что физически лежит в репозитории

Корень (без `node_modules/`, `vendor/`, `uploads/`):

| Путь | Размер | Роль |
|---|---|---|
| `backend/server.js` | 26 038 Б (`read` → 813 строк) | весь HTTP-сервер, сессии, статика, генерация `data.js` |
| `backend/db/schema.sql` | 4 872 Б | DDL, 17 таблиц |
| `backend/scripts/seed.js` | 9 055 Б | наполнение БД из JSON |
| `backend/scripts/smoke.js` | 9 247 Б | smoke-проверки (spawn сервера) |
| `backend/seed/initial-data.json` | 33 356 Б (1 196 строк) | доменные данные |
| `backend/seed/ncs-tables.json` | 50 795 Б (1 836 строк) | 6 таблиц НЦС |
| `backend/seed/pdf-pages-all.txt` / `pdf-pages-1-15.txt` | 402 202 / 60 375 Б | исходные тексты PDF, из которых собраны НЦС-таблицы |
| `backend/db/ocenka.sqlite` | 163 840 Б | **бинарная БД закоммичена в git** (`git ls-files` её содержит, `git cat-file -s HEAD:backend/db/ocenka.sqlite` = 163 840), в рабочем дереве не изменена |
| `compose.yaml` | ~16,5 КБ, переписывается параллельной работой (22:04 — 16 146 Б, 22:14 — 16 554 Б) | заменён на стек из 6 сервисов, см. §1.2 |
| `legacy/compose.legacy.yaml` | 1 115 Б | сохранённая одно-контейнерная конфигурация (untracked) |
| `ui_kits/ocenka-app-v2/*` | 13 `.jsx` + 2 `.html` + `data.js` | актуальный frontend |
| `ui_kits/ocenka-app/*` | 11 `.jsx` + `index.html` + `data.js` | старая версия прототипа |
| `ui_kits/ocenka-app-v2/vendor/` | react/babel/lucide/chart UMD | локальные копии библиотек |
| `components/`, `tokens/`, `styles.css`, `_ds_bundle.js`, `_ds_manifest.json` | — | дизайн-система |
| `uml/*.puml` + `uml/README.md` | 6 диаграмм | PlantUML-модель |
| `Оценка PRO v2.html` | 1 963 575 Б | self-contained бандл-экспорт (артефакт, сервером не отдаётся) |
| `.codex-run/` | 5 js + png/log | ручные playwright-скрипты, **в `.gitignore`** |

`node_modules/` содержит фактически только `pdfjs-dist` (+ служебный `.package-lock.json`),
но **`pdfjs-dist` нигде не импортируется**: единственные упоминания — `package.json:16`,
`package-lock.json:11` и сам пакет. Runtime-зависимостей у сервера нет, он живёт на
встроенных модулях `node:http`, `node:sqlite`, `node:crypto`, `node:fs`.

---

## 3. Компоненты

### 3.1. Backend — `backend/server.js`

- Node.js **22+**, `type: commonjs` (`package.json:5`), БД через встроенный `node:sqlite`
  (`DatabaseSync`, `server.js:6`) — экспериментальный модуль, поэтому все скрипты запускаются
  с `--no-warnings` (`package.json:7-10`).
- Путь БД: `OCENKA_DB_PATH` или `backend/db/ocenka.sqlite` (`server.js:9-11`).
- Порт: `PORT` или `4173` (`server.js:20`), валидация `readPositiveIntegerEnv` (`server.js:14-18`).
- Сессии: **in-memory** `Map` (`server.js:21`), id = `crypto.randomUUID()` (`server.js:246`),
  cookie `ocenka_session`, `HttpOnly; SameSite=Lax; Path=/; Max-Age=28800` (`server.js:169-178`,
  `server.js:672`), TTL 8 ч с продлением при каждом запросе (`server.js:26`, `server.js:156`),
  рестарт процесса = разлогин всех.
- Пароли: PBKDF2-SHA256, 120 000 итераций, 32 байта, соль 16 байт (`seed.js:28-37`),
  сверка `crypto.timingSafeEqual` (`server.js:206-228`); итерации < 100000 отвергаются
  (`server.js:209-212`). Пользователь ровно один: `CHECK (id = 1)` (`schema.sql:8`).
- Rate limit логина: 8 попыток / 10 мин, ключ `ip:login`, IP берётся из `x-forwarded-for`
  без проверки доверия (`server.js:116-141`, `server.js:28-29`). Ответ 429 (`server.js:657-660`).
- Заголовки: `Cache-Control: no-store`, `nosniff`, `X-Frame-Options: DENY`,
  `Referrer-Policy`, `Permissions-Policy` (`server.js:67-75`); CSP только для HTML:
  `script-src 'self' 'unsafe-inline' 'unsafe-eval'`, `object-src 'none'`,
  `frame-ancestors 'none'` (`server.js:584-603`). `unsafe-eval` обязателен, потому что
  Babel компилирует JSX в браузере.
- Маршруты (все — `server.js:741-799`): `GET /login`, `POST /login`, `GET|POST /logout`,
  `GET /healthz`, далее всё остальное — статика. `/` → `/ui_kits/ocenka-app-v2/index.html`
  (`server.js:24`, `server.js:692-694`).
- Статика: белый список путей (`isPublicPath` `server.js:612-618` — `/login`, `/styles.css`,
  `/tokens/`, `/components/`, `/assets/`; `isProtectedAppPath` `server.js:620-628` —
  `/ui_kits/`, `/_ds_bundle.js`, `/_ds_manifest.json`, `/_adherence.oxlintrc.json`,
  `/uploads/`, `/screenshots/`). `backend/` отдаётся 404 (`server.js:696`), «чувствительные»
  расширения `.sqlite/.db/.sql/.env`, dot-файлы, `package.json`, `package-lock.json` — 404
  (`server.js:634-644`), выход за `rootDir` — 403 (`server.js:712-716`).
- **`data.js` генерируется на каждый GET** из SQLite (`server.js:701-710`): `loadOcenkaData()`
  открывает read-only соединение, делает ~15 запросов + отдельный запрос на каждый аналог
  (`server.js:509`), сериализует через `serializeForScript` (экранирование `<`, U+2028/2029,
  `server.js:77-82`).
- Автоматическая «миграция» при старте: `ensureDatabase()` (`server.js:411-431`) — если БД нет,
  spawn `seed.js`; затем `migrateDatabase()` (`server.js:433-473`) делает `ALTER TABLE clients`
  при отсутствии колонок и пачку `UPDATE` (переименование ФИО, нормализация `ОЗ-` → `03-`,
  тип «Кадастровая» → «Рыночная», ИНН/юр. адреса клиентов). Выполняется **на каждом старте**,
  версий/журнала миграций нет.
- **REST API отсутствует полностью**: нет ни одного `PUT/PATCH/DELETE`, нет JSON-эндпоинтов,
  нет записи в БД из HTTP-слоя. Единственные POST: `/login` и `/logout`.

### 3.2. Frontend — `ui_kits/ocenka-app-v2/`

- React 18 UMD + Babel standalone **в браузере**, без сборки. `index.html:42-61` подключает
  `vendor/react.development.js`, `react-dom.development.js`, `babel.min.js`, `lucide.min.js`,
  `../../_ds_bundle.js`, `data.js`, затем 13 файлов `<script type="text/babel" src="...">`.
- `vendor/` — локальные копии (react, react-dom, babel 3.1 МБ, lucide, chart.js). В старой
  версии те же библиотеки грузятся с `unpkg.com` (`ui_kits/ocenka-app/index.html:23-26`).
- Данные: `window.OcenkaData` из `data.js` (`ui_kits/ocenka-app-v2/data.js:1-2` — заглушка,
  в рантайме файл подменяет сервер).
- Роутинг — состояние `active` в `App` (`index.html:132`, карта экранов `index.html:165-176`),
  без URL-маршрутов и history API.
- Глобальные события-«шины»: `ocenka:create-request` (`index.html:184`), `ocenka:request-search`
  (`TopbarV2.jsx:27`), `ocenka:calc-tab` (`CalcScreenV2.jsx:204-209`),
  `ocenka:start-onboarding` (`OnboardingV2.jsx:371`, `TopbarV2.jsx:115`),
  `ocenka:settings-updated` (`MiscScreensV2.jsx:158`), `window.ocenkaGoTo` (`index.html:154-157`).
- Миграция legacy-ключей localStorage `ОЗ-` → `03-` при старте (`index.html:96-128`),
  включая вырезание `ncsTables` из сохранённого `cst`.
- Экраны: `DashboardScreenV2`, `RequestsScreenV2`, `ObjectScreenV2`, `AnalogsScreenV2`,
  `CalcScreenV2`, `FsoScreenV2`, `ReportScreenV2`, `ClientsScreenV2`/`SettingsScreenV2`
  (в `MiscScreensV2.jsx`), `AnalyticsScreen`, плюс `OnboardingV2`/`ContextHelpV2`.

### 3.3. Дизайн-система

- `styles.css:1-14` — единая точка входа, `@import` из `tokens/` (fonts, colors, typography,
  spacing, elevation, base) + `components/ui.css`; далее layout-утилиты `.ock-*`.
- `components/` — 17 React-примитивов с `.d.ts` и `.prompt.md` (Button, IconButton, Card, Badge,
  StatusBadge, KpiCard, ProgressBar, Table, Tabs, Avatar, Input, Select, Checkbox, Switch).
- `_ds_bundle.js` — собранный бандл, публикует `window.OcenkaPRODesignSystem_7e0e51`
  (`_ds_bundle.js:1`, `_ds_bundle.js:5`); `_shared.jsx:2` алиасит его в `window.NS`.
- `assets/mark.svg`, `guidelines/*.card.html`, `_ds_manifest.json`, `_adherence.oxlintrc.json`.

### 3.4. UML

`uml/` — 6 PlantUML-файлов (use case, class, sequence, activity, state, component) +
`uml/README.md` с инструкциями. Диаграммы **описывают целевую/желаемую модель**, а не
реализованные маршруты: например, состояний заявки в коде 6 (`RequestsScreenV2.jsx:6`),
а серверных переходов между ними нет вообще. Использовать UML как источник истины нельзя.

### 3.5. Появившееся параллельно (не часть baseline)

`infrastructure/postgres/init/01-databases.sh`, `infrastructure/clickhouse/*`,
`legacy/compose.legacy.yaml`, `docs/audit/SOURCE_SCHEMA.md` — созданы другими агентами
в ходе той же миграционной работы. В аудит не включались.

Дерево продолжало меняться и после снятия среза: к 22:15 в нём появились `contracts/`,
`libs/`, `scripts/`, `tools/`, `.cache/`, `go.mod`, `go.sum` — каркас целевых сервисов.
Ни один из этих путей не относится к baseline-приложению: `backend/`, `ui_kits/`,
`package.json` и `compose.yaml`-в-коммите не менялись (mtime цитируемых файлов ≤ 21:16,
исключение — `compose.yaml`, см. §1.2).

---

## 4. Как запускается

### 4.1. Локально

```bash
npm run db:seed   # node --no-warnings backend/scripts/seed.js
npm start         # node --no-warnings backend/server.js
npm run check     # node --check server.js && seed.js && smoke.js
npm run smoke     # node --no-warnings backend/scripts/smoke.js
```

- `package.json:6-11`, `readme.md:9-14`. Приложение: `http://localhost:4173/`.
- `npm start` сам создаёт БД, если её нет (`server.js:411-431`), поэтому `db:seed` формально
  не обязателен, но нужен для сброса данных.
- Логин по умолчанию `ocenka`, пароль — `OCENKA_SEED_PASSWORD`, иначе `ocenka123`
  (`seed.js:30`); в `NODE_ENV=production` без переменной seed падает (`seed.js:31-33`).

### 4.2. Docker / compose

- `Dockerfile`: `node:22-bookworm-slim`, `npm ci --omit=dev`, `CMD ["npm","start"]`,
  `HEALTHCHECK` на `/healthz` (`Dockerfile:1-21`). Файл не менялся с 00:49 и относится
  к legacy-приложению; новый `compose.yaml` его не использует.
- Legacy-compose (рабочая версия до 22:04, сохранена в `legacy/compose.legacy.yaml:1-25`):
  сервис `ocenka`, образ `ocenka-pro-v2:local`, порт `4173:4173`,
  volume `ocenka_data:/app/data`, `OCENKA_DB_PATH=/app/data/ocenka.sqlite`,
  обязательный `OCENKA_SEED_PASSWORD` (`legacy/compose.legacy.yaml:11-12`).
- Healthcheck: `fetch('http://127.0.0.1:4173/healthz')`
  (`legacy/compose.legacy.yaml:18`, `Dockerfile:18-19`).
- Коммит `9f545c1` содержит ту же конфигурацию, но с **захардкоженным**
  `OCENKA_SEED_PASSWORD: ocenka123`.
- Корневой `compose.yaml` на момент составления документа — **не legacy**, а заготовка
  целевой архитектуры (6 сервисов + Postgres/ClickHouse/MinIO/RabbitMQ/Dex/Caddy),
  она ссылается на отсутствующий каталог `services/` и сегодня не собирается (§1.2).
  Для запуска baseline использовать `npm start` или
  `docker compose -f legacy/compose.legacy.yaml up`.

### 4.3. Переменные окружения (полный список по коду)

| Переменная | Где | По умолчанию | Смысл |
|---|---|---|---|
| `PORT` | `server.js:20` | `4173` | HTTP-порт |
| `OCENKA_DB_PATH` | `server.js:9-11`, `seed.js:7-9` | `backend/db/ocenka.sqlite` | путь к SQLite |
| `OCENKA_SEED_PASSWORD` | `seed.js:30` | `ocenka123` | пароль seed-пользователя |
| `OCENKA_COOKIE_SECURE` | `server.js:25` | выкл. | атрибут `Secure` у cookie |
| `OCENKA_SESSION_TTL_MS` | `server.js:26` | `28800000` (8 ч) | TTL сессии |
| `OCENKA_MAX_SESSIONS` | `server.js:27` | `1000` | предел числа сессий (вытеснение старых) |
| `OCENKA_LOGIN_MAX_ATTEMPTS` | `server.js:28` | `8` | попыток логина на окно |
| `OCENKA_LOGIN_WINDOW_MS` | `server.js:29` | `600000` (10 мин) | окно rate limit |
| `OCENKA_MAX_BODY_BYTES` | `server.js:30` | `10000` | предел тела формы |
| `OCENKA_REQUEST_TIMEOUT_MS` | `server.js:31` | `30000` | таймаут запроса |
| `NODE_ENV` | `seed.js:31`, `Dockerfile:5` | — | включает требование пароля |
| `SMOKE_PORT` | `smoke.js:7` | `4183` | порт для smoke |

`.env.example:1` содержит единственную строку `OCENKA_SEED_PASSWORD=replace-with-strong-password`.

Новый (не-legacy) `compose.yaml` вводит ещё десятки переменных — `POSTGRES_*`,
`CONTROL_DB_PASSWORD`, `CORE_DB_PASSWORD`, `MARKET_DB_PASSWORD`, `VALUATION_DB_PASSWORD`,
`INTELLIGENCE_DB_PASSWORD`, `REPORT_DB_PASSWORD`, `CLICKHOUSE_*`, `S3_*`, `RABBITMQ_*`,
`DEX_*`, `INTERNAL_SERVICE_TOKEN`, `PUBLIC_BASE_URL` и др. Они относятся к целевой
архитектуре и к baseline-приложению не применяются.

---

## 5. Где хранится бизнес-состояние

Два независимых хранилища, между которыми **нет синхронизации**.

### 5.1. SQLite (только чтение при работе приложения)

Схема — `backend/db/schema.sql`, 17 таблиц. Фактические счётчики строк в локальной БД
(read-only запрос `COUNT(*)`):

| Таблица | Строк | Ключевые поля |
|---|---|---|
| `users` | 1 | `login`, `password_salt/hash/iterations`, `CHECK (id=1)` (`schema.sql:7-16`) |
| `nav_items` | 10 | `key`, `label`, `icon`, `badge`, `sort_order` (`schema.sql:18-24`) |
| `kpis` | 5 | `label`, `value` (текст!), `tone`, `delta`, `dir` (`schema.sql:26-36`) |
| `clients` | 5 | `name UNIQUE`, `kind`, `orders`, `contact`, `inn`, `legal_address` (`schema.sql:38-46`) |
| `requests` | 7 | `id` (`03-####`), `object`, `address`, `client`, `type`, `status`, `date`, `owner` (`schema.sql:48-57`) |
| `appraisal_objects` | 1 | `id`, `title`, `area` (текст «214,6 м²»), `docs` — отдельной таблицей (`schema.sql:59-73`) |
| `object_documents` | 4 | `object_id` FK, `name`, `size`, `kind` (`schema.sql:75-82`) |
| `analogs` | 4 | `price INT`, `area REAL`, `per_m2 INT`, `adj`/`final`/`comp` — **строки** (`schema.sql:84-108`) |
| `analog_adjustments` | 11 | `analog_id` FK, `factor`, `pct REAL` (`schema.sql:110-116`) |
| `approaches` | 3 | `key`, `applied`, `value` (строка), `weight`, `note` (`schema.sql:118-126`) |
| `valuation_results` | 1 | `value/low/high` (строки), `date` (`schema.sql:128-134`) |
| `fso_items` | 10 | `label`, `done` (`schema.sql:136-141`) |
| `report_sections` | 6 | `label`, `done` (`schema.sql:143-148`) |
| `report_settings` | 1 | `page_count`, `formats` (JSON, `CHECK json_valid`) (`schema.sql:150-154`) |
| `analytics_properties` | 27 | 19 полей рынка, `price_per_m2`, `rent_per_m2` (`schema.sql:156-176`) |
| `calculation_settings` | 1 | `subject_area REAL`, `weights/applied/income/cost` — JSON (`schema.sql:178-185`) |
| `calculation_comparable_rows` | 3 | `price`, `area`, `w`, `adj_torg/loc/rep/flr` (`schema.sql:187-199`) |

Плюс служебная `sqlite_sequence`.

Все эти данные **read-only** для приложения: `loadOcenkaData()` открывает
`new DatabaseSync(dbPath, { readOnly: true })` (`server.js:477`), запись в БД происходит только
в `seed.js` и в `migrateDatabase()` при старте.

Сам файл БД закоммичен в git (см. §2), поэтому состояние таблиц из таблицы выше — это
воспроизводимый из репозитория срез, а `npm run db:seed` его перезаписывает
(включая соль/хэш пароля и `users.id = 1`).

### 5.2. localStorage (всё, что пользователь меняет)

`window.readLocalJson` / `writeLocalJson` — обёртки над `localStorage` с try/catch
(`_shared.jsx:26-41`). Полный список ключей (grep по `localStorage`):

| Ключ | Где | Что лежит |
|---|---|---|
| `ocenka.requests.kanban.v1` | `RequestsScreenV2.jsx:23`, `DashboardScreenV2.jsx:7`, `index.html:110` | весь массив заявок (создание, редактирование, удаление, drag&drop) |
| `ocenka.object.<id>.v1` | `ObjectScreenV2.jsx:6`, `CalcScreenV2.jsx:13`, `ReportScreenV2.jsx:16` | отредактированная карточка объекта + `docs` |
| `ocenka.calculation.<id>.v1` | `CalcScreenV2.jsx:8`, `AnalogsScreenV2.jsx:154`, `ObjectScreenV2.jsx:29`, `ReportScreenV2.jsx:36` | `{weights, applied, rows, inc, rentRows, cst, ncsTableIdx, final}` |
| `ocenka.analogs.<id>.v1` | `AnalogsScreenV2.jsx:11` | `{rows, statuses}` — подборка аналогов и флаги «учитывать» |
| `ocenka.analogs.open.<id>.v1` | `AnalogsScreenV2.jsx:12`, `CalcScreenV2.jsx:244` | id аналога, который надо открыть в модалке (одноразовый «навигационный» ключ) |
| `ocenka.fso.<id>.v1` | `FsoScreenV2.jsx:5` | массив пунктов чек-листа ФСО с `done` |
| `ocenka.report.review.<id>.v1` | `ReportScreenV2.jsx:24` | `'1'`/`'0'` — «отправлен на проверку» |
| `ocenka.clients.v1` | `MiscScreensV2.jsx:5` | весь справочник клиентов (CRUD) |
| `ocenka.settings.v1` | `MiscScreensV2.jsx:144,157`, `ReportScreenV2.jsx:20`, `TopbarV2.jsx:8` | профиль оценщика, формат отчёта, флаги |
| `ocenka.onboarding.v1` | `OnboardingV2.jsx:3` | `{status, stepIndex, autoDisabled}` онбординга |

Следствия: данные привязаны к браузеру, не видны другим пользователям, теряются при очистке
storage, не бэкапятся, не валидируются сервером. `id` в ключах — это `request.id`, поэтому
переименование заявки не поддержано, а `—`/`draft` используется как fallback
(`CalcScreenV2.jsx:8`, `FsoScreenV2.jsx:5`).

---

## 6. Экраны и реально работающие сценарии

| Экран | Файл | Что действительно работает |
|---|---|---|
| Дашборд | `DashboardScreenV2.jsx` | 5 KPI считаются из заявок (`:13-23`), таблица последних 5 заявок (`:99`), кнопки-переходы; источник заявок — localStorage, иначе `D.requests` (`:5-12`) |
| Заявки (канбан) | `RequestsScreenV2.jsx` | 6 колонок (`:6-22`), поиск/фильтры (`:76-84`), drag&drop (`:92-96`, `:288-331`), создание/редактирование/удаление (`:143-170`), id `03-NNNN` (`:135-141`), сохранение в localStorage (`:47-49`) |
| Карточка объекта | `ObjectScreenV2.jsx` | табы параметры/документы/фото, режим редактирования, загрузка файла (только имя и размер, `:179-194`), удаление документов, «готовность» (`:70-72`), сводка берёт `savedCalculation.final` (`:66-69`) |
| Аналоги | `AnalogsScreenV2.jsx` | таблица, переключатель `true/false` «учитывать» (`:107-135`), модалка с поправками (`:249-376`), ручное добавление (`:58-94`), перенос в расчёт (`:148-173`), средние по выборке (`:137-146`) |
| Расчёт | `CalcScreenV2.jsx` | 3 подвкладки + живой сайдбар; все три подхода пересчитываются на каждый рендер (`:175-196`); веса связаны (`:30-87`); экспорт JSON (`:211-225`) |
| ФСО | `FsoScreenV2.jsx` | чек-лист с `done`, процент и кольцо (`:18-19`), «Перепроверить» сбрасывает на seed (`:21-24`) |
| Отчёт | `ReportScreenV2.jsx` | превью, состав отчёта, DOC-выгрузка (`:98-102`), PDF через `window.print()` (`:103-114`), «на проверку» (`:119-122`), таблицы 6 и 8 |
| Клиенты | `MiscScreensV2.jsx:2-139` | CRUD, поиск, ИНН/юр. адрес, счётчик заказов, всё в localStorage |
| Настройки | `MiscScreensV2.jsx:141-197` | ФИО, реестр, e-mail, формат, 3 переключателя; сохраняются в localStorage |
| Аналитика | `AnalyticsScreen.jsx` | 27 объектов, 5 фильтров (`:102-115`), KPI avg/median/min/max (`:117-123`), 9 графиков Chart.js, таблица по районам, CSV-экспорт (`:163-183`) |
| Онбординг | `OnboardingV2.jsx` | 24 шага тура (`:48-252`), `PAGE_HELP` по 10 маршрутам (`:5-46`), контекстная плашка (`:348-376`) |

Сценарий «сквозной»: `Заявки` → карточка → аналоги → «В расчет» → расчёт → ФСО → отчёт.
Он работает только внутри одной сессии браузера и только на seed-данных: новых заявок в SQLite
не появляется, отчёт по новой заявке строится из `D.object` (единственный объект оценки).

### 6.1. Старая версия `ui_kits/ocenka-app/` — отличия от v2

Старый кит остаётся в репозитории и **до сих пор отдаётся сервером** по
`/ui_kits/ocenka-app/index.html` (путь попадает в `isProtectedAppPath`, `server.js:620-628`;
`data.js` для него тоже генерируется, `server.js:701`). Это чисто витринный прототип:

| Аспект | `ocenka-app` (старая) | `ocenka-app-v2` (актуальная) |
|---|---|---|
| Библиотеки | CDN `unpkg.com` (react, react-dom, babel, lucide) — `index.html:23-26` | локальные `vendor/*` — `index.html:42-45` |
| Экраны | 9: нет `analytics`, нет онбординга/`ContextHelp` — `index.html:70-80` | 10 + онбординг — `index.html:165-176` |
| Заявки | список с табами, кнопки «Новая заявка»/«Фильтры» без обработчиков — `RequestsScreen.jsx:11-52` | канбан с DnD, CRUD, фильтры, localStorage |
| Расчёт | статические значения из `D.approaches`, формул нет — `CalcScreen.jsx:13-42`; «Достоверность 88 %» захардкожена — `:71` | три живых подхода + веса + итог (`CalcScreenV2.jsx:175-196`) |
| Аналоги | только таблица, средняя скорр. стоимость захардкожена `23 207 300 ₽` — `AnalogsScreen.jsx:54`; в заголовке `Объект ОЗ-1040` — `:14` | переключатели, модалка, ручное добавление, перенос в расчёт |
| Отчёт | кнопки только показывают toast (`ReportScreen.jsx:49-51`), итог из `D.result.value` (`:43`), «Готовность 80» захардкожена (`:60`) | реальная HTML/DOC/PDF-генерация (`ReportScreenV2.jsx:97-114`) |
| Состояние | ничего не сохраняется, localStorage не используется | 10 ключей localStorage (§5.2) |
| `_shared.jsx` | 1 770 Б / 34 строки: только `NS`, `Icon`, `PageHead`, `DetailField` (см. `ui_kits/ocenka-app/README.md`) | 5 337 Б / 171 строка: + `readLocalJson`/`writeLocalJson`, `safeExternalUrl`, `safeFileName`, `downloadBlob`, `HelpTip` |
| `data.js` | одинаковая заглушка `window.OcenkaData = window.OcenkaData \|\| {}` в обоих китах | то же |

Вывод: старая версия — источник исторических решений по UI, но **не** источник математики
и не источник актуальных данных: числа в ней захардкожены.

---

## 7. Существующие проверки: что реально проверяется

### 7.1. `npm run check` (`package.json:9`)

Только синтаксис: `node --check backend/server.js`, `backend/scripts/seed.js`,
`backend/scripts/smoke.js`. **Не проверяет** JSX, не запускает lint, не проверяет формулы,
не валидирует JSON seed-файлов, не трогает `ui_kits/`.

### 7.2. `npm run smoke` (`backend/scripts/smoke.js`)

Запускает `spawn(process.execPath, ['--no-warnings','backend/server.js'])` на `SMOKE_PORT`
(по умолчанию 4183) и ждёт `/login` до 8 с (`smoke.js:7-34`, `smoke.js:84-94`).

Проверки **файлов онбординга** без запуска браузера (`validateOnboardingFiles`, `smoke.js:40-79`):
- в `TOUR_STEPS` ≥ 15 шагов, id уникальны, `route` из известного набора 10 маршрутов,
  каждый `target` существует как `data-tour-id` в `.jsx/.html` (`smoke.js:61-72`);
- `PAGE_HELP` содержит все 10 маршрутов (`smoke.js:74-78`).

HTTP-проверки (`smoke.js:96-172`):
1. анонимный `GET /ui_kits/ocenka-app-v2/index.html` → 302 на `/login` (`:97`);
2. `GET /package.json` → 404 (`:100`);
3. битый URL `/%E0%A4%A` → 400 (`:103`);
4. неверный логин → 401 и **без** `Set-Cookie` (`:114-115`);
5. верный логин (`ocenka`/`ocenka123`) → 302 + cookie (`:117-127`);
6. `index.html` содержит `RequestsScreenV2.jsx`, `OnboardingV2.jsx`,
   `<ContextHelpV2 active={active} />` (`:130-133`);
7. `data.js` отдаётся, не содержит `</script`, парсится как JSON (`:135-138`);
8. `data.requests` непустой, `data.calculation.cost.ncsTables.length >= 6` (`:139-140`);
9. `data.user.name === 'Игорь Дорощенко'`, `data.object.id === '03-1040'`,
   `data.object.client === 'Игорь Дорощенко'` (`:141-143`);
10. все id заявок `^03-\d{4}$`, нет типа «Кадастровая», нет `ОЗ-`,
    нет «Петров Андрей Сергеевич» (`:144-147`);
11. `RequestsScreenV2.jsx` доступен, без `beenb|iframe|crmSrc`, содержит маркеры
    `requests-create` и `requests-board` (`:149-153`);
12. `AnalogsScreenV2.jsx` содержит `<TH>Учитывать</TH>` и `active ? 'true' : 'false'` (`:155-158`);
13. `OnboardingV2.jsx` содержит `ocenka.onboarding.v1`, `ocenka:start-onboarding`,
    `TOUR_STEPS` (`:160-164`);
14. `TopbarV2.jsx` содержит `ocenka:start-onboarding` (`:166-168`);
15. `POST /logout` → 302 на `/login` и `Max-Age=0` (`:170-172`).

### 7.3. Чего в проверках нет

- Ни одной проверки **формул** (comparative/income/cost/final) и ни одного числового
  ожидания, кроме длины `ncsTables`.
- Нет тестов `seed.js` (что данные действительно вставились), нет round-trip `db:seed`.
- Нет проверки `migrateDatabase()` (идемпотентность UPDATE при повторном старте).
- Нет проверки, что `approaches`/`valuation_results` согласованы с расчётом.
- Нет фронтенд-тестов: JSX не компилируется в CI, браузер не поднимается.
- `.codex-run/*.js` (5 скриптов) — ручные playwright-прогоны, требуют `playwright` и
  `@playwright/test`, которых **нет** в `package.json` и нет в `node_modules`
  (проверено: `node_modules` содержит только `pdfjs-dist`). Каталог в `.gitignore:1`.
  Запустить их в текущем окружении нельзя.
- Нет CI-конфигурации (`.github/`, `.gitlab-ci.yml` отсутствуют).
- Smoke пишет в **ту же** БД (`backend/db/ocenka.sqlite`), а не во временную: `server.js:84-88`
  передаёт только `PORT`, `OCENKA_DB_PATH` не переопределяется, поэтому `migrateDatabase()`
  выполнит свои `UPDATE` на рабочей БД.

---

## 8. Ограничения и риски

### 8.1. Архитектурные

1. **Нет REST/JSON API.** `server.js` умеет только логин/логаут/healthz/статику. Любая
   серверная фича (сохранение заявки, версионирование расчёта, аудит) потребует нового слоя.
2. **Все пользовательские изменения — в localStorage** (`_shared.jsx:26-41`), сервер о них
   не знает. Многопользовательская работа, история и бэкапы невозможны.
3. **`data.js` — глобальный снапшот** (`server.js:701-710`): один объект `window.OcenkaData`,
   нет пагинации, нет выборки по заявке. Расчёт привязан к `D.calculation`, а карточка — к
   единственному `D.object` (`server.js:487-497`, `LIMIT 1`).
4. **Формулы живут во фронтенде и продублированы минимум в двух местах**
   (`CalcScreenV2.jsx:175-196` и `ReportScreenV2.jsx:46-67`) — риск расхождения.
5. **Нет версионирования схемы.** `migrateDatabase()` (`server.js:433-473`) — набор
   идемпотентных `UPDATE`/`ALTER`, без журнала; `schema.sql:4-5` вообще делает
   `DROP TABLE IF EXISTS users` при каждом `db:seed`.
6. **`python`-подобных зависимостей нет, но и npm-зависимостей нет**: `pdfjs-dist` объявлен
   (`package.json:16`) и не используется — мёртвая зависимость, из-за неё `npm ci` тянет
   лишние пакеты в образ.

### 8.2. Данные и предметная область

7. **Объект оценки один.** `appraisal_objects` содержит 1 строку, `loadOcenkaData` берёт
   `ORDER BY id LIMIT 1`; карточка любого другого объекта — синтетика из заявки
   (`ObjectScreenV2.jsx:7-16`).
8. **Строковые деньги.** `approaches.value = "23 200 000"`, `analogs.adj = "−4.0%"`,
   `analogs.final = "23 904 000"` (`initial-data.json:421`, `:226-227`) — парсятся регулярками
   (`AnalogsScreenV2.jsx:140-143`), а не хранятся числами.
9. **`approaches` и `valuation_results` не связаны с расчётом.** В БД:
   `comp 60 % / income 0 % (не применялся) / cost 40 %`, `result = 23 840 000`
   (`initial-data.json:416-447`), а калькулятор по seed-данным даёт `25 267 216 ₽`
   при весах 60/10/30 (расчёт — см. `VALUATION_FORMULAS.md`). Значения в БД — «замороженные»
   цифры прошлой версии, `approaches` в v2 вообще не читается (единственное упоминание —
   `data-tour-id="calc-approaches"` в `CalcScreenV2.jsx:650`).
10. **НЦС-показатель в seed не соответствует таблице.** `cost.n = 95000`
    (`initial-data.json:1151`), а строка `01-02-001-01` из `ncs-tables.json:1493-1497` даёт
    `56,82 тыс. руб. × 1000 = 56 820`, при мощности `1 050 м²` против `m = 214,6`.
11. **`analog_adjustments` не влияет на расчёт.** Поправки аналогов (`pct`) показываются в
    модалке и суммируются для витрины (`AnalogsScreenV2.jsx:326-337`), но в
    `calculation_comparable_rows` — отдельные поля `adjTorg/adjLoc/adjRep/adjFlr`
    (`schema.sql:187-199`), заполняемые независимо от `analogsDetailed.adjRows`.
12. **Даты — строки `dd.mm.yyyy`** (`initial-data.json:115`), сортировка заявок идёт
    `ORDER BY date DESC` (`server.js:485`) по тексту, то есть лексикографически.
13. **Площадь — строка с единицами** `"214,6 м²"` (`initial-data.json:184`), парсится
    эвристикой `toNum` (`CalcScreenV2.jsx:18-21`) с fallback `214.6` (`:90`).

### 8.3. Безопасность / эксплуатация

14. **CSP с `unsafe-eval`/`unsafe-inline`** (`server.js:592-593`) — неизбежное следствие
    Babel-в-браузере; любой XSS в данных (например, имя клиента) исполняется.
15. **HTML отчёта собирается конкатенацией строк** (`ReportScreenV2.jsx:97`) и пишется в новое
    окно через `win.document.write` (`:110`). Текстовые поля объекта/настроек сейчас
    экранируются `escapeHtml` (`:85-91`, `:92-97`; в шаблоне — `escapeHtml(row.addr)`,
    `escapeHtml(row.name)`), т.е. в текущем виде дыры нет, но добавление любого нового поля
    без `escapeHtml` сразу даёт XSS. Нужен тест REP-02 на экранирование и запрет
    `document.write` при переезде на серверный рендер отчёта.
16. **Rate limit обходится** подменой `x-forwarded-for` (`server.js:117-118`) — заголовок
    не проверяется.
17. **Сессии в памяти** (`server.js:21`): рестарт/деплой = разлогин, горизонтальное
    масштабирование невозможно, `maxSessions` = 1000 с вытеснением (`server.js:103-107`).
18. **Логин один, без ролей.** `users.role` — строка «Оценщик», `CHECK (id=1)`
    (`schema.sql:8`); разграничения доступа нет, `uploads/` отдаётся любому
    авторизованному (`server.js:626`).
19. **Загрузка файлов фиктивна**: `ObjectScreenV2.jsx:179-194` читает только `name` и `size`,
    файл никуда не отправляется; кнопка скачивания генерирует `.txt`
    (`ObjectScreenV2.jsx:49-53`).
20. **Отчёт «DOCX» — это HTML с MIME `application/msword`** (`ReportScreenV2.jsx:99`),
    «PDF» — `window.print()` (`:103-114`), а кнопка «Скачать DOC» в расчёте просто уводит
    на экран отчёта (`CalcScreenV2.jsx:671`).
21. **Бинарная SQLite-БД закоммичена в git** (`backend/db/ocenka.sqlite`, 163 840 Б,
    `git cat-file -s HEAD:backend/db/ocenka.sqlite` = 163 840). В ней лежит PBKDF2-хэш и соль
    пользователя (`users.password_salt/hash/iterations`), т.е. секреты прототипа находятся
    в истории репозитория. Плюс это делает `db:seed`/`migrateDatabase` неидемпотентными
    относительно состояния в коммите.
22. **Пароль seed был захардкожен в коммите**: `9f545c1:compose.yaml` содержит
    `OCENKA_SEED_PASSWORD: ocenka123`; незакоммиченная правка убрала его в переменную
    (`legacy/compose.legacy.yaml:12`) — эта правка ещё не в истории.
23. **`compose.yaml` в рабочем дереве нерабочий**: сборка ссылается на отсутствующий
    `services/` (`compose.yaml:166-168` по состоянию на 22:14). Риск: кто-то запустит
    `docker compose up` и получит ошибку сборки, решив, что «проект сломан» (см. §1.2).

---

## 9. Открытые вопросы

1. Какой из наборов согласования считать эталоном: `approaches` (60/0/40,
   `result = 23 840 000`) или калькулятор (60/10/30 → `25 267 216`)? Нужно решение владельца
   продукта до написания golden-тестов.
2. `cost.n = 95000` — это ручная подстановка «по образцу» или ошибка переноса из PDF?
   В `ncs-tables.json` такого значения нет.
3. Нужно ли сохранять возможность редактирования карточки объекта в браузере после перехода
   на серверное хранение, или localStorage подлежит удалению?
4. Один объект оценки на БД (`LIMIT 1`) — это осознанное упрощение прототипа или дефект
   модели данных?
5. Почему `pdfjs-dist` объявлен зависимостью, но не используется? Удалять или он нужен для
   будущего парсинга PDF (`backend/seed/pdf-pages-*.txt`)?
6. Ветка `refactor/six-service-platform` создана в процессе аудита; считать ли baseline
   именно её (SHA тот же) и нужно ли фиксировать незакоммиченный security-рефакторинг
   `server.js` отдельным коммитом перед миграцией?
7. `.env.example` не в индексе — включать ли его в репозиторий как часть baseline?
