# Runbook: импорт данных существующего приложения (AC16)

Перенос данных монолита (SQLite + localStorage) в платформу. Исходные данные
**не изменяются и не удаляются**; импорт можно повторять.

## Что переносится

| Legacy (SQLite) | Куда | Что происходит |
|---|---|---|
| `requests` (заявки/канбан) | `core.projects` | код = legacy id (`03-####`), статус маппится в workflow, ревизия 1 |
| `appraisal_objects` | `core.assets` + `core.assignments` | характеристики, кадастровый номер, площадь, дата/цель/заказчик |
| `object_documents` | `core.documents` | **только метаданные**: файлов в репозитории нет → `status=rejected`, причина `legacy_metadata_only`; sha256 — детерминированный маркер |
| `analogs` + `analog_adjustments` | `core.comparable_snapshots` | статус `approved`, полный снимок в `snapshot`, корректировки внутри снимка |
| `clients`, `users` | — | пароли не переносятся (вход через OIDC); клиенты входят в `assignment.customer` |
| `calculation_settings`, `calculation_comparable_rows`, `valuation_results` | — | **не копируются**: расчёт воспроизводится методикой valuation, а не переносом результата |
| `analytics_properties` | — | **не импортируется**: в legacy нет даты наблюдения и источника; публикация в ClickHouse без них исказила бы рыночные данные (решение владельца данных) |
| `fso_items`, `report_sections`, `kpis`, `nav_items` | — | презентационные данные старого UI, в новой модели не используются |

Все неперенесённые записи перечислены в отчёте (`import-report.json`) с
причиной — молча ничего не теряется.

## Порядок

```powershell
# 1. Экспорт SQLite → JSON (исходная БД только читается)
node scripts/legacy-import/export.mjs

# 2. Пробный прогон: план и отчёт, без записи
make legacy-import TENANT=<uuid> DRY_RUN=1

# 3. Реальный импорт
make legacy-import TENANT=<uuid>

# 4. Повторный запуск — идемпотентен (все записи «existing»)
make legacy-import TENANT=<uuid>
```

Отчёт: `.cache/legacy-export/import-report.json` — счётчики по сущностям
(`read/inserted/existing/skipped/failed`), карта `legacy id → новый UUID`,
заметки и ошибки. При любой ошибке инструмент завершается с кодом 1.

## localStorage

10 ключей старого интерфейса (`docs/audit/CURRENT_STATE.md`) автоматически не
читаются. Перенос — явным действием пользователя: экспорт JSON из браузера и
загрузка через API с проверкой владельца и организации. Автоматический импорт
не реализован (нет доступа к браузерным данным с сервера).

## Проверка после импорта

```sql
-- ocenka_core
SELECT count(*) FROM projects WHERE code LIKE '03-%';          -- 7 в тестовом наборе
SELECT count(*) FROM documents d JOIN projects p ON p.id=d.project_id
  WHERE p.code LIKE '03-%' AND d.status='rejected';            -- 4 (метаданные)
SELECT count(*) FROM comparable_snapshots c JOIN projects p ON p.id=c.project_id
  WHERE p.code LIKE '03-%';                                    -- 4
```

Ожидаемые значения для текущего тестового набора: projects=7, assets=1,
assignments=1, documents=4, comparables=4; повторный запуск — `inserted=0`,
`existing` равен количеству строк.

## Ограничения

- Бинарные файлы документов отсутствуют в репозитории — перенести их нельзя;
  записи помечены `rejected` с причиной, чтобы это было видно в UI, а не
  выглядело как загруженный документ.
- `analytics_properties` требует решения: либо добавить дату наблюдения и
  источник, либо явно оставить данные только в legacy.
- Импорт выполняется прямыми SQL-вставками под ролью-владельцем с проверкой
  арендатора; доменные инварианты (workflow, аудит) для исторических записей не
  переигрываются — это зафиксировано в отчёте.
