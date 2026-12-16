# Серверные бэкапы Ocenka (SERVER_BACKUP)

> Настроено и проверено 2026-12-16 (UTC) на `serverjoski`; последняя проверка
> восстановления — по бэкапу `20261216T143919Z` (ADS-импорт уже работает).
> Документ описывает **серверный** бэкап `/opt/backups/ocenka` и процедуры
> восстановления. Исторический `docs/runbooks/BACKUP_RESTORE.md` относится к
> dev-стенду и скриптам `scripts/backup.sh` / `scripts/restore-test.sh`; для
> сервера используется описанный здесь контур.
>
> **Секреты.** В бэкапе лежат `.env` (включая `ADS_API_TOKEN`, `ADS_API_USER`,
> `ADS_API_BASE_URL`, `OCENKA_BIND_ADDR`, `S3_*`, `POSTGRES_*`,
> `CLICKHOUSE_*`), `config.generated.yaml`, хеши паролей ролей PostgreSQL
> (`pg_dumpall`) и MinIO-маркеры `.root_user`/`.root_password`. Каталог
> бэкапов — `root:root 0700`, файлы — `0600`. Не коммитить, не пересылать в
> открытом виде, хранить off-host в шифрованном виде и ограничивать доступ.
> Пароли и токены в этом документе не приводятся.

## 1. Что и куда бэкапится

| Компонент | Способ | Файл в `<BACKUP>/` |
|---|---|---|
| PostgreSQL: глобальные роли + все БД | `pg_dumpall` из контейнера `postgres` (plain SQL, gzip) | `postgres/pg_dumpall.sql.gz` |
| ClickHouse `market`: данные | `clickhouse-client ... FORMAT Native` для каждой таблицы, gzip | `clickhouse/<table>.native.gz` |
| ClickHouse `market`: схема | `SHOW CREATE TABLE ... FORMAT TSVRaw` | `clickhouse/schema.sql` |
| ClickHouse: список таблиц и счётчики строк | `system.tables`, `count()` | `clickhouse/tables.tsv`, `clickhouse/row-counts.tsv` |
| MinIO | `tar -C /bitnami/minio/data -czf - .` внутри контейнера `minio` | `minio/minio-data.tar.gz` |
| Секреты | копии `.env` и `infrastructure/identity/dex/config.generated.yaml` | `secrets/env`, `secrets/dex-config.generated.yaml` |
| Метаданные | манифест и SHA256 всех файлов | `MANIFEST.txt`, `SHA256SUMS` |

Бэкап **не** включает: образы контейнеров, конфиги `/etc/netdata`,
`/etc/caddy`, systemd units, логи, локальный `sdb`, а также иные данные вне
перечисленных компонентов. Это ограничение зафиксировано в §8.

### 1.1. PostgreSQL

- Dump: `docker compose exec -T postgres pg_dumpall -U "$POSTGRES_SUPERUSER"`
  (имя суперпользователя читается из `/opt/ocenka/.env`; пароль не нужен —
  подключение по локальному сокету контейнера, пароль в лог не попадает).
- Фактически в кластере **6 прикладных БД** + служебная `postgres`:
  `ocenka_control`, `ocenka_core`, `ocenka_intelligence`, `ocenka_market`,
  `ocenka_report`, `ocenka_valuation`. `pg_dumpall` сохраняет глобальные роли,
  настройки ролей и все БД; в дампе 6 `CREATE DATABASE` и 14 `CREATE ROLE`
  (13 ролей приложения/админа + `netdata_monitor` для Netdata).
- Служебная БД `postgres` не имеет пользовательских таблиц и отдельного
  `CREATE DATABASE postgres` в дампе нет; при восстановлении она уже есть в
  новом кластере.
- После деплоя ADS в `ocenka_market` появились таблицы `ads_*`
  (`ads_listings`, `ads_versions`, `ads_price_history`, `ads_actual_checks`,
  `ads_import_jobs`, `ads_import_intervals`, `ads_api_requests`, `ads_sources`,
  `ads_categories`, `ads_param_defs`, `ads_cursors`, `ads_rate_limit`,
  `ads_state`). На момент последнего бэкапа (14:39 UTC) в дампе **97 таблиц**
  и **81 630 строк** (без учёта extension-таблицы PostGIS `spatial_ref_sys`);
  `ocenka_market` — 27 таблиц, из них 13 ADS. `pg_dumpall` сохраняет их
  автоматически, отдельных настроек не требуется.
- Формат — plain SQL; восстановление — `psql`, не `pg_restore`.

### 1.2. ClickHouse `market`

Бэкапятся все таблицы БД `market`, кроме временной `ingest_staging`
(исключается всегда, даже если содержит строки):

