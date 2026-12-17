# Серверные бэкапы Ocenka (SERVER_BACKUP)

> Обновлено 2026-12-16 16:40 UTC после переноса PostgreSQL на HDD
> `/mnt/ocenka-data` и запуска полной выгрузки ADS (~199,45 млн версий).
> Актуальная схема — **tiered**: ежедневный `core` и недельный `full`;
> бэкапы пишутся на HDD `/mnt/ocenka-data/backups/ocenka`, старые копии в
> `/opt/backups/ocenka` (SSD) оставлены как legacy и больше не обновляются.
> Пароли и токены в документе не приводятся.
>
> **Секреты.** В новых бэкапах лежат: `secrets/env` (`.env`, включая
> `ADS_API_TOKEN`, `POSTGRES_*`, `CLICKHOUSE_*`, `S3_*`, `INTERNAL_SERVICE_TOKEN`),
> `secrets/dex-config.generated.yaml`, `configs/` (Caddyfile, netdata/go.d с DSN
> PostgreSQL, health/notify-конфиги, systemd/journald units, compose, scripts),
> полнотекстовые дампы с хешами паролей ролей PostgreSQL и MinIO-архив
> (`.minio.sys`, `.root_user`, `.root_password`). Всё root-only (`0700/0600`);
> не коммитить, хранить off-host в шифрованном виде, не пересылать в открытом
> виде. `full`-дамп дополнительно содержит все bulk-данные ADS.

## 1. Зачем изменена схема

До 2026-12-16 действовала схема: ежедневный полный `pg_dumpall` + Native-дамп
всех таблиц ClickHouse + MinIO + секреты, 7 daily / 4 weekly на SSD
`/opt/backups/ocenka`. При ~199 млн строк ADS это перестаёт помещаться и
становится слишком тяжёлым:

- `ads_versions` уже занимает основную часть `ocenka_market`: при 157 тыс.
  полученных строк (16:32 UTC) БД `ocenka_market` — 1 123 MB, вся PG —
  ~1,7 GB на диске. Линейная проекция на 199,45 млн строк — **~1,4 TB**
  (диапазон 1,2–1,6 TB с учётом других таблиц/индексов); оценка ведущего
  0,8–1,5 TB.
- Полный `pg_dumpall` на 16:23 UTC: 138 647 228 B gz при ~1,0 GB БД (≈14%
  от размера БД); к концу выгрузки ожидается ~0,2–0,35 TB gz. Держать 7 daily
  + 4 weekly таких дампов на HDD 1,9 TB одновременно с PG невозможно.
- ClickHouse `market` — **проекция** данных PostgreSQL/ADS; его Native-дамп
  на сотни миллионов строк не нужен для восстановления источника. Native-дампы
  ClickHouse исключены из новых бэкапов; в старых legacy-бэкапах они остаются.
- HDD 1,8 TB (1,7 TB свободно на 16:32 UTC) — единственное место под PG и
  бэкапы; регулярного off-host хранилища пока нет. Есть готовый pull-скрипт
  для шифрованной off-host копии (`scripts/backup/pull-offhost.ps1`, §6.6);
  реальную копию нужно запустить с паролем владельца и поставить в расписание.

Поэтому:

| Профиль | Запуск | PostgreSQL | ClickHouse | MinIO, секреты, конфиги | Retention |
|---|---|---|---|---|---|
| **core** (daily) | ежедневно 03:00 MSK = 00:00 UTC | `pg_dumpall` **без данных bulk ADS-таблиц**: роли, все БД/схемы, все остальные таблицы и ADS-метаданные | только `schema.sql` + `tables.tsv`, **без данных** | да | 7 daily |
| **full** (weekly) | воскресенье 04:00 MSK = 01:00 UTC | полный `pg_dumpall` (все данные, включая ADS bulk) | только схема, без данных | да | 2 weekly |

**RPO (фактически):**

- операционные данные (не-ADS БД, настройки, пользователи, ADS-метаданные,
  MinIO, секреты, конфиги) — **до 24 ч** (daily core);
- bulk-данные ADS — **до 7 дней** (weekly full). Если weekly full пропущен
  из-за нехватки места/ошибки, ADS bulk восстанавливается **повторным
  импортом из ADS API** (сейчас ETA полной выгрузки ~3 недели, см. §7);
- ClickHouse данные — **не бэкапятся**; восстанавливаются как проекция из
  PostgreSQL/ADS (см. §6.3), RPO определяется PG/ADS;
- WAL-архивирования/PITR и потоковой репликации нет; регулярная off-host
  копия пока не настроена (pull-скрипт готов, см. §6.6).

## 2. Что именно бэкапится

### 2.1. PostgreSQL

- Источник: контейнер `postgres`, `pg_dumpall -U "$POSTGRES_SUPERUSER"` (пароль
  не нужен, локальный сокет; имя суперпользователя читается из `.env`).
- Кластер: 6 прикладных БД + служебная `postgres`; 14 ролей (13 прикладных +
  `netdata_monitor`); plain SQL, gzip, восстанавливается через `psql`.
- **core**: из потока `pg_dumpall` удаляются только `COPY`-блоки (данные)
  следующих таблиц `ocenka_market`:
  `ads_versions`, `ads_listings`, `ads_price_history`, `ads_version_extras`,
  `ads_actual_checks`, `ads_api_requests`.
  Схемы/индексы/последовательности этих таблиц, все остальные таблицы всех БД
  и ADS-метаданные (`ads_sources`, `ads_categories`, `ads_param_defs`,
  `ads_cursors`, `ads_rate_limit`, `ads_state`, `ads_import_intervals`,
  `ads_import_jobs`, `ads_backfill_scans`) сохраняются. `\connect`-секции БД
  сохраняются (важно: ранняя версия фильтра их теряла; исправлено и проверено,
  в дампе 6 `\connect ocenka_*`).
- **full**: полный `pg_dumpall`, без исключений — это единственный бэкап
  bulk-данных ADS (RPO до 7 дней).
- Размеры на 16:28 UTC: core `pg_dumpall.sql.gz` — 123 257 B (6 БД, 14 ролей,
  6 `\connect`, 93 таблицы в дампе + 6 исключённых ADS = 99 таблиц после
  restore); full на 16:23 UTC — 138 647 228 B (99 таблиц, 287 474 строки в
  `COPY`; после restore — 295 974 с extension `spatial_ref_sys`).
- ADS bulk в core-бэкапе отсутствует (0 строк) — это осознанный компромисс;
  **core не является полным бэкапом ADS**.

### 2.2. ClickHouse `market`

- `schema.sql` (SHOW CREATE TABLE для всех 7 таблиц, включая `ingest_staging`,
  `schema_migrations`) и `tables.tsv` (`system.tables`: name, engine,
  total_rows, total_bytes) — только метаданные/DDL.
- **Данные ClickHouse в новых бэкапах не сохраняются.** `listings_current`,
  `listings_history`, `observation_registry`, `market_aggregates`,
  `market_dimensions` — проекция/агрегаты поверх PostgreSQL и ADS; Native-дампы
  на ~199 млн строк не помещаются в бюджет и не нужны для источника.
- Для сравнения: на 16:31 UTC CH занимает 2,4 GB на SSD; при 199 млн строк
  ожидаем рост (история/реестр) на порядки; SSD 466 GB, свободно 421 GB.
  Поэтому CH остаётся на SSD и контролируется алертом `/` (80/90%) и
  disk-guard (85%).
