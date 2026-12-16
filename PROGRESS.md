# PROGRESS — домашний сервер и ADS-импорт

Обновлено: 2026-12-16 15:17 UTC (Asia/Irkutsk 23:17). Ветка:
`refactor/six-service-platform`.

## Сервер `home` (192.168.0.28)

### Аудит (факты)

- ОС: Ubuntu 26.04.1 LTS, kernel 7.0.0-48-generic, x86_64.
- CPU: Intel Xeon E5-2680 v4, 14 ядер / 28 потоков.
- RAM: 61 ГиБ, swap 8 ГиБ (`/swap.img`).
- Диски: SSD 477 ГБ Kingston SKC400S (`/dev/sda`, LVM), HDD 1.8 ТБ
  ST2000VX008 (`/dev/sdb1`, NTFS, не монтировался и не изменялся).
  Корневой LV расширен 100 → 466 ГиБ.
- SMART: оба диска `PASSED`; sda ~33 °C, sdb ~31–32 °C.
- Сеть: `enp9s0` 192.168.0.28/24, шлюз 192.168.0.1; до работ снаружи был
  открыт только SSH:22.
- Установлено: Docker 29.1.3, Compose v2.40.3, Go 1.26.8, make,
  smartmontools, lm-sensors, Netdata v2.13.0, Caddy 2.6.2.
- Docker daemon: json-file, max-size 10m, max-file 3, live-restore.
- UFW: deny incoming; 22/8080/19998 только из `192.168.0.0/24`; sshd не менялся.
- `igor` в группе docker; NOPASSWD sudo включён владельцем (пароль не сохранён).
- journald: 500M / 50M / 14 дней.

### Проект

- `/opt/ocenka` (публичный репозиторий, ветка main); 12 контейнеров healthy.
- Web: <http://192.168.0.28:8080>, только LAN-IP (`OCENKA_BIND_ADDR=192.168.0.28`),
  UFW — дополнительный слой. Smoke 4/4, OIDC-вход и route-sweep 10/10.
- Образы загружены с локальной машины из-за медленного Docker Hub; запуск без
  сборки: `OCENKA_SKIP_BUILD=1 make up`.
- `.env` 0600; ADS-токен и dev-пароль только в `.env`/секретах, в Git и логи
  не попали (проверки ниже).
- После перезагрузки Docker может поднять market раньше PostgreSQL/RabbitMQ.
  Исправлено: market завершается при недоступном RabbitMQ/Postgres, Docker
  перезапускает контейнер; после готовности инфраструктуры consumer и ADS
  поднимаются (подтверждено reboot-тестами). ADS при старте возвращает
  `running`-интервалы в очередь (иначе они ждали lease до 15 минут).

### Мониторинг (Netdata + Caddy)

- Netdata на `127.0.0.1:19999`; LAN-доступ —
  <http://192.168.0.28:19998> через Caddy basic auth (`admin`, пароль в
  `/home/igor/ocenka-secrets.txt`). Снаружи 19999 не слушает.
- Собираются: CPU/load/температура, RAM/swap, диски (место/IOPS), SMART sda/sdb,
  сеть, Docker (12 контейнеров, health, CPU/RAM, рестарты), systemd,
  PostgreSQL (отдельная роль netdata_monitor: БД, connections, размеры,
  rollback), HTTP-проверки web/OIDC/API, Prometheus `/metrics` сервисов
  (включая `market_ads_*`).
- Retention: tier0 2 ГиБ/14д, tier1 1 ГиБ/90д, tier2 1 ГиБ/1г; health log 5д.
- Алерты: syslog + `/var/backups/ocenka-alerts/alerts.log`; ADS-алерты
  `ocenka_ads_import_paused`, `ocenka_ads_queue_failed` (самотесты доставки
  пройдены). На момент финального снимка: **WARNING/CRITICAL — 0**
  (234 CLEAR, 39 UNDEFINED, 8 UNINITIALIZED).
- WARNING rollback-ratio `ocenka_report` исправлен: read-only
  `pending_events`/`message_seen` коммитят транзакцию; после рестарта report
  rollback прекратился, алерт CLEAR.
- Netdata Logs требует Netdata Cloud SSO (локально HTTP 412): системные логи —
  `journalctl`, логи сервисов — `docker compose logs`, ошибки импорта — панель.

### Бэкапы

- `scripts/server/backup.sh` + `ocenka-backup.service/timer` (03:00 МСК =
  00:00 UTC, Persistent=true, enabled). `/opt/backups/ocenka/{daily,weekly}`,
  root-only 0700/0600, 7 daily + 4 weekly, flock, SHA256SUMS, манифест.
- Последний бэкап: `daily/20261216T151650Z`, **93 МБ**, 4 daily всего;
  PostgreSQL pg_dumpall (6 БД, 14 ролей; в т.ч. все `ads_*`), ClickHouse Native
  (5 таблиц + schema_migrations), MinIO tar, секреты.
- Восстановление PostgreSQL проверено на данных ADS: 97 таблиц, 96
  non-extension таблиц совпали, ADS-таблицы 1:1, 14 ролей; ClickHouse — все 5
  непустых таблиц восстановлены в тестовую БД (current 24 906, history 27 870,
  observation_registry 24 906, aggregates 2 736, dimensions 243), production
  не менялась. Тестовые контейнеры/БД удалены.