- `listings_current`, `listings_history`, `market_aggregates`,
  `market_dimensions`, `observation_registry` — требуемые пять;
- `schema_migrations` — дополнительно, чтобы сохранить состояние миграций
  (11 строк на момент аудита).

**Состояние после ADS-импорта (бэкап `20261216T143919Z`):** таблицы данных
уже не пусты. В `row-counts.tsv` (физический `count()` перед дампом):
`listings_current` 25 657, `listings_history` 31 872, `observation_registry`
33 845, `market_aggregates` 2 736, `market_dimensions` 243,
`schema_migrations` 11. Размеры Native-gz: 1 602 470 / 27 151 724 /
2 208 777 / 301 137 / 35 304 / 713 байт соответственно.

> **Важно про счётчики.** Таблицы `market.*` — `ReplacingMergeTree`;
> физический `count()` нестабилен (фоновые merge удаляют дубликаты).
> `row-counts.tsv` фиксирует физический count **до** дампа; сам Native-дамп
> содержит строки на момент чтения, а логическое количество — `count() FINAL`.
> Например, в бэкапе `20261216T143919Z`: `listings_history` — 31 872 в
> `row-counts.tsv`, но 27 870 строк в Native-дампе и `FINAL`; `listings_current`
> — 25 657 в `row-counts.tsv`, 24 906 в Native/FINAL. При восстановлении
> сверяйте `FINAL` (см. §5.2). В будущем имеет смысл добавить в
> `row-counts.tsv` отдельную колонку `FINAL`.
>
> ADS-источники в `listings_history` (на момент проверки): `ads:cian` 20 954,
> `ads:yandex_realty` 2 494, `ads:youla` 2 120, `ads:sob` 1 682,
> `ads:avito` 620.
>
> На момент первого бэкапа (14:08 UTC, до ADS) пять таблиц были пусты, их
> `.native.gz` — 20 байт; `schema_migrations` — 713 байт (11 строк).

### 1.3. MinIO

Архив всего каталога данных `/bitnami/minio/data` (включая `.minio.sys`,
`.root_user`, `.root_password`). Бакеты: `ocenka-core`, `ocenka-intelligence`,
`ocenka-market-parquet`, `ocenka-market-quarantine`, `ocenka-market-raw`,
`ocenka-report`. На момент последнего бэкапа: **170 tar-записей**, 19 246
байт gz, 77 файлов / 332K после распаковки, `format.json` 232 байта.
`.root_user`/`.root_password` — служебные файлы Bitnami-образа с
root-креденшелами MinIO; архив считается секретным.

### 1.4. Секреты

`secrets/env` — копия `/opt/ocenka/.env`; `secrets/dex-config.generated.yaml`
— копия `infrastructure/identity/dex/config.generated.yaml`. Оба файла
`0600 root:root` в каталоге `0700`. В `.env` после ADS-деплоя входят
`ADS_API_TOKEN`, `ADS_API_USER`, `ADS_API_BASE_URL`, `ADS_*`, а также
`OCENKA_BIND_ADDR=192.168.0.28`; обращаться с копией как с секретом.
Бэкап `20261216T143054Z` был снят до коммита `9bfacf4` (LAN bind + fix
report) и не содержит `OCENKA_BIND_ADDR`; бэкап `20261216T143919Z` содержит
актуальный `.env` (5 395 байт).

## 2. Расположение, права, размеры

Корень: `/opt/backups/ocenka` (владелец `root:root`, `0700`; родитель
`/opt/backups` — также `root:root 0700`). Структура:

```text
/opt/backups/ocenka/
├── .backup.lock                       # flock, 0600 root
├── daily/
│   ├── 20261216T140837Z/              # первый, до ADS: 136K
│   ├── 20261216T143054Z/              # после ADS, до 9bfacf4: 60M
│   └── 20261216T143919Z/              # последний (ADS + актуальный .env): 67M
│       ├── MANIFEST.txt               # 615 B
│       ├── SHA256SUMS                 # 1367 B
│       ├── clickhouse/                # 5 non-empty data tables + schema_migrations
│       │   ├── listings_current.native.gz       1602470 B
│       │   ├── listings_history.native.gz      27151724 B
│       │   ├── market_aggregates.native.gz       301137 B
│       │   ├── market_dimensions.native.gz        35304 B
│       │   ├── observation_registry.native.gz   2208777 B
│       │   ├── schema_migrations.native.gz         713 B
│       │   ├── schema.sql                         6198 B
│       │   ├── tables.tsv                          316 B
│       │   └── row-counts.tsv                      181 B
│       ├── minio/minio-data.tar.gz              19246 B
│       ├── postgres/pg_dumpall.sql.gz        37820908 B
│       └── secrets/
│           ├── env                              5395 B
│           └── dex-config.generated.yaml        1976 B
└── weekly/
    └── <UTC timestamp>/               # копия воскресного daily-бэкапа
```