- Старые Native-снимки CH за 14:08–15:16 UTC лежат в legacy
  `/opt/backups/ocenka/daily/*/clickhouse/` (до 15:16 UTC, 36 MB history) и
  могут быть использованы как исторический снимок; для нового restore
  используйте PG/ADS (см. §6.3).

### 2.3. MinIO, секреты, конфиги

- MinIO: `tar -C /bitnami/minio/data -czf - .` внутри контейнера; архив
  содержит `.minio.sys`, `.root_user`, `.root_password`; на 16:23 UTC —
  138 tar-записей, 14 899 B gz; на 16:28 UTC — 106 записей (живой MinIO).
- Секреты: `secrets/env`, `secrets/dex-config.generated.yaml` (`0600`).
- Конфиги (новое, 45–46 файлов в `configs/`; на 18:24 UTC full — 45, добавлен
  `caddy/ocenka-web.Caddyfile`): `compose.yaml`, `.env.example`,
  `/etc/caddy/Caddyfile` (системный Caddy → Netdata `:19998`/`:19997`),
  `infrastructure/caddy/Caddyfile` (Caddy веб-приложения → `:8080`/`:8443`),
  `/etc/netdata/{netdata.conf,health_alarm_notify.conf}`,
  `health.d/*.conf`, `go.d/*.conf`, `go.d/sd/*.conf`,
  `/etc/systemd/journald.conf.d/ocenka.conf`, systemd units `ocenka-*`,
  `scripts/server/*`. В `configs/netdata/go.d/postgres.conf` — DSN с паролем
  `netdata_monitor`; всё root-only.
- `MANIFEST.txt`: режим, timestamp, commit, число БД/ролей, список исключённых
  ADS-таблиц (для core), CH-режим (`schema-only`), число MinIO-записей/конфигов,
  retention, предупреждение о секретах. `SHA256SUMS` — все файлы, кроме себя.

## 3. Расположение, размеры, права

Новый корень: **`/mnt/ocenka-data/backups/ocenka`** (HDD ext4
`/mnt/ocenka-data`, `rw,noatime`; `root:root 0700`, файлы `0600`).
`/mnt/ocenka-data` — отдельный диск `/dev/sdb1` (ST2000VX008, 1.8T), в
`/etc/fstab`: `UUID=67c87210-ec4d-4a99-9ad5-c9e035370f4f /mnt/ocenka-data ext4
defaults,noatime 0 2`. На нём же — PG data dir `/mnt/ocenka-data/postgres`
(1,7 GB на 16:31 UTC; старый том `ocenka_pgdata` на SSD, 608 MB, **не удалён**).

```text
/mnt/ocenka-data/backups/ocenka/
├── .backup.lock
├── state/status.env                    # состояние для heartbeat/алертов (0600)
├── daily/
│   └── 20261216T162807Z/               # core: 488K, 16:28 UTC
│       ├── MANIFEST.txt, SHA256SUMS
│       ├── postgres/pg_dumpall.sql.gz  # 123 257 B: bulk ADS data исключены
│       ├── clickhouse/{schema.sql,tables.tsv}  # без данных
│       ├── minio/minio-data.tar.gz
│       ├── secrets/{env,dex-config.generated.yaml}
│       └── configs/…                   # 36 файлов
└── weekly/
    └── 20261216T162314Z/               # full: 133M, 16:23 UTC
        ├── postgres/pg_dumpall.sql.gz  # 138 647 228 B: все данные, включая ADS
        ├── clickhouse/{schema.sql,tables.tsv}
        ├── minio/minio-data.tar.gz
        ├── secrets/…, configs/…
        └── MANIFEST.txt, SHA256SUMS
```

Фактическое состояние на 16:33 UTC:

- `daily/` — 1 (`20261216T162807Z`, 488K), `weekly/` — 2
  (`20261216T162314Z`, 133M; `20261216T182222Z`, 490M — ручной full в 18:22–18:24
  UTC после TLS/OIDC и роста данных: PG dump 512 620 256 B, MinIO 525 738 B,
  configs 45, `sha256sum -c SHA256SUMS` OK, retention 2/2); HDD занято 4,7 GB (1%),
  свободно 1,7 TB; `/` занято 26 GB (6%), свободно 421 GB.
- `ocenka-backup.timer`: следующий плановый core — `2026-12-17 00:00 UTC`;
  `ocenka-backup-full.timer`: первый плановый full — `2026-12-20 01:00 UTC`
  (вс 04:00 MSK). Ручные прогоны 16:22/16:23/16:28 UTC: core 16–17 с, full 34 с.
- Legacy `/opt/backups/ocenka` (SSD): 219M, 4 daily (14:08, 14:30, 14:39,
  15:16 UTC) старого формата с CH Native. Не обновляется, не удаляется;
  retention/очистку не применять без отдельного решения.
- `daily/20261216T162252Z` (первый core) был удалён как некорректный тестовый
  артефакт: фильтр терял `\connect`; после исправления создан
  `20261216T162807Z`, restore которого проверен. `weekly/20261216T162314Z`
  создан до этой правки, но full-дамп фильтр не использует — он корректен и
  проверен restore.

Права: `0700` на все каталоги, `0600` на файлы (umask 077; секреты/конфиги
копируются `install -m 0600`). Запуск только от root.

## 4. Файлы, расписание, эксплуатация

### 4.1. Файлы

Репозиторий (новые/изменённые, не закоммичены; коммит — ведущий):

- `scripts/server/backup.sh` — новые профили `core`/`full`, `--full-postgres`,
  HDD-корень, preflight, state, конфиги;
- `scripts/server/ocenka-backup.service` + `.timer` — daily core;
- `scripts/server/ocenka-backup-full.service` + `.timer` — weekly full;
- `scripts/server/netdata-backup-status.sh` +
  `ocenka-backup-status.service` + `.timer` — heartbeat для алертов;
- `scripts/server/ocenka-disk-guard.sh` +
  `ocenka-disk-guard.service` + `.timer` — авто-пауза ADS при >85%;
- `scripts/server/netdata-docker-restarts.sh` + units — см. SERVER_INFRA §5.3.

Установлено на сервере: `/opt/ocenka/scripts/server/*` (`0755` скрипты),
`/etc/systemd/system/ocenka-*.{service,timer}` (`0644`); таймеры enabled:
`ocenka-backup.timer`, `ocenka-backup-full.timer`,
`ocenka-backup-status.timer`, `ocenka-disk-guard.timer`,
`ocenka-docker-restarts.timer`.

### 4.2. Расписание

| Таймер | OnCalendar | Действие |
|---|---|---|
| `ocenka-backup.timer` | `*-*-* 03:00:00 Europe/Moscow` = 00:00 UTC | `backup.sh` (core) |
| `ocenka-backup-full.timer` | `Sun *-*-* 04:00:00 Europe/Moscow` = Sun 01:00 UTC | `backup.sh --full-postgres` |
| `ocenka-backup-status.timer` | каждую минуту | heartbeat в StatsD (127.0.0.1:8125) |
| `ocenka-disk-guard.timer` | каждые 5 минут (`*:0/5:00`) | проверка диска / авто-пауза ADS при >85% |

`Persistent=true` у backup/full; full запускается через час после daily
(чтобы не пересекаться). Общий `flock -n` на `.backup.lock`: параллельный
запуск завершается ошибкой. Полный full может идти часами; `TimeoutStartSec=20h`.
Если full затянулся дольше ~23 ч, следующий daily упадёт по lock и поднимет
`ocenka_backup_core_failed`/`stale` — следить за журналом.

### 4.3. Ручной запуск и проверка

