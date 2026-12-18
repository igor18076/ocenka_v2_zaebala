# TODO — сервер, полная выгрузка ADS и развитие оценки

> **Статус 17.12 14:00 UTC:** иркутский проход завершён 8/8; идёт общий проход
> по регионам — земля running (3 950 стр., ID 589,3 млн); версий 6 876 291;
> земля 4 076 874; listings 1 884 325; CH rows=obs=6 876 489, дублей 0;
> `verify` 13:24: done=8/16, running=1, pending=7, failed=0, прогресс 3,15%;
> watcher 13:59: progress 3,23%, stall=0; **агрегаты/срезы 51/51**;
> **orphans 0** (2 939 архивированы и удалены); **PG-тюнинг**, **FK-индекс
> 0010**, **provider-индекс 0011** и оптимизация тяжёлых запросов worker'а
> применены; market image с `rebuild-analytics` CLI и таймаутом 10 мин;
> fresh full `125256Z` / core `130634Z` / off-host `132219Z`;
> **full restore 125256Z — PASSED 1 173 с**; core restore 130634Z — PASSED 7 с;
> 5/5 ADS-алертов CLEAR; 12/12 healthy; WARNING только disk_backlog sdb;
> ETA земли ~1,5–2 суток, общая — ~4–8 недель. Остаётся владельцу: внешний
> диск >=500–600 ГБ + ключ, B9-утверждение/старые final, аренда, `year_built`;
> финальный отчёт после 16/16 и автофинализации. Сводка:
> [`docs/audit/FINAL_REPORT.md`](docs/audit/FINAL_REPORT.md) (§12), runbook —
> `docs/runbooks/ADS_BACKFILL_COMPLETION.md`.

## Итерация 18–19.12.2026 — переработка процесса оценки и подбора аналогов

> Итог и доказательства: [`docs/audit/VALUATION_WORKFLOW_REWORK_REPORT_20261219.md`](docs/audit/VALUATION_WORKFLOW_REWORK_REPORT_20261219.md)
> (16 выполнено, 6 частично, 0 не проверено целиком). Задеплоен `e29e951`;
> документация — следующим docs-коммитом.

### Сделано 18–19.12

- [x] Аудит baseline: `docs/audit/VALUATION_WORKFLOW_AUDIT.md` + приложения
      backend/frontend/search-data + 38 скриншотов `docs/screenshots/workflow-audit/`.
- [x] Независимые требования методик (`requirements-v1`): comparative ≥1 approved;
      cost/income — 0 аналогов; combined — только при `applied.comp`; факты не
      блокируют расчёт; нерассмотренные кандидаты не блокируют.
- [x] `POST readiness` + valuation `/validate` (422 `field_errors`), 8 условий,
      `missing/data_errors/warnings/next_actions`, preflight в `RequestCalculation`.
- [x] «Завершить подбор»: proposed/selected→not_used, min-check, CALCULATING,
      `selection_closed_at`, повторное открытие через restore/from-object.
- [x] Массовые действия: approve/reject/select/unapprove/exclude/restore/not_used,
      ≤500 id, одна ревизия, tenant/ownership, audit; чекбоксы/«Выбрать все».
- [x] 409/422: русский detail, ConflictPanel только по revision (legacy-алиасы
      сохранены), `acknowledged_findings`, 422 field errors, stale, без
      «Конфликт версий» на бизнес-409.
- [x] UI cost/income/combined: формы параметров, NCS-таблицы/подборщики,
      prefill площади, overrides, readiness-gate, disabled с причиной.
- [x] Воспроизводимость: request_input/result, method+version+params, steps,
      approaches (combined), is_stale/project_revision, approved immutable,
      старые расчёты не перезаписываются. Остаток — в «Осталось».
- [x] Полная карточка: галерея/lightbox/zoom, описание, характеристики по
      категории, история версий/цен/изменений, актуальность/проверки, дубли,
      действия, контакты скрыты, CSP для внешних фото, fallback; 224/224.
- [x] Расширенный поиск: 54 поля DTO (без 8 неподдержанных групп), сортировки,
      keyset-курсор v2, exact total/lower bound, серверная пагинация.
- [x] Наборы фильтров (localStorage), hash/reload, CSV текущей страницы, столбцы,
      авто-поиск от объекта; карточный/табличный/картный режимы.
- [x] Из поиска: from-object (одиночно/последовательно), массовый approve,
      `/objects/batch` (≤50), approved/selected overlay на карте.
- [x] `workflow-v1`: 10 критериев, веса по категориям, missing→0/coverage,
      `weights`/`min_score`, объяснение в UI, score≠пригодность.
- [x] Сравнение (19 строк, отклонения, поправки/формула, «Почему предложен»,
      сортировка, действия, `cmp_ids`); 154/154.
- [x] 9 целевых вкладок + постоянная шапка; обёртки Объект/Отчёт/История;
      legacy-маршруты; 13 скриншотов `docs/screenshots/workflow-rework/`.
- [x] H3-карта: серверная агрегация, zoom/pan/bbox, лимит/truncated, fallback;
      PostGIS-ограничения задокументированы; дубли PG 150 мс; история/актуальность.
- [x] Документы/контракты: OpenAPI core/market/valuation, миграция 0009,
      ANALOG_SEARCH, VALUATION_METHODS validate, CORE §18, user guide,
      PROGRESS/TODO/IMPLEMENTATION_STATUS/readme.
- [x] Проверки: search 109/109, compare 154/154, methods 33/33, card 224/224,
      legacy UX 63/63, check-syntax 46/46, check-render/wiring PASSED, Go
      27 ok/0 FAIL, build rc=0; P0/cost/income API smoke; UI smoke 9 вкладок.
- [x] Данные/деплой: `e29e951`; 12/12 healthy; backfill 14 832 515 (7,06 %),
      failed=0; 3 smoke-проекта ARCHIVED; пользовательский проект не изменён.

### Осталось

