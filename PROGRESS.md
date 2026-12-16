# PROGRESS — домашний сервер и ADS-импорт

Обновлено: 2026-12-16 (Asia/Irkutsk). Ветка: `refactor/six-service-platform`.

## Сервер `home` (192.168.0.28)

Аудит (факты, команды воспроизводимы через `ssh home`):

- ОС: Ubuntu 26.04.1 LTS (Resolute Raccoon), kernel 7.0.0-48-generic, x86_64.
- CPU: Intel Xeon E5-2680 v4, 14 ядер / 28 потоков.
- RAM: 61 ГиБ, swap 8 ГиБ (файл `/swap.img`).
- Диски: SSD 477 ГБ Kingston SKC400S (`/dev/sda`, корень LVM), HDD 1.8 ТБ
  ST2000VX008 (`/dev/sdb1`, NTFS, не монтировался и не изменялся).
  Корневой LV расширен с 100 ГиБ до 466 ГиБ (`lvextend` + `resize2fs`).
- SMART: оба диска — `PASSED`; температура sda ~33 °C, sdb ~31 °C.
- Сеть: `enp9s0` 192.168.0.28/24, шлюз 192.168.0.1; снаружи (до установки)
  слушал только SSH:22.
- Установлено для задачи: Docker 29.1.3 (docker.io), Compose v2.40.3, Go 1.26.8,
  make, smartmontools, lm-sensors, Netdata v2.13.0, Caddy 2.6.2.
- Docker daemon: json-file, `max-size=10m`, `max-file=3`, `live-restore=true`.
- UFW: вход по умолчанию запрещён; разрешены 22, 8080 и 19998 только из
  `192.168.0.0/24`. Существующий sshd не менялся.
- `igor` добавлен в группу `docker`; включён `NOPASSWD` для `sudo` по решению
  владельца (файл `/etc/sudoers.d/90-ocenka`) — пароль в репозиторий не попал.
- Права sudo-пароль были переданы владельцем в чате и использованы только для
  настройки; в Git/логи не записывались.

### Проект

- Развёрнут в `/opt/ocenka` из публичного репозитория
  `https://github.com/igor18076/ocenka_v2_zaebala` (ветка `main`).
- 12 контейнеров healthy: postgres, clickhouse, minio, rabbitmq, dex, control,
  core, market, valuation, intelligence, report, web.
- URL: <http://192.168.0.28:8080>; smoke 4/4, вход через Dex проверен
  (route-sweep 10/10, OIDC discovery 200).
- Сборка образов на сервере шла очень медленно из-за низкой скорости Docker
  Hub; образы шести сервисов и шести инфраструктурных контейнеров загружены с
  локальной машины (`docker save` → `scp` → `docker load`). Для повторных
  запусков добавлен флаг `OCENKA_SKIP_BUILD=1 make up` (миграции, seed,
  запуск и smoke выполняются, образы не пересобираются).
- `.env` на сервере — 600, создан bootstrap-ом со случайными секретами;
  `PUBLIC_BASE_URL`/`OIDC_*` указывают на `http://192.168.0.28:8080`.
- Dev-пользователи и пароль — в `/home/igor/ocenka-secrets.txt` на сервере.

### Мониторинг

- Netdata v2.13.0, слушает `127.0.0.1:19999`; наружу — только Caddy
  `http://192.168.0.28:19998` с basic auth (логин `admin`, пароль в
  `/home/igor/ocenka-secrets.txt`), UFW ограничивает доступ LAN.
- Retention Netdata: tier 0 — 2 ГиБ / 14 дней, tier 1 — 1 ГиБ / 90 дней,
  tier 2 — 1 ГиБ / 1 год; health log retention 5 дней.
- Docker-коллектор видит контейнеры; системные метрики CPU/RAM/диск/сеть/SMART —
  настраиваются/проверяются (см. docs/infrastructure/SERVER_INFRA.md).
- Уведомления: health alarms Netdata включены; канал syslog (`SEND_SYSLOG=YES`).

## ADS API импорт

Реализовано в Market Service (седьмой сервис не добавляется):

- `services/market/internal/ads`: клиент API, централизованный rate limiter,
  историческая/инкрементальная загрузка, проверка актуальности, нормализация,
  запись в PostgreSQL и проекция в ClickHouse.
- Миграция `services/market/migrations/postgres/0005_ads.sql`: объявления,
  версии, история цен, проверки актуальности, задания, интервалы, курсоры,
  журнал запросов, справочник параметров, rate limiter, состояние импорта.
- Endpoints: `GET /internal/v1/ads/overview`, `POST /internal/v1/ads/control`,
  `POST /internal/v1/ads/jobs`; Core проксирует как
  `/api/v1/market/ads/*`. Право `market.ads` (platform_admin + org_admin,
  licenseExempt; миграция control 0005).
- Админ-панель: вкладка «Импорт объявлений» в «Администрировании»
  (`apps/web/js/components/import-panel.jsx`).
- Ограничения API: `withphone=0` всегда; лимит 1000; минимальный интервал 5 с
  (по умолчанию 6 с); 429 увеличивает интервал (до 120 с); сетевые ошибки —
  ограниченные ретраи с нарастающей задержкой; 401/402/403/452/455 — пауза
  импорта и причина в панели/логах/метриках; TLS-проверка не отключается.
- Идентичность: `(source_id, avitoid)`; версия: месяц `time` (уникальность
  `(source_id, avitoid, version_month)`); повторная загрузка идемпотентна.
- Персональные поля (phone/person/contactname) не сохраняются.
- Тесты: `go test ./services/market/internal/ads` — нормализация, параметры,
  идентичность, время, аномалии.

### Факты тестирования (локально)

- `go build ./libs/... ./services/...` — успешно.
- `go test ./services/market/... ./services/core/... ./services/control/...` —
  успешно (после добавления `market.ads` в каталоги разрешений).
- contract-тесты market/core — успешно (новые endpoints описаны в OpenAPI).

### Что ещё не проверено на сервере (на момент записи)

- Применение миграции 0005 и запуск воркера ADS на сервере (деплой в процессе).
- Реальные запросы к ads-api.ru с сервера, поступление данных, отсутствие
  дублей при повторной загрузке.
- Настройка/проверка коллекторов Netdata (SMART, PostgreSQL, httpcheck,
  Prometheus), бэкапы и тест восстановления (ведёт server-ops).

## Следующие шаги

1. Задеплоить образы market/core/control с ADS-кодом на сервер, применить
   миграции, включить `ADS_ENABLED=true` в серверном `.env` (токен только там).
2. Проверить реальный импорт (инкремент + исторический за короткий период),
   отсутствие дублей, лимит интервала, 429/ошибки, паузу.
3. Бэкапы PostgreSQL/ClickHouse/MinIO + тест восстановления; systemd-таймер.
4. Завершить мониторинг (SMART/Postgres/httpcheck/Prometheus, алерты).
5. Далее: развитие поиска/карты/аналогов/оценки на реальных данных.