Итого на 2026-12-16 14:45 UTC: `daily` — 3 (`14:08`, `14:30`, `14:39`),
`weekly` — 0; `/opt/backups/ocenka` целиком — 126M. Последний бэкап
`20261216T143919Z`: `du -sh` — 67M, 15 файлов, `SHA256SUMS` проверен
(`sha256sum -c` — 14 файлов `OK`; сам файл SHA в список не входит). Первый
бэкап `20261216T140837Z` (136K) был снят до появления ADS-данных; он остаётся
в ротации до вытеснения. `MANIFEST.txt` последнего бэкапа: commit
`ee4cfd1e843bba841ebb8ac519f68f06ae58351d`, 6 БД, 14 ролей, MinIO 170
записей, `ingest_staging` исключён.

Права: каталоги `0700 root:root`, файлы `0600 root:root` (umask 077 +
`install -m 0600` для секретов). Скрипт запускается только от root: читает
`.env`, `/opt/ocenka`, Docker-сокет и пишет в `/opt/backups`.

## 3. Расписание, установка, эксплуатация

### 3.1. Файлы

В репозитории (новые, не закоммичены):

- `scripts/server/backup.sh` — скрипт бэкапа (на сервере
  `/opt/ocenka/scripts/server/backup.sh`, `0755`);
- `scripts/server/ocenka-backup.service` — oneshot, `User=root`,
  `ExecStart=/opt/ocenka/scripts/server/backup.sh`;
- `scripts/server/ocenka-backup.timer` — расписание.

Установленные на сервере:

- `/etc/systemd/system/ocenka-backup.service`
- `/etc/systemd/system/ocenka-backup.timer` (enabled)

### 3.2. Расписание

`ocenka-backup.timer`:

```ini
[Timer]
OnCalendar=*-*-* 03:00:00 Europe/Moscow
Persistent=true
AccuracySec=1min
Unit=ocenka-backup.service
```

Сервер работает в UTC; `03:00 Europe/Moscow` = `00:00 UTC`. systemd 259
поддерживает явный часовой пояс: `systemd-analyze calendar
'*-*-* 03:00:00 Europe/Moscow'` → следующий запуск `Thu 2026-12-17 00:00:00
UTC` (03:00 MSK). `Persistent=true` — пропущенный из-за простоя запуск будет
выполнен после старта.

### 3.3. Ручной запуск и проверка

```bash
# через systemd (рекомендуется; пишет в journal)
sudo systemctl start ocenka-backup.service
systemctl show -p Result -p ExecMainStatus --value ocenka-backup.service
sudo journalctl -u ocenka-backup.service -n 100 --no-pager

# напрямую (из любого каталога)
sudo /opt/ocenka/scripts/server/backup.sh

# таймер
systemctl list-timers --all --no-pager | grep ocenka-backup
systemctl is-enabled ocenka-backup.timer

# результат
ls -l /opt/backups/ocenka/daily/
cd /opt/backups/ocenka/daily/<TS> && sha256sum -c SHA256SUMS
```

Установка (воспроизводимо): скопировать `scripts/server/backup.sh` в
`/opt/ocenka/scripts/server/` (0755), `ocenka-backup.service` и
`ocenka-backup.timer` — в `/etc/systemd/system/` (0644), затем
`sudo systemctl daemon-reload && sudo systemctl enable --now
ocenka-backup.timer`.

### 3.4. Поведение и защита

- `set -euo pipefail`, `umask 077`; `set -x` не используется, пароли не
  печатаются.
- `flock -n` на `/opt/backups/ocenka/.backup.lock`: параллельный запуск
  завершается ошибкой.
- Бэкап пишется в `.tmp-<TS>`, затем атомарно переименовывается в
  `daily/<TS>`; при ошибке временный каталог удаляется (trap), успешный
  бэкап не публикуется частично.
- `SHA256SUMS` считается по всем файлам, кроме самого `SHA256SUMS`.
- Зависимости: `docker` (Compose v2), `gzip`, `tar`, `flock`, `sha256sum`,
  `find`, `stat`, `awk`, `git` (для commit в манифесте; при отсутствии —
  `unknown`), стандартные coreutils.
- `.env` не исполняется как shell-скрипт: нужные ключи (`POSTGRES_SUPERUSER`,
  `CLICKHOUSE_USER`, `CLICKHOUSE_PASSWORD`, `CLICKHOUSE_DB`) читаются
  построчно. Пароль ClickHouse передаётся в контейнер через
  `docker compose exec -e NAME` (без значения) и не попадает в argv/логи.
