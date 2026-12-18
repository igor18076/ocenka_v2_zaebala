# Ocenka на сервере home — итоговый отчёт (обновляется)

> **Статус: промежуточная версия.** Полная выгрузка ADS ещё идёт; отчёт
> обновляется по мере завершения этапов. Последнее обновление:
> **2026-12-17 13:40 UTC**. Снимок 07:14 — в §1–§10; состояние 12:00 — §11;
> **доведение до ideal (PG-тюнинг, аналитика 51/51, FK-индекс, orphan-очистка,
> свежие бэкапы/off-host, restore) — §12**. Финальная версия — после
> завершения плана 16 задач, полной пересборки витрин и
> `ocenka-backfill-verify.sh` → `COMPLETE`.
>
> **Итог сессии 17.12 (без завершения выгрузки):** сервер и 6 сервисов
> развёрнуты и здоровы; Иркутск 8/8 done; идёт общий проход (земля 1 994 стр.,
> 2,16 млн земельных версий); всего 4,91 млн версий, CH rows=obs, дублей 0;
> устранены CH-дубли (0014–0016), земляные единицы (v3–v5), сквозная оценка и
> B9-шаблон v2, инкремент с 22, бэкапы/restore/off-host preflight, watcher и
> алерты финализатора; автофинализация готова; QA зелёный. Выгрузка занимает
> недели — см. ETA, §9–10 и `PROGRESS.md`.

## 1. Краткое резюме

- На сервере `home` (Ubuntu 26.04, 28 потоков, 61 ГиБ RAM, HDD 1,8 ТБ под
  `/mnt/ocenka-data`) развёрнуты **шесть** прикладных сервисов Ocenka и
  инфраструктура (PostgreSQL+PostGIS, ClickHouse, MinIO, RabbitMQ, Dex,
  Caddy); все 12 контейнеров healthy.
- Полная история ADS API выгружается по плану **16 задач** (Иркутская область,
  затем все регионы; порядок `5 → 2 → 4 → 7 → 6 → 3 → 8 → 22`); ожидаемый
  объём ~210 млн строк; прогресс на 07:14 UTC 17.12 — **2,29%** (4,807 млн
  строк `rows_received`; `verify` 07:14), ETA — недели (см. §3).
- **Иркутский проход завершён 00:56:37 UTC:** все 8 задач Иркутской области
  (земля, квартиры, дома, коммерческая, гаражи, комнаты, зарубежная,
  транспорт) — `done`; Иркутск — 2 490 951 версия. Автоматически стартовал
  **общий проход по всем регионам** с земли (priority 100; 1 994 стр. на 07:14,
  id 567 969 591); all-region cat2 — сохранённый прогресс 319 стр.
- Впервые загружен транспорт: 91 334 версии категории 22 (Иркутск) в PG;
  ClickHouse domain `vehicle` — 91 334 obs / 62 507 listings; `real_estate` —
  4 809 974 obs; поиск/аналитика не смешиваются; дублей 0.
- В базе на 07:14 UTC: **4 912 023 версии**; земля **2 157 863**; CH
  rows=obs=4 912 023, **дублей 0**. DQ-снимок 07:13: версий 4 899 337,
  listings 1 470 646, extras 64 942, осиротевших **2 953**, дублей версий 0;
  CH `history_obs=history_rows=4 901 308`, `history_listings` 1 468 021;
  квартиры 1 725 685, комнаты 92 702, дома 590 575, земля **2 148 089**,
  коммерческая 151 608, гаражи 102 130, транспорт 91 334, зарубежная 126;
  топ-регионы: Иркутская 2 491 166, Московская 191 824, Краснодарский 146 453,
  Крым 99 937, Самарская 68 451; `verify` 07:14: CH-дублей 0, земля pending 0.
- **Инкремент с транспортом (22) проверен live 02:54–03:08 UTC:** временно
  categories `{2..8,22}`, интервал 5; два job (`d4599b99-…`, `a9e43a69-…`) —
  90/90 и 12/12 интервалов, failed 0, rows_loaded 44 188 + 2 719 (new 38 979 +
  1 481), ошибок 0; env возвращён в `2..8`/1440. Автофинализатор безопасно
  добавит 22 и поставит 5; после его срабатывания проверить incremental.
- **Автофинализация:** установлен `ocenka-backfill-finalize.timer` (каждые
  5 мин; `scripts/server/ocenka-backfill-finalize.sh`): при 16/16 done и
  `verify=COMPLETE` сам возвращает `ADS_INCREMENTAL_INTERVAL_MINUTES=5`,
  добавляет 22 в `ADS_CATEGORIES`, пересоздаёт market, ждёт новый incremental
  job, повторяет verify, снимает data quality и запускает core-бэкап
  (state/логи — `state/finalize/`). Проверено: dry-run, systemd-юнит (1 с,
  success, `.env` не изменён), mock-прогон полной ветки и повторный запуск
  (идемпотентность) — OK; таймер включён (следующий запуск 02:15 UTC).
  Runbook §3.1; финализатор не запускает weekly full/off-host — они на
  штатных таймерах.
- Оценка на реальных данных: два демо-проекта FINALIZED, отчёты DOCX/PDF/XLSX
  (см. §5). Сквозной сценарий, TLS, мониторинг, бэкапы/restore и off-host
  копии работают; открытые вопросы — §9.

## 2. Доступы и эксплуатация

- Web: <http://192.168.0.28:8080> и <https://192.168.0.28:8443>
  (Caddy `tls internal`, CA `/home/igor/ocenka-web-ca.crt`; HTTP сохранён).
- Netdata: <http://192.168.0.28:19998> и <https://192.168.0.28:19997>
  (CA `/home/igor/ocenka-netdata-ca.crt`; basic-auth).
- Оба CA самоподписанные; доступ только LAN; `SESSION_COOKIE_SECURE=false`.
  Для внешнего доступа нужны домен/публичный сертификат (ACME), `Secure`
  cookies и VPN/reverse-proxy — не делалось.
- OIDC: Dex с двумя redirect URI (HTTP и HTTPS); выбор по `X-Forwarded-Proto`,
  allowlist в signed state-cookie; проверено: HTTPS-вход даёт
  `redirect_uri=https://...`, HTTP — `http://...`.
- Документация инфраструктуры: `docs/infrastructure/SERVER_INFRA.md`,
  `docs/runbooks/SERVER_BACKUP.md`, `docs/runbooks/ADS_BACKFILL_COMPLETION.md`,
  `docs/architecture/ADS_IMPORT.md`.

## 3. Полная выгрузка ADS API

### План и состояние (03:25 UTC)

| Область | Категории | Состояние |
|---|---|---|
| Иркутская область | 5 земля, 2 квартиры | **done** (196 стр. / 195 539; 1 316 стр. / 1 315 228) |
| Иркутская область | 4 дома | **done** (572 стр. / 571 845, id 690 918 699) |
| Иркутская область | 7 коммерческая | **done** (141 стр. / 140 059) |
| Иркутская область | 6 гаражи | **done** (102 стр. / 101 249) |
| Иркутская область | 3 комнаты | **done** (94 стр. / 93 598) |
| Иркутская область | 8 зарубежная | **done** (1 стр. / 126) |
| Иркутская область | 22 транспорт | **done** (92 стр. / 91 495) |
| Все регионы | 5 земля | **running** (1 994 стр. на 07:14, id 567 969 591) |
| Все регионы | 2→4→7→6→3→8→22 | pending (all-region cat2: 319 стр., id 443 957 760 сохранён) |

- Оценка объёма: недвижимость ~199,45 млн версий + транспорт ~8–10 млн
  (категории 21 и 22 отдают одинаковые строки; сканируется только 22).
- Ожидаемые строки: `ADS_BACKFILL_EXPECTED_ROWS=210000000`; прогресс по
  `rows_received` на 02:10 — ~1,6% (~3,3 млн строк). ETA: **недели**; ориентир
  ~3–6+ недель с 16:06 UTC 16.12 (скорость 5–7,4 стр./мин; all-region земля
  идёт по плотным ID — 1 994 стр. на 07:14, ID 568,0 млн, плотность выросла
  до ~41 тыс. ID/стр., ETA земли ~9–12 ч; all-region cat2 — длинный полюс;
  ETA уточняется по факту; автофинализация и мониторинг готовы).