```bash
# daily core
sudo systemctl start ocenka-backup.service
systemctl show -p Result -p ExecMainStatus --value ocenka-backup.service
sudo journalctl -u ocenka-backup.service -n 80 --no-pager

# weekly full (вручную; осторожно: объём ~вся PG, займёт место/время)
sudo systemctl start ocenka-backup-full.service
sudo journalctl -u ocenka-backup-full.service -n 80 --no-pager

# напрямую (для тестового корня)
sudo /opt/ocenka/scripts/server/backup.sh
sudo /opt/ocenka/scripts/server/backup.sh --full-postgres

# последние артефакты и checksums
DC=$(sudo find /mnt/ocenka-data/backups/ocenka/daily -mindepth 1 -maxdepth 1 -type d -name '20*T*Z' | sort | tail -1)
WF=$(sudo find /mnt/ocenka-data/backups/ocenka/weekly -mindepth 1 -maxdepth 1 -type d -name '20*T*Z' | sort | tail -1)
echo "$DC $WF"; sudo cat "$DC/MANIFEST.txt"
(cd "$DC" && sudo sha256sum -c SHA256SUMS)
sudo gzip -t "$DC/postgres/pg_dumpall.sql.gz" "$DC/minio/minio-data.tar.gz"

# state/heartbeat/алерты
sudo cat /mnt/ocenka-data/backups/ocenka/state/status.env
sudo journalctl -u ocenka-backup-status.service -n 5 --no-pager
curl -sS http://127.0.0.1:19999/api/v1/alarms | jq '.alarms'
curl -sS http://127.0.0.1:19999/api/v1/alarm_log | jq -c '.[]|select(.name|test("^ocenka_(disk|sdb|backup)"))'
sudo journalctl --namespace=netdata --since '1 hour ago' | grep -E 'netdata (WARNING|CRITICAL|CLEAR)|ocenka_(backup|disk|sdb)'
```

### 4.4. Поведение и защита

- `set -euo pipefail`, `umask 077`, без `set -x`; пароли читаются из `.env`
  построчно (`POSTGRES_SUPERUSER`, `CLICKHOUSE_*`) и не печатаются; пароль CH
  передаётся через `docker compose exec -e NAME` (без значения в argv).
- Запись в `.tmp-<TS>` внутри `daily/`/`weekly/`, затем атомарный `mv`; при
  ошибке trap пишет состояние `failed` и удаляет временный каталог.
- `full`: **preflight свободного места** до дампа. Оценка:
  `prev_full_size × 1.25 + 50 GB`, минимум **180 GB** (настройки
  `OCENKA_BACKUP_FULL_MIN_FREE_GB`, `OCENKA_BACKUP_FULL_HEADROOM_GB`). Если
  места мало, скрипт удаляет самые старые weekly-full (только их, не daily и не
  legacy) до появления запаса; если всё равно мало — full **пропускается**
  (`FULL_LAST_STATUS=skipped_space`), пишется ошибка, exit 1; core продолжает
  работать. Это защита HDD/PG от переполнения, но означает отсутствие свежего
  ADS-бэкапа — нужен off-host/расширение HDD или ручной full после освобождения.
- `core`: preflight минимум 2 GB; после успеха оставляет 7 последних daily;
  `full`: после успеха оставляет 2 последних weekly. Удаляются только каталоги
  `YYYYMMDDTHHMMSSZ` в своих каталогах.
- `OCENKA_BACKUP_ROOT`, `OCENKA_BACKUP_TS`, `OCENKA_BACKUP_KEEP_DAILY`,
  `OCENKA_BACKUP_KEEP_WEEKLY`, `OCENKA_BACKUP_EXCLUDED_ADS_TABLES` — для
  тестов/настройки; в units не заданы.
- `core` — быстрый (16–17 с): читает только небольшие таблицы; `full` читает
  всю PG и грузит HDD; на 199 млн строк ожидаемо часы и конкуренция с ADS
  backfill по I/O. Запускать full в воскресенье 01:00 UTC (после daily).

### 4.5. Ёмкость и когда full перестанет помещаться

На 16:32 UTC: PG 1,7 GB (БД `ocenka_market` 1 123 MB), full-дамп 138,6 MB gz
(≈14% от БД), HDD занято 1,8 GB. При росте PG до 1,2–1,6 TB и full-дампе
~0,2–0,35 TB (сжатие может ухудшиться):

- PG 1,2 TB + 2 full (~0,33–0,5 TB) ≈ 1,53–1,7 TB — впритык, но при текущем
  коэффициенте сжатия ещё помещается; при 1,4 TB + 2 full (~0,4–0,6 TB) —
  на грани 1,8 TB;
- PG 1,5 TB + 2 full (~0,42–0,6 TB) = 1,92–2,1 TB — **не влезает**;
- auto-pause при 85% HDD (~1,53 TB занято, ~0,27 TB свободно) остановит ADS,
  но full на ~0,3 TB может уже не поместиться; preflight его пропустит.
- Вывод: при приближении PG к ~1,2–1,4 TB нужно **off-host хранилище**
  (внешний диск/S3/сеть) или расширение HDD; иначе останется только core
  (без ADS bulk) + повторный импорт ADS. Порог 85% выбран с запасом ~15% на
  служебные нужды и возможный full; 80% — warning, 90% — critical.
- Не удалять старый том `ocenka_pgdata` (608 MB, SSD) и legacy-бэкапы без
  отдельного решения.

## 5. Мониторинг бэкапов и диска

### 5.1. Heartbeat и health-алерты

`backup.sh` обновляет `/mnt/ocenka-data/backups/ocenka/state/status.env`
(`CORE_LAST_SUCCESS_EPOCH`, `CORE_LAST_STATUS`, `FULL_LAST_SUCCESS_EPOCH`,
`FULL_LAST_STATUS`, пути, ошибки). `netdata-backup-status.sh` каждую минуту
читает state и отправляет StatsD-gauges:

- `ocenka.backup.core_age_seconds`, `ocenka.backup.core_last_status`;
- `ocenka.backup.full_age_seconds`, `ocenka.backup.full_last_status`.

Netdata chart IDs: `statsd_ocenka.backup.core_age_seconds_gauge`,
`statsd_ocenka.backup.core_last_status_gauge`,
`statsd_ocenka.backup.full_age_seconds_gauge`,
`statsd_ocenka.backup.full_last_status_gauge` (dimension `gauge`).
Health-файл `/etc/netdata/health.d/ocenka-storage.conf` (0644):

| Алерт | Chart ID | Условие | every / delay |
|---|---|---|---|
| `ocenka_backup_core_failed` | `statsd_ocenka.backup.core_last_status_gauge` | `$gauge < 1` | 1m / up 2m, down 5m |
| `ocenka_backup_stale` | `statsd_ocenka.backup.core_age_seconds_gauge` | warn `> 93600` (26ч), crit `> 172800` (48ч) | 5m / up 5m, down 15m |
| `ocenka_backup_full_failed` | `statsd_ocenka.backup.full_last_status_gauge` | `$gauge < 1` (failed или skipped_space) | 5m / up 5m, down 15m |
| `ocenka_backup_full_stale` | `statsd_ocenka.backup.full_age_seconds_gauge` | warn `> 777600` (9д), crit `> 1382400` (16д) | 5m / up 30m, down 2h |

Все — `to: sysadmin` → `SEND_SYSLOG` + `SEND_CUSTOM` → `alerts.log` и
`journalctl --namespace=netdata`. При пропуске full из-за места `full_last_status=0`
и растёт `full_age`; алерты сработают. После первого запуска 16:22–16:28 UTC
все четыре алерта загружены и `CLEAR` (`1 status`, age в секундах).