- Для отладки/тестов поддерживаются `OCENKA_BACKUP_ROOT`,
  `OCENKA_BACKUP_TS`, `OCENKA_BACKUP_KEEP_DAILY`, `OCENKA_BACKUP_KEEP_WEEKLY`;
  в systemd-юните они не заданы.

## 4. Ротация и недельные копии

- Хранится **7 ежедневных** (`daily/`) и **4 недельных** (`weekly/`).
- Недельная копия создаётся, когда UTC-дата запуска — воскресенье
  (`date -u +%u` = 7): `cp -a daily/<TS> weekly/<TS>` (полная копия, не
  hardlink). Так как запуск в 03:00 MSK = 00:00 UTC, воскресный запуск имеет
  UTC-дату воскресенья.
- После публикации/копии старые каталоги удаляются: сортировка по timestamp,
  остаются `KEEP_DAILY=7` и `KEEP_WEEKLY=4`; текущий запуск не удаляется.
  Удаляются только каталоги с именем `YYYYMMDDTHHMMSSZ`.
- Если пропущенный воскресный запуск `Persistent=true` выполнится в
  понедельник, его UTC-дата будет понедельником, и недельная копия
  автоматически не создастся. При необходимости её можно создать вручную:
  `sudo cp -a /opt/backups/ocenka/daily/<TS> /opt/backups/ocenka/weekly/<TS>`.
  (Штатный сценарий — воскресный запуск по расписанию.)

**Проверка ротации (изолированный корень).** 2026-12-16 выполнен прогон с
`OCENKA_BACKUP_ROOT=/opt/backups/ocenka-rotation-test` и
`OCENKA_BACKUP_TS=20261220T000000Z` (воскресенье), с предварительно
созданными 8 daily и 5 weekly каталогами. Результат: `daily_count=7`,
`weekly_count=4`, недельная копия создана, старые удалены; тестовый корень
удалён, реальный `/opt/backups/ocenka` не затронут (осталась 1 daily).

**Фактическое состояние на 2026-12-16 14:45 UTC:** `daily` — 3
(`20261216T140837Z` до ADS, `20261216T143054Z` после ADS,
`20261216T143919Z` — последний, с актуальным `.env`), `weekly` — 0; первая
недельная копия появится после запуска в воскресенье 2026-12-20 00:00 UTC
(03:00 MSK). Ротация 7/4 проверена в изолированном корне (см. выше).
Ручной запуск 14:39 UTC: `ocenka-backup.service` → `success`, exit 0, 26 с,
67M; предыдущий 14:30 UTC — 24 с, 60M.

## 5. Проверка восстановления

Тесты выполнялись на временных объектах, рабочее окружение не изменялось.
Временные контейнеры/БД удалены.

### 5.1. PostgreSQL — полный restore во временный контейнер (PASSED)

**Последний тест (бэкап `20261216T143919Z`, ADS-данные внутри):** дамп
восстановлен в отдельный контейнер PostgreSQL 16/PostGIS
(`ocenka-restore-test`, `--network none`, без публикации портов); время
восстановления — **17–18 с**, `psql` exit 0, stderr пуст. Проверено:

- список БД: 6 прикладных БД совпал;
- количество таблиц: `ocenka_control` 18, `ocenka_core` 26,
  `ocenka_intelligence` 11, `ocenka_market` 27 (14 + 13 `ads_*`),
  `ocenka_report` 7, `ocenka_valuation` 8 — всего **97 таблиц**, совпало;
- **сверка по всем таблицам:** количество строк вычислено двумя независимыми
  способами — (а) подсчётом строк в `COPY`-блоках самого дампа (81 630 строк)
  и (б) `count(*)` в восстановленном кластере. Все **96 не-extension таблиц**
  совпали точно; `ocenka_market.spatial_ref_sys` создаётся расширением
  PostGIS и содержит 8 500 строк (в дампе его данные не копируются). Итого
  восстановлено **90 130 строк** = 81 630 + 8 500;
- **ADS-таблицы (dump → restored):** `ads_listings` 27 918 → 27 918,
  `ads_versions` 24 906 → 24 906, `ads_price_history` 25 147 → 25 147,
  `ads_actual_checks` 3 015 → 3 015, `ads_import_intervals` 153 → 153,
  `ads_import_jobs` 12 → 12, `ads_api_requests` 121 → 121,
  `ads_sources` 7 → 7, `ads_categories` 10 → 10, `ads_param_defs` 128 → 128,
  `ads_cursors` 6 → 6, `ads_rate_limit` 1 → 1, `ads_state` 4 → 4;