- [ ] **210M:** дождаться 16/16 backfill, повторить замеры и полноценные
      нагрузочные тесты search/map/card/compare/аналитики на полном объёме;
      сейчас замеры на ~14,7–14,8M (14 832 515 версий PG, 7,06 %).
- [ ] **PostGIS:** реальные справочники районов/улиц/метро/полигонов (сейчас
      15 синтетических строк `geo_reference`); карта остаётся схематичной H3.
- [ ] **Ручные корректировки с историей:** UI-редактирование поправок с журналом
      версий; сейчас поправки — из снимка.
- [ ] **Единый `input_hash`** core/valuation; экспонирование `request_input`
      (сейчас скрыт) и проксирование `verify` в core/UI.
- [ ] **Полная интеграция аналитики v2** в карточку и сравнение (P4; сейчас
      отдельный раздел/API, замеры 2–7 с, витрины отстают ~2 ч).
- [ ] **Живые UI-мутации через форму:** Playwright-клики по реальному backend для
      cost/income/combined, approve/reject/exclude/finish; сейчас формы/gate —
      Playwright, cost/income — API smoke, comparative — mock, поиск/сравнение/
      карточка — route-mock.
- [ ] **Firefox/Safari** (проверен Chromium + 390 px); длительные multi-user
      нагрузочные прогоны новых эндпоинтов.
- [ ] **Photo CDN:** доступность внешних фото не гарантируется; placeholder,
      без прокси/скачивания; проверка контента/прав не ведётся.
- [ ] **CH `is_active` — фикция** (`=1` у всех), `only_active` no-op; актуальность
      только по PG `ads_actual_checks`/`is_actual`, неполная; витрина/фильтр —
      отдельная задача.
- [ ] **Глубина 2000 кандидатов** и сортировки не по score (среди 2000 свежих);
      расширенный поиск 2,4–2,6 с (`slow=true`), тяжёлая карта до ~6 с без
      периода. Нужны отдельный план/оптимизация.
- [ ] **Старые объяснения `baseline-v2`** у ранее утверждённых аналогов —
      пересчёт/миграция объяснений не выполнялись.
- [ ] **Браузерные ограничения:** saved sets — localStorage; CSV — текущая
      страница; пошаговый browser Back не создаётся (`replaceState`).
- [ ] **Docs-коммит:** этот отчёт/гайд и обновления — следующим коммитом;
      окончательный SHA зафиксировать в PROGRESS/истории `main`.

## Итерация 18.12.2026 — роли и Аналитика рынка v2

- [x] Роли → 3: `platform_admin`, `org_admin`, `appraiser`; миграция 0006
      (appraiser=18 прав, org_admin=23, platform_admin=5; users/memberships/
      licenses 6/7/4; reviewer@ → appraiser в обеих организациях); UI/seed/
      policy/contracts/docs/e2e обновлены; живой OIDC + `/me` проверены.
- [x] Аудит аналитики (`docs/audit/MARKET_ANALYTICS_AUDIT.md`), v2-витрины
      (0017–0021), rebuild CLI, 8 API-эндпоинтов, CSV, 6 подразделов UI,
      H3-гео, фильтры регион→город→район, предупреждения backfill.
- [x] Проверки: API 78/78, Playwright UI 92/92, legacy UX 63/63, Go tests PASS;
      отчёт §13 — `docs/audit/ANALYTICS_REWORK_REPORT_20261218.md`.
- [ ] Дождаться 16/16 backfill → полный `rebuild-analytics-v2` + verify
      (orphans/extras/агрегаты) + `--current-only`; повторить consistency на
      полном объёме (сейчас 14,65M, 6,948%).
- [ ] Актуальность `is_active`/снятие объявлений из PG `ads_actual_checks` →
      в v2-витрины и фильтр; пока фильтр справочный, quality предупреждает.
- [ ] Производительность: compare → current-витрина (цель <1 с), quality →
      current+aggregated дубли (цель <5 с), geo-витрина H3, серверный TTL-кэш
      30–60 с, партиционирование latest; первый экран ~4 с → <3 с.
- [ ] 210M: бенчмарк после backfill, отказ от FINAL на тяжёлых чтениях,
      память/диски; обновить `docs/performance/ANALYTICS_PERF_20261217.md`.
- [ ] Данные: year_built/condition/walls, rent_unknown, price_kind=demand;
      улучшить эвристику дублей (координаты/нормализованный адрес).
- [ ] Эксплуатация: очистить Docker reclaimable (images 19 GB + volumes 56,6 GB
      + cache 13,7 GB), внешний диск ≥500–600 ГБ, следить за `/` (25%).

## Инфраструктура сервера

- [x] SSH-подключение `ssh home`, аудит ОС/CPU/RAM/дисков/сети/пакетов/портов
- [x] Docker 29.1.3 + Compose v2.40.3, автозапуск, лимиты логов
- [x] Netdata 2.13.0 + Caddy basic auth (19998), только LAN; retention 14д/90д/1г
- [x] Проект в `/opt/ocenka`, 12 контейнеров healthy, OIDC, smoke, route-sweep
- [x] Web/Caddy только на LAN-IP; UFW 22/8080/19998 из `192.168.0.0/24`
- [x] SMART/Docker/PostgreSQL/HTTP/Prometheus коллекторы Netdata; ADS-алерты
- [x] Backfill-мониторинг: 7 метрик `market_ads_backfill_*` (добавлены
      categories_total/failed), gauges failed/inactive_incomplete, health-алерты
      `ocenka_ads_backfill_failed`/`_inactive_incomplete` (17:35 UTC, все CLEAR);
      файл `scripts/server/ocenka-backfill.health.conf` в репозитории
- [x] Бэкапы PG/CH/MinIO/секретов; systemd timer; проверка восстановления
- [x] Исправлены rollback-ratio report, startup-race RabbitMQ, lease ADS
- [x] HDD 1.8 ТБ (пустой NTFS) → ext4 `/mnt/ocenka-data`, fstab, noatime
- [x] PostgreSQL перенесён на HDD (`POSTGRES_DATA_DIR`), старый том сохранён
- [x] Tiered-бэкапы: daily core (без bulk ADS), weekly full PG, CH — схема;
      preflight места, heartbeat, retention 7/2 (проверить restore и размеры)
