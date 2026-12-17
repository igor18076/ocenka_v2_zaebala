# Ocenka — прогноз ёмкости дисков при 210 млн версий ADS

**Дата снимка:** 2026-12-17 18:16–18:24 UTC (18.12.2026 02:16–02:24 Irkutsk)
**Сервер:** `home` (`serverjoski`), Ubuntu 26.04, 12/12 контейнеров healthy
**Рабочая копия:** `D:\all_proj\ocenka12`, сервер: `/opt/ocenka`
**Скрипт:** `scripts/server/ocenka-capacity-forecast.sh` (только чтение БД;
единственная запись — `state/capacity-forecast.env`)
**Состояние:** `/mnt/ocenka-data/backups/ocenka/state/capacity-forecast.env`
(146 строк, mode 0600, снимок `GENERATED_UTC=2026-12-17T18:20:39Z`)
**Запуск:** `sudo bash /opt/ocenka/scripts/server/ocenka-capacity-forecast.sh` —
exit 0 (полный прогон 18:16:28 UTC; state обновлён 18:20:39 UTC).
Сервисы не перезапускались, данные/схема не изменялись, секреты не выводились.

> **Единицы.** Все «GB»/«GiB» в этом отчёте и ключах `state/capacity-forecast.env` —
> **GiB (1024³)**, как в `df -h`. Ёмкости ФС: HDD `1832.70 GiB`, `/` `465.88 GiB`.
> Для сравнения в байтах: HDD `1 967 843 901 440 B`, `/` `500 235 124 736 B`.

## 1. Короткий вывод

- **На 210 млн версий HDD 1.8 ТБ помещается с запасом:** прогноз 52.1% занятости
  в обычном режиме (2 weekly full + 7 daily core), 58.2% в пике записи нового
  full (3 full до удаления старого); свободно ~878 GiB; preflight полного
  бэкапа требует ~190 GiB. По HDD порог 85% достигается только к ~344 млн
  версий (steady) / ~307 млн (пик при full), preflight перестанет проходить
  около ~343 млн.
- **`/` 466 ГБ — узкое место, а не HDD.** На 210 млн: **75.8%** без очистки
  (в пределах guard 85%, но выше желаемого warn-порога 75%) и **61.8%** после
  очистки Docker reclaimable (65.34 GiB). Без очистки 85% на `/` достигаются
  уже на **~244 млн** версий; на 250 млн прогноз **86.5% → SAFE=0**. Очистка
  отодвигает 85% до **~297 млн**; на 300 млн даже после полной очистки
  **85.8% → всё ещё выше 85%**, требуется вынос/расширение CH или снижение
  его overhead.
- **`SAFE=1` для 210 млн** (HDD и `/` ниже 85%, free под preflight). Но запас
  по `/` без очистки — всего ~43 GiB до guard; **очистку старых Docker-томов
  и неиспользуемых образов/кэша нужно сделать до подхода к ~220–240 млн**.
- **CF-бэкапы:** консервативный прогноз одного full на 210 млн — **111.93 GiB**
  (диапазон 84.3–111.9 GiB: маржинальная оценка по двум full даёт 84.3 GiB,
  прямая — 111.9 GiB; для capacity взят максимум). Два weekly full — 223.9 GiB;
  7 daily core — ~0.01 GiB (core не содержит bulk ADS). На HDD при 210 млн:
  PG 728.5 + 2×full 223.9 + прочее/резервы ≈ 954 GiB (52.1%).
- **Off-host (D: `D:\ocenka-offhost`) не вместит финальные full:** сейчас на D:
  свободно 150.3 ГБ, лежит 5 full-архивов (13.20 ГБ) + 4 core-архива (4.75 МБ).
  При 210 млн пять full по 111.9 GiB ≈ 560 GiB (даже два — 224 GiB), а
  preflight `pull-offhost.ps1` требует ~4.2×full+2 ≈ 472 ГБ. Сработает
  `-AutoCoreFallback` → останутся только core-архивы; для сохранения full
  off-host нужен внешний диск ≥500–600 ГБ либо смена стратегии/retention.