- production в момент сверки (14:42 UTC): 90 142 строки, т.е. +12 к снимку
  бэкапа (живой ADS-импорт; `ads_api_requests` 121 → 123). Остальные
  ADS-таблицы на тот момент совпадали;
- роли: 14 = 14, списки совпали (включая `netdata_monitor`);
- временный контейнер и временные файлы удалены.

Ранее, до ADS (бэкап `20261216T140837Z`), тот же тест дал 84 таблицы и
6 с; с появлением ADS объём вырос до 97 таблиц / 37,8 МБ gz.

**Важные особенности, выявленные при тесте:**

1. PostGIS-образ при первом старте поднимает временный сервер, загружает
   расширения, останавливает его и запускает финальный сервер. `pg_isready`
   успевает ответить на временном сервере; нужно дождаться **второй** строки
   `database system is ready to accept connections` в `docker logs` (или
   `PostgreSQL init process complete; ready for start up.`). Иначе restore
   обрывается `FATAL: terminating connection due to administrator command`.
2. `pg_dumpall` сохраняет членство `GRANT pg_monitor TO netdata_monitor ...
   GRANTED BY ocenka_admin`. При восстановлении под **другим** суперпользователем
   (например, `restore_admin`) PostgreSQL выдаёт `permission denied to grant
   privileges as role "ocenka_admin"`. Проверенная процедура: инициализировать
   временный кластер с тем же `POSTGRES_USER=ocenka_admin` и исключить из
   потока дублирующую строку `CREATE ROLE ocenka_admin;` (роль уже создана
   образом). Остальной дамп восстанавливается с `ON_ERROR_STOP=1` без ошибок.
3. Restore в **существующий** кластер поверх данных не проверялся и не
   рекомендуется: `pg_dumpall` рассчитан на чистый кластер (роли/БД уже
   существуют). Для аварийного восстановления используйте новый том/кластер.

Проверенная команда (адаптировать `<TS>`; если `POSTGRES_SUPERUSER` в `.env`
отличается от `ocenka_admin`, заменить имя суперпользователя во всех
командах ниже; пароль не требуется — trust только внутри временного
контейнера без сети):

```bash
REPO=/opt/ocenka
LATEST=$(find /opt/backups/ocenka/daily -mindepth 1 -maxdepth 1 -type d -name '20*T*Z' | sort | tail -1)
NAME=ocenka-restore-test
docker rm -f "$NAME" 2>/dev/null || true

docker run -d --name "$NAME" --network none \
  -e POSTGRES_HOST_AUTH_METHOD=trust \
  -e POSTGRES_USER=ocenka_admin -e POSTGRES_DB=postgres \
  postgis/postgis:16-3.4

# ждём завершения init (две готовности в логе), а не только pg_isready
for i in $(seq 1 60); do
  cnt=$(docker logs "$NAME" 2>&1 | grep -c 'database system is ready to accept connections' || true)
  if [ "$cnt" -ge 2 ] && docker exec "$NAME" pg_isready -U ocenka_admin -d postgres -q; then break; fi
  sleep 1
done

gzip -dc "$LATEST/postgres/pg_dumpall.sql.gz" \
  | grep -vx 'CREATE ROLE ocenka_admin;' \
  | docker exec -i "$NAME" psql -U ocenka_admin -d postgres -v ON_ERROR_STOP=1 -q

# сверка (пример)
docker exec -i "$NAME" psql -U ocenka_admin -d postgres -Atc \
  "SELECT datname FROM pg_database WHERE datname LIKE 'ocenka_%' ORDER BY 1"
docker exec -i "$NAME" psql -U ocenka_admin -d ocenka_market -Atc \
  "SELECT count(*) FROM pg_tables WHERE schemaname NOT IN ('pg_catalog','information_schema')"

docker rm -f "$NAME"   # только временный контейнер!
```

Для аварийного восстановления на чистом сервере: развернуть compose-стек с
**новым** томом PostgreSQL, не запуская прикладные сервисы, поднять
`postgres` с `POSTGRES_USER` из `.env` и восстановить дамп тем же способом
(исключив дублирующий `CREATE ROLE`), затем запустить остальные сервисы.
Полный disaster-recovery прогон на реальном стеке не выполнялся.

### 5.2. ClickHouse — восстановление непустых таблиц (PASSED)

**Последний тест (бэкап `20261216T143919Z`):** в отдельную временную БД
`market_restore_test` восстановлены все пять непустых таблиц данных по схеме
из `schema.sql` и Native-файлам. Результат (restored = physical = `FINAL`):