- [x] Disk-guard (пауза ADS при заполнении диска) + health-алерты 80/90%
- [x] Reboot-тест после переноса на HDD (16:50 UTC): fstab/PG на HDD,
      12 healthy, backfill продолжился с 255-й страницы, таймеры enabled
- [x] Tiered restore проверен: core 7 с (99 таблиц, ADS bulk=0, метаданные
      на месте), full 49 с (98 таблиц, 295 974 строки, 14 ролей)
- [x] Full restore нового бэкапа (18:22–18:24 UTC, 490M) — PASSED 18:38 UTC:
      164 с; `ocenka_market` 31 таблица, 743 088 версий, 230 293 listings;
      `ocenka_core` 2 проекта/6 отчётов/8 артефактов; прочие БД 18/8/11/7
      таблиц; `spatial_ref_sys` 8500; temp-контейнер удалён
- [x] Core после CH 0016 (17.12 03:20:56 UTC): `daily/20261217T032056Z`,
      1,6 МБ, SHA OK, retention 7/7; CH schema содержит `PARTITION BY
      toYYYYMM(observed_at,'Europe/Moscow')`; core-only off-host 03:27:
      daily 59 файлов OK, архив `ocenka-core-20261217T032749Z.tar.gz.enc`
      1 191 616 Б, sha 623a24ba…; 3 core-архива
- [x] DQ-снимок 03:19:53 UTC: версий 3 742 382, listings 1 266 611, осиротевших
      2 966, дублей 0; CH rows=obs=3 744 309, дублей 0; земля 1 023 287
      (converted 1 022 796, unverified 225, out 14, pending 0); квартиры
      1 701 776, дома 584 200, коммерческая 149 976, гаражи 101 943, комнаты
      92 666, транспорт 91 334
- [x] Core после B9 (17.12 01:29–01:32 UTC): `daily/20261217T012913Z`, 1,5 МБ,
      SHA OK, 6/7; включает report DB 0005 + шаблон v2; образ report
      пересобран 01:45 UTC (0005 в образе, healthy, readyz 200)
- [x] Автоматический daily core backup: таймер сработал 00:00:01–00:02:43 UTC
      (17.12); `daily/20261217T000001Z` 1,2 МБ, SHA OK, retention 5/7;
      `CORE_LAST_STATUS=success`; systemd-юнит вручную проверен 22:46–22:48 UTC
- [x] Full через systemd 17.12 02:17–02:25 UTC: success, 8 мин 05 с;
      `weekly/20261217T021728Z` — 2,3 ГБ, SHA OK, retention 2/2; HDD 18 ГБ;
      off-host 02:26: архив `20261217T022625Z` 2 379 924 624 Б, sha256
      a9fee94a…, weekly 59 + daily 54 файла SHA OK; в D:\ocenka-offhost
      4 архива, свободно 158,5 ГБ (включает B9-шаблон/миграцию)
- [x] Restore-test full 021728Z (17.12): **PASSED, 670 с**; 3 421 759 версий,
      1 188 444 listings, 31 674 extras, 4 262 запроса, 16 сканов; core
      2/8/12; control 18 / valuation 8 / intelligence 11 / report 7 таблиц;
      roles 28, databases 10, spatial_ref_sys 8500; temp удалён
- [x] Full 21:05–21:08 UTC (963M, PG dump 1 008 013 634 Б, CH schema 0015) +
      restore-test 21:13 UTC — PASSED, 286 с; 1 359 152 версии, 457 417
      listings, 24 040 extras, 2 171 запрос, 16 сканов; core 2/6/8; temp удалён;
      core 21:03–21:04 UTC (3/7 daily) также успешен
- [ ] Проверить реальный размер/время weekly full PG после роста БД
      (первый weekly full — 20.12 01:00 UTC; следить за preflight/алертами)
- [x] Netdata LAN HTTPS (19997): Caddy `tls internal` + тот же basic auth,
      сертификат на IP 192.168.0.28, HTTP 19998 сохранён; root CA —
      `/home/igor/ocenka-netdata-ca.crt`; проверено 401/200 (curl --cacert и
      LAN); UFW 19997/tcp из LAN; `/etc/caddy/Caddyfile` в бэкапе конфигов.
- [x] Web HTTPS (8443, 18:05 UTC): Caddy `tls internal` + `default_sni`,
      HTTP 8080 сохранён; core `OIDC_REDIRECT_URL_HTTPS` + выбор redirect по
      X-Forwarded-Proto, state-cookie allowlist, unit-тест; Dex — второй
      redirect URI (шаблон/bootstrap + generated); compose 8443, UFW 8443;
      CA `/home/igor/ocenka-web-ca.crt`; вход по HTTPS проверен в браузере
      (Dex → callback HTTPS → /me 200, дашборд), HTTP-вход и route-sweep
      18/18 работают. Ограничения: CA самоподписанный, `SESSION_COOKIE_SECURE=false`,
      только LAN.
- [x] Off-host pull-скрипт `scripts/backup/pull-offhost.ps1`: weekly+daily,
      SHA256SUMS, AES-256-CBC/PBKDF2, проверка расшифровки, ротация; тест
      18:29 UTC (52+53 файла OK, архив 505 577 520 Б, sha `372f1333…`),
      тестовый каталог удалён, пароль не сохранялся; документация §6.6
- [x] Первая реальная off-host копия 18:31 UTC: D:\ocenka-offhost\encrypted\
      ocenka-backup-20261216T183124Z.tar.gz.enc (505 577 520 Б, sha256
      82c8d52d…; AES-256; weekly+daily; SHA OK); ключ —
      C:\Users\igor1\.ocenka\offhost-passphrase.txt (ACL пользователь/SYSTEM/
      Administrators, не в git), README-RESTORE.txt рядом