- Параметры: `startid`-пагинация (1000 строк/страница — предел ADS API
  подтверждён: `limit=2000/5000` всё равно возвращает 1000), интервал 6 с,
  `withphone=0`, `city=<регион>` для иркутского прохода (проверено для всех
  категорий 2–8 и 22), 5 источников/категории через `ADS_SPLIT_SOURCES`.
- **Скоростной режим (20:23 UTC):** `ADS_INCREMENTAL_INTERVAL_MINUTES=1440`
  (инкремент раз в сутки; checkfeed включён) — освобождены слоты rate limiter;
  замер 20:23–20:30: 47 стр. за 6 мин 23 с = **7,36 стр./мин** (было
  ~5,5–6,1), только scan-запросы. После завершения backfill вернуть 5–15.
- Устойчивость: курсоры в `ads_backfill_scans`, `paused` в `ads_state`,
  heartbeat, watcher/алерты stall/failed/inactive; рестарты market
  возобновляют скан; numeric overflow и 429 обработаны.
- Транспорт (22): domain=vehicle, property_type=car; в real_estate
  поиск/аналитика не смешиваются; после исторической загрузки добавить 22 в
  `ADS_CATEGORIES` для инкремента (сейчас 2..8).

## 4. Качество данных и исправленные дефекты

- **Земля — единицы площади (v3/v4/v5, 18:17–20:17 UTC):** ADS отдаёт
  «Площадь» земли в сотках (`params2` «Площадь, сот.»), а не в м²; v3
  конвертирует сотки/га/м² (ключи params2 и число+единица), v4 исправляет
  длинные JSON-числа (`24.600000000000001` ↔ «24.6 сот.»), v5 — ratio-эвристику
  «N га» ↔ сотки/м² (`area≈N*100` / `N*10000`). Итог: **198 840** участков,
  converted **198 377 (99,77%)**, unverified **177 (0,09%)**, 286 без площади,
  `area_out_of_range` 8; медианы земли: **1 030 м² / 1 000 000 ₽ /
  820–833 ₽/м²** (было 11 «м²» / 80 000 ₽/м²). `verify` требует `pending=0`.
  По мере общего прохода (01:52 UTC 17.12): земли **540 726**, converted
  **539 977 (99,86%)**, unverified 184, `area_null` 579, `area_out_of_range`
  14; медианы **1 300 м² / 600 000 ₽ / 371 ₽/м²**; к 02:07 земли 671 312.
  Топ-регионов: Иркутская 194 698, Московская 32 987, Краснодарский 15 877,
  Пермский 14 276, Самарская 12 915; новые строки нормализуются текущей v5.
  На 07:14 UTC земля **2 157 863**; DQ 07:13: converted **2 145 430**,
  unverified **699** (0,03%), `area_out_of_range` **68**, pending 0;
  v5 2 063 686, v3/v4 33 229/51 174 (общий проход продолжается; новые строки —
  v5; 2 145 628 строк с флагом converted).
- **ClickHouse — дедупликация истории (0014–0016):**
  - 0014/0015 (20:53–20:59 UTC): ORDER BY включал `payload_sha256` и
    `observed_at`, поэтому перепроекции земли и разные записи месяца с одним
    `observation_id` не схлопывались `FINAL` (19 053 групп / 38 417 строк на
    20:41); detail поиска возвращал старую строку, нарушая `area_min`/`price_min`.
    Миграции пересоздали таблицу с дедупликацией по последней
    `observed_at/ingested_at`; поиск/detail — `FINAL` + `ORDER BY observed_at
    DESC, ingested_at DESC LIMIT 1 BY observation_id`. После 0015: дублей 0.
  - **0016 (17.12 03:15 UTC):** инкремент с транспортом выявил **47 групп**
    дублей house/sale: у одного `observation_id` город менялся «Москва» →
    «Новая Москва», а `PARTITION BY region_code` и ORDER BY с
    `region_id/city_id/property_type/deal_type` оставляли строки в разных
    партициях (PG хранит одну каноническую версию месяца). Миграция
    `0016_history_dedup_month`: `PARTITION BY toYYYYMM(observed_at,
    'Europe/Moscow')` (месяц версии, как ObservationID), `ORDER BY (scope_key,
    observation_id)`, дедупликация по observation_id, bloom-индексы
    region/city/region_id/city_id/property_type/deal_type/source_code.
    Применена 03:12:58–03:15:09 UTC при остановленном market (новый бинарник с
    embedded-миграцией; checksum `28d4d4d98486…`). После: **rows=obs=3 728 560,
    дублей 0; PG=CH=3 728 560**; `ads_4ed0af6f…` — одна строка «Новая Москва»
    (observed 01:48, ingested 02:55); поиск/аналитика проверены.
  - На 03:19 UTC: CH rows=obs=**3 744 309**, дублей 0; домены `real_estate`
    3 652 975 / `vehicle` 91 334.
- **Поиск/аналитика:** фильтры `area_min/max`, `price_min`, `city`,
  `property_type`, `deal_type` соблюдаются; дедуп по listing_id (свежая
  версия); land 500–5000 → 500..5000 м², PPM 550–13 750; серия land —
  51 месяц (~2 850 ₽/м²), apartment Москва — 31 месяц (~512 374 ₽/м²);
  `aggregated` с city → 422 `aggregates_unsupported` (UI использует
  `/analytics`).
- **Пропуски/особенности:** `year_built` — 100% null (ADS не отдаёт
  структурно; парсинг описаний даёт ~3–4%, нецелесообразен); `condition` не
  заполняется; у квартир price null 0,1%, area 0,4%, rooms 0,8%, floor 1,6%;
  координаты есть; **аренда** — смешение суток/месяцев в ADS (150 536 флагов
  PPM из 533 584 rent-квартир); не ошибка нормализации, sale не затронут.
- **Транспорт (22, Иркутск, 00:56 UTC):** 91 334 версии; нормализация
  `domain=vehicle`, `property_type=car`; CH `vehicle` — 91 334 obs / 62 507
  listings; `real_estate` поиск/аналитика не смешиваются; `area_m2`/PPM
  отсутствуют (`missing_area`) — норма для автомобилей; цены/заголовки
  («Kia Rio 1.6 AT, 2017…») корректны.
- **Осиротевшие listings:** 2 953 строки без версий/extras на 07:13 UTC (источники 6/3/5,
  созданы 16.12) — не удалялись, решение за владельцем.
- **Прочее:** числовой overflow (id 679988647) закрыт guard-границами;
  `price_per_m2_anomaly` 155k — в основном аренда; мелкие «м²»-участки
  (1 м²) — ошибки источника; `year_built`/`condition` — ограничения ADS.
- Подробности: `docs/audit/ADS_DATA_QUALITY_20261216.md`.

## 5. Оценка на реальных данных

- Демо-проект №1 «2-комн. квартира, Москва»: 3 утверждённых sale-аналога,
  `comparative.real_estate.v1` = **24 418 574 ₽**; проект FINALIZED, отчёты
  DOCX/PDF/XLSX ready; снимок VALID.
- Демо-проект №2: поиск без фильтров → 20/20 sale; расчёт **21 166 578 ₽**;
  FINALIZED, отчёты ready.
- Исправлены B1–B5, B8 (year_built NULL→null, deal_type в подборе, comparables
  в черновике/валидации/снимке, откат FINALIZING, observed_at `Z`), B6
  (фильтры series/dimensions, history fallback), B9-механизм (системный
  `valuation_report_v1`, warnings в API/UI).
