# Report Service (порт 8086)

Сервис формирования отчётов об оценке: шаблоны, DOCX/PDF/XLSX, метаданные
артефактов, идемпотентность, события. Python 3.13 + FastAPI, PostgreSQL
(`ocenka_report`), S3-совместимое хранилище, RabbitMQ.

Подробности архитектуры и ограничений — `docs/architecture/REPORT_SERVICE.md`,
внутренний контракт — `contracts/openapi/internal/report.v1.yaml`.

## Что делает

* принимает **только зафиксированный снимок** (project, assignment, asset,
  comparables, calculation, draft, validation, template) и не меняет результат
  оценки;
* формирует DOCX (python-docx) по системному DOCX-шаблону
  `valuation_report_v1` v2 (миграция `0005_valuation_template_v2`, файл в S3,
  статус `requires_review`) либо по встроенному нейтральному шаблону с явной
  пометкой «Требует проверки методики и оформления»; порядок загрузки и
  проверки — `docs/runbooks/REPORT_TEMPLATES.md`;
* формирует XLSX (openpyxl): листы «Расчёт», «Аналоги», «Проверка»; защита от
  formula injection для всех пользовательских строк;
* формирует PDF через LibreOffice headless (`soffice`) в контейнере с таймаутом,
  изолированной временной директорией и проверкой `%PDF-`;
* публикует `report.finalized.v1` / `report.draft.created.v1` / `job.failed.v1`
  через transactional outbox и потребляет `report.commands`
  (`report.requested.v1`);
* хранит артефакты в S3 (`S3_BUCKET_REPORT`) с шардированием по
  `tenant/project/revision`.

## Запуск

```bash
# из корня репозитория
docker compose build report
docker compose up -d report
```

Миграции (роль-владелец, отдельной командой):

```bash
docker compose run --rm -e MIGRATE_DB_URL="postgresql://ocenka_report_owner:...@postgres:5432/ocenka_report" \
  -e INTERNAL_SERVICE_TOKEN=... report alembic upgrade head
# либо локально: cd services/report && MIGRATE_DB_URL=... alembic upgrade head
```

## Переменные окружения

| Переменная | Обязательна | Назначение |
|---|---|---|
| `HTTP_PORT` | нет (8086) | Порт внутреннего API |
| `INTERNAL_SERVICE_TOKEN` | да | Bearer-токен внутренних вызовов |
| `DATABASE_URL` / `DB_URL` | да | DSN runtime-роли `ocenka_report` |
| `RABBITMQ_URL` | при `REPORT_CONSUMER_ENABLED=true` | Брокер |
| `S3_ENDPOINT`, `S3_ACCESS_KEY`, `S3_SECRET_KEY` | да (dev — MinIO) | Хранилище |
| `S3_BUCKET_REPORT` | да (`ocenka-report`) | Bucket артефактов и шаблонов |
| `REPORT_RENDER_TIMEOUT_SECONDS` | нет (120) | Таймаут конвертации PDF |
| `REPORT_SOFFICE_BIN` | нет | Явный путь к `soffice` |
| `REPORT_CONSUMER_ENABLED` | нет (true) | Включить потребитель команд |
| `REPORT_OUTBOX_RELAY_ENABLED` | нет (true) | Включить relay outbox |
| `REPORT_MAX_REQUEST_BYTES` | нет (8 MiB) | Предел тела запроса |
| `LOG_LEVEL` | нет (info) | Уровень JSON-логов |

## API (внутри docker-сети)

| Метод | Путь | Назначение |
|---|---|---|
| GET | `/internal/v1/templates` | системные и tenant-шаблоны |
| POST | `/internal/v1/reports` | создать запуск (нужен `Idempotency-Key`) |
| GET | `/internal/v1/reports/{id}` | метаданные и статус |
| GET | `/internal/v1/reports/{id}/artifacts/{format}` | файл после проверки прав |
| POST | `/internal/v1/reports/{id}/render` | синхронный рендер (тесты/эксплуатация) |
| GET | `/healthz`, `/readyz`, `/metrics` | наблюдаемость |

## Тесты

```bash
# unit-тесты (без контейнеров)
cd services/report && python -m pytest -q

# интеграционные (нужны реальные PostgreSQL/S3 из compose.test.yaml)
python -m pytest -q tests/integration/report_pipeline_test.py
```

PDF-тест выполняется только при доступном LibreOffice; иначе он пропускается с
явной причиной (фиктивный PDF не используется ни в тестах, ни в проде).

## Ограничения

* Электронная подпись не реализована: отчёт не является подписанным документом.
* PDF на dev-машине без LibreOffice не формируется: сервис честно возвращает
  ошибку `renderer_unavailable`, а не подменяет файл.
* Шаблоны организации поддерживают подстановку документированных
  плейсхолдеров `{{...}}` и маркер `{{REPORT_BODY}}`; произвольная вёрстка
  Word-шаблонов не интерпретируется.
* Системный DOCX-шаблон v2 — проект, требующий методической проверки
  (`requires_review`); ЭП не реализована. Старые final-отчёты остаются на
  прежних версиях шаблона.
