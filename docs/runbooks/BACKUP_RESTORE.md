# Резервное копирование и восстановление

## 1. Что входит в полный бэкап

`bash scripts/backup.sh` (полный режим по умолчанию):

| Компонент | Способ | Где лежит |
|---|---|---|
| PostgreSQL (6 БД) | `pg_dump --clean --if-exists` + gzip -9 | `<backup>/postgres/*.sql.gz` |
| ClickHouse `market` (данные) | `BACKUP DATABASE market TO Disk('backups','ch-<ts>')` | `backups/clickhouse/ch-<ts>/` (~29 ГБ на 162,7 млн строк) |
| ClickHouse схема и счётчики | `system.tables`, `system.parts` | `<backup>/config/clickhouse-schema.tsv`, `clickhouse-tables.tsv` |
| S3: объектные бакеты | `mc mirror` (core, report, intelligence, quarantine) | `backups/s3/<ts>/<bucket>/` |
| S3: сырьё и Parquet | слепок тома MinIO `tar` без сжатия | `backups/s3/<ts>/minio-data.tar` (~32 ГБ) |
| Конфигурация | compose, Caddyfile (dev/prod), ClickHouse config, Dex config | `<backup>/config/` |
| Манифест и контрольные суммы | SHA256 всех файлов каталога | `<backup>/MANIFEST.txt`, `CHECKSUMS.sha256` |

`--fast` — только PostgreSQL, схема ClickHouse и листинги S3 (быстро, неполно;
для ежедневной проверки связности).
`--skip-s3` — без объектов S3.

Время полного бэкапа на текущей машине: **336 с** (CH 29 ГБ + S3 34 ГБ + PG).

## 2. RPO и RTO (измерено)

- **RPO** = момент создания бэкапа. Регулярное расписание задаётся эксплуатацией
  (cron/CI отдельной задачей); локально бэкап создаётся вручную. Каталог
  `backups/` лежит на том же диске — от потери сервера не защищает, требуется
  репликация во внешнее хранилище (не настроена: нет внешних ресурсов).
- **RTO измерен** (офлайн-восстановление из бэкапа `20261126T142224Z`, dev-стек остановлен):

  | Стадия | Время |
  |---|---|
  | PostgreSQL (6 БД) | **5 с** |
  | ClickHouse `RESTORE DATABASE` (29 ГБ, 162,7 млн строк) | **239 с** |
  | S3: объектные бакеты (core 135, report 198, intelligence 69, quarantine 644, parquet 1229 объектов) | **203 с** |
  | Слепок тома MinIO (14 117 файлов, tar) — проверка целостности | входит в S3 |
  | **Итого** | **461 с (~7,7 мин)** |

  Все счётчики ClickHouse сверены с манифестом (`ingest_staging = 5 096 060` и др.),
  контрольные суммы бэкапа сходятся.

## 3. Восстановление (проверка)

```bash
bash scripts/restore-test.sh backups/<timestamp>
```

Скрипт:
1. проверяет `CHECKSUMS.sha256`;
2. поднимает **отдельное** окружение `ocenka-restore-test`
   (`compose.restore-test.yaml`: PostgreSQL 25432, ClickHouse 28123, MinIO 29100);
3. восстанавливает шесть БД PostgreSQL;
4. выполняет `RESTORE DATABASE market FROM Disk('backups','ch-<ts>')`;
5. копирует объектные бакеты S3 и проверяет целостность слепка тома;
6. сверяет счётчики с манифестом (`clickhouse-tables.tsv`, `*.du.json`);
7. печатает RTO по стадиям.

Рабочее окружение не затрагивается.

## 4. Ограничение локальной проверки ClickHouse-восстановления

На этой машине **16 ГиБ** памяти под контейнеры, из которых dev-ClickHouse
занимает до 8 ГиБ. Одновременный `RESTORE DATABASE` в отдельный инстанс
(29 ГБ, параллельное чтение) упирается в память хоста:

```text
Code: 74. DB::Exception: Cannot read from file ... errno: 12,
strerror: Cannot allocate memory
```

Правильная процедура для локальной приёмки: **остановить dev-стек** (или только
`clickhouse`) на время восстановления, поднять `ocenka-restore-test`, выполнить
`RESTORE DATABASE`, затем вернуть dev-стек. На стенде с 64+ ГиБ это ограничение
отсутствует.

Проверено офлайн-прогоном: PG 5 с, ClickHouse 239 с, S3 203 с, итого 461 с;
счётчики совпали с манифестом. Сырьевые бакеты `market-raw`/`market-parquet`
покрываются **слепком тома** (объектный `mc mirror` на 20 ГБ упирается в память
контейнера), поэтому объектная сверка выполняется по фактически скопированным
объектам, а полнота сырья — по целостности слепка (14 117 файлов).

## 5. Восстановление без бэкапа ClickHouse (replay)

Если бэкапа ClickHouse нет, но цел S3-архив:
1. применить схему `services/market/migrations/clickhouse/*.sql` (мигратор);
2. восстановить PostgreSQL `ocenka_market` (манифесты, watermarks, партии);
3. выполнить replay Parquet-манифестов (`docs/runbooks/MARKET_INGESTION.md` §6);
4. пересобрать витрины:
   `bash scripts/market-aggregates-backfill.sh`,
   `bash scripts/market-dimensions-backfill.sh`;
5. сверить `count()`/агрегаты с манифестами.

## 6. Чего бэкап НЕ покрывает

- секреты `.env` — хранятся отдельно (secret-хранилище, не в git);
- TLS-сертификаты Caddy — выпускаются заново;
- образы контейнеров — восстанавливаются из реестра/сборки по `git sha` (есть в
  манифесте).
