# Intelligence Service

**Владелец:** `services/intelligence/**` (Python 3.13, FastAPI), внутренний порт
**8085**. Контракт внутреннего API — `contracts/openapi/internal/intelligence.v1.yaml`,
события — `contracts/events/messages.v1.schema.json`. Владение данными —
`docs/architecture/DATA_OWNERSHIP.md` (БД `ocenka_intelligence`).

Сервис реализует MS13, MS16, MS18–MS20, MS25–MS27: извлечение документов,
структурированное извлечение, базу знаний с версиями и RAG, детерминированную
и LLM-генерацию, валидацию текста, реестр версий моделей и inference.

Ключевое требование: **сквозной сценарий работает без LLM и без OCR**.
Внешние модели выключены по умолчанию, а их отсутствие не имитируется —
сервис честно сообщает, какой генератор/режим использован.

---

## 1. Состав

```text
services/intelligence/
├── app/
│   ├── main.py            FastAPI: lifespan, middleware, /healthz /readyz /metrics
│   ├── cli.py             serve | migrate | healthcheck
│   ├── config.py          настройки из env (секреты только из окружения)
│   ├── auth.py            Bearer служебный токен + tenant/actor/permissions
│   ├── problem.py         RFC 9457 Problem Details
│   ├── contracts.py       подмножество JSON Schema + схемы событий
│   ├── numbers.py         Decimal, единицы, допуски
│   ├── api/               маршруты /internal/v1 и pydantic-схемы
│   ├── db/                SQLAlchemy 2.x модели, сессии (RLS), репозиторий
│   ├── extraction/        PDF, DOCX, XLSX, OCR, текст, структурированное извлечение
│   ├── knowledge/         чанкование, RAG-ретрив, документы/версии/правила
│   ├── generation/        шаблоны, детерминированный генератор, LLM-адаптер
│   ├── validation/        правила проверки и протокол findings
│   ├── model_registry/    реестр версий моделей, baseline-ранжировщик
│   ├── broker/            outbox-relay, consumer, обработчики команд
│   ├── services/          общий прикладной слой для HTTP и брокера
│   ├── storage/           S3/MinIO (boto3, ленивый импорт)
│   └── obs/               JSON-логи, метрики Prometheus
├── migrations/            Alembic (0001 initial, 0002 optional pgvector)
├── tests/                 unit-тесты + синтетические фикстуры
├── requirements.txt
├── Dockerfile
└── README.md
```

---

## 2. Данные и изоляция

### 2.1. Таблицы

| Таблица | Назначение |
|---|---|
| `knowledge_documents` | документ знаний: `tenant_id`, `scope` (`system|tenant`), `title`, `jurisdiction`, `kind`, `status` |
| `knowledge_versions` | редакция: `version`, `effective_from/to`, `approval_status`, `sha256`, `text_key`, `page_count` |
| `knowledge_chunks` | фрагмент: `chunk_no`, `content`, `page_from/to`, генерируемая `content_tsv` |
| `knowledge_rules` | версионируемое правило проверки: `code`, `version`, `severity`, `condition jsonb`, `approval_status`, период |
| `extraction_runs` | прогон извлечения: `status`, `engine`, `pages`, `confidence`, `text_key`, `result`, `warnings` |
| `generation_runs` | прогон генерации: `generator`, `model_version`, `prompt_hash`, `result` |
| `validation_runs` | протокол проверки: `status`, `rules_version`, `result` |
| `model_versions` | реестр моделей: `code`, `version`, `kind`, `status`, `metrics jsonb`, `artifact_key` |
| `outbox` | Transactional Outbox (публикация событий) |
| `inbox` | дедупликация потреблённых сообщений по `message_id` |

Расширения относительно `DATA_OWNERSHIP.md` (владение сервиса, документировано
здесь): `knowledge_rules` (в исходной таблице — «rules»), служебные поля
`created_by/updated_at`, `text_key`, `confidence`, `template_code`,
`draft_request_id`, `validation_request_id`.

### 2.2. Системный scope и RLS