| Таблица | Native-файл gz, B | row-counts.tsv (физ. до дампа) | restored physical/FINAL | production FINAL на момент теста |
|---|---:|---:|---:|---:|
| `listings_current` | 1 602 470 | 25 657 | **24 906** | 25 026 → 25 939 (росло) |
| `listings_history` | 27 151 724 | 31 872 | **27 870** | 28 308 → 29 229 (росло) |
| `observation_registry` | 2 208 777 | 33 845 | **24 906** | 25 026 → 25 939 (росло) |
| `market_aggregates` | 301 137 | 2 736 | **2 736** | 2 736 = 2 736 |
| `market_dimensions` | 35 304 | 243 | **243** | 243 = 243 |

- `listings_history`/`listings_current`/`observation_registry` — непустые
  ADS-данные; распределение `listings_history` по источникам: `ads:cian`
  20 954, `ads:yandex_realty` 2 494, `ads:youla` 2 120, `ads:sob` 1 682,
  `ads:avito` 620.
- Восстановление вставкой Native прошло за 0–2 с на таблицу; суммарно ~4 с.
- `production FINAL` на момент теста немного больше restored и растёт —
  ADS-импорт продолжался. `market_aggregates` и `market_dimensions` совпали
  точно (на момент теста импорт в них не писал).
- Тестовая БД удалена (`SHOW DATABASES` → `default`, `market`, системные);
  production не изменялась (только живой ADS-импорт).
- **Почему restored меньше `row-counts.tsv`:** `listings_*` и
  `observation_registry` — `ReplacingMergeTree`; физический `count()` до
  дампа включает дубликаты, которые удаляются фоновыми merge. Контрольный
  опыт с `SYSTEM STOP MERGES` показал, что в Native-дампе ровно **27 870**
  строк `listings_history` и **24 906** `listings_current`, т.е. restored
  равен содержимому дампа и `FINAL`; потерь нет. Для проверки используйте
  `FINAL`; `row-counts.tsv` — физический счётчик до дампа.
- Ранее (до ADS) проверялись `schema_migrations` (11 → 11) и пустая
  `listings_current`: для 0 строк Native-поток пуст, ClickHouse отвечает
  `NO_DATA_TO_INSERT` — это не повреждение. Сейчас эти таблицы непустые.

Метод (использует `market_migrator` из `.env`, не `market_app`, т.к. нужны
DDL/DROP; пароли не печатать; для каждой таблицы — DDL из `schema.sql`,
затем insert Native):

```bash
cd /opt/ocenka
set -a; . ./.env; set +a
export CLICKHOUSE_USER="$CLICKHOUSE_MIGRATOR_USER"
export CLICKHOUSE_PASSWORD="$CLICKHOUSE_MIGRATOR_PASSWORD"
LATEST=$(find /opt/backups/ocenka/daily -mindepth 1 -maxdepth 1 -type d -name '20*T*Z' | sort | tail -1)

ch() { docker compose exec -T -e CLICKHOUSE_USER -e CLICKHOUSE_PASSWORD -e CLICKHOUSE_DB \
  clickhouse sh -c 'clickhouse-client --user "$CLICKHOUSE_USER" --password "$CLICKHOUSE_PASSWORD" --database "$CLICKHOUSE_DB" --query "$1"' _ "$1" < /dev/null; }

ch "CREATE DATABASE market_restore_test"
for table in listings_current listings_history observation_registry market_aggregates market_dimensions; do
  awk -v t="$table" '$0=="-- Table: " t {p=1;next} p&&/^-- Table: /{exit} p{print}' \
    "$LATEST/clickhouse/schema.sql" \
    | sed -E "0,/^CREATE TABLE /s/^CREATE TABLE [^ ]+/CREATE TABLE market_restore_test.${table}/" \
    > "/tmp/ch-${table}.sql"
  ch "$(cat "/tmp/ch-${table}.sql")"
  gzip -dc "$LATEST/clickhouse/${table}.native.gz" \
    | docker compose exec -T -e CLICKHOUSE_USER -e CLICKHOUSE_PASSWORD -e CLICKHOUSE_DB clickhouse \
        sh -c 'clickhouse-client --user "$CLICKHOUSE_USER" --password "$CLICKHOUSE_PASSWORD" --database "$CLICKHOUSE_DB" --query "INSERT INTO market_restore_test.'"${table}"' FORMAT Native"'
  ch "SELECT count() FROM market_restore_test.${table} FINAL"
done
ch "DROP DATABASE market_restore_test"
```