### 5.2. Диск и SMART

- `ocenka_disk_root_usage` (`disk_space./`) и `ocenka_disk_data_usage`
  (`disk_space./mnt/ocenka-data`): warn `>=80%`, crit `>=90%`, every 1m,
  delay up 5m/down 15m; формула `$used*100/($avail+$used)` (как stock).
- `ocenka_sdb_smart_status` (`smartctl.device_sdb_type_sat_smart_status`,
  `$failed > 0`, crit), `ocenka_sdb_smart_temperature` (warn 50°C/crit 55°C),
  `ocenka_sdb_smart_pending` (`current_pending_sector > 0`),
  `ocenka_sdb_smart_reallocated` (`reallocated_sector_ct > 0`),
  `ocenka_sdb_smart_offline_uncorrectable` (`offline_uncorrectable > 0`).
- В Netdata также есть stock `disk_space_usage` на `disk.space` (первый
  warning при 90%, далее гистерезис 80%; crit 98% и avail<5 GB). Наши алерты
  дают явные 80/90 для `/` и `/mnt/ocenka-data`; на 90% возможны два
  уведомления (stock + custom) — это ожидаемо.
- Проверка доставки: временные selftest-алерты на тех же chart ID (16:25–16:26
  UTC) подняли WARNING для диска, SMART sdb и backup-графиков; записи в
  `alerts.log` и syslog подтверждены; selftest-файл удалён, Netdata
  перезапущен, активных алертов нет (warning 0, critical 0 на 16:37 UTC).
  Актуальные значения: `/` 5.30%, HDD 0.10%, SMART sdb PASSED,
  34–35°C, pending/reallocated/offline = 0.

### 5.3. Disk guard — авто-пауза ADS при >85%

`scripts/server/ocenka-disk-guard.sh` + `ocenka-disk-guard.timer` (каждые 5 мин,
root). Логика:

1. `df` для `/` и `/mnt/ocenka-data`; если любой **> 85%** (порог
   `OCENKA_DISK_GUARD_THRESHOLD`), идёт в внутренний API market
   (`127.0.0.1:8083/internal/v1/ads/overview`) с service token из `.env`
   (curl-config во временном 0600-файле, токен не в argv/логах) и tenant UUID
   (из `CORE_DEFAULT_TENANT_ID` или первый не-nil tenant в `ocenka_control`).
2. Читает `import.paused`. Если уже `true` — **no-op**, ничего не пишет.
3. Иначе `POST /internal/v1/ads/control {"action":"pause"}`; проверяет
   `paused==true`; пишет причину в `/var/backups/ocenka-alerts/alerts.log`
   (`name=ocenka_disk_guard`, значения `/=…%`, `/mnt/ocenka-data=…%`) и в
   syslog (`logger`), завершает работу. **Авто-resume отсутствует** — после
   разбора/освобождения места импорт возобновляется вручную (админ-панель
   «Импорт объявлений» → старт, либо `POST /api/v1/market/ads/control
   {"action":"start"}` / внутренний control). Пока использование >85%, guard
   снова поставит паузу после ручного старта.
4. Если API недоступен/ошибка — пишет `ERROR`-строку в `alerts.log`, exit 1;
   повтор через 5 мин.

**Live-проверка (согласована с ведущим) 2026-12-16 16:28:35–16:28:38 UTC:**
запуск с `OCENKA_DISK_GUARD_THRESHOLD=0` (принудительно; боевой порог 85%):
`paused false` → pause → `paused true`, `pause_reason=manual`, в `alerts.log`
добавлена строка `ocenka_disk_guard`; повторный запуск — `ADS already paused
(reason=manual); no-op`, новых строк в `alerts.log` нет; затем `{"action":"start"}`
→ `paused=false`, `ads_state.paused=false`, `worker_heartbeat` обновился,
backfill `pages 131→132`, `rows 132000`, импорт продолжился. `market` не
перезапускался. Штатный запуск таймера 16:30 UTC: `/` 5.30%, HDD 0.10% —
действий нет. Порог 85% согласован с алертами 80/90 и запасом под full:
на 85% HDD свободно ~0,27 TB.

## 6. Проверка восстановления

Все тесты — во временных контейнерах/БД, production не изменялся; временные
объекты удалены. Полный код сверки — в истории задачи; ниже — методика и
фактические результаты.

### 6.1. PostgreSQL — core (PASSED, 2026-12-16 16:29 UTC)

Бэкап `daily/20261216T162807Z/postgres/pg_dumpall.sql.gz` (123 257 B gz).
Восстановление в `ocenka-restore-core` (`--network none`, PostGIS 16-3.4,
`POSTGRES_USER=ocenka_admin`, trust, ждём две готовности) — **7 с, exit 0,
stderr пуст**. Результат:

- 99 таблиц после restore (93 в дампе + 6 исключённых ADS с пустыми данными);
  **все 99 совпали** с ожидаемыми: 92 non-extension таблицы — точно по `COPY`
  (1 160 строк), 6 ADS bulk = **0**, `spatial_ref_sys` = 8 500 (создаётся
  PostGIS, в дампе 0);
- ADS-метаданные восстановлены: `ads_sources` 7, `ads_categories` 10,
  `ads_param_defs` 128, `ads_import_jobs` 35, `ads_import_intervals` 503,
  `ads_backfill_scans` 7, `ads_state` 6, `ads_rate_limit` 1, `ads_cursors` 6;
  `ads_versions`/`ads_listings`/`ads_price_history`/`ads_version_extras`/
  `ads_actual_checks`/`ads_api_requests` — 0;
- роли: 14 = 14, списки совпали (включая `netdata_monitor`).

**Смысл:** core восстанавливает рабочую систему, пользователей, лицензии,
шаблоны, настройки и ADS-метаданные, но **не** bulk-историю ADS. После такого
restore ADS-история пуста; её нужно импортировать заново (или использовать
full-бэкап). `ads_backfill_scans`/`ads_state` восстанавливаются как в снимке;
перед запуском ADS на восстановленном кластере проверить/сбросить состояние
выгрузки (иначе воркер может продолжить с сохранённого курсора).

### 6.2. PostgreSQL — full (PASSED, 2026-12-16 16:30 UTC)

Бэкап `weekly/20261216T162314Z/postgres/pg_dumpall.sql.gz` (138 647 228 B gz).
Восстановление в `ocenka-restore-full` (те же условия) — **49 с, exit 0,
stderr пуст**. Результат:

- 99 таблиц; **все 98 non-extension таблиц совпали с дампом точно** по
  `COPY`-строкам (287 474 строки в дампе); `spatial_ref_sys` — 8 500
  (extension); итого восстановлено 295 974 строки;
- ADS-данные восстановлены (снимок 16:23 UTC): `ads_versions` 140 205,
  `ads_listings` 60 481, `ads_price_history` 79 611, `ads_version_extras` 2 663,
  `ads_actual_checks` 3 015, `ads_import_intervals` 496, `ads_import_jobs` 34,
  `ads_api_requests` 500, `ads_backfill_scans` 7; (production на 16:32 UTC уже
  больше — живой backfill);
- роли: 14 = 14, списки совпали; временный контейнер удалён.

**RPO ADS ≤ 7 дней** (при условии, что weekly full выполнился). Полный restore
проверен на текущем объёме; на 199 млн строк время/место не измерялись —
ожидаемо десятки минут–часы и ~0,2–0,35 TB gz.

### 6.3. Как восстановить PostgreSQL