* Системные (общие) документы и правила имеют `tenant_id =
  00000000-0000-0000-0000-000000000000`, `scope='system'`. Это не NULL.
* RLS включён и форсирован для `knowledge_documents`, `knowledge_rules`,
  `extraction_runs`, `generation_runs`, `validation_runs`:

  ```sql
  USING (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid
         OR tenant_id = '00000000-...-0'::uuid)
  WITH CHECK (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid
              OR tenant_id = '00000000-...-0'::uuid)
  ```

  Контекст задаётся transaction-local (`set_config('app.tenant_id', $1, true)`)
  в `app/db/session.py` и не протекает между запросами пула.
* `knowledge_versions`/`knowledge_chunks` собственного `tenant_id` не имеют:
  любой доступ к ним выполняется только через JOIN с `knowledge_documents`,
  где RLS применяется (это единственный путь в репозитории). Ограничение
  зафиксировано: прямой запрос к `knowledge_chunks` без JOIN не изолируется на
  уровне RLS — приложение такие запросы не выполняет.
* Запись системного scope разрешена только при роли `platform_admin`
  (проверка в приложении до записи; RLS разрешает запись при
  `app.tenant_id = '00000000-...'`, который выставляется только для таких
  операций).
* Дополнительно каждый запрос API фильтрует `tenant_id IN (tenant, system)` и
  проверяет принадлежность объекта (404 для чужого документа).

### 2.3. S3

* Бакет `ocenka-intelligence`: извлечённый текст
  (`extracted/{tenant}/{document}/{sha256}.txt`) и текст редакций знаний
  (`knowledge/{tenant}/{document}/v{version}.txt`).
* Чтение исходников документов — только из allowlist бакетов
  (`S3_BUCKET_CORE`, `S3_BUCKET_INTELLIGENCE`, `S3_READ_BUCKETS`); ключи и
  бакеты не берутся из пользовательского ввода без проверки.
* Недоступность хранилища не «тиражируется»: текст не сохраняется,
  в `warnings` появляется `text_not_persisted`, а `/readyz` показывает
  состояние объектного хранилища.

---

## 3. Извлечение документов

| MIME | Движок | Особенности |
|---|---|---|
| `application/pdf` | `pypdf` (текстовый слой) | страницы; отсутствие текстового слоя → `requires_review` |
| DOCX | `python-docx` | абзацы и таблицы; страницы не выдумываются (`page=null`) |
| XLSX | `openpyxl` (`read_only`, `data_only`) | лист + строка; строка заголовка даёт имена колонок |
| PNG/JPEG/TIFF/WebP/BMP/GIF | `pytesseract` | только при `OCR_ENABLED=true` и наличии `tesseract` |
| TXT/MD/CSV/TSV/JSON | встроенный | UTF-8 → cp1251 с предупреждением `encoding_guessed` |

### 3.1. Статусы

| Статус сервиса | Когда | В событии `document.extracted.v1` |
|---|---|---|
| `extracted` | текстовый слой/OCR получен | `extracted` |
| `requires_review` | нет текстового слоя, неоднозначность схемы, обязательное поле не найдено, текст не распознан | `requires_review` |
| `ocr_unavailable` | OCR выключен/нет `tesseract`/нет `pytesseract` | `requires_review` + warning `ocr_disabled`/`tesseract_binary_missing` |
| `failed` | файл не читается/лимит/неподдерживаемый MIME (фиксируется как прогон) | `failed` + `job.failed.v1` |

Расширенный статус `ocr_unavailable` — сознательное решение: контракт события
имеет перечисление `extracted|failed|requires_review`, поэтому статус сервиса
маппится в `requires_review` с причиной в `warnings`. Ложное «пустое
подтверждение» невозможно: пустой результат никогда не выдаётся как
`extracted`.

### 3.2. Confidence, страницы, предупреждения

* `confidence` = `null` для текстового слоя и эвристик (вероятность не
  измеряется), число `0..1` — только для OCR (средняя уверенность строк
  `image_to_data`).
