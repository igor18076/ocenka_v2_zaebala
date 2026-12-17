# Ocenka на сервере home — итоговый отчёт (обновляется)

> **Статус: промежуточная версия.** Полная выгрузка ADS ещё идёт; отчёт
> обновляется по мере завершения этапов. Последнее обновление:
> **2026-12-17 00:05 UTC**. Финальная версия — после завершения плана
> 16 задач, полной пересборки витрин и `ocenka-backfill-verify.sh` →
> `COMPLETE`.

## 1. Краткое резюме

- На сервере `home` (Ubuntu 26.04, 28 потоков, 61 ГиБ RAM, HDD 1,8 ТБ под
  `/mnt/ocenka-data`) развёрнуты **шесть** прикладных сервисов Ocenka и
  инфраструктура (PostgreSQL+PostGIS, ClickHouse, MinIO, RabbitMQ, Dex,
  Caddy); все 12 контейнеров healthy.
- Полная история ADS API выгружается по плану **16 задач** (Иркутская область,
  затем все регионы; порядок `5 → 2 → 4 → 7 → 6 → 3 → 8 → 22`); ожидаемый
  объём ~210 млн строк; прогресс на 00:05 UTC 17.12 — **~1,2%** (~2,49 млн
  строк `rows_received`), ETA — недели (см. §3).
- Иркутская область: **земля (196 стр.), квартиры (1 316 стр.) и дома
  (572 стр.) завершены**; идёт категория 7 (коммерческая, 86 стр. на 00:04
  UTC). Осталось 6/3/8/22, затем общий проход по регионам (8 задач, включая
  all-region cat2 с сохранённым прогрессом 319 стр.).
- В базе на 00:04 UTC: **2 541 719 версий**, 1 669 363 квартиры, 580 162 дома,
  198 840 земельных участков; ClickHouse `rows = uniqExact(observation_id)` =
  2 541 719, дублей 0; поиск/аналитика проверены на реальных данных.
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

### План и состояние (22:50 UTC)

| Область | Категории | Состояние |
|---|---|---|
| Иркутская область | 5 земля, 2 квартиры | **done** (196 стр. / 195 539; 1 316 стр. / 1 315 228) |
| Иркутская область | 4 дома | **done** (572 стр. / 571 845, id 690 918 699) |
| Иркутская область | 7 коммерческая | **running** (86 стр. на 00:04, id 648 410 258) |
| Иркутская область | 6/3/8/22 | pending |
| Все регионы | 5→2→4→7→6→3→8→22 | pending (all-region cat2: 319 стр., id 443 957 760 сохранён) |

- Оценка объёма: недвижимость ~199,45 млн версий + транспорт ~8–10 млн
  (категории 21 и 22 отдают одинаковые строки; сканируется только 22).