- **B9 (DOCX-шаблон, 17.12 01:35 UTC):** миграция `0005_valuation_template_v2`
  зарегистрировала `valuation_report_v1` v2 — реальный DOCX-шаблон
  (`templates/valuation_report_v1/v2.docx`, 38 987 Б, sha `7674e9c5…`,
  `requires_review`): титульный лист, общие сведения, методические основания,
  `{{REPORT_BODY}}`, подписи. Новые черновики проекта №2 используют его:
  `a1e68c05-…` (docx/xlsx) — template_version 2, warnings только
  `template_requires_review`, DOCX 44 683 Б; `675c0cd2-…` (pdf/docx) — PDF
  313 737 Б (`%PDF-`); неразрешённых плейсхолдеров 0, neutral не используется.
  Runbook — `docs/runbooks/REPORT_TEMPLATES.md`. **Образ `ocenka/report:local`
  пересобран 01:45 UTC** (включает миграцию 0005; контейнер healthy,
  `/readyz` 200). **Остаётся:** методическая и юридическая проверка/утверждение
  шаблона владельцем; старые final-отчёты демо-проектов не пересобирались и
  остаются на историческом `system.neutral`.
- Отчёты/скриншоты: `.cache/realdata/` (локально, не в git); аудит —
  `docs/audit/REAL_DATA_VALUATION_20261216.md`.

## 6. Бэкапы и восстановление

- Tiered-схема: **daily core** (00:00 UTC; PG без bulk ADS + MinIO + секреты/
  конфиги + CH schema; retention 7) и **weekly full** (вс 01:00 UTC; полный
  PG, MinIO, секреты/конфиги, CH schema; retention 2), preflight свободного
  места, heartbeat/алерты, disk-guard 85%.
- **Full 21:05–21:08 UTC:** 963 МБ (PG dump 1 008 013 634 Б, MinIO 520 651 Б,
  CH schema 0015), SHA OK; **restore 21:13 UTC — PASSED, 286 с**: 1 359 152
  версии, 457 417 listings, 24 040 extras, 2 171 запрос, 16 сканов; core 2/6/8;
  control 18 / valuation 8 / intelligence 11 / report 7 таблиц; temp удалён.
- **Core:** systemd-юнит проверен 22:46–22:48 UTC (Result=success; daily 4/7,
  SHA OK); **автоматический запуск по таймеру 00:00:01–00:02:43 UTC 17.12**:
  `daily/20261217T000001Z` 1,2 МБ, SHA OK, retention 5/7, `CORE_LAST_STATUS=success`.
  **Core после B9 01:29–01:32 UTC 17.12:** `daily/20261217T012913Z`, 1,5 МБ,
  SHA OK, retention 6/7; включает report DB с миграцией 0005 и шаблон v2 в
  MinIO. **Full через systemd 02:17–02:25 UTC 17.12:** success, 8 мин 05 с;
  `weekly/20261217T021728Z` — **2,3 ГБ**, SHA OK, retention 2/2, HDD 18 ГБ.
  **Off-host 02:26 UTC:** weekly 021728Z (59 файлов) + daily 012913Z (54 файла)
  SHA OK; архив `ocenka-backup-20261217T022625Z.tar.gz.enc` — **2 379 924 624 Б**,
  sha256 `a9fee94a…`; в `D:\ocenka-offhost` 4 архива, свободно 158,5 ГБ;
  включает B9-шаблон/миграцию. **Restore-тест full 021728Z: PASSED, 670 с**
  (3 421 759 версий, 1 188 444 listings, 31 674 extras, 4 262 запроса,
  16 сканов; core 2/8/12; control 18 / valuation 8 / intelligence 11 /
  report 7 таблиц; roles 28, databases 10, spatial 8500; temp удалён).
  Ранее core 21:03–21:04 — 3/7.
- **Off-host:** `scripts/backup/pull-offhost.ps1` (SHA256SUMS,
  AES-256-CBC/PBKDF2, проверка расшифровки, ротация). Task Scheduler:
  `Ocenka Offhost Backup` (вс 10:00, weekly full+daily core, KeepArchives 5,
  `pull.log`) и **`Ocenka Offhost Core`** (ежедневно 10:05, `-CoreOnly`,
  только daily core ~1,2 МБ, `encrypted-core/`, KeepArchives 14, `pull-core.log`,
  создана 17.12 10:44 local; тест `LastTaskResult=0`). Копии full: 18:31/18:40
  (505 МБ), 21:28 (995 МБ), **02:26 — 2 379 924 624 Б, sha `a9fee94a…`**
  (weekly 021728Z + daily 012913Z, SHA 59+54 OK; включает B9); core-only:
  `ocenka-core-20261217T024351Z` (`79777c6f…`) и `…024409Z` (`ba2b9b93…`).
  Ключ — `C:\Users\igor1\.ocenka\offhost-passphrase.txt` (ACL user/SYSTEM/
  Admins, вне git); восстановление из архива по README проверено 18:46 UTC.
  **Ёмкость (оценка):** при 3,42 млн версий PG 13 ГБ / full dump 2,41 ГБ /
  архив 2,38 ГБ; линейно к 210 млн — PG ~0,8 ТБ, full ~146 ГБ; сервер
  ~1,1 ТБ из 1,8 ТБ (при 300 млн ~1,5 ТБ — tight); `D:` 158,5 ГБ не вместит
  финальный full + временную копию проверки (~2×146 ГБ) → нужен внешний диск
  >=500 ГБ либо стратегия «server weekly full + daily core-only off-host».
  **Core-only restore test (17.12):** архив 024409Z расшифрован (SHA OK),
  SHA256SUMS 54/54; PG restore 7 с; databases 10, roles 28, spatial 8500;
  report alembic 0005 + template v2; core 2/8/12; market 31 таблица, 16 сканов,
  ADS bulk 0; `minio-data.tar.gz` содержит объект шаблона v2; temp удалён.
  **Full-mode regression после CoreOnly (02:49 UTC):** pull weekly+daily —
  SHA 59+54 OK; архив `ocenka-backup-20261217T024914Z.tar.gz.enc` —
  2 379 924 624 Б, sha `99a7482d…`; 5 full + 3 core архива, `D:` свободно
  156,2 ГБ. **Core после CH 0016 (03:20:56 UTC):** `daily/20261217T032056Z`
  1,6 МБ, SHA OK, retention 7/7; CH schema содержит `PARTITION BY
  toYYYYMM(observed_at, 'Europe/Moscow')`; core-only off-host 03:27 — 59 файлов
  OK, архив `ocenka-core-20261217T032749Z.tar.gz.enc` 1 191 616 Б, sha
  `623a24ba…`. **Core restore 032056Z (05:13 UTC): PASSED, 6 с**; databases 10,
  roles 28, spatial 8500; report alembic 0005, template_versions 3, runs 5;
  core 2/8/12; market ads_versions 0, scans 16; temp удалён — core после 0016
  восстановим и содержит B9-шаблон/миграцию.
  **Preflight/AutoCoreFallback (06:03–06:12 UTC):** `pull-offhost.ps1` требует
  ~4,2× full + 2 ГБ свободного места (tar, распаковка, encrypt/decrypt-проверка);
  при нехватке — `-AutoCoreFallback` (weekly wrapper) уходит в CoreOnly, иначе
  ошибка до копирования. Тесты: forced fallback → `ocenka-core-20261217T060316Z`
  (1 191 616 Б, sha `6da2534d…`, 59 файлов); guard без fallback → exit 1, tmp
  удалён; full → `ocenka-backup-20261217T060333Z` (2 379 935 264 Б, sha
  `ab108efb…`, 59+59 OK); scheduled full → `…060721Z` (sha `d4eba908…`,
  `LastTaskResult=0`, pruned 184020Z). Сейчас 5 full + 4 core архива, `D:`
  свободно 152,3 ГБ; full off-host работает до ~35 ГБ, дальше авто-CoreOnly;
  финальный full ~146 ГБ требует ~615 ГБ → внешний диск >=500–600 ГБ.
- Ограничения: RPO ADS ≤7 дней; CH — проекция (не бэкапится); off-host копии и
  ключ на одной станции; внешний/off-site носитель для финальных full пока не
  заведён (core-only ежедневно защищает метаданные/шаблоны/секреты).