Только в **чистый** кластер/новый том; restore поверх существующего не
проверялся и не рекомендуется. Порядок (адаптировать `<TS>` и `POSTGRES_USER`):

```bash
REPO=/opt/ocenka
DUMP=/mnt/ocenka-data/backups/ocenka/weekly/<TS>/postgres/pg_dumpall.sql.gz   # full
# или .../daily/<TS>/postgres/pg_dumpall.sql.gz                               # core
NAME=ocenka-restore-test
docker rm -f "$NAME" 2>/dev/null || true
docker run -d --name "$NAME" --network none \
  -e POSTGRES_HOST_AUTH_METHOD=trust \
  -e POSTGRES_USER=ocenka_admin -e POSTGRES_DB=postgres \
  postgis/postgis:16-3.4
# ждать ДВЕ строки 'database system is ready to accept connections' (PostGIS init)
for i in $(seq 1 60); do
  cnt=$(docker logs "$NAME" 2>&1 | grep -c 'database system is ready to accept connections' || true)
  [ "$cnt" -ge 2 ] && docker exec "$NAME" pg_isready -U ocenka_admin -d postgres -q && break
  sleep 1
done
sudo gzip -dc "$DUMP" | grep -vx 'CREATE ROLE ocenka_admin;' \
  | docker exec -i "$NAME" psql -U ocenka_admin -d postgres -v ON_ERROR_STOP=1 -q
```

Особенности: PostGIS init (две готовности); `GRANT pg_monitor ... GRANTED BY
ocenka_admin` требует инициализировать временный кластер тем же
суперпользователем и исключить дублирующий `CREATE ROLE`; `spatial_ref_sys`
создаётся расширением (8 500 строк); для аварийного DR — новый том/кластер,
не запуская прикладные сервисы, затем восстановить дамп и поднять стек.
Полный DR на реальном стеке не выполнялся.

### 6.4. ClickHouse, MinIO, секреты

- **ClickHouse:** новые бэкапы содержат только `schema.sql` + `tables.tsv`;
  данных нет. Это проекция PG/ADS; после восстановления PostgreSQL нужно
  поднять стек/ADS и пересобрать проекцию/агрегаты (ADS replay + штатный
  `RebuildAggregates`/`RebuildDimensions`; полный rebuild-скрипт для 199 млн
  строк не проверялся). Старые Native-снимки CH (до 15:16 UTC) есть в legacy
  `/opt/backups/ocenka`; старый тест restore пяти таблиц (14:39 UTC) проходил,
  но к новой схеме не относится. RTO/RPO CH определяются PG/ADS; полный
  restore всего `market` не измерялся.
- **MinIO:** проверены `gzip -t`, `tar -tzf` (106/138 записей) и наличие
  `.minio.sys/format.json`; полный restore в новый MinIO не выполнялся.
- **Секреты/конфиги:** `sha256sum -c SHA256SUMS` для core и full — OK;
  `gzip -t` дампов — OK; `secrets/` и `configs/` root-only. Восстановление:
  `secrets/env` → `/opt/ocenka/.env` (0600); `secrets/dex-config.generated.yaml`
  → `infrastructure/identity/dex/config.generated.yaml`; `configs/` — по
  назначению (Caddy, netdata, systemd); после восстановления проверить/
  перегенерировать OIDC-секреты при подозрении на утечку.

### 6.5. Итог тестов

| Проверка | Результат |
|---|---|
| core backup 16:28 UTC | success, 17 с, 488K; 6 БД, 14 ролей; bulk ADS data исключены |
| core backup через systemd (22:46–22:48 UTC) | `systemctl start ocenka-backup.service`: Result=success, exit 0, 2 мин 17 с (активный скан); `daily/20261216T224629Z`, 1,2 МБ, SHA OK; retention 4/7; heartbeat/status обновлены |
| автоматический daily core (00:00–00:02 UTC 17.12) | таймер сработал; `daily/20261217T000001Z`, 1,2 МБ, SHA OK; retention 5/7 |
| core backup после B9 (01:29–01:32 UTC 17.12) | `systemctl start ocenka-backup.service`: success, 3 мин 18 с; `daily/20261217T012913Z`, 1,5 МБ, SHA OK; retention 6/7; включает report DB с миграцией 0005 и шаблон v2 в MinIO |
| core restore temp PG | PASSED, 7 с; 99 таблиц; 6 ADS bulk = 0; ADS metadata; 14 ролей; `spatial_ref_sys` 8500 |
| full backup 16:23 UTC | success, 34 с, 133M; PG dump 138 647 228 B; CH schema-only; MinIO 138 entries |
| full restore temp PG (16:30) | PASSED, 49 с; 98 non-extension таблиц точно; 295 974 строки; ADS 140 205/60 481/79 611…; 14 ролей |
| full backup 18:22–18:24 UTC | success, 490M; PG dump 512 620 256 B; 45 configs; `sha256sum -c` OK; retention 2/2 |
| **full restore temp PG (18:38 UTC)** | **PASSED, 164 с**; 6 прикладных БД; `ocenka_market`: 31 таблица, 743 088 версий, 230 293 listings, 12 972 extras, 1 345 запросов, 16 сканов; `ocenka_core`: 2 проекта, 6 отчётов, 8 артефактов; `ocenka_control` 18 / `valuation` 8 / `intelligence` 11 / `report` 7 таблиц; `spatial_ref_sys` 8500; temp-контейнер удалён |
| full backup 21:05–21:08 UTC | success, **963M**; PG dump **1 008 013 634 B**; MinIO 520 651 B; CH schema содержит 0015; `sha256sum -c` OK; retention 2/2 (18:22, 21:05); HDD 8,0 ГБ |
| **full restore temp PG (21:13 UTC)** | **PASSED, 286 с**; 6 прикладных БД; `ocenka_market`: 31 таблица, **1 359 152 версии**, 457 417 listings, 24 040 extras, 2 171 запрос, 16 сканов, 10 категорий; `ocenka_core`: 2 проекта, 6 отчётов, 8 артефактов; `control` 18 / `valuation` 8 / `intelligence` 11 / `report` 7 таблиц; `spatial_ref_sys` 8500; temp-контейнер удалён |
| full backup через systemd (02:17–02:25 UTC 17.12) | `systemctl start ocenka-backup-full.service`: success, 8 мин 05 с; `weekly/20261217T021728Z` — **2,3 ГБ**, SHA OK; retention 2/2 (21:05, 02:17); HDD 18 ГБ |
| off-host 02:26 UTC 17.12 | weekly `021728Z` (59 файлов) + daily `012913Z` (54 файла) SHA OK; архив `ocenka-backup-20261217T022625Z.tar.gz.enc` — **2 379 924 624 Б**, sha256 `a9fee94a…`; в `D:\ocenka-offhost` 4 архива, свободно 158,5 ГБ; включает B9-шаблон/миграцию |
| core backup после CH 0016 (03:20–03:22 UTC 17.12) | success; `daily/20261217T032056Z` — 1,6 МБ, SHA OK; retention 7/7; CH schema содержит `PARTITION BY toYYYYMM(observed_at, 'Europe/Moscow')` (0016); core-only off-host 03:27: daily 59 файлов OK, архив `ocenka-core-20261217T032749Z.tar.gz.enc` — 1 191 616 Б, sha256 `623a24ba…`; 3 core-архива |
| core restore temp PG (daily 032056Z, 17.12 05:13 UTC) | **PASSED, 6 с**; databases 10, roles 28, spatial 8500; `ocenka_report`: alembic **0005**, template_versions 3, report_runs 5; `ocenka_core`: 2 проекта / 8 отчётов / 12 артефактов; `ocenka_market`: ads_versions 0 (core), scans 16; temp-контейнер удалён |
| **full restore temp PG (17.12, full 021728Z)** | **PASSED, 670 с**; dump 2 411 907 252 Б; 6 прикладных БД; `ocenka_market`: 31 таблица, **3 421 759 версий**, 1 188 444 listings, 31 674 extras, 4 262 запроса, 16 сканов, 10 категорий; `ocenka_core`: 2 проекта, 8 отчётов, 12 артефактов; control 18 / valuation 8 / intelligence 11 / report 7 таблиц; roles 28, databases 10, `spatial_ref_sys` 8500; temp-контейнер удалён |
| manual full backup (12:52–13:05 UTC 17.12) | success, **12 мин 33 с**; `weekly/20261217T125256Z`; pg_dumpall **3 735 673 981 Б** (6,7 млн версий + orphan до очистки); weekly 2/2; SHA OK; HDD 1,7 ТБ free |
| manual core backup (13:06–13:12 UTC 17.12) | success, **5 мин 41 с**; `daily/20261217T130634Z` — 59 файлов, pg dump 332 922 Б; daily 7/7; SHA OK |
| off-host full+core 13:22 UTC 17.12 | preflight weekly 3,5 ГБ → required 16,6 ГБ, free 152,3 ГБ; SHA 59+59 OK; архив `ocenka-backup-20261217T132219Z` — **3 683 807 840 Б**, sha256 `b8dacabe…`; pruned 212824Z; 5 full + 4 core; `D:` 149,8 ГБ |
| core restore temp PG (daily 130634Z, 13:28 UTC) | **PASSED, 7 с**; report alembic 0005, templates 3, runs 5; core 2/8/12; market listings/versions 0, scans 16; temp удалён |
| **full restore temp PG (full 125256Z, 13:28–13:48 UTC)** | **PASSED, 1 173 с**; dump 3 735 673 981 Б; 6 527 466 версий, 1 806 881 listings, 2 939 orphans (снимок до очистки), 16 сканов, 8 категорий; report alembic 0005; core 2/8/12; temp-контейнер удалён |
| `sha256sum -c` / `gzip -t` | OK для core и full |
| CH data backup | не выполняется по дизайну; только schema; restore данных не тестировался |
| MinIO | архив целостен; полный restore не тестировался |
| disk/SMART/backup алерты | selftest WARNING доставлены в `alerts.log`+syslog; боевые CLEAR; активных нет |
| disk-guard | live pause→no-op→resume; `paused false/true/false`; backfill продолжился; market не перезапускался |
| weekly full по расписанию | первый — 2026-12-20 01:00 UTC; пока был только ручной |