- Ожидаемые строки: `ADS_BACKFILL_EXPECTED_ROWS=210000000`; прогресс по
  `rows_received` на 22:50 — ~2,0 млн (~1%). ETA: **недели**; ориентир
  ~3–3,5 недели с 16:06 UTC 16.12 (пиковая скорость 7,4 стр./мин ≈ 7,4 тыс.
  строк/мин; all-region cat2 — длинный полюс).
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
- **ClickHouse — дедупликация истории (0014/0015, 20:53–20:59 UTC):**
  ORDER BY включал `payload_sha256` и `observed_at`, поэтому перепроекции
  земли и разные записи одного месяца с одним `observation_id` не
  схлопывались `FINAL` (19 053 групп / 38 417 строк на 20:41); detail поиска
  возвращал старую строку, нарушая `area_min/price_min`. Миграции пересоздали
  таблицу с ключом `(scope_key, region_id, city_id, property_type, deal_type,
  listing_id, observation_id)` и дедупликацией по последней
  `observed_at/ingested_at`; поиск/detail — `FINAL` + `ORDER BY observed_at
  DESC, ingested_at DESC LIMIT 1 BY observation_id`. После 0015: rows=obs,
  дублей 0; на 22:50 — **2 056 947 = 2 056 947, дублей 0**.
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
- **Осиротевшие listings:** 2 986 строк без версий/extras (источники 6/3/5,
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
- **Остаток B9:** используется встроенный нейтральный рендерер с пометкой
  `requires_review`; собственный методический шаблон требует внешнего
  методического источника/проверки (нормативные тексты осознанно не
  переносились). Финальные отчёты демо-проектов сформированы на старом
  system.neutral.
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
  Ранее core 21:03–21:04 — 3/7.
- **Off-host:** `scripts/backup/pull-offhost.ps1` (weekly+daily, SHA256SUMS,
  AES-256-CBC/PBKDF2, проверка расшифровки, ротация); Task Scheduler
  `Ocenka Offhost Backup` (вс 10:00 местного, interactive, лог
  `D:\ocenka-offhost\pull.log`). Копии: 18:31/18:40 (505 МБ) и **21:28
  (995 087 472 Б, sha `ff3fa0d3…`, full 21:05 + core 21:03, SHA 53+53 OK)**;
  ключ — `C:\Users\igor1\.ocenka\offhost-passphrase.txt` (ACL user/SYSTEM/
  Admins, вне git); восстановление из архива по README проверено 18:46 UTC.
- Ограничения: RPO ADS ≤7 дней; CH — проекция (не бэкапится); off-host копии и
  ключ на одной станции; внешний/off-site носитель пока не заведён.
- Детали: `docs/runbooks/SERVER_BACKUP.md`.

## 7. Мониторинг и алерты

- Netdata: 7 ADS-backfill метрик, watcher (каждую минуту) — stalled/failed/
  inactive; health-алармы `ocenka_ads_backfill_stalled/_failed/_inactive_
  incomplete`; диски 80/90%, SMART sdb, backup failed/stale, docker restarts;
  disk-guard при >85% ставит импорт на паузу и пишет причину.
- Проверено: алертов WARNING/CRITICAL нет; watcher `LAST_ACTIVE=1`,
  `STALL_SECONDS=0`; все контейнеры healthy; диск HDD 11 ГБ / 1,8 ТБ (1%),
  `/` 37 ГБ / 466 ГБ (9%).
- Ёмкость на 22:45: PG `ocenka_market` 8,37 ГБ (ads_versions 7,55 ГБ) при
  2,03 млн версий; CH `listings_history` 1,03 ГиБ. Линейная проекция на
  210 млн: PG ~0,9–1,1 ТБ, CH ~100 ГиБ — в пределах HDD/SSD; следить за
  preflight и disk-guard.

## 8. Проверки

- `go build`/`go test`/`go vet` по `libs/...` и `services/...` — OK;
  `py -3 -m compileall services/intelligence` — OK; `gofmt` чисто.
- Восстановление PG (core 7 с, full 164 с / 286 с) — PASSED; SHA256SUMS — OK.
- Поиск/аналитика на реальных данных: фильтры/дедуп/серии/срезы — проверено
  после CH 0014/0015 и правок поиска.
- E2E оценки: два проекта FINALIZED, отчёты готовы; DOM/UI и HTTPS-вход
  проверялись ранее (route-sweep 18/18).
- Скрипты: `scripts/server/ocenka-backfill-verify.sh` (план, земля v3/v4/v5,
  CH-дубли 0, витрины), `scripts/server/ocenka-data-quality.sh`,
  `scripts/backup/pull-offhost.ps1`.

## 9. Открытые вопросы и следующие шаги

1. **Завершить выгрузку** (осталось: Иркутск 4/7/6/3/8/22, затем все регионы
   5→2→4→7→6→3→8→22; ETA недели). Контроль: `ads_backfill_scans`,
  `ocenka-backfill-verify.sh`, watcher/алерты.
2. После завершения: вернуть `ADS_INCREMENTAL_INTERVAL_MINUTES=5`,
  перезапустить market, проверить инкремент; добавить 22 в `ADS_CATEGORIES`;
  полная пересборка агрегатов/срезов за все месяцы; `verify` → `COMPLETE`;
  итоговый `ocenka-data-quality.sh`; финальная версия этого отчёта.
3. **Осиротевшие listings (2 986):** удалить/оставить — нужно решение
   владельца (данные не удалялись).
4. **B9:** собственный методический шаблон отчёта (внешний источник/проверка).
5. **Аренда:** при необходимости — отдельная нормализация сутки/месяц и
   пересмотр порога rent PPM (потребует переработки ~540 тыс. версий).
6. **Off-host:** продублировать ключ отдельно от архива, вынести архив на
   внешний носитель/off-site; при необходимости — задача с паролем Windows
   для режима «вне зависимости от входа».
7. **Мелкое:** `year_built` из описаний (низкий потенциал), аномальные мелкие
   «м²»-участки, `condition` отсутствует; внешний TLS/ACME/VPN — при
   необходимости внешнего доступа.