- **Ограничения прогноза:** линейная экстраполяция по фактическим bytes/version
  при текущей категорийной смеси; точность ±15–20% (см. §5). Текущий темп
  ~100–110 версий/с; прогресс 4.07% (8.55 млн из 210 млн на 18:20).

## 2. Фактические размеры (снимок 18:16–18:24 UTC)

### 2.1. Ход выгрузки (контекст)

- `ads_backfill_scans`: всего 16, **done 8**, running 1 (земля, все регионы),
  pending 7, failed 0; pages/rows_received — 8,548,139 строк (4.07% от 210 млн).
- `ads_versions` = **8,612,170** (18:20:39 UTC); темп за последние 120 с —
  ~98–107 версий/с (замеры скрипта 18:16–18:22). Рост ~100 тыс. версий/15 мин.
- `ads_listings` = 2,388,169; `ads_version_extras` = 101,512;
  `ads_price_history` = 3,712,369; `ads_actual_checks` = 5,521 (18:20:39).

### 2.2. Файловые системы (`df -B1`)

| Точка | Размер | Занято | Свободно | Занято % |
|---|---:|---:|---:|---:|
| `/mnt/ocenka-data` (HDD) | 1832.70 GiB | 38.60 GiB | 1700.93 GiB | 2.1% |
| `/` (SSD, LVM ext4) | 465.88 GiB | 89.45 GiB | 356.44 GiB | 19.2% |

Декомпозиция `/` (18:07–18:16 UTC, `du`, `docker system df`):

- `/var/lib/docker` ≈ 65 GiB: тома **64 GiB** (в т.ч. `ocenka_clickhouse-data`
  **11.72 GiB**, `ocenka_pgdata` 0.6 GiB, старые анонимные тома restore/тестов
  1.7 / 4.2 / 6.5 / 14 / 24 GiB и др.); `/var/lib/containerd` ≈ 11 GiB;
- `docker system df`: Images 11.66 GB (reclaimable 9.43 GB), Containers 1.15 GB,
  Local Volumes 68.41 GB (reclaimable **56.59 GB**), Build Cache 4.98 GB
  (reclaimable 4.02 GB);
- **reclaimable всего 65.34 GiB** (volumes 52.70 + images 8.89 + cache 3.74),
  очистка не выполнялась; остальное — ОС, `/usr` 4.2 GiB, `/opt` 0.55 GiB,
  `/var/cache` 1.1 GiB, `/var/log` 0.12 GiB, журнал 95 MiB.
- **Вывод:** `/` уже сейчас на ~65 GiB раздут старыми тестовыми/restore-томами;
  это главный резерв под CH на 210+ млн.

### 2.3. PostgreSQL (`ocenka_market`)

| Показатель | Значение |
|---|---:|
| Размер БД (`pg_database_size`) | 29.66 GiB (31 852 384 739 B) |
| Каталог PG на HDD (`/mnt/ocenka-data/postgres`) | 32.86 GiB (включая WAL) |
| WAL (`pg_ls_waldir`) | 3.12 GiB, 200 файлов; `max_wal_size=4GB`, `archive_mode=off` |
| WAL-резерв в модели | 1.88 GiB (до `max_wal_size+1GiB`) |
| `bytes/version` (DB / versions) | **3699 B/version** (включает heap+TOAST+индексы+остальные ADS-таблицы) |
| `ads_versions` (18:16:28, 8 588 103 версий) | **26.99 GiB**: heap 7.04, TOAST 17.87, индексы 1.82 |
| `ads_listings` | 1.49 GiB: heap 0.61, индексы 0.87 |
| `ads_price_history` | 0.80 GiB: heap 0.36, индексы 0.44 |
| `ads_version_extras` | 0.28 GiB: heap 0.08, TOAST 0.17, индексы 0.03 |
| прочие `ads_*` (checks/requests/jobs/…) | ~0.02 GiB суммарно |