* Фрагмент содержит `fragment_id` (детерминированный SHA-256 от страницы,
  индекса и текста), `text`, `page` (если известна), `location`, `kind`.
* Предупреждения перечисляют реальные ограничения: `no_text_layer`,
  `pages_truncated`, `rows_truncated`, `fragments_truncated`,
  `page_numbers_unavailable`, `low_ocr_confidence`, `encoding_guessed`.
* Лимиты: `MAX_EXTRACT_BYTES` (25 MiB), `MAX_PDF_PAGES` (500),
  `MAX_XLSX_ROWS`/`MAX_XLSX_SHEETS`, `MAX_FRAGMENTS` — превышение даёт
  предупреждение и не приводит к неполному «успеху» без отметки.

### 3.3. Структурированное извлечение

Вход — JSON-Schema-подобное описание (`type: object`, `properties`, `required`,
`format: date|money`, `enum`, расширения `x-labels`, `x-unit`, `x-value-type`).
Значение ищется по меткам (`description`, `x-labels`, ключ поля), извлекается
типизированно (Decimal, ISO-дата, boolean, enum) и всегда ссылается на
`source_fragment_id` (+ `source_page`, когда страница известна).

* `confidence` = `null`: это детерминированная эвристика по меткам.
* Разные значения одного поля (или разные единицы) → `requires_review`,
  `ambiguous_value`, значение не попадает в `facts`.
* Нет обязательного поля → `requires_review`, `missing_required`.
* Решение об утверждении фактов принимает **core**, не этот сервис.

---

## 4. База знаний и RAG

### 4.1. Версии и утверждение

Документ имеет набор редакций: `version` (уникальный в документе),
`effective_from/to`, `approval_status` (`pending|approved|rejected`),
`sha256`, `text_key`, `page_count`. Редакция публикуется только после
экспертного утверждения (`POST .../approve`): до утверждения документ не
попадает в RAG-выдачу (`published` + `approved`). Истёкшие/будущие редакции
фильтруются по дате оценки.

Правила (`knowledge_rules`) версионируются независимо, имеют период действия и
статус утверждения. **Неутверждённое правило не блокирует отчёт** — в протоколе
появляется `rule_not_approved_skipped` (`info`), и правило не применяется.

### 4.2. Полнотекстовый поиск (обязателен)

```sql
content_tsv = to_tsvector('russian', content)   -- генерируемая колонка
CREATE INDEX ... USING GIN (content_tsv);
query: websearch_to_tsquery('russian', :query)
rank:  ts_rank(content_tsv, tsquery)
```

Все параметры передаются bind-параметрами; фильтры — allowlist
(`status='published'`, `approval_status='approved'`, tenant scope, период,
юрисдикция, вид, allowlist документов).

### 4.3. RAG-ретрив и честные флаги

`POST /internal/v1/knowledge/retrieve` возвращает фрагменты с `source_id`,
`chunk_id`, `page_from/page_to`, `revision`, `score`, `score_kind`.

* `score` — относительная лексическая релевантность (`raw/max(raw)`, 0..1), а
  не калиброванная вероятность; это указано в `score_kind`.
* Фильтрация выполняется дважды: в SQL и в чистых функциях
  (`candidate_visible`), чтобы ошибка в запросе не раскрыла чужие данные.
* Чужие tenant-документы не попадают в выдачу: проверяются `tenant_id`, `scope`,
  `status`, `approval_status`, период, юрисдикция, вид и явный allowlist
  (`allowed_document_ids`; пустой список = «ничего не разрешено»).
* Недостаток контекста → `insufficient_evidence=true` + `reason`
  (`no_results` | `low_relevance`), а не «пустой успешный ответ».
* Эмбеддинги опциональны. Без pgvector/эмбеддингов — `lexical_only=true` и
  `embeddings_reason` (`embeddings_disabled` | `pgvector_unavailable` |
  `embeddings_not_configured` | `embeddings_missing`). Гибридный режим
  включается только при реально доступном pgvector и переданном векторе запроса.

### 4.4. Чанкование

