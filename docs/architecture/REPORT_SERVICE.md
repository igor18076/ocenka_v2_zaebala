# Report Service — шаблоны, DOCX/PDF/XLSX, метаданные артефактов

Сервис `services/report` (Python 3.13 + FastAPI, внутренний порт **8086**,
`/internal/v1`). Реализует раздел 4.6 `docs/AGENT_SPEC_v2.md` и критерий AC12:
выгрузка открывающихся DOCX, PDF, XLSX с кириллицей, таблицами, источниками и
расчётом при сохранённых хешах.

Документ фиксирует принятые решения, схему БД, контракты и **границы
проверенного**: всё, что не проверено в текущем окружении, помечено явно.

---

## 1. Границы ответственности

| Сервис делает | Сервис не делает |
|---|---|
| принимает **только зафиксированный снимок** (project, assignment, asset, comparables, calculation, draft, validation, template) | не читает чужие БД (core/valuation/market/intelligence) |
| рендерит DOCX/PDF/XLSX из снимка | не пересчитывает стоимость и не меняет результат оценки |
| хранит шаблоны (версии) и артефакты в S3 | не управляет метаданными знаний (это intelligence) |
| фиксирует SHA-256, размер, MIME, версию шаблона | не подписывает документы ЭП (механизм не реализован) |
| публикует события через outbox | не гарантирует exactly-once (at-least-once) |

Снимок неизменяем: `report_runs.input_snapshot` (JSONB) и `input_hash`
(SHA-256 канонического JSON) сохраняются на момент создания запуска. Повторный
рендер использует сохранённый снимок, а не новые данные.

## 2. Схема снимка (`schema_version = 1`)

Реализация — `services/report/app/snapshot.py`; контракт —
`contracts/openapi/internal/report.v1.yaml` (`components.schemas.Snapshot`).

* `project` — `id`, `code`, `title`, `revision`, `status`, `stage`, `assignee`;
* `assignment` — цель, вид стоимости, дата оценки, заказчик, ограничения, основание;
* `asset` — вид объекта, адрес, регион, кадастровый номер, площадь, этажность, год,
  стены, состояние, координаты, произвольные `attributes`;
* `comparables[]` — `observation_id`, `source`, `source_url`, `observed_at`,
  цена/валюта/тип цены, площадь, цена за м², score, вес, причина выбора,
  `adjustments[]`;
* `calculation` — `calculation_id`, `method_code`, `method_version`,
  `input_hash`, итог, валюта, `approaches[]`, `steps[]` (формула, значение,
  единица, `source_refs`), предупреждения;
* `draft` — `draft_id`, `revision`, `status` (`draft|approved`), `generator`,
  `sections[]` (текст + `evidence_ids`);
* `validation` — `validation_id`, `status` (`passed|failed|warnings`),
  `findings[]` (`code`, `severity`, `message`, `location`, `evidence_ids`),
  `rules_version`;
* `finalization` — `approved_revision`, `validation_id`, `approved_by`,
  `approved_at`, комментарий;
* `sources[]` — нумеруемые источники: `title`, `url`, `observed_at`,
  `accessed_at`, `identifier`, `publisher`;
* `appendices[]`, `report` (версия, дата, ответственные), `template`.

Ограничения размеров: ≤ 200 аналогов, ≤ 500 шагов, ≤ 500 findings, ≤ 500
источников, ≤ 100 разделов, тело запроса ≤ `REPORT_MAX_REQUEST_BYTES` (8 MiB;
проверяется и по `Content-Length`, и ASGI-счётчиком фактических байт — chunked
без `Content-Length` не обходит лимит).
Деньги принимаются строкой (`"23840000.00"`); запятая и пробелы нормализуются,
нечисловые значения отклоняются 422 (`snapshot_invalid`) с `field_errors`.

## 3. Гейт «черновик / финал»

`artifact_stage` в `POST /reports` обязателен (`draft` или `final`). Для `final`
в снимке обязательны подтверждающие атрибуты; проверка выполняется в report
повторно, независимо от core:

