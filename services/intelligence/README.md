# Intelligence Service (`services/intelligence`)

Python 3.13 + FastAPI, внутренний порт **8085**. Отвечает за извлечение
документов, версионируемую базу знаний с полнотекстовым/RAG-поиском,
детерминированную генерацию текста, валидацию черновика и реестр версий моделей.

Сквозной сценарий оценки работает **без LLM и без OCR**: генерация
детерминированная, валидация — по правилам. Внешние модели подключаются только
явными флагами и при наличии ключей.

- Контракт API: `contracts/openapi/internal/intelligence.v1.yaml`
- Контракты событий: `contracts/events/messages.v1.schema.json`
- Архитектура и ограничения: `docs/architecture/INTELLIGENCE_SERVICE.md`

## Быстрый старт (локально, без Docker)

```powershell
cd services/intelligence
python -m pip install -r requirements.txt

$env:INTERNAL_SERVICE_TOKEN = "dev-internal-token-0123456789"
$env:DATABASE_URL = "postgresql://ocenka_intelligence:password@127.0.0.1:5432/ocenka_intelligence"
$env:MIGRATE_DB_URL = "postgresql://ocenka_intelligence_owner:password@127.0.0.1:5432/ocenka_intelligence"
$env:RABBITMQ_URL = "amqp://ocenka:password@127.0.0.1:5672/"
$env:S3_ENDPOINT = "http://127.0.0.1:9000"
$env:S3_ACCESS_KEY = "ocenka"; $env:S3_SECRET_KEY = "password"

python -m app.cli migrate   # alembic upgrade head (роль-владелец)
python -m app.cli serve     # uvicorn на :8085
```

Проверки:

```powershell
pytest -q                                  # unit-тесты
pytest -m integration -q                   # нужна инфраструктура (см. docs)
python -m app.cli healthcheck              # локальный /healthz
```

## Переменные окружения

| Переменная | Обязательна | Назначение |
|---|---|---|
| `INTERNAL_SERVICE_TOKEN` | да | служебный Bearer-токен внутреннего API |
| `DATABASE_URL` | да | runtime DSN (`ocenka_intelligence`) |
| `MIGRATE_DB_URL` | для `migrate` | DSN роли-владельца |
| `RABBITMQ_URL` | для заданий | брокер; без него consumer выключен |
| `S3_ENDPOINT`, `S3_ACCESS_KEY`, `S3_SECRET_KEY` | для файлов | MinIO/S3 |
| `S3_BUCKET_INTELLIGENCE`, `S3_BUCKET_CORE` | нет | бакеты (по умолчанию `ocenka-intelligence`, `ocenka-core`) |
| `LLM_ENABLED`, `LLM_API_KEY`, `LLM_MODEL`, `LLM_BASE_URL` | нет | внешняя LLM (по умолчанию выключена) |
| `OCR_ENABLED`, `OCR_LANGUAGES` | нет | OCR изображений (нужен `tesseract`) |
| `HTTP_PORT` | нет | 8085 |
| `LOG_LEVEL` | нет | `info` |
| `VALIDATION_NUMBER_RTOL` / `VALIDATION_NUMBER_ATOL` | нет | допуск чисел: 0.005 / 1.0 |

Полный список — `app/config.py`. Отсутствие обязательного секрета = падение на
старте (по конвенции платформы).

## Маршруты

| Метод | Путь | Право |
|---|---|---|
| POST | `/internal/v1/extract` | `document.write` |
| POST | `/internal/v1/generate` | `draft.write` |
| POST | `/internal/v1/validate` | `validation.run` |
| POST | `/internal/v1/knowledge/retrieve` | tenant-контекст |
| GET/POST | `/internal/v1/knowledge/documents` | чтение / `knowledge.manage` |
| GET | `/internal/v1/knowledge/documents/{id}` | tenant-контекст |
| POST | `/internal/v1/knowledge/documents/{id}/versions` | `knowledge.manage` |
| POST | `/internal/v1/knowledge/documents/{id}/versions/{version}/approve` | `knowledge.manage` |
| GET/POST | `/internal/v1/knowledge/rules` | чтение / `knowledge.manage` |
| GET/POST | `/internal/v1/models` | чтение / `knowledge.manage` |
| POST | `/internal/v1/inference` | tenant-контекст |
| GET | `/healthz`, `/readyz`, `/metrics` | без авторизации (внутренняя сеть) |

Синхронные вызовы **не** публикуют события. Длительные задания приходят
сообщениями `document.extract.requested.v1`, `generation.requested.v1`,
`validation.requested.v1` в очередь `intelligence.commands`.

## Зависимости

Зафиксированы в `requirements.txt`; для каждого пакета указано, проверена ли
версия в текущем окружении (`[verified]`) или выбрана офлайн (`[pinned]`).
Сеть и `pip install` в среде разработки были недоступны, поэтому production-
сборку нужно один раз выполнить в среде с сетью и зафиксировать lock.

## Docker

```powershell
docker build -f services/intelligence/Dockerfile -t ocenka/intelligence:local .
```

Образ: `python:3.13-slim`, непривилегированный пользователь UID/GID 10001,
`tini` для корректного SIGTERM, `tesseract-ocr` (+`rus`) для OCR (сама OCR
выключена флагом `OCR_ENABLED`). Для сборки без OCR:
`--build-arg INSTALL_OCR=false`.