### 6.6. Off-host pull (Windows) — `scripts/backup/pull-offhost.ps1`

Скрипт для рабочей станции/внешнего диска: забирает последние **weekly full**
и **daily core** с `home`, проверяет `SHA256SUMS` обоих бэкапов, при `-Encrypt`
шифрует архив AES-256-CBC/PBKDF2 (OpenSSL из Git for Windows), проверяет
расшифровку и удаляет открытый текст; на диске остаются только
`encrypted/ocenka-backup-<ts>.tar.gz.enc`, `.sha256` и `.info.txt`.

```powershell
# пароль не логируется и не хранится в архиве; вводится в сессии
$env:OCENKA_OFFHOST_PASSPHRASE = Read-Host -AsSecureString | ConvertFrom-SecureString -AsPlainText
powershell -ExecutionPolicy Bypass -File .\scripts\backup\pull-offhost.ps1 `
  -Destination 'D:\ocenka-offhost' -Encrypt -KeepArchives 5
```

Для Task Scheduler пароль можно не держать в окружении: `-PassphraseFile`
читает его из файла (ACL — только пользователь/SYSTEM/Administrators),
переменная окружения очищается в `finally`; проверено 18:33 UTC
(`OCENKA_OFFHOST_PASSPHRASE` после запуска не установлена):
```powershell
powershell -ExecutionPolicy Bypass -File .\scripts\backup\pull-offhost.ps1 `
  -Destination 'D:\ocenka-offhost' -Encrypt -KeepArchives 5 `
  -PassphraseFile 'C:\Users\igor1\.ocenka\offhost-passphrase.txt'