Структура `ads_versions` (объясняет рост): ~2.24 КБ/версия приходится на
TOAST (raw JSONB; для новых версий `description`/`normalized` не дублируются —
они пустые, всё сырьё в `raw`), ~0.88 КБ — heap, ~0.23 КБ — индексы.
Категорийная смесь влияет на размер: земля (4.80 версии/листинг) сейчас 67%
версий; квартиры (2.52), дома (2.31), коммерция (1.97), гаражи (2.43),
комнаты (3.67), авто (1.46). При переходе на квартиры/дома доля листингов
на версию вырастет — это учтено в `bytes/version` через `ads_listings`
(0.277 листинга/версию сейчас); на 210 млн прогноз листингов ~58 млн.

Недавние версии «легче» старых: full-бэкап растёт медленнее, чем PG-база
(см. §2.4) — в модели это даёт диапазон full 84–112 GiB.

### 2.4. Full/core бэкапы на HDD и off-host

| Объект | Факт |
|---|---:|
| Weekly full `20261217T021728Z` | 2 411 907 252 B (`pg_dumpall.sql.gz`); 3 421 559 версий на момент |
| Weekly full `20261217T125256Z` (latest) | **3 735 673 981 B** (3.48 GiB); 6 527 266 версий на момент |
| Full: прямая оценка | 572.32 B/version → **111.93 GiB** на 210 млн (консервативно) |
| Full: маржинальная оценка по двум точкам | slope 426.24 B/version, intercept ~0.953 ГБ → **84.3 GiB** на 210 млн |
| Daily core (7 шт.) | всего 0.01 GiB; последний `pg_dumpall.sql.gz` 332 922 B + MinIO 0.84 МБ; каталог 1.65 МБ |
| Бэкапы `backups/ocenka` всего | 5.74 GiB (2 weekly + 7 daily + state) |
| Retention | `KEEP_WEEKLY=2`, `KEEP_DAILY=7`; `FULL_MIN_FREE_GB=180`, `FULL_HEADROOM_GB=50` |
| Off-host `D:\ocenka-offhost` | D: 892.87 ГБ всего, **свободно 150.31 ГБ**; `encrypted/` 15 файлов = 13.20 ГБ (5 full: 4×2.22 + 3.43 ГБ); `encrypted-core/` 4 файла = 4.75 МБ (по ~1.18 МБ); `KeepArchives 5`; `-AutoCoreFallback` |

Полный дамп — `pg_dumpall | gzip` (схема+данные всех БД); core исключает DATA
шести bulk-таблиц (`ads_versions`, `ads_listings`, `ads_price_history`,
`ads_version_extras`, `ads_actual_checks`, `ads_api_requests`), поэтому core
практически не растёт (~1.2–1.6 МБ). ClickHouse в бэкап не входит (только
схема — проекция восстанавливается из PG/ADS). WAL-архивирования нет.

### 2.5. ClickHouse (`market`, на `/` SSD)

`system.parts` (мигрант, active), 18:24:19 UTC:

| Таблица | Строк (физ.) | На диске | Несжато | Частей | Байт/строка | Сжатие |
|---|---:|---:|---:|---:|---:|---:|
| `listings_history` | 8 713 287 | 8.02 GiB (8 615 729 000 B) | 23.80 GiB | 394 (51 партиция) | 988.8 | 2.97× |
| `observation_registry` | 8 648 404 | 1.00 GiB | 1.19 GiB | 8 | 124.7 | 1.19× |
| `listings_current` | 2 425 018 | 0.23 GiB | 0.41 GiB | 7 | 101.4 | 1.80× |
| `market_aggregates` | 234 019 | 0.06 GiB | 0.14 GiB | 76 | 290.8 | 2.15× |
| `market_dimensions` | 30 603 | 0.01 GiB | 0.02 GiB | 56 | 439.2 | 1.71× |
| `ingest_staging` | 1 000 | 0.003 GiB | 0.006 GiB | 1 | 2689.1 | 2.30× |

- `market` всего **9.32 GiB** (18:20:39); FINAL rows = **8 612 170** = uniq obs
  = PG versions (на 18:20:39); uniq listing_id = 2 388 169.