- [x] `-PassphraseFile` в pull-offhost.ps1 (для расписания; env очищается),
      проверено 18:33 UTC (52+53 файла OK, 505 577 520 Б, sha256 e8f60a06…;
      тестовый каталог удалён); команда Task Scheduler — в README-RESTORE и
      SERVER_BACKUP §6.6
- [x] Проверка восстановления из off-host архива (18:46 UTC): decrypt по
      README (`-pass file:<ключ>`) → 505 577 499 Б, tar OK, SHA256SUMS
      weekly 52/52 + daily 53/53 (bad=0); temp удалён
- [x] Off-host обновлён 21:28 UTC на latest full 21:05 (963M) + core 21:03:
      архив 20261216T212824Z, 995 087 472 Б, sha256 ff3fa0d3…, SHA 53+53 OK;
      в D:\ocenka-offhost 3 архива; README-RESTORE обновлён
- [x] Task Scheduler `Ocenka Offhost Backup`: вс 10:00 местного, wrapper
      D:\ocenka-offhost\pull-offhost.cmd, лог pull.log, StartWhenAvailable,
      2 ч, interactive; тестовый запуск 18:40 UTC — LastTaskResult=0, архив
      20261216T184020Z (505 577 520 Б, sha256 bed3c1ac…); следующий
      2026-12-20 10:00; README-RESTORE обновлён
- [x] Core-only off-host (17.12 02:43–02:44 UTC): `pull-offhost.ps1 -CoreOnly`
      (только с `-Encrypt`, daily-only, ~1,2 МБ, `encrypted-core/`); ручной
      тест → `ocenka-core-20261217T024351Z` (sha 79777c6f…); задача
      `Ocenka Offhost Core` (ежедневно 10:05 local, KeepArchives 14,
      pull-core.log); тестовый запуск LastTaskResult=0, архив 024409Z
      (sha ba2b9b93…); next 2026-12-18 10:05; weekly full task не менялся
- [x] Off-host preflight/AutoCoreFallback (17.12 06:03–06:12 UTC):
      `pull-offhost.ps1` проверяет размер latest weekly и свободное место
      (~4,2× full + 2 ГБ); `-AutoCoreFallback` → CoreOnly, иначе ошибка до
      копирования. Тесты: forced fallback (MinFreeFactor=1000) → core-архив
      060316Z (sha 6da2534d…, 59 файлов, exit 0); guard без fallback → error
      exit 1, tmp удалён; full → 060333Z (2 379 935 264 Б, sha ab108efb…,
      59+59 OK); scheduled full (wrapper с -AutoCoreFallback) → 060721Z
      (sha d4eba908…, LastTaskResult=0, pruned 184020Z). 5 full + 4 core,
      D: 152,3 ГБ; полный off-host до ~35 ГБ, далее авто-CoreOnly; финальный
      full ~146 ГБ требует ~615 ГБ (внешний диск >=500–600 ГБ)
- [x] Full-mode regression после CoreOnly (17.12 02:49 UTC): pull weekly+daily —
      SHA 59+54 OK; архив 024914Z (2 379 924 624 Б, sha 99a7482d…); 5 full +
      2 core архива, D: 156,2 ГБ свободно
- [x] Core restore после CH 0016/B9 (05:13 UTC): `daily/20261217T032056Z` —
      PASSED, 6 с; databases 10, roles 28, spatial 8500; report alembic 0005,
      template_versions 3, runs 5; core 2/8/12; market ads_versions 0, scans
      16; temp удалён (тот же daily в off-host архиве 032749Z)
- [x] Core-only restore test (17.12): архив 024409Z расшифрован, SHA 54/54,
      PG restore 7 с; report alembic 0005 + template v2; core 2/8/12; market
      31 таблица / 16 сканов / ADS bulk 0; minio-data.tar.gz содержит
      templates/valuation_report_v1/v2.docx; temp удалён
- [ ] Внешний носитель для финальных full-копий: `D:` 158,5 ГБ не вместит
      финальный full (~146 ГБ) + временную копию проверки; нужен диск >=500 ГБ
      либо стратегия «server weekly full + daily core-only off-host». Также
      продублировать ключ отдельно от архива; при необходимости — задача
      «вне зависимости от входа» с паролем Windows; при внешнем доступе —
      домен/публичный сертификат + Secure-cookie/VPN.
- [ ] Netdata Logs без Cloud SSO (системные логи — journalctl)

## Полная выгрузка ADS (в работе с 16:06 UTC 16.12.2026)

- [x] Разведка startid: max id ~690,9M; оценка ~199,45 млн строк (163–236M);
      93% строк в id 575–691M; ~101 млн объявлений; до 46 версий на id
- [x] Алгоритм пагинации: `startid=last_id`, добор граничных версий, стоп при
      <1000 строк; защита от зацикливания
- [x] `ads_backfill_scans` (0007): курсор/статистика/статус по категориям,
      продолжение после рестарта; `ScanListings`; воркер в свободных слотах
- [x] Все записи API: `ads_version_extras` (0008) для нескольких версий месяца
- [x] Экономия PG: без дублирования description/normalized в новых строках
      (raw сохраняет всё); замер ~4,4–4,6 КБ/новую версию
- [x] Прогресс в админ-панели + Prometheus-метрики backfill
- [x] Аналитика на время выгрузки — только текущий/предыдущий месяц
- [x] Сервер: `ADS_BACKFILL_ENABLED=true`, expected_rows=210000000 (оценка:
      недвижимость ~199,45M + транспорт ~8–10M + повтор Иркутска),
      poll=1s, interval=6s (5s давал 429), incremental overlap=5m
- [x] Запуск: категория 2 (Квартиры), 319 страниц; ETA ~3 недели
- [x] Приоритетный порядок по указанию владельца: Иркутская область (земля →
      квартиры → остальное), затем все регионы в том же порядке (0009,
      region/priority, `ScanListings(city=...)`, UI с регионом); старый
      прогресс all-region cat2 (319 стр., id 443 957 760) сохранён
- [x] Проверено: Иркутская область, земельные участки — running (scan-запросы
      с `city=Иркутская область`, category_id=5)