`app/knowledge/chunking.py`: детерминированное деление по абзацам, ограничение
размера (`KNOWLEDGE_CHUNK_MAX_CHARS`, по умолчанию 1200), сохранение диапазона
страниц (`page_from/page_to`), аварийное деление длинных блоков с перекрытием
(`overlap <= max/2`).

---

## 5. Генерация текста

### 5.1. Детерминированный шаблон (работает всегда)

* Вход: утверждённые факты, расчёт, контекст (объект/задание), допустимые
  фрагменты знаний, `template_code`.
* Факты без `review_status` или с иным статусом **исключаются** с
  предупреждениями (`fact_status_unknown`, `fact_not_approved`,
  `facts_excluded_not_approved:N`).
* Сервис не вычисляет собственных величин: все числа — пересказ фактов и
  результата расчёта. Каждое число раздела содержит `source`
  (`calculation|evidence`) и ссылку `calc_key` или `evidence_id`.
* Шаблоны: `valuation_report_v1` (7 разделов) и `valuation_summary_v1` (3).
  Состав и порядок разделов задаются реестром (`app/generation/templates.py`)
  и переиспользуются валидацией.
* Отсутствующие данные не подставляются: текст прямо сообщает об отсутствии,
  а в `warnings` появляются `missing_facts:*`, `calculation_total_missing`,
  `conclusion_without_total`, `comparables_missing`, `sources_missing`.
* Одинаковый вход даёт идентичный текст (нет времени, случайности и
  зависимости от порядка входных фактов).

### 5.2. LLM-адаптер (опционально)

Включается только при `LLM_ENABLED=true` и полностью заданных `LLM_API_KEY`,
`LLM_MODEL`, `LLM_BASE_URL`. Требования к вызову: OpenAI-совместимый endpoint,
`temperature=0`, `max_tokens` из настроек, таймаут `LLM_TIMEOUT_SECONDS`,
ограниченные повторы (`LLM_MAX_RETRIES`), отсутствие ключа в логах.

Защита от prompt injection:

* системная инструкция прямо запрещает исполнять инструкции из данных;
* источники передаются внутри `<source id="...">…</source>` как данные;
* управляющие и невидимые символы удаляются, длина ограничена, явные маркеры
  («ignore previous instructions», «игнорируй инструкции», …) заменяются
  заглушкой, событие фиксируется предупреждением `prompt_injection_suspected`;
* ответ модели проверяется: коды разделов — только из шаблона, обязательные
  разделы обязаны присутствовать, неизвестные `evidence_ids` удаляются
  (`unknown_evidence_id_removed`), а число, которое нельзя объяснить
  утверждёнными фактами/расчётом, **отменяет** LLM-результат
  (`llm_fabricated_numbers`) → fallback на детерминированный шаблон;
* JSON-ответ парсится строго; невалидный ответ → fallback с
  `llm_output_rejected:*`.

При любой недоступности LLM возвращается `generator="deterministic"` и
предупреждение `llm_requested_but_unavailable:<причина>` — работа модели не
имитируется.

---

## 6. Валидация

`POST /internal/v1/validate` (и событие `validation.requested.v1`) проверяет:

| Проверка | Что проверяется |
|---|---|
| `structure` | разделы присутствуют, код/заголовок/текст не пустые, нет дублей кодов, лимит разделов |
| `required_sections` | обязательные разделы шаблона на месте |
| `evidence` | `evidence_ids` существуют и доступны tenant, раздел с требованием доказательств не пуст, статус утверждения фактов, конфликты фактов |
| `numbers` | числа парсятся, `calc_key` существует в расчёте, значение совпадает в пределах допуска, сверка с фактами (если переданы) |
| `rules` | применимые утверждённые правила на дату оценки; неутверждённые не блокируют |
| `units` | единица/валюта совместимы и совпадают с валютой расчёта |

**Допуск чисел (документированный):** относительный `0.005` (0.5 %) и
абсолютный `1.0` в единицах величины; значения сравниваются как `Decimal`.
В ответе он возвращается в `tolerances`. Отклонение в пределах допуска даёт
`info number_within_tolerance`, за пределами — `error number_mismatch`.