| Условие | Код ошибки |
|---|---|
| нет `payload.finalization` | `final_requires_approval` |
| нет `payload.validation` или статус ≠ `passed` | `final_requires_passed_validation` |
| `finalization.validation_id` ≠ `validation.validation_id` | `final_validation_mismatch` |
| `finalization.approved_revision` ≠ `project.revision` | `final_revision_mismatch` |
| `draft.revision` ≠ `project.revision` | `final_revision_mismatch` |
| `draft.status` ≠ `approved` | `final_requires_approved_draft` |
| есть findings со `severity=error` | `final_has_blocking_findings` |
| `calculation.value` пуст | `final_requires_calculation` |
| `artifact_stage=draft`, но снимок содержит `finalization` | `stage_mismatch` |

`draft` разрешён всегда (кроме противоречивого `stage_mismatch`). Артефакты
получают `status = draft|final`, результат публикуется разными routing keys.
ЭП не реализуется: отчёт не заявляется подписанным, это написано в самом
документе и в разделе ограничений XLSX.

## 4. Форматы

### DOCX (python-docx)

Обязательные разделы: титул, «Задание на оценку», «Сведения об объекте оценки»,
«Аналоги» (таблица), «Корректировки» (таблица), «Расчёт по подходам и
согласование» (таблица + шаги), «Разделы отчёта» (утверждённый текст),
«Источники» (нумерованные, URL/даты/идентификаторы), «Проверка (протокол
findings)», «Ограничения», «Приложения», «Версия отчёта, дата, ответственный».

* шрифт `DejaVu Sans` (`w:rFonts` для ascii/hAnsi/cs/eastAsia) — кириллица
  отображается и в Word, и в LibreOffice (в образе `fonts-dejavu-core`);
* нумерация страниц в футере полями Word `PAGE`/`NUMPAGES` («стр. X из Y»);
* если шаблон организации не передан/не найден — встроенный нейтральный шаблон
  с явной пометкой **«Требует проверки методики и оформления»**;
* системный `valuation_report_v1` начиная с миграции `0005_valuation_template_v2`
  использует **реальный DOCX-шаблон v2** из S3
  (`templates/valuation_report_v1/v2.docx`, статус `requires_review`):
  титульный лист, общие сведения, методические основания, `{{REPORT_BODY}}`,
  подписи; встроенный neutral остаётся fallback и исторической версией v1
  (старые отчёты). Порядок загрузки/проверки — `docs/runbooks/REPORT_TEMPLATES.md`;
* шаблон организации: DOCX из S3, подстановка документированных плейсхолдеров
  `{{project.code}}`, `{{project.title}}`, `{{asset.address}}`,
  `{{asset.area_m2}}`, `{{assignment.valuation_date}}`,
  `{{assignment.customer}}`, `{{calculation.value}}`, `{{report.version}}`,
  `{{report.date}}`, `{{report.responsible}}` и др.; маркер
  `{{REPORT_BODY}}` заменяется сформированными разделами (иначе они
  добавляются в конец). SHA-256 шаблона проверяется перед использованием
  (`template_checksum_mismatch`);
* управляющие символы XML удаляются, иначе документ не открывается.

### XLSX (openpyxl)

Листы: **«Расчёт»** (метаданные, входные данные, подходы и согласование, шаги с
формулами-значениями, единицами и идентификаторами источников), **«Аналоги»**
(наблюдения, URL, даты, цены, score, веса, корректировки), **«Проверка»**
(статус, правила, findings, итоги по severity). Числовые значения пишутся
числами с форматами `#,##0.00` / `0.0000`.

**Защита от formula injection** (`UNSAFE_PREFIXES = = + - @ TAB CR LF`):
любая пользовательская строка, начинающаяся с опасного символа (в том числе
после ведущих пробелов), записывается с префиксом `'` и остаётся текстом;
числа (Decimal/int/float) не экранируются. Это отдельный тест
(`tests/test_xlsx.py::test_formula_injection_is_escaped`) и юнит-тесты
`escape_formula`/`safe_cell`.