- Детали: `docs/runbooks/SERVER_BACKUP.md`.

## 7. Мониторинг и алерты

- Netdata: ADS-backfill gauges (stall, failed, inactive_incomplete,
  finalize_status, finalize_failed) + watcher (каждую минуту); health-алармы
  `ocenka_ads_backfill_stalled/_failed/_inactive_incomplete/_finalize_failed`;
  диски 80/90%, SMART sdb, backup failed/stale, docker restarts; disk-guard при
  >85% ставит импорт на паузу.
- **Исправлен дефект мониторинга (17.12 04:50–05:00 UTC):**
  `market_ads_backfill_rows_received` при rows≥1e6 отдаётся как `4.121139e+06`;
  `is_num` в `netdata-ads-backfill-watch.sh` не принимал экспоненту → watcher
  падал `metric rows missing/invalid`, state застыл на 21:13 UTC, stall/failed/
  inactive алерты не публиковались ~7,5 ч (обнаружено при проверке). Исправлено:
  regex принимает `e/E`, счётчики нормализуются `as_int`; watcher снова
  публикует (`active=1 pages=4147 rows=4.142e+06 stall=0`, state обновлён).
  Добавлены `ocenka.ads.finalize_status`/`finalize_failed` и alarm
  `ocenka_ads_backfill_finalize_failed` (`on: statsd_ocenka.ads.finalize_failed_gauge`);
  проверено: 4/4 backfill-алерта — **CLEAR 0**; Netdata health перезагружен.
  **Тест алерта (05:03–05:11 UTC):** при mock `systemctl` (таймер не active,
  Result=failed) `finalize_failed=1` → alarm перешёл в **CRITICAL 1** через
  ~130 с; после восстановления (`finalize_failed=0`, down 5 мин) — снова
  **CLEAR 0**; оба таймера active, mock удалён.
- Проверено 07:14 UTC: все 12 контейнеров healthy; 4/4 наших ADS-алерта
  CLEAR; таймеры active; core/full бэкапы success; finalize `Result=success`.
  **Штатные WARNING (не ошибки сервисов):**
  - `disk_backlog.sdb.10min_disk_backlog` = 6 091,7 мс (порог >5000 мс) —
    средний backlog HDD под интенсивной записью backfill; `iostat` sdb
    %util 30–61%, `aqu-sz` 2,2–5,5, loadavg 5,85 на 28 потоках; данные идут,
    ошибок нет;
  - PG cache hit ratio 50–52% по `ocenka_core/market/valuation/postgres`
    (`shared_buffers=128MB`, `effective_cache_size=4GB`, PG на HDD) — следствие
    большого working set/нагрузки; при желании — отдельный тюнинг памяти PG.
  Наши ADS-алерты (stalled/failed/inactive/finalize_failed) — CLEAR.
- Ёмкость на 07:14 UTC: PG `ocenka_market` 18 ГБ при 4,91 млн версий;
  CH `listings_history` ~5,3 ГиБ (4,90 млн строк; 4,64 ГиБ на 4,26 млн,
  партиции по месяцам + индексы 0016). Линейная проекция на 210 млн: PG ~0,8 ТБ,
  CH ~230–250 ГиБ — в пределах HDD/SSD (на `/` свободно 389 ГБ); следить за
  preflight, disk-guard и временем запросов на финальном объёме; диск HDD
  23 ГБ / 1,8 ТБ (2%), `/` 58 ГБ / 466 ГБ (13%).

## 8. Проверки

- `go build`/`go test`/`go vet` по `libs/...` и `services/...` — OK
  (повторно 17.12 05:25 UTC после CH 0016/мониторинга); `py -3 -m compileall
  services/intelligence` — OK; `gofmt` чисто; report pytest — 119 passed.
- Health-check 07:14 UTC: 12/12 контейнеров healthy; 4/4 ADS-алерта CLEAR;
  таймеры active; core/full бэкапы success; finalize Result=success; штатные
  WARNING: disk backlog sdb 6 091,7 мс (порог 5000; HDD под backfill, %util
  30–61%) и PG cache hit ratio 50–52% (shared_buffers 128MB; см. §7); CH
  rows=obs=4 912 023, дублей 0.
- `verify` 07:14: total=16, done=8, running=1, pending=7, failed=0; pages=4 812,
  rows_received=4 807 139; прогресс **2,29%**; CH-дублей 0; земля pending 0
  (v5 2 060 741, v3/v4 converted 84 293, converted 2 142 521, unverified 699);
  результат `IN_PROGRESS` (ожидаемо — общий проход не завершён).
- Off-host preflight/AutoCoreFallback (06:03–06:12 UTC): forced fallback →
  core-архив 060316Z, exit 0; guard без fallback → ошибка, exit 1, tmp удалён;
  normal full → 060333Z (59+59 OK); scheduled full с wrapper → 060721Z,
  `LastTaskResult=0`; 5 full + 4 core, D: 152,3 ГБ.
- Восстановление PG (core 7 с, full 164 с / 286 с / **670 с** для 3,42 млн
  версий) — PASSED; SHA256SUMS — OK; полный restore 021728Z: 31 таблица
  market, 3 421 759 версий, 1 188 444 listings; core-only off-host restore:
  7 с, alembic 0005/template v2, ADS bulk 0; temp удалён.
- DQ-снимок 07:13 UTC: версий 4 899 337, listings 1 470 646, extras 64 942,
  осиротевших 2 953, дублей версий 0; CH rows=obs=4 901 308, дублей 0;
  земля 2 148 089 (converted 2 145 430, unverified 699, out 68, pending 0;
  v5 2 063 686, v3/v4 33 229/51 174; `land_area_unit_converted` 2 145 628,
  `price_per_m2_anomaly` 220 925); core после 0016 — SHA OK, схема 0016;
  core restore 032056Z — PASSED 6 с (B9/0016 внутри).
- Поиск/аналитика на реальных данных: фильтры/дедуп/серии/срезы — проверено
  после CH 0014/0015 и правок поиска.
- E2E оценки: два проекта FINALIZED, отчёты готовы; DOM/UI и HTTPS-вход
  проверялись ранее (route-sweep 18/18).
- Отчёты с DOCX-шаблоном v2: draft `a1e68c05-…` (docx/xlsx) и `675c0cd2-…`
  (pdf/docx) — template_version 2, warnings только `template_requires_review`,
  неразрешённых плейсхолдеров 0; PDF 313 737 Б с `%PDF-`; XLSX 11 088 Б.
  Миграция report 0005 применена; старые final не затронуты.
- Report Service unit-тесты: **119 passed** (pytest в контейнере report с
  монтированием репозитория; предупреждения — только httpx deprecation и
  read-only cache).
- `verify` 04:58: done=8/16, running=1, pending=7, failed=0; CH-дублей 0;
  земля pending 0 (converted 1 495 553, unverified 381, v5 1 408 468).
- Мониторинг: watcher после фикса публикует (state обновлён, `stall=0`);
  4/4 backfill-алерта (включая finalize_failed) — CLEAR 0; Netdata health
  перезагружен; тест отказа финализатора: CRITICAL 1 → восстановление →
  CLEAR 0; таймеры active.
- Инкремент с категорией 22: live-тест — 2 job, 90/90 и 12/12 интервалов,
  failed 0, 46 907 строк загружено, ошибок 0; env возвращён; CH 0016:
  применена при остановленном market; rows=obs=3 728 560, дублей 0,
  PG=CH=3 728 560; ранее дублировавшийся `ads_4ed0af6f…` — одна строка;
  поиск/аналитика и verify после миграции — OK.
- Автофинализатор: `--dry-run` на сервере (`16/8/8/0`, exit 0, `.env` не
  изменён); ручной запуск systemd-юнита (1 с, success, `.env` не изменён);
  mock-прогон полной ветки (env → market → incremental → verify → data
  quality → core backup → success) и повторный запуск — OK; mock-прогон
  сбоя/повтора (incremental running → exit 1; затем done → success;
  идемпотентный `compose up` на каждом запуске) — OK; автоматический запуск
  таймера 02:15:01 UTC — success (<1 с, no-op, `.env` не изменён, next 02:20).
