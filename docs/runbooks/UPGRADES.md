# Runbook: обновление и миграции

## Принципы

- Миграции **forward-only**: откат — восстановление из backup, а не downgrade.
- Миграции выполняет владелец схемы (`ocenka_<svc>_owner`), не runtime-роль.
- Перед миграцией: backup (`make backup`), затем `make migrate`.
- Одна миграция — одно логическое изменение; checksum фиксируется в
  `schema_migrations`, изменение применённой миграции запрещено (раннер упадёт).

## Порядок обновления

```bash
git pull
make backup            # обязательно
make migrate           # применить новые миграции всех сервисов
make up                # пересобрать и перезапустить
make smoke
make test-e2e
```

Если миграция упала: контейнеры не поднимаются с новой версией; исправить
миграцию (новая версия файла или следующая миграция), повторить. При
необходимости — восстановить дамп и вернуться на предыдущий тег.

## Порядок применения к сервисам

`control` → `core` → `market` → `valuation` → `intelligence` → `report`.
Причина: контракты событий и ссылки на сущности; но breaking-изменения не
должны попадать в один релиз без ADR (используйте `.v2` routing keys).

## ClickHouse

DDL — `services/market/migrations/clickhouse/*.sql`, применяется
`docker compose run --rm market migrate`. Изменение ключей сортировки/партиций
требует новой таблицы и переноса (`INSERT SELECT`) — задокументировать в
`MARKET_DATA_PLATFORM.md`, выполнить на копии.

## Проверки после обновления

- `make status` — все healthy; `make smoke`.
- `SELECT version FROM schema_migrations ORDER BY applied_at DESC` в каждой БД.
- Отсутствие ошибок в логах: `make logs core` и т.д.
- Квоты/лицензии: `GET /organizations/{id}/usage`.

## Откат

1. Остановить новые контейнеры (`make down`).
2. Восстановить PostgreSQL из backup (`scripts/restore-test.sh` — проверить на
   отдельном окружении; production — по процедуре восстановления).
3. Развернуть предыдущий образ/тег.
4. При откате после публикации рыночных данных — не откатывать ClickHouse
   вручную: использовать replay/manifest (см. BACKUP_RESTORE.md).