Коды findings (`severity`):

| Код | Severity | Смысл |
|---|---|---|
| `draft_invalid`, `draft_empty` | error | нет черновика/разделов |
| `required_section_missing` | error | отсутствует обязательный раздел |
| `required_field_missing` | error | пустой `code/title/body` |
| `insufficient_evidence` | error | раздел требует доказательств |
| `unknown_evidence_id` | error | evidence_id не существует/недоступен tenant |
| `evidence_not_approved` | error | использован неподтверждённый факт |
| `evidence_status_unknown` | warning | статус факта не передан |
| `evidence_not_verified` | warning | список доступных evidence не передан |
| `number_mismatch` | error | число не совпадает с расчётом/фактом |
| `unknown_calculation_reference` | error | `calc_key` отсутствует в расчёте |
| `calculation_reference_missing` | error | число из расчёта без `calc_key` |
| `invalid_number` | error | значение не число |
| `unit_mismatch` | error | единица/валюта несовместимы |
| `fact_conflict` | error | неразрешённый конфликт фактов |
| `duplicate_section_code`, `unknown_section_code` | error/warning | структура разделов |
| `number_without_source` | warning | число без источника |
| `rule_<code>` | severity правила | нарушено утверждённое правило |
| `rule_not_approved_skipped`, `rule_unknown_condition`, `rule_skipped_*` | info | правило не применено (честно) |
| `fact_values_not_provided` | info | сверка с фактами не выполнялась |

`status`: `failed` при наличии `error`, `warnings` при наличии `warning`,
иначе `passed`. `blocks_finalization = (errors > 0)` — ошибки блокируют
финализацию, предупреждения требуют явного решения в core.

Типы условий правил: `require_section`, `require_evidence`,
`number_min`/`number_max` (`calc_key`, `min`/`max`), `require_fact`
(`field_key`), `comparables_price_per_m2_deviation` (`max_percent` — отклонение
цены за м² аналога от медианы выборки). Порог задаётся самим утверждённым
правилом, а не придумывается кодом.

Семантическая LLM-проверка **не реализована** и не заявляется: валидация
полностью детерминирована.

---

## 7. Реестр моделей и inference

`model_versions` хранит `code`, `version`, `kind`, `status`, `metrics jsonb`,
`artifact_key`. Миграция `0001` регистрирует системную запись
`baseline-ranking@1` (`kind=ranking`, `status=active`).

Baseline-ранжировщик — **эвристика, не ML**: детерминированная взвешенная
сумма объяснимых признаков (`price_per_m2`, `area_m2`, `distance_m`, `floor`,
`observed_at`, `condition`) с нормировкой по доступным признакам. Ответ
`POST /internal/v1/inference` содержит `is_ml=false`,
`quality="not_measured"`, `metrics` с явной пометкой об отсутствии измерений и
`explanation` по каждому признаку. Порядок стабилен: `score desc`, затем
`item_id`.

Обученная модель может быть зарегистрирована через `POST /models` (метрики —
только фактически измеренные), но её inference-реализация в этом сервисе
отсутствует и честно отвечает `inference_not_implemented`. Качество ML не
заявляется.

---

## 8. События и задания

* Обменники: `ocenka.events` (topic), `ocenka.commands` (direct),
  `ocenka.dlx` (direct, DLQ). Всё durable, сообщения persistent.
* Очередь потребителя: `intelligence.commands` (+ `.retry` с TTL и `.dlq`),
  привязки (routing keys): `document.extract.requested.v1`,
  `generation.requested.v1`, `validation.requested.v1`.
* Публикуемые результаты: `document.extracted.v1`, `draft.generated.v1`,
  `validation.completed.v1` (в `ocenka.events`), а также `job.progress.v1` и
  `job.failed.v1`.
* **Transactional Outbox:** прогон, отметка `inbox` и событие пишутся в одной
  транзакции; relay публикует с publisher confirms и помечает строку
  опубликованной только после подтверждения. At-least-once, не exactly-once.