- Скрипты: `scripts/server/ocenka-backfill-verify.sh` (план, земля v3/v4/v5,
  CH-дубли 0, витрины), `scripts/server/ocenka-data-quality.sh`,
  `scripts/backup/pull-offhost.ps1`.

## 9. Открытые вопросы и следующие шаги

1. **Завершить общий проход:** идёт земля (1 994 стр. на 07:14 UTC; ID 568 млн;
   земля 2 157 863; ETA земли ~9–12 ч), затем all-region cat2 → 4 → 7 → 6 →
   3 → 8 → 22 (cat2 — длинный полюс; общая ETA ~3–6+ недель). Контроль:
   `ads_backfill_scans`, `ocenka-backfill-verify.sh`, watcher/Netdata-алерты.
2. После завершения: автоматически — воркер пересобирает витрины, затем
  `ocenka-backfill-finalize.timer` возвращает `ADS_INCREMENTAL_INTERVAL_MINUTES=5`,
  добавляет 22 в `ADS_CATEGORIES`, пересоздаёт market, ждёт incremental job,
  повторяет verify, снимает data quality и запускает core-бэкап (state/логи —
  `state/finalize/`). Инкремент с 22 уже проверен live (см. §8). Контроль:
  `finalize.env = success`, `dups=0` после инкрементов, свежий weekly
  full/off-host, итоговый data quality, финальная версия этого отчёта.
3. **Осиротевшие listings (2 953 на 07:13 UTC):** удалить/оставить — нужно решение
   владельца (данные не удалялись).
4. **B9:** техническая часть закрыта — DOCX-шаблон v2 зарегистрирован и
   проверен; остаётся методическая/юридическая проверка и утверждение шаблона
   владельцем, решение о перегенерации старых final-отчётов.
5. **Аренда:** при необходимости — отдельная нормализация сутки/месяц и
   пересмотр порога rent PPM (потребует переработки ~540 тыс. версий).
6. **Off-host:** ежедневный core-only настроен (`Ocenka Offhost Core`);
   preflight требует ~4,2× full + 2 ГБ; при нехватке weekly wrapper
   (`-AutoCoreFallback`) уходит в CoreOnly. `D:` 152,3 ГБ хватает для full до
   ~35 ГБ; финальный full ~146 ГБ требует ~615 ГБ — нужен внешний диск
   **>=500–600 ГБ** либо стратегия «server weekly full + daily core-only
   off-host». Продублировать ключ отдельно от архива; при необходимости —
   задача с паролем Windows для режима «вне зависимости от входа».
7. **Мелкое:** `year_built` из описаний (низкий потенциал), аномальные мелкие
   «м²»-участки, `condition` отсутствует; внешний TLS/ACME/VPN — при
   необходимости внешнего доступа.

## 10. Контроль завершения без оператора

- **Автоматика:** воркер после 16/16 пересобирает витрины; таймер
  `ocenka-backfill-finalize.timer` (каждые 5 мин) ждёт `verify=COMPLETE`,
  затем ставит `ADS_INCREMENTAL_INTERVAL_MINUTES=5`, добавляет 22 в
  `ADS_CATEGORIES`, пересоздаёт market, ждёт новый incremental job, повторяет
  verify, снимает data quality и запускает core-бэкап. State/логи:
  `/mnt/ocenka-data/backups/ocenka/state/finalize/{finalize.env,finalize.log,verify.log,verify-after.log,data-quality.log}`;
  при сбое/неактивном таймере Netdata-alarm `ocenka_ads_backfill_finalize_failed`.
  Ручной запуск/проверка: `sudo ./scripts/server/ocenka-backfill-finalize.sh [--dry-run]`
  (runbook `ADS_BACKFILL_COMPLETION.md` §3.1).
- **После `FINALIZE_STATUS=success` проверить:**
  1. `verify-after.log` = `COMPLETE`; `ocenka-backfill-verify.sh` → `COMPLETE`;
     `finalize.env` = success; incremental job после старта — `done`,
     `failed=0`; `ads_api_requests` method=listings продолжает идти.
  2. `data-quality.log`: `dups=0`, земля pending 0, orphan listings, размеры;
     `ocenka-data-quality.sh` повторно.
  3. Свежий weekly full (вс 01:00 UTC) и off-host: `Ocenka Offhost Backup`
     (вс 10:00) + `Ocenka Offhost Core` (ежедневно 10:05); для финального full
     нужен внешний диск >=500 ГБ (см. §6/§9).
  4. Решения владельца: 2 953 осиротевших listings, методическая проверка
     B9-шаблона, перегенерация старых final-отчётов, нормализация аренды.
  5. Обновить финальную версию отчёта/README/TODO и снять временный
     скоростной режим с повестки.
- **Команды контроля:** `sudo cat .../state/finalize/finalize.env`;
  `sudo journalctl -u ocenka-backfill-finalize.service -n 100 --no-pager`;
  `curl -s http://127.0.0.1:19999/api/v1/alarms?all` (алерты);
  `systemctl list-timers 'ocenka-*'`; `docker compose ps`.
- **Риски:** полный объём/ETA зависит от плотности ADS ID (земля уже дала
  ~1,7 млн версий и продолжает; all-region cat2 может быть кратно больше);
  при исчерпании места сработает disk-guard (85%) и preflight full; при
  постоянных ошибках incremental после финализации — CRITICAL-алерт и
  ручной разбор (`DEFAULT` — повторить запуск finalize/verify).

## 11. Состояние на 12:00 UTC 17.12 и остаточные улучшения

### 11.1. Актуальный снимок (11:46–11:48 UTC)
- Земля: **3 264 стр.**, id 582 836 324; земля **3 415 172**; версий всего
  **6 206 587**; CH rows=obs=**6 208 561**, дублей 0; ошибок нет.
  `verify` 11:46: done=8/16, running=1 (земля), pending=7, failed=0;
  pages=6 098, rows_received=6 093 139, прогресс **2,90%**; земля pending 0
  (v5 3 339 868, v3/v4 29 969/46 135, converted 3 408 176, unverified 4 253,
  out 82).
- DQ 11:48: listings 1 739 207, extras 95 497, осиротевших **2 941**,
  дублей 0; CH `history_listings` 1 736 610; категории: квартиры 1 754 678,
  комнаты 92 802, дома 596 349, земля 3 415 172, коммерческая 156 814,
  гаражи 102 457, транспорт 91 334, зарубежная 126; топ-регионы: Иркутская
  2 491 363, Московская 318 552, Краснодар 237 075, Крым 168 780,
  Ленинградская 112 120.
- 12/12 контейнеров healthy; core/full бэкапы success; finalize
  `Result=success`; PG 22 ГБ; HDD 27 ГБ / 1,8 ТБ (2%); `/` 60 ГБ / 466 ГБ
  (14%). Штатный WARNING: `disk_backlog.sdb.10min_disk_backlog` 6 159,9 мс
  (порог 5000; HDD под backfill); PG cache-WARNING ранее очистились.
- ETA: плотность земли упала до ~11,6 тыс. ID/стр.; осталось ~108 млн ID →
  ориентир земли **~1–1,5 суток**, общая оценка **~4–8 недель** (уточняется).

### 11.2. Исправлено: мониторинг зависания завершения
- Пробел: при 16/16 и `verify!=COMPLETE` (пересборка всех витрин, verify-after,
  incremental, core-бэкап) не было алерта — `finalize_failed` проверяет только
  таймер/Result, `inactive_incomplete` — только `done<total`.
- Добавлены watcher-gauge `ocenka.ads.completion_pending_seconds` (state
  `PLAN_DONE_EPOCH`, растёт с первого наблюдения `active=0, done>=total` до
  `finalize_status=2`) и Netdata-alarm
  `ocenka_ads_backfill_completion_pending` (warn >1 ч, crit >2 ч).