```
**Task Scheduler создан и проверен 18:40 UTC:** `Ocenka Offhost Backup`,
еженедельно вс 10:00 местного (full на сервере — 01:00 UTC = 09:00 Irkutsk),
действие `D:\ocenka-offhost\pull-offhost.cmd`, лог
`D:\ocenka-offhost\pull.log`, `StartWhenAvailable=true`, таймаут 2 ч,
LogonType=Interactive (запуск при входе пользователя; пропущенный запуск —
при следующем входе; если ПК выключен — пропуск). Тестовый запуск:
`LastTaskResult=0`, создан `ocenka-backup-20261216T184020Z.tar.gz.enc`
(505 577 520 Б, sha256 `bed3c1ac…`); следующий запуск — 2026-12-20 10:00.
Для режима «вне зависимости от входа» нужно перерегистрировать задачу с
паролем Windows.

- Без `-Encrypt` скрипт оставляет распакованные бэкапы (содержат `secrets/env`
  и Dex-конфиг) — только на зашифрованном томе (BitLocker/VeraCrypt).
- Ротация: `-KeepArchives` (encrypted) или `-KeepWeekly`/`-KeepDaily` (plain).
- Проверено 2026-12-16 18:29 UTC: weekly `20261216T182222Z` — 52 файла OK,
  daily `20261216T182534Z` — 53 файла OK; tar+scp, SHA256SUMS, AES-256,
  decrypt-roundtrip hash — успешно; зашифрованный архив 505 577 520 Б,
  sha256 `372f1333…`; тестовый каталог удалён (пароль не сохранялся).
  **Первая реальная копия создана 18:31 UTC:** `D:\ocenka-offhost\encrypted\ocenka-backup-20261216T183124Z.tar.gz.enc`
  (505 577 520 Б, sha256 `82c8d52d…`; weekly `20261216T182222Z` + daily
  `20261216T182534Z`, SHA OK); **обновление 21:28 UTC:** latest full
  `20261216T210519Z` (963 МБ) + daily `20261216T210306Z` → архив
  `ocenka-backup-20261216T212824Z.tar.gz.enc` (**995 087 472 Б**, sha256
  `ff3fa0d3…`; SHA 53+53 файла OK); в `D:\ocenka-offhost` 3 архива, свободно
  160,7 ГБ; ключ — `C:\Users\igor1\.ocenka\offhost-passphrase.txt`
  (ACL: пользователь/SYSTEM/Administrators; не в git), рядом
  `D:\ocenka-offhost\README-RESTORE.txt`. Запуск пока ручной; ключ и архив на
  одной станции — ключ продублировать отдельно, архив при возможности вынести
  на внешний носитель. Для регулярности — Task Scheduler после weekly full.
  **18:46 UTC:** проверено восстановление из off-host архива ровно по README:
  `openssl enc -d ... -pass file:<ключ>` → 505 577 499 Б, `tar -xzf` OK,
  `SHA256SUMS` weekly 52/52 и daily 53/53 (bad=0); временные файлы удалены.
- Ограничение: при потере пароля архив не восстановить; пароль хранить
  отдельно от архива. Скрипт не заменяет off-site (географически удалённую)
  копию; для этого нужен внешний носитель/облако.

### 6.6.1. Core-only off-host (с 17.12) и ёмкость на финальном объёме

Полный off-host архив растёт вместе с ADS; на финальном объёме он не поместится
на `D:` (свободно 158,5 ГБ). Поэтому добавлен режим **`-CoreOnly`** (только с
`-Encrypt`): тянет лишь последний **daily core** (метаданные, report DB,
MinIO/шаблоны, секреты/конфиги, CH schema; ~54–59 файлов, ~1,2 МБ), weekly full
пропускается; архивы складываются в `encrypted-core/` с префиксом
`ocenka-core-` и отдельной ротацией. Weekly full остаётся на сервере
(2 копии) и для внешнего носителя.

- Проверено 17.12: manual core-only pull → `encrypted-core/ocenka-core-20261217T024351Z.tar.gz.enc`
  (1 179 984 Б, sha256 `79777c6f…`; daily `20261217T012913Z` — 54 файла OK);
- Task Scheduler `Ocenka Offhost Core` создан 10:44 local: ежедневно 10:05
  (после server core 00:00 UTC = 08:00 Irkutsk), `pull-offhost-core.cmd`
  (`-CoreOnly -Encrypt -KeepArchives 14`), лог `D:\ocenka-offhost\pull-core.log`,
  interactive/StartWhenAvailable; тестовый запуск `LastTaskResult=0`, архив
  `ocenka-core-20261217T024409Z.tar.gz.enc` (1 179 984 Б, sha256 `ba2b9b93…`);
  следующий запуск 2026-12-18 10:05. Full-task `Ocenka Offhost Backup`
  (вс 10:00) теперь вызывает `pull-offhost.ps1 -AutoCoreFallback` (см. ниже).
- **Preflight места и `-AutoCoreFallback` (17.12):** перед weekly full скрипт
  проверяет размер latest weekly на сервере и свободное место на диске
  назначения; требуется **~4,2 × full + 2 ГБ** (tar, распаковка, encrypt/
  decrypt-проверка). Если места не хватает: с `-AutoCoreFallback` — warning и
  автоматический переход на `CoreOnly` (архив в `encrypted-core/`); без него —
  ошибка до копирования, без частичных файлов. Проверено: forced fallback
  (`MinFreeFactor=1000`) → `ocenka-core-20261217T060316Z` (1 191 616 Б, sha
  `6da2534d…`, 59 файлов, exit 0); guard без fallback → понятная ошибка, exit 1,
  tmp удалён; обычный full → `ocenka-backup-20261217T060333Z` (2 379 935 264 Б,
  sha `ab108efb…`, 59+59 OK); scheduled task с новым wrapper →
  `ocenka-backup-20261217T060721Z` (2 379 935 264 Б, sha `d4eba908…`,
  `LastTaskResult=0`, при этом pruned старый 184020Z). Сейчас: 5 full-архивов
  (212824Z, 022625Z, 024914Z, 060333Z, 060721Z) и 4 core (024351Z, 024409Z,
  032749Z, 060316Z); `D:` свободно 152,3 ГБ.
- **Проверка восстановления core-only (17.12):** архив `024409Z` расшифрован
  по README (encrypted SHA OK), SHA256SUMS **54/54**, PG restore в temp
  PostGIS — **7 с**; databases 10, roles 28, spatial 8500; `ocenka_report`:
  alembic **0005**, template v2 (`templates/valuation_report_v1/v2.docx`,
  requires_review); core 2 проекта / 8 отчётов / 12 артефактов; `ocenka_market`:
  31 таблица, 16 сканов, 10 категорий, ADS bulk 0 (core их исключает);
  `minio-data.tar.gz` содержит объект `ocenka-report/templates/valuation_report_v1/v2.docx`;
  temp удалён.
- **Оценка ёмкости (линейно от 3,42 млн версий, 17.12 — ориентир, не гарантия):**
  - сейчас: PG 13 ГБ, full dump 2 411 907 252 Б, full-архив 2 379 924 624 Б;
  - к 210 млн версий: PG ~0,8 ТБ; full dump/архив ~146 ГБ; сервер: PG ~0,8 ТБ +
    2 weekly full ~0,3 ТБ ≈ 1,1 ТБ из 1,8 ТБ (при фактическом объёме 300 млн —
    ~1,5 ТБ, tight; следить за preflight/disk-guard);
  - `D:` 152 ГБ: при preflight **~4,2×+2 ГБ** full off-host работает, пока
    размер full не превысит ~35 ГБ; далее weekly task автоматически уходит в
    `CoreOnly`. Финальный full ~146 ГБ требует ~615 ГБ свободных (4,2× + 2 ГБ):
    нужен внешний диск **>=500–600 ГБ** либо стратегия «server weekly full +
    daily core-only off-host». Core-only архивы (~1,2 МБ × 14) помещаются всегда.

## 7. ADS backfill, ETA и влияние на бэкапы

- Прогресс: `ads_backfill_scans` (SQL) и админ-панель «Администрирование →
  Импорт объявлений» (`GET /api/v1/market/ads/overview`, поле `backfill`;
  `progress_percent` = `rows_received / expected_rows × 100`, `pages`, `scans`).
- Команды:

```bash
cd /opt/ocenka; set -a; . ./.env; set +a
docker compose exec -T postgres psql -U "$POSTGRES_SUPERUSER" -d ocenka_market -c \
 "SELECT category_id,status,pages,rows_received,rows_new,rows_updated,next_start_id,started_at,updated_at FROM ads_backfill_scans ORDER BY category_id"
docker compose exec -T postgres psql -U "$POSTGRES_SUPERUSER" -d ocenka_market -Atc \
 "SELECT key,value FROM ads_state WHERE key IN ('paused','backfill_expected_rows','backfill_upper_id','worker_heartbeat') ORDER BY key"