- Том `ocenka_clickhouse-data` = **11.72 GiB**; разница с `market` — system БД
  (~1.0–1.1 GiB: `text_log` 664 MiB, `part_log` 131 MiB, `processors_profile_log`
  94 MiB, `trace_log` 92 MiB, …), метаданные и обычный merge-запас.
- **`bytes/version` CH = 1162 B/version** (market-таблицы, всё включено:
  history 989 + registry 125 + current ~28 + aggregates ~8 + dims ~1).
  Это в ~7.5× больше старой синтетической оценки 155 B/row из
  `MARKET_DATA_PLATFORM.md`: реальные ADS-описания/атрибуты дают ~1 КБ/строку.
- Физических дублей `listings_history` (до merge) — 78 342 строки (~0.9%);
  `FINAL` схлопывает; после FINAL дублей 0. Часть физического запаса учтена
  коэффициентом 1.15.

## 3. Методика прогноза

Все сценарии считаются от текущего снимка (V = `ads_versions`):

1. **PostgreSQL.** `PG(V) = PG_DIR + (V − V_now)×(PG_DB/V_now) + WAL_резерв`.
   `PG_BYTES_PER_VERSION = 3699 B` (фактический `pg_database_size`/versions,
   включает TOAST и индексы). `PG_DIR` = 32.86 GiB (фактический `du` каталога
   PG, включая WAL); WAL ограничен `max_wal_size` и не растёт с числом версий;
   добавлен резерв до `max_wal_size+1GiB`.
2. **Full-бэкап.** Консервативно: `F_full = F_latest × V / V_at_latest_full`,
   где `V_at_latest_full` = число версий с `created_at <=` метке latest full
   (6 527 266 для `20261217T125256Z`). Это даёт 572.32 B/version. Дополнительно
   по двум full (3 421 559 → 6 527 266 версий; 2.412 → 3.736 ГБ) — линейная
   регрессия: 426.24 B/version + ~0.953 ГБ → 84.3 GiB на 210 млн. Для capacity
   берётся **max(direct, marginal)** = 111.93 GiB. Core: 7 daily ≈ 0.01 GiB
   (не содержит bulk ADS), в модели константа.
3. **HDD.**
   - steady = `PG + 2×full + 7×core + HDD_other + 2 GiB резерв`;
   - peak = `PG + 3×full + 7×core + …` — пока пишется новый full, два старых
     ещё на диске; retention/удаление происходит после успеха;
   - preflight backup.sh: free перед full ≥ `max(180, 1.25×full + 50) GiB`;
   - `HDD_other` — фактический `df used − PG_DIR − backups` (сейчас ≈0) + 2 GiB.
4. **ClickHouse (на `/`).**
   - таблицы: `CH_tables(V) = CH_BPV × V` (1162 B/version);
   - том: `CH_vol(V) = CH_vol_now + (CH_tables(V) − CH_tables_now)×1.15 + 8 GiB`.
     Коэффициент 1.15 — запас на физические дубли/merge (сейчас 0.9%) и
     возможные перепроекции; 8 GiB — system-логи/метаданные/ temp merge
     (сейчас system+overhead ≈ 2.4 GiB, с ростом объёма и числа merge растёт).
5. **`/`.**
   `ROOT(V) = ROOT_used_now + (CH_vol(V) − CH_vol_now) + 5 GiB` (резерв на
   логи/кэш/образы). Вариант «после очистки» вычитает `docker reclaimable`
   (65.34 GiB = volumes 52.70 + images 8.89 + build cache 3.74; очистка не
   выполнялась). Базовый `SAFE` считается **без очистки** — консервативно.
6. **Порог.** `SAFE_PCT=85` (действующий `ocenka-disk-guard`), для пика full —
   `PEAK_SAFE_PCT=90`; при 210M `SAFE=1`, если HDD steady/peak в пределах,
   HDD free ≥ preflight и `/` ≤85%.
7. **Чувствительность.** ±15–20%: категорийная смесь будущих версий
   (land → apartments/houses), сжатие `raw`, фактический рост `ads_listings`/
   `price_history`, физические дубли/merge CH, system-логи CH, размер
   Docker-слоёв. Оценка не является гарантией; скрипт воспроизводим и
   обновляет state при каждом запуске.