- Проверено mock-тестами (plan done → pending растёт; success → 0;
  ENV_APPLIED → растёт; active=1 → 0); установлено, health перезагружен:
  **5/5 backfill-алертов CLEAR**.
- Риск финальной пересборки: в PG 51 месяц версий, `market_aggregates` — 25,
  `market_dimensions` — 2; во время backfill воркер пересобирает только 2
  свежих месяца (каждые ~15 мин, без ошибок), после завершения — все; verify
  проверяет покрытие месяцев при `plan_done`, новый алерт ловит зависание.
  На финальном объёме пересборка 51 месяца может быть тяжёлой (таймаут
  2 мин/месяц) — следить за `ads analytics rebuilt` и алертом.

### 11.3. Что ещё стоит улучшить (по приоритету)
1. **PG-тюнинг:** сейчас `shared_buffers=128MB`, `effective_cache_size=4GB`
   при 61 ГиБ RAM (40 ГиБ buff/cache, 56 ГиБ available), PG на HDD; диск-
   бэклог 6 с. Рекомендуется `shared_buffers=4GB`, `effective_cache_size=24GB`,
   `work_mem=16MB`, `maintenance_work_mem=1GB` (shared_buffers — короткий
   restart PG; делать в окно, не во время активного скана).
2. **RPO/бэкапы:** core последний 03:20, full 02:17; сейчас 6,2 млн версий.
   Следующие: daily core 18.12 00:00 UTC, weekly full 20.12 01:00 UTC.
   При желании — внеплановый core/full + off-host (D: 152 ГБ хватает;
   preflight ~4,2×+2 ГБ; финальный full ~146 ГБ — только внешний диск).
3. **Внешний диск >=500–600 ГБ** для финальных full-копий и дублирование ключа;
   weekly off-host task при нехватке места сам уходит в CoreOnly.
4. **Осиротевшие listings (2 941)** — решение владельца; **B9** — методическая
   проверка/утверждение и перегенерация старых final; **аренда** — отдельная
   нормализация; `year_built` — низкий приоритет.
5. **4 253 unverified земли (0,12%):** явные единицы в заголовке лишь у ~22;
   остальные без явной единицы; парсинг описаний/ручная проверка — низкий
   приоритет.

## 12. Доведение до ideal (12:40–13:35 UTC 17.12)

### 12.1. Сделано
- **PG-тюнинг:** `shared_buffers=4GB`, `effective_cache_size=24GB`,
  `work_mem=16MB`, `maintenance_work_mem=1GB`, `max_wal_size=4GB`,
  `checkpoint_timeout=15min`; compose `shm_size: 1gb`, `stop_grace_period: 60s`.
  Postgres пересоздан за 86 с (recovery-checkpoint 70 с), backfill продолжился,
  failed=0, 12/12 healthy. После восстановления `disk_backlog.sdb` снизился
  6 159→~4 490 мс, PG cache-WARNING очистились; полный бэкап затем снова поднял
  I/O (~6,5 с WARNING — не ошибка).
- **Аналитика:** таймаут пересборки месяца 2→10 мин + логирование длительности;
  CLI `docker compose run --rm --no-deps market rebuild-analytics [YYYY-MM ...]`;
  проверено: 2022-10 — 0,4 с; **все 51 месяц — 44,03 с, failed=0**; покрытие
  `market_aggregates` 51/51 и `market_dimensions` 51/51; verify 13:24 —
  «агрегаты и срезы пересобраны за все месяцы».
- **PG-миграция 0010 + FK-индекс:** `ads_versions(listing_id)` создан
  concurrently (12 с, 96 МБ); миграция `0010_ads_versions_listing_idx`
  применена; каскадное удаление перестало сканировать всю таблицу.
- **Устранены тяжёлые сканы, блокировавшие backfill:** после PG-тюнинга/
  restore `renormalizeBatch` (OR с `normalization_version < 5`) и
  `updateBackfillUpper` (`MAX(provider_id::bigint)` + regex) ушли в
  параллельный seq scan 6,8 млн строк (10+ мин; backfill встал 13:43–13:54).
  Запросы завершены; `updateBackfillUpper` → `MAX(provider_id::numeric)` +
  частичный индекс **миграция 0011** (`ads_versions_provider_num_idx`,
  CONCURRENTLY; план 0,128 мс); `renormalizeBatch` разбит на 3 селективные
  `UNION ALL`-ветки + 60 с timeout (0 строк при завершённом repair). Образ
  пересобран/развёрнут 13:56 UTC (`7b0cd523`); backfill продолжился,
  stall=0. Без этого на 210 млн строк сканы были бы неприемлемы.
- **CH migrate:** checksum 0016 приведён к repo LF-версии (8472a113…);
  `market migrate` — PG 0 pending, CH 0 pending, complete.
- **Осиротевшие listings:** 2 939 строк экспортированы в
  `state/orphans/orphans-20261217T130436Z.csv` (SHA256 `d6ce557c…`), затем
  удалены после fresh full+core; **orphans=0**; DQ 13:22: listings 1 842 445,
  versions 6 716 948, extras 101 006, CH rows=obs=6 718 895, дублей 0.
- **Бэкапы:** full `20261217T125256Z` (12 мин 33 с, dump 3 735 673 981 Б;
  weekly 2/2); core `20261217T130634Z` (5 мин 41 с, 59 файлов); off-host
  `ocenka-backup-20261217T132219Z` 3 683 807 840 Б, SHA256 `b8dacabe…`,
  59+59 OK (preflight 3,5 ГБ → 16,6 ГБ, free 152,3 ГБ; 5 full + 4 core;
  `D:` 149,8 ГБ). Core restore 130634Z — **PASSED 7 с** (alembic 0005,
  templates 3, runs 5; core 2/8/12; scans 16; ADS bulk 0). **Full restore
  125256Z — PASSED, 1 173 с** (13:28:53–13:48:39 UTC): 6 527 466 версий,
  1 806 881 listings, 2 939 orphans (снимок бэкапа до очистки), 16 сканов,
  8 категорий; report alembic 0005; core 2/8/12; temp-контейнер удалён.

### 12.2. Состояние (13:59 UTC)
- Версий **6 876 291**; земля **4 076 874**; listings 1 884 325; CH
  rows=obs=6 876 489, дублей 0; земля **3 950 стр.**, id 589 296 425.
- `verify` 13:24: done=8/16, running=1, pending=7, failed=0; watcher 13:59:
  progress **3,23%**, done=8/16, failed=0, **stall=0**; земля pending 0 (v5
  3 854 590, old converted 72 186, converted 3 914 660, unverified 5 512);
  CH-дублей 0; агрегаты/срезы 51/51.
- 12/12 контейнеров healthy; 5/5 ADS-алертов CLEAR; WARNING — `disk_backlog`
  sdb (~6,3 с под I/O бэкапа/restore/backfill; PG cache-warning нет);
  core/full success; finalize `Result=success`; `market migrate` чистый
  (PG 0/CH 0).
- ETA: земля ~1–1,5 суток; общая оценка ~4–8 недель (плотность ~8–12 тыс.
  ID/стр., уточняется).

### 12.3. Остаётся только владельцу / вне кода
1. **Внешний диск >=500–600 ГБ** для финальных full-копий и **дублирование
   ключа** вне станции; weekly off-host автоматически уходит в CoreOnly при
   нехватке места.
2. **B9:** методическая/юридическая проверка и утверждение шаблона v2;
   решение о перегенерации старых final-отчётов (технически всё готово).
3. **Аренда:** отдельная нормализация сутки/месяц и порог rent PPM — требует
   методологического решения (не меняли формулы).
4. `year_built`/`condition`; наблюдение `disk_backlog` на финальном объёме;
   финальная версия отчёта после 16/16, `verify=COMPLETE` и автофинализации.

## 13. 14:00–18:30 UTC 17.12.2026 — orphan fix, rooms-аналоги, PG↔CH, ёмкость/алерты, perf, UX/Playwright