curl -sS http://127.0.0.1:8083/metrics | grep -E '^market_ads_(import_paused|queue_failed|queue_pending|listings_total)'
```

- Состояние на 16:32 UTC: идёт категория 2 (`running`), **157 страниц /
  157 000 строк** за 1 514,5 с; `rows_new` 21 141, `rows_updated` 133 704,
  `rows_skipped` 2 155; `next_start_id` 183 634 023; `backfill_expected_rows`
  199 450 000; `backfill_upper_id` 690 916 446; `paused=false`.
  `market_ads_listings_total` 66 083; `success_rate_24h` 98.6%;
  `queue_failed` 0; `queue_pending` 0.
- Наблюдаемая скорость: 5,2–7,5 страниц/мин; средняя с 16:06:47 —
  **6,2 страниц/мин** (≈8,95 млн строк/сутки при 1000 строк/странице).
  Всего страниц: 199 450 000 / 1000 ≈ **199 450**.
  - при 6,2 стр/мин: всего ≈ **22,3 суток**; категория 2 (≈70% строк,
    ~139,6 млн) — ~15,6 суток; категории 3–8 — ~6,7 суток;
  - при 7,0–7,5 стр/мин: всего ≈ 18,5–19,8 суток;
  - при 5,2 стр/мин: всего ≈ 26,6 суток.
  Оценка ведущего 14–18 суток исходила из 5–6 с/страницу; фактически
  наблюдается ~8–12 с/страница (rate limit `ADS_MIN_INTERVAL_SECONDS=6` +
  обработка/запись). **Ориентир: ~3–3,5 недели всего, категория 2 — ~2–2,5
  недели**; ETA зависит от rate limit/429 и скорости записи, обновлять по
  `ads_backfill_scans`.
- Влияние на бэкапы: full weekly (RPO ADS 7 дней) конкурирует с backfill за
  HDD I/O; запускать в 01:00 UTC в воскресенье; при PG ~1,4 TB full может не
  поместиться — тогда ADS RPO = повторный импорт (ETA выше), а HDD guard
  остановит импорт на 85%. До завершения backfill PG растёт ~1 GB/15–20 мин
  (на 16:32: 1 123 MB); следить за HDD и `/` (CH). Не удалять старый том PG.

## 8. Ограничения и риски

1. **Off-host копии: механизм и расписание готовы, есть копии; остаётся
   независимость от одной станции.** PG и новые бэкапы — на одном HDD
   `/mnt/ocenka-data`; потеря диска/сервера без off-host уничтожит оба.
   `scripts/backup/pull-offhost.ps1` (§6.6) забирает weekly+daily, проверяет
   SHA256SUMS, шифрует AES-256; реальные копии: 18:31 UTC (ручная) и 18:40 UTC
   (Task Scheduler `Ocenka Offhost Backup`, вс 10:00, interactive; тест
   `LastTaskResult=0`) в `D:\ocenka-offhost` (505 МБ каждая). Осталось:
   продублировать ключ отдельно от архива, при возможности вынести архив на
   внешний носитель/off-site (или S3/сеть), при необходимости перевести задачу
   в режим «вне зависимости от входа» с паролем Windows. Legacy-бэкапы на
   SSD — только старый снимок (219M), не замена.
2. **RPO ADS до 7 дней, а не 24 ч.** Daily core не содержит bulk ADS; weekly
   full может быть пропущен при нехватке места (см. §4.5). В худшем случае
   ADS-историю придётся импортировать заново (~3–3,5 недели).
3. **ClickHouse данные не бэкапятся.** Восстановление — через PG/ADS и
   пересборку проекции; end-to-end rebuild на 199 млн строк не проверялся; CH
   на SSD растёт, поэтому алерты `/` и auto-pause 85% обязательны.
4. **WAL/PITR/репликации нет.** RPO операционных данных — до 24 ч; при
   ежедневном полном дампе на 1,4 TB время/нагрузка вырастут; для строгого RPO
   нужен WAL-архив + base backup на отдельный носитель (pgBackRest/WAL-G) и
   перезапуск PG для `archive_mode` — отдельная задача, сейчас не делалось.
5. **Full preflight может пропустить бэкап.** Это защита от переполнения HDD;
   алерты `ocenka_backup_full_failed`/`full_stale` известят. Нужен план
   расширения/off-host; не отключать preflight без альтернативы.
6. **Full dump — тяжёлый и секретный:** содержит все ADS-данные, хеши ролей,
   MinIO-маркеры; только root/0600, шифрование при выносе. Full-дамп на
   ~1,2–1,6 TB ожидаемо 0,2–0,35 TB gz и часы; restore и RTO на таком объёме
   не измерялись.
7. **Core — не полный бэкап.** Он не заменяет full для ADS; после restore
   ADS-история пуста, `ads_backfill_scans`/`ads_state` из снимка могут
   продолжить старый курсор — проверить/сбросить перед запуском.
8. **Auto-pause — ручной resume.** При >85% guard поставит паузу и напишет
   причину; сам не возобновит. Если причина — временный всплеск, после
   очистки/роста HDD нужно вручную запустить импорт; при всё ещё >85% guard
   снова остановит. Мониторить `ocenka_disk_guard` в `alerts.log` и
   `journalctl -u ocenka-disk-guard`. Guard зависит от доступности market и
   service token; при ошибке API пишет ERROR и повторяет через 5 мин.
9. **Alerts:** disk 80/90; stock disk alert тоже сработает на 90% (возможны
   дубли); SMART-алерты — порог температуры 50/55°C (текущие 34–35°C);
   backup-алерты зависят от heartbeat-таймера и StatsD; при остановленном
   Netdata heartbeat-графики устаревают. `health.d` подхватывается только после
   рестарта Netdata.
10. **Старые артефакты:** `/opt/backups/ocenka` (219M) и том `ocenka_pgdata`
    (608M) сохранены; новый скрипт их не трогает. Не удалять без решения.
11. **Скрипты/units/health-конфиги не закоммичены** (коммит — ведущий);
    `configs/` в бэкапе фиксирует их состояние на момент снимка.

## 9. Следующие шаги

1. Организовать off-host/второй носитель под бэкапы (шифрованный S3/диск) до
   приближения PG к ~1,2–1,4 TB; проверить полный restore на объёме.
2. Рассмотреть WAL-архивирование + base backup (pgBackRest/WAL-G) на
   отдельный носитель для RPO < 24 ч и PITR; потребуется перезапуск PG и место.
3. После завершения ADS backfill: проверить `ads_backfill_scans` (все `done`),
   размеры PG/CH, прогнать full restore на актуальном объёме, пересчитать
   бюджет HDD и при необходимости расширить/вынести бэкапы.
4. Проверить rebuild ClickHouse из PG/ADS на отдельном стенде и зафиксировать
   RTO; при необходимости — периодический Native-снимок только малых таблиц
   (`market_aggregates`, `market_dimensions`) или отказ от него.
5. Проверить полный MinIO restore и восстановление `configs/` на чистом хосте.
6. Следить за `ocenka_disk_guard`/`ocenka_backup_full_*`; при пропуске full —
   не отключать preflight, а освобождать место/выносить бэкапы.
7. После стабилизации — off-host алертинг (внешний мониторинг) и проверка
   восстановления по расписанию (раз в квартал).

## 10. Созданные/изменённые файлы

Репозиторий (новые/изменённые, не закоммичены; коммит — ведущий):

- `scripts/server/backup.sh` (tiered core/full);
- `scripts/server/ocenka-backup-full.service`, `.timer`;
- `scripts/server/netdata-backup-status.sh`,
  `ocenka-backup-status.service`, `.timer`;
- `scripts/server/ocenka-disk-guard.sh`,
  `ocenka-disk-guard.service`, `.timer`;
- `scripts/server/netdata-ads-backfill-watch.sh`,
  `ocenka-ads-backfill-watch.service`, `.timer` — stall-алерт ADS backfill
  (см. SERVER_INFRA §5.8);
- `scripts/server/ocenka-backup.service`, `.timer` (без изменений, daily core);
- `docs/infrastructure/SERVER_INFRA.md`, `docs/runbooks/SERVER_BACKUP.md`.

Сервер:

- `/mnt/ocenka-data/backups/ocenka/{daily,weekly,state}/…` (HDD);
- `/opt/ocenka/scripts/server/{backup.sh,netdata-backup-status.sh,ocenka-disk-guard.sh,…}`;
- `/etc/systemd/system/ocenka-{backup,backup-full,backup-status,disk-guard,docker-restarts}.{service,timer}`;
- `/etc/netdata/health.d/ocenka-storage.conf` (новый), `ocenka-ads.conf`;
- `/etc/netdata/health_alarm_notify.conf` (изменён ранее; бэкап оригинала в
  `/var/backups/ocenka-monitoring/`); `alerts.log` — новые записи guard/selftest;
- `/etc/systemd/journald.conf.d/ocenka.conf`;
- HDD: `/dev/sdb1` ext4 `/mnt/ocenka-data`, fstab UUID
  `67c87210-ec4d-4a99-9ad5-c9e035370f4f`, `noatime`; PG bind
  `/mnt/ocenka-data/postgres`; старый том `ocenka_pgdata` (608M) сохранён.

> На 16:33 UTC серверный checkout — commit `3bde5de`
> (`fix(ads): throttle analytics during backfill`); наши новые файлы не
> закоммичены. Legacy-бэкапы `/opt/backups/ocenka` (219M) и старый том PG
> сохранены.