### PDF (LibreOffice headless)

`PdfConverter` (`app/rendering/pdf.py`): `soffice --headless --convert-to
pdf:writer_pdf_Export` с таймаутом `REPORT_RENDER_TIMEOUT_SECONDS`,
изолированным `tempfile.mkdtemp` (HOME/TMPDIR/профиль LibreOffice внутри
директории, удаление в `finally`), проверкой файла: существует, размер > 0,
начинается с `%PDF-`. При отсутствии конвертера — ошибка
`renderer_unavailable` (retryable), при сбое/таймауте —
`pdf_conversion_failed`/`pdf_conversion_timeout`; **фиктивный PDF не
возвращается**. `/readyz` показывает доступность конвертера.

## 5. Данные

Схема `ocenka_report`, Alembic (`services/report/migrations`):

| Таблица | Назначение |
|---|---|
| `templates` | шаблоны: `scope system|tenant`, `code`, `kind docx|xlsx`, `status` |
| `template_versions` | неизменяемые версии (`s3_key`, `sha256`, `status requires_review|verified|deprecated`); триггер запрещает UPDATE/DELETE |
| `report_runs` | запуск: `tenant_id`, `project_id`, `revision`, `job_id`, `status`, `stage`, `formats`, `template_*`, `input_hash`, `input_snapshot`, `warnings`, `error_*`, `report_request_id`, `idempotency_key` |
| `artifacts` | файл: `format`, `s3_key`, `mime`, `size_bytes`, `sha256`, `status draft|final`; unique(`report_run_id`,`format`) |
| `inbox` | дедупликация сообщений (`message_id`) |
| `outbox` | transactional outbox (exchange, routing_key, envelope, attempts, published_at) |

Расширения относительно перечня в `DATA_OWNERSHIP.md` (осознанные, для
идемпотентности и воспроизводимости): `report_runs.stage`, `.formats`,
`.input_snapshot`, `.warnings`, `.error_*`, `.report_request_id`,
`.idempotency_key`, `.created_by`; `template_versions.created_by`;
`artifacts.mime`.

Индексы идемпотентности: уникальный `report_request_id`; частичный уникальный
`(tenant_id, idempotency_key) WHERE idempotency_key IS NOT NULL`;
уникальность `(report_run_id, format)`.

### RLS

`FORCE ROW LEVEL SECURITY` на `templates`, `template_versions`, `report_runs`,
`artifacts`. Политика `tenant_isolation`:

* `report_runs`/`artifacts` — только `tenant_id = current_setting('app.tenant_id')`;
* `templates` — свои tenant-строки + системные (`tenant_id = 0…0`,
  `scope='system'`); создавать системные строки может только системный контекст;
* `template_versions` — доступны, если доступен их шаблон (EXISTS-подзапрос
  проходит через RLS `templates`).