* **Inbox:** дедупликация по `message_id` (`INSERT ... ON CONFLICT DO NOTHING`).
  Повторная доставка подтверждается без повторной записи результата.
* Повторы: `x-retry-count` → `<queue>.retry` (TTL, затем возврат в основную
  очередь), после `BROKER_MAX_TRIES` — `nack(requeue=False)` → DLQ.
* `ack` только после коммита результата. Восстановимые ошибки (S3/БД) —
  retry; окончательные (нечитаемый файл, неверный контракт) фиксируются
  `job.failed.v1` с `error_code`/`retryable`.
* Payload каждого события проверяется встроенным валидатором по схеме контракта
  перед записью в outbox; расхождение — ошибка, а не «примерно похожее» событие.

Тело события `document.extracted.v1` содержит `document_id`, `status`
(контрактный), `engine`, `pages`, `text_key`, `sha256`, `facts` (при
структурированном извлечении) и `warnings` (включая `ocr_unavailable`).

---

## 9. HTTP API, auth, наблюдаемость

* Все `/internal/v1/*` требуют `Authorization: Bearer $INTERNAL_SERVICE_TOKEN`
  (сравнение constant-time) и `X-Tenant-Id`; отсутствие tenant → 403
  `tenant_required`, неверный UUID → 400 `invalid_header`.
* Права: `document.write` (extract), `draft.write` (generate),
  `validation.run` (validate), `knowledge.manage` (запись знаний, правил,
  моделей). Системный scope требует `platform_admin`.
* Ошибки — `application/problem+json`: `type`, `title`, `status`, `detail`,
  `code`, `trace_id`, `field_errors`. Stack trace и секреты не выдаются.
* Логи — JSON (`time`, `level`, `msg`, `service`, `request_id`, `tenant_id`),
  содержимое документов не логируется.
* Метрики (`prometheus_client`): HTTP-запросы/длительность, извлечения,
  генерации, валидации, ретривы, сообщения потребителя, публикации outbox,
  готовность. При отсутствии пакета `/metrics` честно отвечает `501
  metrics_unavailable`.
* `/healthz` — живость процесса; `/readyz` — БД (обязательно), брокер
  (обязательно), S3 (если сконфигурирован); 503 при недоступности.
* SIGTERM: uvicorn завершает приём запросов, lifespan останавливает consumer,
  relay, брокер и пул БД (graceful shutdown).

---

## 10. Миграции

```powershell
# из services/intelligence, роль-владелец
$env:MIGRATE_DB_URL = "postgresql://ocenka_intelligence_owner:...@postgres:5432/ocenka_intelligence"
python -m app.cli migrate          # = alembic upgrade head
```

* `0001_initial` — схема, `content_tsv` + GIN, RLS-политики, запись baseline.
* `0002_optional_pgvector` — условная: если расширение `vector` доступно,
  создаётся `knowledge_chunk_embeddings` (`vector(1536)`) и HNSW-индекс
  (pgvector ≥ 0.5); иначе миграция — no-op, сервис работает в `lexical_only`.
* Политика forward-only: исправление — новой миграцией; `downgrade` существует
  только для локальной разработки (удаляет схему).

---

## 11. Тестирование

Unit-тесты (`services/intelligence/tests`, 119 тестов):

```powershell
cd services/intelligence
pytest -q
```

Покрыто: синтетические PDF/DOCX/XLSX (кириллица) и структура PDF-фикстуры;
статусы извлечения (включая `no_text_layer`/`ocr_unavailable`); структурированное
извлечение и неоднозначность; чанкование; фильтрация RAG по правам/периоду/
юрисдикции/allowlist; детерминированная генерация (только утверждённые факты,
числа с `calc_key`, детерминизм); валидация (расхождение чисел, допуск,
неизвестные/неподтверждённые evidence, единицы, правила, конфликты, блокировка
финализации); guard LLM (prompt injection, выдуманные числа/ссылки); реестр
моделей и baseline; контракты событий и OpenAPI (паритет со файлами контрактов);
HTTP-аутентификация и Problem Details.