## 4. Таблица прогноза (GiB; 210M — целевой)

Значения — из `state/capacity-forecast.env` (18:20:39 UTC; V=8 612 170).
`full` — консервативный max(direct, marginal); `CHvol` — прогноз тома CH;
`ROOTclean%` — после очистки Docker reclaimable 65.34 GiB.

| Сценарий | PG | full | 2×full | CHvol | HDD used% | HDD free | HDD peak% | ROOT% | ROOTclean% | SAFE |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| 150M | 521.8 | 80.0 | 159.9 | 195.7 | 37.3 | 1149.0 | 41.7 | 59.8 | 45.7 | 1 |
| **210M** | **728.5** | **111.9** | **223.9** | **270.4** | **52.1** | **878.3** | **58.2** | **75.8** | **61.8** | **1** |
| 250M | 866.3 | 133.3 | 266.5 | 320.1 | 61.9 | 697.9 | 69.2 | 86.5 | 72.5 | 0 |
| 300M | 1038.6 | 159.9 | 319.8 | 382.4 | 74.2 | 472.3 | 83.0 | 99.8 | 85.8 | 0 |

Дополнительно на 210M: полный бэкап 111.9 GiB; preflight требует 189.9 GiB
free (есть 878.3); HDD пик 58.2%; HDD 85% достигается на ~343.8 млн (steady),
~307.4 млн (пик full), preflight-лимит ~343.0 млн, 90% пик — ~325.6 млн.
`/` без очистки достигает 85% на **~244.5 млн**; после очистки — на
**~297.0 млн**.

Ключи `state/capacity-forecast.env` (обязательные): `VERSIONS=8612170`,
`TARGET=210000000`, `PG_BYTES_PER_VERSION=3699`,
`HDD_FORECAST_USED_PCT_210M=52.08`, `HDD_FREE_GB_210M=878.32`,
`ROOT_FORECAST_USED_PCT_210M=75.79`, `SAFE=1`,
`PROJECTED_FULL_BACKUP_GB_210M=111.93`; также `HDD_FORECAST_PEAK_USED_PCT_210M=58.18`,
`ROOT_FORECAST_USED_PCT_AFTER_CLEANUP_210M=61.76`,
`HDD_SAFE_210M=1`, `ROOT_SAFE_210M=1`, `SCENARIO_SAFE_250M=0`, `SCENARIO_SAFE_300M=0`,
`HDD_85PCT_STEADY_VERSIONS=343764523`, `HDD_85PCT_PEAK_VERSIONS=307437941`,
`ROOT_85PCT_VERSIONS=244483442`, `ROOT_85PCT_AFTER_CLEANUP_VERSIONS=296986622`.

## 5. Когда закончится место и пороги безопасности

| Ресурс / порог | Текущий прогноз | Комментарий |
|---|---:|---|
| HDD steady 85% (2 full) | ~343.8 млн версий | запас ~1.6× от цели |
| HDD пик full 85% (3 full) | ~307.4 млн версий | полный бэкап — самый «толстый» момент |
| HDD preflight перестанет проходить | ~343.0 млн версий | free < 1.25×full+50 GiB |
| HDD пик 90% | ~325.6 млн версий | выше guard; потребуется расширение/сокращение full |
| `/` 85% без очистки | **~244.5 млн версий** | **главный ограничитель** |
| `/` 85% после очистки 65.3 GiB | ~297.0 млн версий | на 300M всё ещё 85.8% |
| `/` 100% (оценка) без очистки | ~285–290 млн | OOM/невозможность merge CH |

**Рекомендуемые пороги/действия (не выполнялись — только рекомендации):**

1. **Сейчас (до 220–230 млн):** освободить `/` — проверить и удалить
   неиспользуемые анонимные тома (`docker volume prune` — 52.7 GiB; старые
   24/14/6.5/4.2/1.7 GiB тома от restore/тестов), неиспользуемые образы
   (8.9 GiB) и build cache (3.7 GiB). Это переводит `/` с 75.8% на 61.8% при
   210M и отодвигает 85% с ~244 до ~297 млн. Не трогать активные тома
   (`ocenka_clickhouse-data`, `ocenka_pgdata`, MinIO/RabbitMQ/Caddy/Dex).