Контекст задаётся транзакционно `set_config('app.tenant_id', …, true)` в
`tenant_session`; между запросами пула не протекает. `outbox`/`inbox` — не
tenant-owned бизнес-таблицы (relay читает все tenant'ы), RLS на них не
включается; доступ к ним ограничен ролью сервиса.

Артефакты: ключ
`{tenant_id}/projects/{project_id}/revisions/{revision}/reports/{report_id}/{report_id}.{format}`
— шардирование по tenant/project/revision, имена из UUID. SHA-256 и размер
проверяются после загрузки в S3.

## 6. API

| Метод | Путь | Права |
|---|---|---|
| GET | `/internal/v1/templates?kind=` | `report.read` |
| POST | `/internal/v1/reports` (+`Idempotency-Key`) | `report.read`; для `final` ещё `report.finalize` |
| GET | `/internal/v1/reports/{id}` | `report.read` |
| GET | `/internal/v1/reports/{id}/artifacts/{format}` | `report.read` |
| POST | `/internal/v1/reports/{id}/render` | `report.read` (синхронный рендер для тестов/эксплуатации) |

Ошибки — RFC 9457 (`application/problem+json`): `type`, `title`, `status`,
`detail`, `code`, `trace_id`, `field_errors`. Основные коды: `unauthorized`,
`permission_denied`, `tenant_required`, `report_not_found`, `artifact_not_ready`,
`artifact_not_found`, `report_failed`, `render_in_progress`,
`idempotency_key_required`, `payload_too_large`, `snapshot_invalid`,
`stage_mismatch`, `final_*`, `formats_invalid`, `format_invalid`,
`storage_unavailable`, `renderer_unavailable`.

Выдача файла: `Content-Type` по MIME, `Content-Length`, `ETag` и
`X-Content-SHA256` = SHA-256, `X-Report-Stage`, `Content-Disposition` с
ASCII-fallback + `filename*=UTF-8''` (кириллица в имени сохраняется).

## 7. События

* Публикация — только через outbox (та же транзакция, что изменение run);
  relay публикует с publisher confirms и помечает `published_at`. Событие,
  которое не удалось опубликовать после 20 попыток, остаётся в outbox с
  `last_error` для диагностики (не теряется молча, но и не блокирует сервис).
* Результаты: `report.finalized.v1` (final) / `report.draft.created.v1`
  (draft) в `ocenka.events`, payload — схема `ReportFinalized`
  (`report_request_id`, `status`, `artifacts[{format,s3_key,sha256,size_bytes,mime,stage}]`,
  `template_version`, `warnings`); ошибки — `job.failed.v1`
  (`job_id`, `failed_type`, `error_code`, `error_detail`, `retryable`).
* Команда `report.requested.v1` в `ocenka.commands` → очередь
  `report.commands` (`report.commands.retry` с TTL 30 s, `report.commands.dlq`
  через `ocenka.dlx`), совместимо с `libs/go/evt`.
* Потребитель: manual ack, ограниченные повторы (`REPORT_MAX_DELIVERY_ATTEMPTS`,
  по умолчанию 5), дедупликация по `message_id` в `inbox`, при окончательной
  ошибке run переходит в `failed` и публикуется `job.failed.v1`.
* В сообщении нет бинарных файлов — только идентификаторы, ключи и хеши.

## 8. Эксплуатация

* `/healthz` — живость; `/readyz` — БД (`SELECT 1`), S3 (`head_bucket`),
  LibreOffice (`soffice` найден); 503 при недоступности любой зависимости;
  `/metrics` — Prometheus (`report_render_total`,
  `report_render_duration_seconds`, `report_artifact_bytes`,
  `report_http_requests_total`, `report_queue_messages_total`,
  `report_outbox_events_total`, `report_errors_total`).
* JSON-логи в stdout (`time`, `level`, `msg`, `service`, `request_id` + поля
  события); содержимое документов и токены не логируются.
* Graceful shutdown: остановка потребителя/relay, отмена задач, `engine.dispose()`.
* Один запуск = один артефакт на формат; зависший рендер (`render_started_at`
  старше `REPORT_STALE_RENDER_SECONDS`) перехватывается повторной доставкой
  сообщения (`claim_run`), а не отдельным сканированием таблицы: кросс-tenant
  `UPDATE` под RLS невозможен, поэтому восстановление идёт по сообщению,
  которое не было подтверждено.
* Миграции forward-only: `alembic upgrade head`, owner-DSN `MIGRATE_DB_URL`;
  downgrade намеренно выбрасывает ошибку, откат — исправляющая миграция.

## 9. Тесты и что фактически проверено

Unit-тесты (`services/report/tests`, без контейнеров):

* схема снимка, деньги/даты, `input_hash`, все ветки гейта `final`;
* DOCX: файл открывается python-docx, обязательные разделы/таблицы,
  кириллица, источники с URL/датами/идентификаторами, пометка о шаблоне,
  футер с `PAGE`/`NUMPAGES`, шаблон организации с плейсхолдерами и маркером;
* XLSX: листы и значения, числовые ячейки, formula injection (включая `=`,
  `+`, `-`, `@`, TAB/CR), отсутствие формул в книге;
* идемпотентность (idempotency key и `report_request_id`), повторный рендер без
  дублей, шардирование ключей, SHA-256 и размеры;
* гейт final на уровне сервиса и API; отказ PDF без конвертера (без фиктивного
  файла); отказ хранилища; queue-команда и повторная доставка;
* API: авторизация/права/tenant, 400/403/404/413/422, выдача файла и заголовки,
  `/healthz`, `/readyz` (200/503), `/metrics`, `X-Request-Id`;
* контракт OpenAPI: набор путей/методов совпадает с реализацией, `$ref`-схемы
  существуют.

Интеграционные тесты (`tests/integration/report_pipeline_test.py`): реальные
PostgreSQL + S3, RLS-изоляция, сохранение артефактов и хешей, неизменяемость
`template_versions`, гейт final, опционально PDF. Запускаются только при
заданных `REPORT_TEST_DATABASE_URL`, `REPORT_TEST_S3_ENDPOINT`,
`REPORT_TEST_S3_BUCKET`; иначе явный skip (моки не подменяют инфраструктуру).

**Не проверено в текущем окружении** (причины):

| Что | Причина |
|---|---|
| PDF-конвертация, кириллица в PDF | LibreOffice на машине разработки не установлен; тест пропускается с явной причиной. Проверка выполняется в контейнере `report`, где ставится `libreoffice-writer` + `fonts-dejavu-core`/`fonts-liberation` |
| Реальные PostgreSQL/S3/RabbitMQ | Нет запущенных контейнеров (Docker недоступен); интеграционные тесты требуют окружения и в текущем прогоне пропущены |
| Сборка Docker-образа | Docker недоступен |
| RLS/триггеры на живой БД | Требуют PostgreSQL (см. интеграционный тест) |
| Выдача в Word/LibreOffice вручную | Заменена программной проверкой открытия DOCX (`python-docx`) и структуры; визуальное оформление не проверялось |

## 10. Ограничения и открытые вопросы

1. Электронная подпись не реализована; отчёт не является подписанным.
2. Шаблоны организации: поддерживаются только плейсхолдеры `{{...}}` и маркер
   `{{REPORT_BODY}}`; произвольная Word-логика (условные поля, повторяющиеся
   блоки) не исполняется — это осознанное ограничение P0.
3. PDF формируется из DOCX, поэтому для PDF нужен тот же шаблон/оформление.
4. Формат `xlsx` не содержит PDF-представления и не является расчётной моделью:
   это приложение к отчёту (значения воспроизводят расчёт valuation, но не
   заменяют его).
5. Встроенный шаблон всегда помечается как «требует проверки методики и
   оформления»; статус `requires_review` у шаблона организации также даёт
   пометку. Системный DOCX-шаблон v2 (`valuation_report_v1`) также имеет
   статус `requires_review` (`template_requires_review`): методическая и
   юридическая проверка не проводилась, ЭП не применяется. Детали —
   `docs/runbooks/REPORT_TEMPLATES.md`.
6. Числа в XLSX пишутся как float (денежные значения с точностью до копеек);
   высокая точность Decimal в Excel ограничена 15 значащими цифрами.
7. `report.requested.v1`, отправленный напрямую в брокер без снимка и без
   существующего запуска, отклоняется (`missing_snapshot` → `job.failed.v1`).

## 11. Команды проверки

```bash
# unit-тесты (без инфраструктуры)
cd services/report && python -m pytest -q

# синтаксис
python -m py_compile services/report/app/*.py services/report/app/rendering/*.py

# миграции
MIGRATE_DB_URL='postgresql://ocenka_report_owner:...@postgres:5432/ocenka_report' \
  alembic -c services/report/alembic.ini upgrade head

# интеграционные тесты
REPORT_TEST_DATABASE_URL=... REPORT_TEST_S3_ENDPOINT=... REPORT_TEST_S3_BUCKET=... \
  python -m pytest -q tests/integration/report_pipeline_test.py

# сборка/запуск в контейнере
docker compose build report && docker compose up -d report
curl -s localhost:8086/readyz
```