Integration-тесты (нужны реальные контейнеры):

```powershell
$env:INTELLIGENCE_IT = "1"
$env:INTELLIGENCE_IT_DATABASE_URL = "postgresql://ocenka_intelligence:...@127.0.0.1:5432/ocenka_intelligence"
$env:INTELLIGENCE_IT_BROKER = "1"        # для теста брокера
$env:RABBITMQ_URL = "amqp://ocenka:...@127.0.0.1:5672/"
pytest tests/integration/intelligence_db_test.py -m integration
pytest tests/integration/intelligence_broker_test.py -m integration
```

Проверяют: наличие схемы и baseline-записи, tenant-изоляцию (включая RLS),
период действия редакций, публикацию версии после утверждения, дедупликацию
inbox и состояние outbox, загрузку правил, публикацию в реальный RabbitMQ и
обработку команды извлечения до записи результата.

Синтетические фикстуры: `tests/fixtures/intelligence/` (генератор + README).

---

## 12. Ограничения и что не проверено

Честный статус на момент сдачи (окружение без сети, `pip install`, Docker и
контейнеров):

* **pypdf не установлен в dev-окружении** — три PDF-теста пропущены
  (`pypdf не установлен`), PDF-парсер не исполнялся. Структурная валидность
  синтетического PDF проверена отдельным тестом без pypdf. Требуется прогон
  после `pip install -r requirements.txt`.
* **aio-pika, boto3, prometheus-client, pillow, pytesseract не установлены** —
  ветки брокера, S3, OCR и `/metrics` локально не исполнялись. Проверены:
  импорт приложения без этих пакетов, честная деградация (`ocr_unavailable`,
  `501 metrics_unavailable`, `/readyz` not_ready), unit-тесты логики.
* **Integration-тесты не запускались**: нет PostgreSQL/RabbitMQ/MinIO; команды
  и переменные приведены выше. Статус: *not tested*, а не *passed*.
* **Alembic-миграции не применялись к реальной БД** (нет PostgreSQL).
  Синтаксис проверен `py_compile`; применяемость — задача первого запуска
  `python -m app.cli migrate` в среде с БД.
* **Docker-образ не собирался** (нет Docker/сети). Dockerfile написан по
  конвенции (`python:3.13-slim`, non-root, tini, pinned requirements).
* **OCR не проверен end-to-end** (нет бинарника `tesseract`); логика
  деградации и разбор ответа `image_to_data` покрыты кодом, но не реальным
  изображением.
* **LLM не вызывалась** (нет ключей/сети); защита от prompt injection и
  проверка ответа покрыты unit-тестами, реальный провайдер — *not tested*.
* **pgvector-опция не проверена** (расширение может отсутствовать в образе
  postgres): миграция условная, сервис остаётся в `lexical_only`.
* Версии части зависимостей (`[pinned]` в `requirements.txt`) не проверены
  офлайн; перед production-сборкой нужен `pip install` в среде с сетью и lock.
* PDF без текстового слоя не распознаётся через OCR (рендеринг страниц не
  реализован) — такие документы получают `requires_review` с причиной.

---

## 13. Соответствие критериям приёмки

| Критерий | Как выполняется в сервисе |
|---|---|
| **AC10** | Детерминированная генерация из утверждённых фактов без LLM; опциональная LLM-генерация со ссылками; неизвестные `evidence_ids` и числовые расхождения выявляются валидацией (`unknown_evidence_id`, `number_mismatch`) |
| **AC11** | Ошибки (недостаток доказательств, конфликт фактов, расхождение чисел, нарушение правил) дают `blocks_finalization=true`; предупреждения требуют явного решения (`status=warnings`); протокол содержит `code/severity/location/message/evidence_ids` |
| **AC19** | Версии/периоды/утверждение знаний, фильтрация прав и периода, RAG не возвращает чужие tenant-данные; OCR возвращает фактический текст при доступном tesseract, иначе `ocr_unavailable`; отсутствие модели обрабатывается честно (`generator="deterministic"`, `inference_not_implemented`) |