- [x] Иркутская земля завершена 17:44 UTC: `done`, 196 стр./195 539 строк,
      последний id 690 910 535; автоматически стартовали иркутские квартиры
      (priority 2; 15 стр. на 17:44 UTC, id 519 579 659); old all-region cat2
      (319 стр., id 443 957 760) остался pending — переход фаз работает
- [x] Numeric overflow fix (17:38 UTC): ADS id 679988647 с «Площадь»
      380 611 141 817 931 блокировал страницу 679541467 (`numeric field
      overflow`, переспрос каждые ~6 с); guard-границы area ≤1e9 м²,
      price/ppm ≤1e15, флаги out_of_range, сырьё сохранено; строка вставлена
      (area NULL, price 2 500 000), скан продолжился (17:41 — 187 стр.,
      id 682 194 093), ошибок нет; unit-тесты добавлены
- [x] Data quality: скрипт `scripts/server/ocenka-data-quality.sh` и
      промежуточный отчёт `docs/audit/ADS_DATA_QUALITY_20261216.md` (18:12 UTC);
      целостность версий/extras/дублей, пропуски полей, флаги, медианы,
      запросы; найдены 3 002 осиротевших listings (источники 6/3/5, без
      версий/extras) и 100% отсутствие year_built/condition
- [x] Единицы земли (v3, 18:17 UTC): сотки/га/м² → м² по ключам params2
      («Площадь, сот.») и числу+единице; было 197 817 unverified и ₽/м² в
      100× больше; успешные — `land_area_unit_converted`, нераспознанные —
      unverified; unit-тесты; renormalizeBatch переобрабатывает землю
      (category=5) до v3, не-земельные v2 не трогает
- [x] v4 (18:51 UTC): areaNumberPattern округляет JSON-число до 2 знаков
      (24.600000000000001 ↔ «24.6 сот.»); repair v3 unverified → v4, земля
      v2 → v4, успешные v3 не трогаются; verify pending = v2 + v3 unverified;
      unit-тест; deploy 18:51; **19:06:54** исправлено SQL-условие (первый
      вариант захватывал и converted v3 — лишние ~32k); на 19:07: v2 123 433,
      v3 38 298 (unverified 229), v4 37 034, pending 123 662, скан 336 стр.
- [x] v5 (19:19 UTC): ratio-эвристика «N га/сот» при площади в сотках/м²;
      проверено 652740435 (3 га/300 → 30 000 м², 9.00 ₽/м²), 665108169
      (7,2 га/720 → 72 000 м², 8.33 ₽/м²); renormalizeBatch: земля v2 и
      v3/v4 unverified → v5; unit-тесты; deploy 19:19:40
- [x] Переработка земли v3/v4/v5 завершена 20:17:48 UTC (`pending=0`,
      verify OK): v3 38 009 / v4 58 516 / v5 102 305; всего 198 840,
      converted 198 377 (99,77%), unverified 177 (0,09%), area_null 294,
      area_out_of_range 8; медианы земли: 1 030 м² / 1 000 000 ₽ / 820–833 ₽/м²;
      снимок 20:18: версий 1 083 975, CH obs = PG; осиротевших 2 998
- [ ] Решить судьбу осиротевших listings (**2 953** на 07:13 UTC; не удалять без разрешения)
- [x] Анализ потенциала `year_built` из описаний (18:44 UTC): выборка 1 100
      (800 квартир, 300 домов), явные паттерны года — ~3–4% (49 строк, в
      основном дома/описания, есть шум); массовый парсинг нецелесообразен,
      год — из документов/внешних источников; `condition` в ADS не заполняется
- [ ] Опционально: точечное извлечение года из описаний с флагом и ручной
      проверкой (только если понадобится для конкретных проектов)
- [x] Анализ аренды (20:44 UTC): 533 584 rent-версий квартир; медиана
      2 600 ₽ / 66 ₽/м²; 150 536 флагов `price_per_m2_anomaly` — из-за
      смешения «сутки/месяц» в ADS (source 1/4 — сутки, 6/3/5 — месяц);
      не ошибка нормализации, sale не затрагивает; отражено в отчёте качества
- [ ] Опционально: отдельная нормализация единиц аренды (сутки/месяц) и
      снижение порога rent PPM; потребует переобработки ~540k версий
- [x] Скоростной режим (20:23 UTC): `ADS_INCREMENTAL_INTERVAL_MINUTES=1440` на
      сервере (инкремент раз в сутки, checkfeed остаётся); замер 20:23–20:30:
      47 стр. за 6 мин 23 с = 7,36 стр./мин (было ~5,5–6,1), только scan,
      ошибок нет; `.env.example`/ADS_IMPORT/runbook обновлены
- [x] Мониторинг зависания завершения (17.12 11:50 UTC): gauge
      `ocenka.ads.completion_pending_seconds` (state `PLAN_DONE_EPOCH`) +
      alarm `ocenka_ads_backfill_completion_pending` (warn >1 ч, crit >2 ч) —
      ловит «done=16/active=0, но finalize_status!=2» (пересборка витрин/
      verify/incremental/core-бэкап); mock-тесты пройдены; 5/5 алертов CLEAR;
      SERVER_INFRA/runbook/FINAL_REPORT §11 обновлены
- [x] PG-тюнинг (12:48 UTC): `shared_buffers=4GB`, `effective_cache_size=24GB`,
      `work_mem=16MB`, `maintenance_work_mem=1GB`, `max_wal_size=4GB`,
      `checkpoint_timeout=15min`; compose `shm_size: 1gb`,
      `stop_grace_period: 60s`; restart 86 с, backfill продолжился, failed=0;
      disk backlog 6 159→~4 490 мс, PG cache-warning очистились
- [x] Аналитика: таймаут месяца 2→10 мин + логи; CLI
      `market rebuild-analytics [YYYY-MM ...]`; 51 месяц — 44,03 с, failed=0;
      покрытие 51/51; verify OK; образ пересобран/развёрнут