2. **Пороги мониторинга:** сохранить guard-pause на 85% (`ocenka-disk-guard`),
   добавить ранние WARN: `/` 70% и 78%, HDD 65% и 75%; отдельный алерт на
   `HDD free < 1.25×last_full + 50 GiB` и на `/` >80%. Учитывать, что
   disk-guard при 85% **останавливает ADS** (paused, ручной resume) — лучше
   реагировать на 75–80%.
3. **План по ёмкости:** до ~240 млн — очистка `/`; к ~250 млн — либо держать
   `/` после очистки (72.5% на 250M), либо переносить CH на HDD/другой диск.
   Проверить сценарий «CH на HDD»: к 210M HDD вырастет примерно до
   728 + 224 + 270 + резервы ≈ 1230 GiB (~67%), пик ~74% — HDD 1.8 ТБ это
   выдерживает; `/` освобождается от 270+ GiB. Альтернатива — расширение `/`
   или отдельный SSD/NVMe под CH.
4. **Бэкапы:** при 210M full ~112 GiB; два weekly = 224 GiB; preflight ~190 GiB
   free — HDD проходит. Пересматривать `KEEP_WEEKLY`/`FULL_MIN_FREE_GB` при
   подходе к ~300M (там полный бэкап ~160 GiB, два = 320 GiB, пик 3 full =
   480 GiB; HDD ещё проходит, но запас ~17% до 85%).
5. **Off-host:** D: 150.3 ГБ не вместит финальный full (даже один 112 GiB +
   проверка/копия требуют ~2×). До следующего weekly full: внешний диск
   ≥500–600 ГБ либо осознанно `-AutoCoreFallback`/CoreOnly (ежедневные core
   ~1.2 МБ покрывают метаданные/шаблоны/секреты, но не ADS). Ключ шифрования
   хранить отдельно от архива (сейчас оба на станции — риск из
   `SERVER_BACKUP.md` остаётся).
6. **CH:** следить за `system.parts` (активные части, дубли, `text_log`/
   `part_log`), при необходимости ограничить TTL системных логов; не делать
   полную пересборку/миграцию CH на пике (нужен дополнительный объём под
   копию); `listings_history` уже 8.02 GiB при 8.7 млн строк физ. — это
   ~1 КБ/строка, а не 155 Б, поэтому старые оценки CH (100 GiB на 210M)
   занижены; актуальный прогноз — 270 GiB тома на 210M.
7. **Проверка прогноза:** перезапускать `ocenka-capacity-forecast.sh`
   минимум еженедельно и на рубежах 50/100/150 млн; пороги в state-файле
   пересчитываются автоматически. При отклонении `bytes/version` >±10% или
   появлении новых крупных таблиц — пересмотреть модель.

## 6. Воспроизводимость

```bash
# на сервере от root
sudo /opt/ocenka/scripts/server/ocenka-capacity-forecast.sh
# состояние (без секретов, mode 0600):
sudo grep -E '^(VERSIONS|TARGET|PG_BYTES_PER_VERSION|HDD_FORECAST_USED_PCT_210M|HDD_FREE_GB_210M|ROOT_FORECAST_USED_PCT_210M|SAFE|PROJECTED_FULL_BACKUP_GB_210M)=' \
  /mnt/ocenka-data/backups/ocenka/state/capacity-forecast.env
```

Скрипт делает только `SELECT` к PostgreSQL/ClickHouse, `df`/`du`,
`docker system df` и чтение каталогов бэкапов; пишет только
`state/capacity-forecast.env` (атомарно, `mktemp`+`mv`, mode 0600). Пароли
читаются из `.env` и не печатаются. Копия state-снимка на 18:20:39 UTC —
в выводе прогона; значения выше взяты из неё. В рабочей копии:
`scripts/server/ocenka-capacity-forecast.sh`, этот отчёт.