Полное восстановление всего `market` в отдельный кластер и замер RTO **не
выполнялись**; бэкап ClickHouse не является атомарным снимком всего кластера
(таблицы читаются последовательно, ADS-импорт продолжает писать). При
реальном восстановлении: остановить импорт/приложение, создать таблицы из
`schema.sql`, залить Native-файлы, проверить `FINAL` и выполнить бэкфилл
агрегатов/переимпорт ADS при необходимости.

### 5.3. MinIO — проверка архива (PASSED, полный restore не выполнялся)

Проверено на последнем бэкапе: `gzip -t` OK; `tar -tzf` читает архив;
**170 записей**, 19 246 байт gz; распаковка во временный каталог успешна —
**77 файлов, 332K**, присутствует `.minio.sys/format.json` (232 байта,
`xl-single`), все шесть бакетов. Полное восстановление в новый MinIO и
проверка объектов **не выполнялись**.

Ориентир для восстановления (не проверено end-to-end): остановить MinIO,
сохранить текущий том, развернуть чистый MinIO с теми же `S3_ACCESS_KEY` /
`S3_SECRET_KEY` из `.env`, распаковать `minio-data.tar.gz` в
`/bitnami/minio/data` (учитывая UID 1001 в образе; лучше делать внутри
контейнера/с корректным chown), запустить и проверить бакеты/объекты.
Не восстанавливать архив поверх живого тома без резервной копии.

### 5.4. Итоговая таблица тестов

| Проверка | Результат |
|---|---|
| `systemctl start ocenka-backup.service` (14:30 UTC, после ADS) | success, exit 0, 24 с, 60M (`20261216T143054Z`) |
| `systemctl start ocenka-backup.service` (14:39 UTC, последний) | success, exit 0, 26 с, 67M (`20261216T143919Z`), `.env` с `OCENKA_BIND_ADDR`/ADS-кредами |
| `sha256sum -c SHA256SUMS` | все 14 файлов OK |
| PostgreSQL restore (последний бэкап, temp container) | PASSED: 6 БД, 97 таблиц; 96 non-extension row counts совпали с дампом точно; `spatial_ref_sys` 8 500 (extension); 90 130 строк; ADS-таблицы 1:1; 14 ролей; 17–18 с |
| PostgreSQL production на момент сверки | 90 142 строки (+12 к снимку; живой ADS-импорт) |
| ClickHouse restore (5 непустых таблиц) | PASSED: current 24 906, history 27 870, observation 24 906, aggregates 2 736, dimensions 243; native rows = FINAL; production FINAL больше на живой прирост; test DB удалена |
| ClickHouse `row-counts.tsv` vs Native | физический count до дампа > Native/FINAL из-за `ReplacingMergeTree`; контроль с `SYSTEM STOP MERGES` подтвердил 27 870/24 906 строк в дампе |
| ClickHouse пустая таблица (до ADS) | Native 0 строк не вставляется (`NO_DATA_TO_INSERT`) — ожидаемо, не повреждение |
| MinIO | архив читается, 170 записей, 19 246 B, 6 бакетов, 77 файлов/332K; полный restore не тестировался |
| Ротация/недельная копия | PASSED в изолированном корне: 7 daily, 4 weekly, воскресная копия |
| Реальный недельный бэкап | ещё не создавался; первый — воскресенье 2026-12-20 00:00 UTC |

## 6. Восстановление секретов

- `secrets/env` → `/opt/ocenka/.env` (`chmod 600`, владелец `igor` или root;
  compose читает файл). Не коммитить.
- `secrets/dex-config.generated.yaml` → 
  `/opt/ocenka/infrastructure/identity/dex/config.generated.yaml` (`0644`,
  как требует bootstrap для чтения контейнером; содержит секреты — не
  коммитить).
- После восстановления на новом хосте проверить/при необходимости
  перегенерировать OIDC-секреты и пароли; секреты из бэкапа считать
  скомпрометированными при утечке.
- `netdata_monitor` и его пароль входят в `pg_dumpall`; DSN для Netdata
  хранится отдельно в `/etc/netdata/go.d/postgres.conf` (в бэкап не входит).

## 7. Проверка после бэкапа

```bash
LATEST=$(find /opt/backups/ocenka/daily -mindepth 1 -maxdepth 1 -type d -name '20*T*Z' | sort | tail -1)
echo "$LATEST"
cat "$LATEST/MANIFEST.txt"
(cd "$LATEST" && sha256sum -c SHA256SUMS)
gzip -t "$LATEST/postgres/pg_dumpall.sql.gz" "$LATEST/minio/minio-data.tar.gz"
tar -tzf "$LATEST/minio/minio-data.tar.gz" | head
cat "$LATEST/clickhouse/row-counts.tsv"
sudo journalctl -u ocenka-backup.service -n 40 --no-pager
```