## 17.12 14:00–18:30 UTC — orphan fix, rooms-аналоги, PG↔CH, ёмкость/алерты, perf, UX/Playwright

### 1. Осиротевшие listings: первопричина устранена
- Причина: checkfeed `UpsertChecks` вставлял `ads_listings` для каждого неизвестного
  объявления (`INSERT ... ON CONFLICT`), а версия не приходила → orphan. Всплеск 14:18 UTC:
  +2 442 orphan (source 6 — 1 657, 3 — 775, 5 — 10).
- Исправлено: `services/market/internal/ads/persist.go` — для неизвестного avitoid
  сохраняется только `ads_actual_checks` с `listing_id=NULL`, listing не создаётся;
  для существующего — связывается и обновляется `last_check_at`.
- Интеграционный тест `services/market/internal/ads/persist_checks_test.go`
  (`TestUpsertChecksNoOrphanListing`, gated `OCENKA_TEST_DB_URL`) на серверной БД — PASS 0.60 с;
  тестовые строки удалены.
- Очистка: `scripts/server/ocenka-cleanup-orphans.sh` — экспорт CSV+SHA и удаление только
  listings без versions/extras (checks ON DELETE SET NULL). 17:44 UTC удалено 2 442;
  CSV `orphans-20261217T174426Z.csv`, SHA256 `4dd72a41f38bf529d9111a18d93090749d388cd8ca4ef25b493f83cfb745cb8a`;
  до этого 13:04 — 2 939 (CSV SHA `d6ce557c…`).
- `ocenka-backfill-verify.sh` дополнен FAIL при orphans/extras без версий; 18:29 UTC:
  `orphans=0; extras без версий=0` OK. Следующий плановый checkfeed ~20:18 UTC —
  наблюдение после него (код исправлен, интеграционный тест зелёный; до 20:18 повтор не проверен).

### 2. Подбор аналогов и автоматическая оценка (rooms и др.)
- `baseline-v2`: компонент `rooms` (вес 0.12, `1/(1+|diff|)`, `rooms_mode=exact`) при наличии
  rooms у subject и кандидата; без rooms — прежние 4 компонента; unit-тесты.
- Candidate payload/contract: `rooms, floor, floors_total, year_built, wall_material, condition,
  quality_score, quality_flags`; core передаёт attributes `rooms/floor/floors_total` и поля
  `year_built/wall_material/condition`; Go-тесты search/queue/core — зелёные.
- UI `ProjectComparables`: rooms/floor/year/walls/condition с русскими подписями.
- Реальный E2E (core→market→reviewer→valuation): проект `4d223b95-775c-4e47-af29-5b2c459f7665`
  (архив): 20 кандидатов, 19 без subject, rooms известны 19, 2-комн. 17, топ-10 — 8×2-комн.;
  deal_type=sale 100% (0 rent); baseline-v2 19/19, rooms_mode=exact 19/19, floor 19/19;
  reviewer 3 approve / 17 reject → CALCULATING; расчёт `comparative.real_estate.v1`:
  **25 090 526 ₽**, rows_used=3, rows_excluded=0, status=computed. 3 тестовых проекта
  CHECK-ROOMS переведены в ARCHIVED.

### 3. Согласованность PostgreSQL ↔ ClickHouse — PASS
Отчёт `docs/audit/PG_CH_CONSISTENCY_20261217.md`, скрипт `scripts/server/ocenka-pg-ch-consistency.sh`
(`RESULT: PASS`, exit 0, 18:22:25 UTC, только чтение):
- PG versions **8 623 982** = CH FINAL rows **8 623 982** = uniq observation_id, diff 0;
  listings PG 2 392 256 vs CH uniq 2 391 896, diff −360 при допуске 2 267 (in-flight страница +
  дрейф 106,76 верс/с × 2,5 с).
- дубли PG 0; CH FINAL observation_id 0; orphans listings 0; extras без версии/листинга 0;
  версий без листинга 0; домены/типы — все diff 0 (real_estate 8 535 637; vehicle 91 332;
  land 5 827 554; apartment 1 756 390; …).
- выборки PG→CH 200/200 (obs+listing_id), CH→PG 200/200 (версия/листинг/хеш); 50 новейших
  PG-строк ещё не в CH (page lag); CH физ. дублей до merge 78 342 (0,9%) — FINAL схлопывает.
- удалённые орфаны (5 381 ключ из 2 CSV): 29 физ. строк / 3 listing_id в CH — все 3 законно
  пересозданы (есть версии PG), остатков без версий 0.
- **Дефект (не исправлялся):** `POST /internal/v1/analytics` для vehicle 3 раза HTTP 500 (~2,6 с;
  18:10–18:12 UTC), CH `Broken pipe while writing to socket`; похоже на транзиентную проблему
  соединения/нагрузки, не данные; аналитика vehicle в этом прогоне не проверена. Также в окне
  были 500 `/analytics/districts` и `/ads/overview`.

### 4. Ёмкость дисков до 210 млн — SAFE=1; узкое место `/`
`docs/audit/CAPACITY_FORECAST_20261217.md`, скрипт `scripts/server/ocenka-capacity-forecast.sh`,
state `/mnt/ocenka-data/backups/ocenka/state/capacity-forecast.env` (0600, 18:20:39 UTC):
- 210M: PG 728.5 GiB; full 111.93 GiB (2 weekly 223.9); CH volume 270.4 GiB; HDD **52.08%**
  (peak 58.18%), free **878.3 GiB**, preflight 189.9; `/` **75.79%** (после очистки
  Docker reclaimable 65.34 GiB → **61.76%**).
- `/` — ограничитель: 85% на `/` без очистки ~**244.5M**, после очистки ~**297M**;
  250M → `/` 86.47% SAFE=0; 300M → `/` 99.83%. HDD 85%: steady ~343.8M, peak full ~307.4M,
  preflight ~343.0M. Off-host D: 150.3 GiB free не вместит full (5×~112 ≈ 560 GiB) →
  `-AutoCoreFallback`/CoreOnly или внешний диск ≥500–600 ГБ (владелец).
- **Очистка Docker не выполнялась**; данные не удалялись. Запас до 85% по `/` ~43 GiB,
  очистку/расширение нужно сделать до ~220–240M.

### 5. Ранние предупреждения о нехватке места — реализованы и проверены
- `ocenka-disk-guard.sh`: ранние WARNING 70/80% (cooldown 6 ч), forecast WARNING при SAFE=0,
  HDD/peak >85% или `/` >75%; StatsD gauges `ocenka.disk.*` / `ocenka.capacity.*`.
  Синтетический тест (dry-run, temp state): 5 предупреждений (4 порога + forecast), повтор
  в пределах cooldown не добавил строк (5→5).
- `ocenka-capacity.health.conf` — 6 Netdata alarms: disk early root/hdd 70/85; HDD forecast
  210M 85/95; peak 85/95; root forecast 210M **75/85**; unsafe 210M. Установлены и
  загружены 6/6 (ASCII-текст; кириллица в info не загружалась — заменили на English).
- Установлены `ocenka-capacity-forecast.service/.timer` (hourly; первый запуск 10,7 с, exit 0),
  `ocenka-disk-guard.timer` (5 мин). 18:29 UTC: `ocenka_capacity_forecast_root_210m` =
  **WARNING 75.79** (ожидаемое раннее предупреждение по `/`), остальные 5 capacity —
  CLEAR; ADS-алерты 7/7 (включая import_paused, queue_failed) CLEAR; disk usage 80/90 CLEAR.
  `alerts.log` 18:25:56 UTC: `ocenka_capacity_forecast_warning` (HDD 52.08/peak 58.18/root 75.79).
- Runbook: `docs/runbooks/DISK_CAPACITY_WARNINGS.md`. Netdata перезапускался технически
  (мониторинг, не импорт); backfill не останавливался.