- MinIO: архив читается (170 записей, 77 файлов); полный restore не выполнялся.
- Off-host копий/шифрования нет; RPO до 24 ч.

## ADS API импорт

- Market Service (седьмого сервиса нет): клиент ads-api.ru, централизованный
  PostgreSQL rate limiter (≥5 с, по умолчанию 6 с), историческая/инкрементальная
  загрузка, проверка актуальности, нормализация, PostgreSQL + проекция в
  ClickHouse (`scope=system`), пересборка агрегатов/срезов, админ-панель,
  Prometheus-метрики.
- Миграции market 0005_ads, 0006_ads_normalization_version; control 0005
  (`market.ads`, licenseExempt, platform_admin + org_admin).
- Ограничения API: `withphone=0` (проверено: 0 запросов listings без него),
  лимит 1000, TLS включён, 429 → рост интервала до 120 с, сетевые ретраи с
  backoff, пауза при 401/402/403/452/455. URL/user/token вырезаются из ошибок
  и журналов (найден и исправлен случай network-ошибки с URL; старые записи
  обезличены).
- Историческая загрузка: разбиение по времени (C+1с), источникам,
  подкатегориям; `incomplete` при невозможности обеспечить полноту.
  Инкрементальные окна 5 минут с перекрытием 15 минут и курсором.
- Нормализация: кодовые и человекочитаемые params, фолбэк из заголовка,
  quality flags; `raw` переобрабатывается при смене версии нормализации;
  `phone/person/contactname` не сохраняются.
- Админ-панель: «Администрирование» → «Импорт объявлений» (orgadmin; право
  `market.ads` не требует лицензии). Аналитика (`market.read`) требует
  лицензию — проверено под `appraiser@ocenka.local`. platform_admin с
  `market.ads` должен выбрать активную организацию.

### Факты проверки на сервере (снимок 2026-12-16 15:17 UTC; значения растут)

- 12 контейнеров healthy; web/Netdata отвечают 200; активных WARNING/CRITICAL
  алертов нет.
- Запросы к API: 227 всего, 224 ok, 3 не-ok (2 контролируемых auth-теста,
  1 network при рестарте). Минимальный интервал между стартами — **6,03 с**
  (156 интервалов), простой до 271 с.
- Данные: **38 664** объявления, **35 653** версии, 35 899 записей истории цен,
  3 015 проверок; активные 37 811, снятые 853, не проверялись 35 649.
- Дубли: 0 по `(source_id, avitoid)` и `(source_id, avitoid, version_month)`;
  повторное окно: 3 157 skipped, 563 updated, 8 new (raw-обновления поставщика).
- Качество: площадь 35 639/35 653, комнаты 24 656/35 653, цена за м² 35 639,
  средний quality_score 99,3.
- ClickHouse (FINAL): history 42 759 строк (35 653 уникальных объявлений),
  current 35 653, aggregates 3 557, dimensions 321. Разница history/listings —
  история обновлений raw внутри месяца (ограничение, см. ниже).
- Работает поиск (200 OK, 200 записей — 0 дублей в выборке), аналитика
  (серии/агрегаты/срезы, квартиры Москвы: медиана ~160 тыс. ₽/м²).
- Auth-тест: неверный токен → 401, `paused=true`, причина `auth: …`;
  после возврата токена и `start` → `paused=false`, новые `ok`-запросы.
- Перезагрузка сервера (3 раза, финальный — после всех исправлений):
  все 12 контейнеров healthy; market перезапустился несколько раз, пока
  RabbitMQ не стал доступен, затем `consuming import commands`; ADS вернул
  running-интервалы в очередь, успешные запросы пошли через секунды после
  старта worker; web/Netdata 200; backup timer запланирован на 00:00 UTC.
- Бэкап 15:16 UTC — 93 МБ; восстановление PG/CH с ADS-данными проверено.

### Тесты и проверки

- `go build ./libs/... ./services/...` — успешно.
- `go test ./libs/... ./services/...` — успешно; ADS: нормализация,
  идентичность, время, заголовок, errors-scrub (unit), API-контракты.
- report: 119 passed (в контейнере `ocenka/report:local`, `pytest`).
- Браузер: панель импорта (orgadmin) — 200 overview и отрисовка; аналитика
  (appraiser с лицензией) — 4 API 200; route-sweep 10/10.
- Токен/email отсутствуют в `ads_api_requests`, в отслеживаемых файлах
  репозитория и в логах (0 совпадений).

## Ограничения и следующие шаги

- ClickHouse хранит несколько наблюдений одного объявления за месяц при
  обновлении raw поставщиком (PG — одна версия в месяц; история цен —
  в ads_price_history). Поиск может вернуть несколько наблюдений одного
  объявления; нужна стабилизация ключа/дедупликация в поиске.
- Netdata Logs без Cloud SSO; TLS для web/Netdata — по согласованию;
  off-host шифрованные бэкапы; RPO 24 ч.
- Длительные исторические периоды (много месяцев) и проверка пропущенных
  интервалов после длительного простоя.
- Тесты HTTP-клиента с моками (429/сеть/401) и интеграционные ADS-тесты.
- Развитие оценки: прогнать сквозной сценарий с проектом на реальных
  ADS-аналогах, оценить достаточность/качество данных, затем ML-модели.