`MANIFEST.txt` содержит timestamp, hostname, commit, число БД/ролей, список
таблиц ClickHouse, число записей MinIO, retention и предупреждение о секретах.

## 8. Ограничения и что осталось

- **Нет off-host копии и шифрования.** Бэкапы на том же SSD; нужна
  репликация во внешнее хранилище (S3/rsync/лента) и шифрование.
- **Секреты.** `.env` (включая `ADS_API_TOKEN`), Dex config, хеши ролей
  PostgreSQL, MinIO `.root_*`/`.minio.sys`; каталог root-only, но при
  копировании вовне нужно шифрование и контроль доступа.
- **RPO до 24 ч**, WAL-архивирования/потоковой репликации нет.
- **ClickHouse:** бэкап — данные таблиц + DDL, без системных БД/пользователей;
  таблицы читаются последовательно, поэтому при активном ADS-импорте это не
  единый атомарный снимок (PG-дамп, напротив, консистентен). Полный restore
  всего `market` в отдельный кластер и RTO не измерялись.
- **ClickHouse `row-counts.tsv`:** хранит физический `count()` до дампа; для
  `ReplacingMergeTree` он не равен логическому `FINAL` (см. §1.2 и §5.2).
  Для сверки восстановления использовать `FINAL`; в будущем — добавить
  колонку `FINAL` в `row-counts.tsv`.
- **MinIO:** полный restore не проверялся; архив содержит служебные данные
  `.minio.sys` и root-маркеры.
- **ADS-импорт продолжает писать** во время бэкапа; production-счётчики после
  снимка растут, поэтому сверять восстановленное с production «сейчас» можно
  только с учётом живого прироста (в тесте PG: +12 строк, CH: +19…+235 строк
  по трём таблицам за несколько минут).
- **PostgreSQL:** восстановление проверено на временном контейнере; полный
  disaster-recovery на реальном стеке и restore в существующий кластер не
  выполнялись. Учтены особенности PostGIS init и `GRANTED BY ocenka_admin`.
- **Недельная копия** в реальном каталоге появится только после воскресного
  запуска; пропущенный воскресный запуск, перенесённый на понедельник, не
  создаёт weekly автоматически (см. §4).
- **Конфиги мониторинга/systemd/Caddy** в бэкап не входят; их нужно
  восстанавливать из репозитория/документации (или добавить в бэкап/IaC).
- **Нет алерта о неуспешном бэкапе/устаревании**; контроль пока ручной
  (`journalctl -u ocenka-backup.service`, `find daily`).
- **Скрипт и units не закоммичены** — коммит выполняет ведущий. На сервере
  файлы лежат в рабочем дереве `/opt/ocenka/scripts/server/`.

## 9. Созданные/изменённые файлы

Репозиторий (новые файлы, не закоммичены):

- `scripts/server/backup.sh`
- `scripts/server/ocenka-backup.service`
- `scripts/server/ocenka-backup.timer`
- `scripts/server/netdata-docker-restarts.sh` (см. SERVER_INFRA §5.3)
- `scripts/server/ocenka-docker-restarts.service`
- `scripts/server/ocenka-docker-restarts.timer`
- `docs/infrastructure/SERVER_INFRA.md`
- `docs/runbooks/SERVER_BACKUP.md`

Сервер:

- `/opt/backups/ocenka/{daily,weekly}/…`; `/opt/backups` `0700 root`.
- `/opt/ocenka/scripts/server/{backup.sh,netdata-docker-restarts.sh}`.
- `/etc/systemd/system/{ocenka-backup,ocenka-docker-restarts}.{service,timer}`.
- `/etc/systemd/journald.conf.d/ocenka.conf`.
- `/etc/netdata/go.d/{postgres.conf,httpcheck.conf,prometheus.conf}`,
  `/etc/netdata/go.d/sd/docker.conf`.
- `/etc/netdata/health_alarm_notify.conf` (изменён; исходник сохранён в
  `/var/backups/ocenka-monitoring/health_alarm_notify.conf.before-20261216`).
- `/etc/netdata/health.d/ocenka-ads.conf` — ADS health-алерты (см. SERVER_INFRA).
- `/var/backups/ocenka-alerts/alerts.log` (`root:netdata 0660`).
- `/opt/backups/ocenka/daily/{20261216T140837Z,20261216T143054Z,20261216T143919Z}`
  (3 daily, 126M суммарно; weekly пока 0).

> На момент последней проверки серверный checkout — commit `ee4cfd1`
> (`feat(ads): rebuild analytics; auth pause on params`); фикс report/LAN bind —
> `9bfacf4`. Наши новые файлы (scripts/server, docs) остаются
> незакоммиченными в рабочем дереве.