- [x] PG-миграция 0010 + FK-индекс `ads_versions(listing_id)` (CONCURRENTLY
      12 с, 96 МБ); CH 0016 checksum приведён к repo LF; `market migrate` чистый
- [x] Orphan listings: 2 939 экспортированы (`state/orphans/…130436Z.csv`,
      SHA256 `d6ce557c…`) и удалены после fresh full+core; orphans=0
- [x] Query hardening (13:56 UTC): `updateBackfillUpper` →
      `MAX(provider_id::numeric)` + частичный индекс `ads_versions_provider_num_idx`
      (миграция 0011; 0,128 мс вместо seq scan); `renormalizeBatch` → 3
      селективные `UNION ALL`-ветки + 60 с timeout; backfill после
      восстановления — stall=0 (3 950 стр. на 13:59); образ `7b0cd523`
- [x] RPO: full `20261217T125256Z` (dump 3 735 673 981 Б, 12 мин 33 с),
      core `20261217T130634Z`, off-host `132219Z` (3 683 807 840 Б, sha
      `b8dacabe…`, 59+59 OK); core restore 130634Z — PASSED 7 с; full restore
      125256Z — в процессе/результат §12
- [ ] Остаётся владельцу/вне кода: внешний диск >=500–600 ГБ и дублирование
      ключа; B9 — методическая/юридическая проверка и утверждение, решение о
      перегенерации старых final; аренда — отдельная нормализация сутки/месяц
      и порог rent PPM; `year_built`/`condition`; наблюдение disk_backlog на
      финальном объёме; финальная версия отчёта после 16/16 + finalize
- [x] Мониторинг финализатора + фикс watcher (17.12 04:50–05:00 UTC):
      `rows_received` ≥1e6 в экспоненциальной записи (`4.121139e+06`) ломал
      `is_num` → watcher падал, state застыл на 21:13 UTC (~7,5 ч без stall/
      failed/inactive алертов); исправлены regex/as_int; watcher публикует
      снова (state обновлён); добавлены gauges finalize_status/finalize_failed
      и alarm `ocenka_ads_backfill_finalize_failed` (on:
      `statsd_ocenka.ads.finalize_failed_gauge`); Netdata health перезагружен,
      4/4 backfill-алерта CLEAR; SERVER_INFRA §5/runbook §3.1 обновлены;
      тест отказа 05:03–05:11 UTC: mock systemctl → CRITICAL 1 (~130 с),
      восстановление → CLEAR 0 после down-delay; таймеры active
- [x] Автофинализация (17.12 02:12 UTC): `ocenka-backfill-finalize.timer`
      (каждые 5 мин) + скрипт; при 16/16 и verify COMPLETE сам ставит
      `ADS_INCREMENTAL_INTERVAL_MINUTES=5`, добавляет 22 в `ADS_CATEGORIES`,
      пересоздаёт market, ждёт incremental job, verify-after, data quality,
      core-бэкап; state/логи — `state/finalize/`. Проверено: timer next 02:15,
      dry-run `16/8/8/0` exit 0 (env не изменён), юнит 1 с success, mock-прогон
      полной ветки + повторный запуск OK. Runbook §3.1
- [ ] После завершения backfill (автофинализатор + контроль): убедиться, что
      `finalize.env` = success, инкремент снова идёт (`ads_api_requests`
      method=listings; категория 22), verify-after/data quality/core backup
      есть; проверить свежий weekly full/off-host; сформировать финальный отчёт
- [x] Иркутские квартиры завершены 22:24:59 UTC: `done`, **1 316 стр. /
      1 315 228 строк**, последний id 690 923 551; автоматически стартовала
      категория 4 (дома, Иркутск). Снимок 22:25: версий 1 889 709, listings
      708 190, осиротевших 2 986, CH rows=obs=1 889 709, дублей 0; verify
      done=2/16, running=1 (дома), failed=0; земля OK
- [x] Иркутские дома (cat 4) завершены 23:51:30 UTC: `done`, 572 стр. /
      571 845 строк, id 690 918 699; стартовала cat 7 (коммерческая).
      Снимок 23:51:55: версий 2 462 388, домов 580 162, Иркутск 2 075 065,
      осиротевших 2 983, CH rows=obs=2 462 988, дублей 0; verify done=3/16
- [x] **Иркутский проход завершён 00:56:37 UTC (17.12):** все 8 задач Иркутска
      `done`; транспорт Иркутска 92 стр. / 91 495 строк; в PG 91 334 версии
      категории 22, CH domain `vehicle` 91 334 obs / 62 507 listings,
      real_estate не смешивается; Иркутск всего 2 490 951 версия.
      Стартовал общий проход: priority 100 — вся земля (7 стр. на 00:57,
      id 4 368 828); all-region cat2 (319 стр.) pending.
      Снимок 00:57: версий 2 889 627, listings 1 127 263, осиротевших 2 981,
      CH rows=obs=2 890 624, дублей 0; verify done=8/16, running=1, failed=0
- [ ] Дождаться завершения общего прохода: все регионы
      (5→2→4→7→6→3→8,22); контроль `ads_backfill_scans` (pending/running → done,
      failed разобрать)
- [ ] После завершения: полная пересборка агрегатов/срезов за все месяцы,
      сверка полноты (строки/уникальные id/категории), проверка поиска
- [x] Транспорт 21/22: 21 и 22 отдают одинаковые строки (21 родитель, 22
      автомобили; cat1=21/cat2=22); включён категорией 22 последним
      приоритетом в обоих проходах (17:56 UTC, план 16 задач); domain=vehicle;
      нормализация и unit-тест добавлены; real_estate поиск/аналитика не
      смешиваются. Оценка объёма ~8–10M строк (+1–1,5 суток); при ненужности
      убрать 22 из order и удалить pending-задачи 22
- [x] Дедупликация аналитики ClickHouse: агрегаты и срезы по одной (самой
      свежей) строке на observation_id; исправлен ORDER BY market_dimensions
      (0013, property/deal/currency), district в API; проверка: суммы срезов
      = 49 253 = уникальные observation_id
