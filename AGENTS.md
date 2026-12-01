# AGENTS.md — постоянные правила работы над Ocenka

Документ обязателен для любого агента и разработчика, работающего в этом
репозитории. Он дополняет техническое задание и не отменяет его.

## Что это за проект

`Ocenka` — B2B SaaS-платформа для оценщиков недвижимости. Приложение
мигрирует из монолита (Node.js + SQLite + `data.js` + localStorage) в
микросервисную архитектуру ровно из **шести** прикладных сервисов.

- Техническое задание: `docs/AGENT_SPEC_v2.md` (обязательный источник истины).
- Архитектура: `docs/architecture/TARGET_ARCHITECTURE.md`,
  `SERVICE_BOUNDARIES.md`, `DATA_OWNERSHIP.md`, `SERVICE_CONVENTIONS.md`.
- Состояние работ и матрицы MS/AC: `docs/IMPLEMENTATION_STATUS.md`.
- Исходное состояние (baseline): `docs/audit/CURRENT_STATE.md`,
  `docs/audit/VALUATION_FORMULAS.md`, `docs/audit/FUNCTIONAL_MATRIX.md`.

## Шесть сервисов и стек

| Сервис | Стек | Каталог | Порт |
|---|---|---|---|
| core | Go | `services/core` | 8081 |
| control | Go | `services/control` | 8082 |
| market | Go | `services/market` | 8083 |
| valuation | Go | `services/valuation` | 8084 |
| intelligence | Python/FastAPI | `services/intelligence` | 8085 |
| report | Python/FastAPI | `services/report` | 8086 |

Инфраструктура: PostgreSQL 16 + PostGIS, ClickHouse, MinIO (S3), RabbitMQ,
Dex (OIDC), Caddy. **Седьмой прикладной сервис не добавлять.**

## Жёсткие правила

1. **Не выдумывать факты, формулы, результаты тестов и производительность.**
   Всё, что заявлено как выполненное, должно иметь команду воспроизведения и
   фактический вывод. Нет данных — писать «не проверено», «blocked».
2. **Не затирать пользовательские изменения.** Рабочее дерево может содержать
   незакоммиченные правки; перед перезаписью файла — прочитать его. Если файл
   заменяется архитектурно (например `compose.yaml`), сохранить копию в
   `legacy/` и зафиксировать в ADR.
3. **Сохранять математику оценки.** Формулы сравнительного/доходного/
   затратного подходов переносятся 1:1 из существующего кода
   (`docs/audit/VALUATION_FORMULAS.md`), без «улучшений» и пересчёта
   эталонов. Расхождения документируются тестами.
4. **Данные и арендаторы.** Любая tenant-owned таблица: `tenant_id NOT NULL`,
   индекс с `tenant_id`, RLS с `FORCE ROW LEVEL SECURITY`. Проверка
   принадлежности объекта — на уровне приложения, независимо от RLS.
   `X-Tenant-Id` из интернета не принимается.
5. **Секреты только в env.** `.env.example` без реальных значений;
   `.env` и `infrastructure/identity/dex/config.generated.yaml` не коммитятся.
6. **Внешние сервисы.** LLM/OCR по умолчанию выключены. Их отсутствие не должно
   ломать сквозной сценарий: работает детерминированная генерация.
7. **Инфраструктура обязательна.** ClickHouse, PostGIS, S3/Parquet, RabbitMQ
   используются реальными операциями, а не имитацией.
8. **Миграции forward-only.** Одна миграция — одно изменение. Данные не удалять
   без явного разрешения.
9. **Документация по ходу.** После значимой итерации обновлять
   `docs/IMPLEMENTATION_STATUS.md` (факты, команды, результаты, остаток).

## Рабочий процесс

```powershell
.\scripts\tasks.ps1 bootstrap      # .env + конфигурация Dex (идемпотентно)
.\scripts\tasks.ps1 up-infra       # PostgreSQL/ClickHouse/MinIO/RabbitMQ/Dex
.\scripts\tasks.ps1 migrate        # миграции всех сервисов
.\scripts\tasks.ps1 up             # собрать и запустить всё
.\scripts\tasks.ps1 smoke          # живость и базовые проверки
.\scripts\tasks.ps1 test           # unit-тесты
.\scripts\tasks.ps1 test-integration
.\scripts\tasks.ps1 test-e2e
```

На Linux/CI те же команды доступны через `make` (`make up`, `make migrate`, ...).

### Go-окружение (важно)

Системные каталоги кеша недоступны в песочнице, поэтому **всегда**:

```powershell
. .\scripts\dev\goenv.ps1
```

или используйте `scripts/tasks.ps1`, который выставляет переменные сам
(`GOCACHE`, `GOMODCACHE`, `GOPATH`, `GOTMPDIR` → `.cache/`).

## Границы владения кодом

- `services/<name>/**` — только владелец сервиса.
- `libs/go/**` — общие технические библиотеки (не бизнес-логика). Менять
  осторожно и согласованно: от них зависят все сервисы.
- `contracts/**` — контракты; ломающие изменения требуют ADR и обновления
  потребителей.
- `compose.yaml`, `Makefile`, `scripts/**` — инфраструктура платформы.
- `apps/web/**` — frontend; не меняет `ui_kits/**` (это исходный UI-кит).

## Проверки перед завершением

- `go build ./libs/... ./services/...`, `go test ./libs/... ./services/...`.
- `\scripts\tasks.ps1 lint` (gofmt, go vet, py_compile).
- `\scripts\tasks.ps1 test-e2e` — сквозной сценарий раздела 12.1 ТЗ.
- Отсутствие секретов в дереве: `git status`, поиск `change-me`/паролей.
- Обновлённый `docs/IMPLEMENTATION_STATUS.md` без ложных «done».

## Полезные ссылки

- `docs/architecture/MARKET_DATA_PLATFORM.md` — рынок, ClickHouse, ETL.
- `docs/runbooks/` — backup/restore, DLQ, обновления, IdP, LLM.
- `docs/performance/MARKET_BENCHMARK.md` — нагрузочные испытания.
