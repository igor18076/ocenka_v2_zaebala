# План миграции (Strangler Fig)

Цель — перенести действующее приложение оценщика в шесть сервисов, сохранив
сценарии, данные, шаблоны и математику. Legacy не удаляется до прохождения
parity и E2E. Реальная production-миграция не выполняется без отдельного
разрешения владельца.

## 0. Зафиксированное исходное состояние

- SHA `9f545c1` (ветка `main`), 23 файла с незакоммиченными изменениями на момент
  начала работ — не откатывались; подробности в `docs/audit/CURRENT_STATE.md`.
- Backend: один Node.js-процесс, SQLite (17 таблиц, файл `backend/db/ocenka.sqlite`
  закоммичен), сессии в памяти, REST API отсутствует; frontend получает данные
  через генерируемый `data.js`.
- Бизнес-состояние, изменяемое пользователем, — 10 ключей localStorage.
- Формулы и эталоны — `docs/audit/VALUATION_FORMULAS.md` (16 golden-кейсов).
- Существующие проверки: `npm run check` (только синтаксис трёх файлов) и
  `npm run smoke` (разметка/HTTP, формулы не проверяет).

## 1. Этапы

| # | Этап | Результат | Проверка |
|---|---|---|---|
| 1 | Baseline и аудит | `docs/audit/*`, матрица функций | документы существуют, факты подтверждены кодом |
| 2 | Инфраструктура и шесть сервисов | `compose.yaml`, миграции, healthchecks | AC01: `up` + `status` — все healthy |
| 3 | control + core (авторизация, проекты, документы, факты) | API `/api/v1`, RLS, аудит | AC02, AC03, AC05, AC06 |
| 4 | market (импорт существующего формата → ClickHouse + S3/Parquet) | партии, поиск, снимки | AC07, AC21–AC24 |
| 5 | valuation (перенос формул, golden-тесты) | расчёт и версии методик | AC09 |
| 6 | intelligence + report (детерминированный сквозной сценарий, затем OCR/LLM) | черновик, проверка, DOCX/PDF/XLSX | AC10–AC12, AC19 |
| 7 | SaaS-функции, задания, аудит, P1 | лицензии, квоты, уведомления | AC04, AC13–AC15 |
| 8 | Полный прогон, восстановление, cutover | E2E, backup/restore | AC17, AC18, AC20, §12.1 |

## 2. Перенос данных

### 2.1 SQLite → PostgreSQL/ClickHouse

Отдельный повторяемый importer (dry-run, отчёт ошибок/конфликтов, старые→новые ID):

1. `users` → `control.users` + `user_idp_subjects` (пользователь создаётся как
   OIDC-субъект; пароль из SQLite **не переносится**, вход — через IdP).
2. `clients`, `requests` (заявки/канбан) → `core.projects` (+ assignment/asset).
   Соответствие статусов канбана и workflow фиксируется явно.
3. `appraisal_objects`, `object_documents` → `core.assets`, `core.documents`
   (файлы документов в репозитории отсутствуют — переносятся только метаданные,
   факт отсутствия фиксируется в отчёте).
4. `analogs`, `analog_adjustments` → `core.comparable_snapshots` со статусом
   `approved` (это уже утверждённые пользователем данные) + `snapshot`.
5. `analytics_properties` → `market` (синтетическая фикстура источника
   `legacy_sqlite`, scope `system`, помечена `synthetic`).
6. `calculation_settings`, `calculation_comparable_rows`, `approaches`,
   `valuation_results` → `valuation.input_snapshots`/`calculations` как
   исторические записи (без пересчёта; `result` помечается как демонстрационный).
7. `ncs-tables.json` → `valuation` (версия методики затратного подхода).
8. `fso_items`, `report_sections`, `report_settings`, `kpis`, `nav_items` —
   справочные/презентационные данные: переносятся только если используются
   новым UI; иначе фиксируются как неподдерживаемые в карантине отчёта.

Требования: повтор не создаёт дублей (уникальные ключи + idempotency),
тенант задаётся явным параметром авторизованной операции, неподдерживаемые
записи не теряются (карантин + оригинал).

### 2.2 localStorage → API

10 ключей (`docs/audit/CURRENT_STATE.md`): импорт выполняется явным действием
пользователя — экспорт JSON из браузера и загрузка через API с проверкой
владельца/тенанта. Автоматически браузерные данные не читаются. Ключи:
`ocenka.requests.kanban.v1`, `ocenka.calculation.<id>.v1`, `ocenka.analogs.<id>.v1`,
`ocenka.object.<id>.v1`, `ocenka.fso.<id>.v1`, `ocenka.clients.v1`,
`ocenka.settings.v1`, `ocenka.onboarding.v1`, `ocenka.report.review.<id>.v1`,
`ocenka.analogs.open.<id>.v1`.

## 3. Parity

| Функция | Эталон | Где проверяется |
|---|---|---|
| Сравнительный подход | 25 640 792 ₽ (seed) | valuation golden-тест |
| Доходный подход | 13 093 461 ₽ (seed) | valuation golden-тест |
| Затратный подход (НЦС) | 28 577 982 ₽ (seed) | valuation golden-тест |
| Согласование 60/10/30 | 25 267 216 ₽; 117 741 ₽/м² | valuation golden-тест |
| Демо-подписи approaches/result | 23.2M / 28.578M / 23.84M | отдельный тест-документация расхождения (ADR-0008) |
| Заявки/канбан | 5 статусов, drag-and-drop | UI + API |
| Отчёт | разделы, DOCX/PDF | report-тесты + E2E |

Расхождение считается допустимым только если зафиксировано в ADR/тесте.

## 4. Cutover и откат

1. `make up` поднимает new stack; `make migrate`; `make seed-demo`.
2. `make test-e2e` — сквозной сценарий §12.1 ТЗ на синтетических данных.
3. Сверка counts/сумм/хешей importer-отчётом.
4. Переключение UI на API (старый backend не обслуживает запросы).
5. Откат: вернуться на `main`, поднять `legacy/compose.legacy.yaml`,
   SQLite не изменялся новым стеком; данные в PostgreSQL/ClickHouse остаются
   для повторной попытки.

## 5. Ограничения и блокеры

- Реальные файлы рынка, документы клиентов и production-оборудование
  отсутствуют: используются маркированные синтетические данные.
- Документы из SQLite не имеют бинарных файлов — перенос только метаданных.
- Проверка SLO на 160 млн наблюдений невозможна на dev-машине — статус
  `not tested` (см. `docs/performance/MARKET_BENCHMARK.md`).