- [x] Поиск: дедупликация по listing_id (остаётся самая свежая версия
      объявления; история — через HistoryForListing); ключи читаются x10;
      проверено: до фикса top-2000 содержал 61 объявление с дублями, после —
      100/100 уникальных listing_id в выдаче, `candidates=2000`, пагинация ок;
      все версии остаются в ClickHouse/PG
- [x] CH 0014 (20:53 UTC): убран `payload_sha256` из ORDER BY; дедуп по
      `observation_id`; rows=obs=1 297 506, дублей 0; поиск FINAL + latest
      (`ORDER BY ingested_at DESC LIMIT 1 BY observation_id`); ADS paused
      20:51–20:54; проверено: фильтры area/price соблюдаются, land 500–5000 →
      500..5000 (PPM 550–13 750), серия 51 месяц
- [x] CH 0015 (20:59 UTC): убран `observed_at` из ORDER BY (ADS отдаёт
      несколько записей одного месяца с одним `observation_id`); дедуп по
      последней `observed_at`/`ingested_at`; поиск/detail — `ORDER BY
      observed_at DESC, ingested_at DESC LIMIT 1 BY observation_id`; ADS paused
      20:57:59–21:00:01; после 0015 rows=obs=1 323 380, дублей 0; на 21:00 PG =
      CH rows = CH obs = 1 329 337, дублей 0; скан 750 стр., id 641 734 060;
      `ads_722c…` — одна строка 2026-06-29
- [x] Инкремент с категорией 22 — live-тест 02:54–03:08 UTC: временно
      `ADS_CATEGORIES=2..8,22`, интервал 5; jobs `d4599b99-…` (90/90, 44 188
      строк, new 38 979) и `a9e43a69-…` (12/12, 2 719 строк) — failed 0,
      ошибок 0; `vehicle` 91 334, real_estate не затронут; env возвращён
      `2..8`/1440, market перезапущен; автофинализатор добавит 22 и 5
- [x] CH 0016 (03:15 UTC 17.12): смена города/региона у observation_id
      («Москва» → «Новая Москва», 47 групп house/sale) при партиции по
      region_code; миграция `0016_history_dedup_month`: `PARTITION BY
      toYYYYMM(observed_at,'Europe/Moscow')`, `ORDER BY (scope_key,
      observation_id)`, дедуп по observation_id, bloom-индексы region/city/
      property/deal/source; применена при остановленном market (03:12:58–
      03:15:09, checksum 28d4d4d98486…); после rows=obs=3 728 560, дублей 0,
      PG=CH=3 728 560; `ads_4ed0af6f…` — одна строка «Новая Москва»; поиск/
      аналитика проверены; verify CH-дублей 0
- [ ] Тесты HTTP-клиента с моками (429/сеть/401), интеграционные ADS-тесты

## Оценка на реальных данных

- [x] Создан демо-проект «Демо ADS: 2-комн. квартира, Москва» (реальное
      объявление sob), объект/задание/факты из ADS
- [x] Подбор аналогов на реальных данных: 20 кандидатов, 3 утверждённых
      продажи; расчёт comparative.real_estate.v1 = 24 418 574 ₽
- [x] Исправлены баги: year_built NULL→0, deal_type в подборе, comparables
      в черновике/валидации/снимке отчёта, откат FINALIZING при ошибке
- [x] Валидация/финализация после фиксов: оба демо-проекта FINALIZED,
      отчёты ready (DOCX/PDF/XLSX), снимок VALID; comparables=3, sources=3
      с URL/датами; в отчётах только утверждённые sale-аналоги
- [x] Второй демо-проект: поиск без фильтров → 20/20 sale, аренды 0;
      расчёт 21 166 578 ₽, полный путь до отчёта
- [x] Проект 7aa… восстановлен после зависания и успешно финализирован
- [x] Исправлены B1–B5, B8 (year_built, deal_type, comparables в черновике/
      валидации/снимке, откат FINALIZING, observed_at RFC3339 Z)
- [x] B6: series/dimensions принимают city/region/price/area/geo/source/
      only_active; «тонкие» фильтры → history fallback (дедуп observation_id),
      без них — агрегаты. Проверено: series city=Москва 6 239 (31 месяц,
      history-v1), walls city=Москва 6 239, price_min=10 млн 15 402; без
      фильтров — aggregates-v1 (dimensions 21 415, series 21 416). Нюанс:
      агрегаты во время backfill только за 2 месяца; `/analytics/aggregated`
      на city/price/area по-прежнему 422 (UI переключается на `/analytics`).
- [x] B9 (маппинг): report-миграция 0004 регистрирует системный
      `valuation_report_v1` (builtin:neutral, requires_review). Новый
      draft-отчёт проекта 2 `a1280864-…` (job `bdbd0c7b-…`): run
      `e6ce1873-…`, template_code `valuation_report_v1`, warnings
      `template_requires_review; neutral_template_requires_review` (без
      template_not_found); DOCX «Шаблон valuation_report_v1 (версия 1)»;
      проект остался FINALIZED. Старый final-отчёт остался на system.neutral.
- [x] B9 (warnings): core `GET /reports` отдаёт `warnings`, UI показывает их
      под статусом отчёта; проверено: draft `a1280864-…` — «шаблон требует
      проверки; нейтральный шаблон требует проверки», старый final
      `df60b0ca-…` — исторические `template_not_found…`
- [x] B9 (DOCX-шаблон v2, 01:35 UTC 17.12): миграция 0005 +
      `templates/valuation_report_v1/v2.docx` (38 987 Б, sha 7674e9c5…,
      requires_review); draft `a1e68c05-…`: template_version=2, warnings
      только `template_requires_review`, DOCX 44 683 Б / XLSX; draft
      `675c0cd2-…`: PDF 313 737 Б (`%PDF-`); неразрешённых `{{…}}` 0,
      neutral не используется; старые final не пересобирались. Runbook:
      `docs/runbooks/REPORT_TEMPLATES.md`