### 6. Производительность аналитики на 8,6 млн версий
`docs/performance/ANALYTICS_PERF_20261217.md`, скрипт `scripts/server/ocenka-analytics-benchmark.sh`
(18:14:50–18:18:55 UTC, n=3, только чтение; фон backfill/verify учтён):
- Поиск Москва квартиры sale: **4 950 / 5 121 мс** (медиана/p95; SLO p95 ≤2 с не выполняется ×2,6);
  с фильтрами 3 943/3 985; земля МО 3 836/3 845; страница 2 4 903/4 948;
  аналитика Москва 2 829/2 993; все регионы 3 117/3 180; витрина 0,10–0,39 с.
- Админ-обзор ADS: 20 224/20 287 мс warm; холодный 500 ровно на 30,0 с (таймаут по умолчанию).
- Главное: `FINAL` в listings_history отключает bloom-индексы → 375/375 parts, 2 871 granules;
  detail-запрос поиска (2000 id) — 11,81 млн строк / 5,61 GiB read / 7,42 GiB RAM за 3,57 с;
  12 мес не отсекает detail (нет observed_at); `upper(region_code)` не использует индекс.
- Масштабирование 210M (экстраполяция ×24,3–24,5): поиск ~90–125 с, аналитика ~70 с,
  overview ~8 мин; лимиты памяти раньше: detail ~15M строк, аналитика ~58–68M, series ~83–86M;
  30-с таймаут отрежет поиск на ~52–68M. Рекомендации P0/P1: dedup без FINAL/проекции,
  region-сегментация/витрина, `region_code=`, detail только страницы; переработать overview;
  CH-volume на HDD; исправить observed_from `YYYY-MM-DD` (UI→400), rooms-фильтр HTTP,
  districts currency/пустой срез, aggregated регион 422. **В этом ходе не исправлялись**
  (кроме prior analytics timeout 10 мин / rebuild-analytics); отчёт фиксирует факт и план.

### 7. Web Interface Guidelines / UX + Playwright
`docs/audit/UX_AUDIT_20261217.md`, `apps/web/tools/playwright-ux-audit.mjs`,
`npm run ui:playwright` (`playwright-core` 1.66 + Chrome headless); отчёт
`.cache/ux/playwright-report.json`, скриншоты `.cache/ux/shots/`.
- **run1: 53/63 PASS, 10 FAIL → run2: 63/63 PASS** (appraiser + orgadmin; desktop 1440×900,
  mobile 390×844, reduced-motion, keyboard).
- Исправлено: skip-link больше не ломает hash-маршрут (фокус в `main-content`, hash не меняется);
  `q/status` фильтров проектов в URL (ссылка, reload, Back/Forward); dashboard/board `<title>`;
  `aria-label` у analytics-dimension; мобильные hit-targets ≥44px, input font-size 16px;
  reduced-motion (scroll auto, animation 0.01ms); overscroll fine-pointer; tabular-nums;
  theme-color; touch-action/tap-highlight; scroll-margin-top; desktop link-button hit-targets
  ≥24px; комнатность/этаж/год/стены/состояние в UI аналогов.
- Подтверждено Playwright: focus-visible (8 элементов), modal focus trap + Escape + возврат
  фокуса, skip-link первым в tab-порядке, URL-фильтры, mobile overflow=0, админ-импорт ADS,
  0 console errors / 5xx. Ограничения: только Chromium; скринридер/APCA/Safari/Firefox не проверялись.

### 8. Состояние 18:29 UTC и коммиты
- Версий **8 674 755**; земля **5 875 340**; listings **2 405 554**; extras 101 524.
  Backfill: running земля priority 100, pages **5 783**, rows_received **5 783 000**,
  next_start_id **603 003 894**, heartbeat 18:29:15Z; done=8/16, running=1, pending=7,
  failed=0; `paused=false`; прогресс ~4,1% (8,67 млн из 210 млн).
- CH FINAL rows=obs=**8 674 955**, дублей 0; агрегаты 231 292 строк / 51 месяц;
  срезы 24 155 / 51 месяц (51/51). Verify 18:29: `orphans 0; extras без версий 0`,
  земля repair OK, агрегаты/срезы OK; итог IN_PROGRESS (ожидаемо: план не завершён).
- 12/12 healthy; диски `/` 90G/466G (21%), `/mnt/ocenka-data` 39G/1.8T (3%);
  ADS alerts 7/7 CLEAR; capacity 6/6 загружены: root forecast WARNING 75.79, остальные CLEAR;
  WARNING в журнале — ранний capacity forecast; импорт не останавливался.
- Коммиты: `9c41abb` (orphan fix, rooms comparables, UX/Playwright, disk warning),
  `ac58c6d` (analytics benchmark + ASCII alarms), `847ca08` (capacity/consistency reports,
  runbook); запушены в `origin/main` (igor18076/ocenka_v2_zaebala), сервер синхронизирован.
  GitHub CLI установлен/авторизован (`gh 2.108.0`, аккаунт `igor18076`) — использован для
  проверки репозитория/ветки; push выполнен git по HTTPS.
- Остаётся: следующий checkfeed ~20:18 UTC (подтвердить orphans 0); очистка Docker/расширение
  `/` до 220–240M; внешний диск ≥500–600 ГБ для off-host full; P0/P1 производительность
  (dedup без FINAL, витрина/регион, overview, observed_from/rooms и др.); разбор transient
  500 vehicle analytics; B9/аренда/year_built как ранее; финальный отчёт после 16/16.

## Итерация 18.12.2026 — три роли и Аналитика рынка v2

Отдельный итоговый отчёт итерации (включая отчётную часть §13 ТЗ по аналитике):
[`ANALYTICS_REWORK_REPORT_20261218.md`](ANALYTICS_REWORK_REPORT_20261218.md).

- **Роли:** 3 (`platform_admin`, `org_admin`, `appraiser`); миграция control
  `0006_three_roles`; `reviewer` объединён с `appraiser` (18 прав), учётки/
  членства/лицензии сохранены (6/7/4), reviewer@ — appraiser в обеих
  организациях; живой OIDC + `/api/v1/me` проверены. Сценарии:
  [`../runbooks/MANUAL_ROLE_SCENARIOS.md`](../runbooks/MANUAL_ROLE_SCENARIOS.md).
- **Аналитика:** аудит [`MARKET_ANALYTICS_AUDIT.md`](MARKET_ANALYTICS_AUDIT.md);
  CH 0017–0021 (`listings_latest`, `analytics_monthly_v2`,
  `analytics_monthly_counts_v2`, `analytics_current_v2`, `listing_lifecycle`);
  rebuild CLI; 8 эндпоинтов `/api/v1/market/analytics/v2/*`; 6 подразделов UI
  (обзор, H3-гео, динамика, сравнение, ликвидность, качество); CSV; покрытие/
  предупреждения backfill; смешанные сегменты без цен.
- **Проверки:** API-верификация 78/78; Playwright UI real backend 92/92;
  legacy UX 63/63; Go unit/contract PASS; сверка с CH: counts/сегменты/типы/
  единицы совпадают, t-digest-медианы 0,1–0,7%.
- **Производительность (14,65M):** overview 1,69 с p95 (было 5,1–5,3), meta
  2,30 с (было 9–10), trends 2,03 с, geo 2,58 с, liquidity 2,02 с, compare
  2,30 с, quality 6,11 с. Цели compare<1 с и quality<5 с не достигнуты;
  первый экран ~3,8–4,0 с; 210M не тестировались.
- **Состояние:** backfill не остановлен — 14 652 465 версий, 6,948% плана,
  done 8 / running 1 / pending 7 / failed 0, paused=false, heartbeat
  14:09:12Z; 6/6 прикладных healthy; `/` 25%, HDD 4%. Orphans 0 по verify
  18:29; тяжёлый повторный NOT EXISTS отменён (не нагружали PG).
- **Ограничения:** фактическая актуальность `is_active` из PG не протянута
  (фильтр справочный, quality предупреждает); 210M не загружены; t-digest
  приближённый; серверного TTL-кэша нет (кэш UI 2 мин + витрины); снапшоты
  overview (current) и quality (latest) могут расходиться на единицы строк
  при активном backfill. Полный список и рекомендации — в отчёте итерации.