- [ ] B9 (остаток): методическая/юридическая проверка и утверждение шаблона
      владельцем (статус requires_review; ЭП нет); решение о перегенерации
      старых final-отчётов (только из FINALIZING).
- [ ] Мелочи: rooms/floor в кандидатах, карта в UI, fact_values в валидации,
      calculation.status/ID отчёта; failed-версии в истории проекта 1,
      дополнительный draft-отчёт B9 в истории проекта 2.
- [ ] Оценка достаточности/качества реальных данных для оценки: частично —
      см. `docs/audit/ADS_DATA_QUALITY_20261216.md` (пропуски/флаги/медианы;
      итог земли §4.1 — 20:18 UTC); итоговая оценка после завершения backfill
      и пересборки витрин; учесть year_built/condition и осиротевшие listings
      (2 998 на 20:18), аномальные «м²»-участки источника
- [ ] ML-модели после накопления достаточного объёма качественных данных

## Документация и коммиты

- [x] README, PROGRESS, TODO, IMPLEMENTATION_STATUS, ADS_IMPORT
- [x] SERVER_INFRA, SERVER_BACKUP, scripts/server (обновляются server-ops)
- [x] Обновить docs после restore-тестов/reboot, valuation-прогона,
      приоритета Иркутска, дедупликации аналитики, B6/B9
- [x] Скрипт проверки полноты `scripts/server/ocenka-backfill-verify.sh` и
      runbook `docs/runbooks/ADS_BACKFILL_COMPLETION.md` (критерии завершения,
      пересборка, failed-задачи, пост-проверки); протестированы на сервере;
      добавлена проверка остатка переработки земли v3/v4/v5 (`pending=0`) и
      дублей `observation_id` в CH (после 0014/0015 ожидается 0);
      проверено 21:02 UTC: земля `OK`, CH-дублей 0, план IN_PROGRESS
      (done=1/16, pages 1276, rows 1 275 539)
- [x] Data quality скрипт/отчёт и исправление единиц земли (v3); обновить
      PROGRESS/TODO/IMPLEMENTATION_STATUS/ADS_IMPORT
- [ ] После завершения: прогнать verify (должен быть COMPLETE), полная
      пересборка витрин за все месяцы, сверка полноты и финальный отчёт
- [x] Сводный отчёт `docs/audit/FINAL_REPORT.md` — промежуточная версия
      (22:50 UTC): доступы, план 16 задач и прогресс, качество/земля/CH,
      оценка, бэкапы/restore/off-host, мониторинг, QA, открытые вопросы
- [ ] Финальная версия отчёта после завершения backfill: пересборка витрин,
      verify → COMPLETE, итоговый data quality, реальные ETA/итоги

## Обновление 17.12 18:30 UTC — orphan fix, rooms-аналоги, capacity, perf, UX

- [x] Oсиротевшие listings: первопричина в `UpsertChecks` (checkfeed создавал listings без
      версий) исправлена; интеграционный тест PASS; очистка 2 442 (17:44, CSV/SHA в отчёте);
      verify 18:29: orphans 0, extras без версий 0. Осталось: подтвердить после checkfeed
      ~20:18 UTC (ожидается 0 новых).
- [x] Подбор аналогов: baseline-v2 rooms-компонент, candidate metadata (rooms/floor/
      floors_total/year_built/wall_material/condition/quality_score/quality_flags),
      передача core→market, UI-подписи; E2E: 20 кандидатов (17×2-комн., топ-10 8×2-комн.,
      0 rent), 3 approved, расчёт 25 090 526 ₽ (computed); тестовые проекты ARCHIVED.
- [x] PG↔CH consistency — PASS (versions 8 623 982 = CH FINAL, diff 0; listings −360 в
      допуске 2 267; дубли/сироты 0; выборки 200/200); отчёт и скрипт в репо.
- [x] Ёмкость 210M: SAFE=1 (HDD 52.08%/peak 58.18%, free 878 GiB; `/` 75.79%; после
      очистки 65.34 GiB → 61.76%); `/` — узкое место (85% на ~244.5M без очистки/~297M
      после; 250M SAFE=0); off-host D 150.3 GiB не вместит full. Очистка НЕ выполнялась.
- [x] Ранние предупреждения: disk-guard 70/80%, forecast warning, 6 Netdata capacity
      alarms (root forecast 75/85 → сейчас WARNING 75.79), hourly capacity timer, gauges;
      синтетический тест и cooldown; runbook DISK_CAPACITY_WARNINGS.md.
- [x] Performance benchmark 8.6M: search 4 950/5 121 мс > SLO ×2.6; analytics 2.8–3.2 с;
      мart 0.10–0.39 с; ads/overview 20.2 с warm/500@30s cold; FINAL отключает индексы;
      отчёт ANALYTICS_PERF_20261217.md; recommendations P0/P1 — НЕ реализованы.
- [x] Web Interface Guidelines/UX: Playwright audit 53/63→63/63; skip-link, URL-фильтры,
      titles, aria-label, mobile targets/font, reduced-motion, touch, rooms UI;
      `npm run ui:playwright`; UX_AUDIT_20261217.md.
- [ ] P0/P1 performance: dedup без FINAL/проекции, витрина region/city/price/area/rooms,
      detail только страницы, `region_code=`, observed_at в detail, переработка ads/overview,
      CH-volume на HDD, observed_from `YYYY-MM-DD`, rooms-фильтр HTTP, districts currency,
      пустой aggregated/region 422; повторный benchmark на 20/50/100/210M.
- [ ] Разобрать транзиентные 500 `POST /internal/v1/analytics` vehicle (Broken pipe, 3×
      18:10–18:12 UTC; данные consistency PASS).
- [ ] Владелец: очистка Docker reclaimable (65.34 GiB, не выполнялась) / расширение `/` до
      220–240M; внешний диск ≥500–600 ГБ для off-host full; B9-утверждение/аренда/year_built;
      финальный отчёт после 16/16.
- [ ] После 20:18 UTC: проверить orphans=0 после планового checkfeed; verify → COMPLETE
      после завершения плана; финальный отчёт.
