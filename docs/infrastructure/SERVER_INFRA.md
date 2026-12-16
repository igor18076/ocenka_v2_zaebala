# Инфраструктура сервера Ocenka (SERVER_INFRA)

> Аудит и настройка выполнены 2026-12-16 (UTC). Все значения ниже — фактические
> результаты команд на сервере `serverjoski`; там, где значение может меняться,
> указано «на момент аудита». Пароли и токены в документ не включены.
>
> Связанные документы: [SERVER_BACKUP.md](../runbooks/SERVER_BACKUP.md) (бэкапы и
> восстановление), `docs/runbooks/MONITORING.md` (профиль Prometheus/Grafana для
> разработки), `docs/runbooks/BACKUP_RESTORE.md` (исторический backup/restore
> монолита).

## 1. Краткое резюме

- Хост: `serverjoski`, Ubuntu 26.04.1 LTS, ядро `7.0.0-48-generic`, часовой пояс
  `Etc/UTC` (NTP активен). Адрес в LAN: `192.168.0.28/24`.
- CPU: Intel Xeon E5-2680 v4, 14 ядер / 28 потоков; RAM 61 GiB; swap 8 GiB
  (`/swap.img`).
- Диск: SSD `sda` 476.9G (KINGSTON), LVM root 466G, занято 20G, свободно 427G
  (5%). Второй диск `sdb` 1.8T (ST2000VX008, NTFS) **не смонтирован и не
  использовался**; в `/etc/fstab` записи для него нет.
- Ocenka развёрнута в `/opt/ocenka` (ветка `main`, commit `ee4cfd1`); 12
  контейнеров Docker Compose, все `healthy`. ADS-импорт задеплоен и работает:
  в PostgreSQL `ocenka_market` 13 таблиц `ads_*`, в ClickHouse `market.*`
  ненулевые данные (`listings_history` 31 872 / `listings_current` 25 657 /
  `observation_registry` 33 845 в `row-counts.tsv` бэкапа 14:39 UTC;
  `market_aggregates` 2 736, `market_dimensions` 243).
- Web: <http://192.168.0.28:8080> (Caddy), слушает **только LAN IP**
  `192.168.0.28:8080` (`OCENKA_BIND_ADDR=192.168.0.28`; коммит `9bfacf4`).
  Проверено: `/healthz` → 200, OIDC discovery → 200, `/api/v1/me` без сессии
  → 401 (ожидаемо).
- Netdata 2.13.0: нативно, `127.0.0.1:19999`; с LAN — только через Caddy на
  <http://192.168.0.28:19998> с basic auth (`admin`; пароль —
  `/home/igor/ocenka-secrets.txt`, в документе не приводится).
- Бэкапы: `/opt/backups/ocenka`, `ocenka-backup.timer` (03:00 Europe/Moscow =
  00:00 UTC), 7 daily / 4 weekly. После ADS выполнены бэкапы 14:30 и 14:39 UTC
  (60M и 67M); восстановление PostgreSQL и ClickHouse с ADS-данными проверено,
  см. [SERVER_BACKUP.md](../runbooks/SERVER_BACKUP.md).
- Мониторинг ADS: 15 графиков `prometheus_ocenka_market.market_ads_*`
  (значения обновляются; `listings_total` растёт, `success_rate_24h` 100,
  `queue_pending` 0–6, `import_paused`=0, `queue_failed`=0). Добавлены и
  проверены health-алерты `ocenka_ads_import_paused` и
  `ocenka_ads_queue_failed` (§5.6).
- Алерты на момент последней проверки (14:44 UTC): **активных нет**
  (`normal` 317, `warning` 0, `critical` 0). WARNING по rollback-ratio
  `ocenka_report` разобран и устранён фиксом `9bfacf4` (§5.6); причина — read-only
  polling outbox, функционально безопасен, алерт был шумным.
- Ребут на момент подготовки этого документа не выполнялся; готовность к
  автозапуску проверена через `systemctl is-enabled`, restart-политики и
  `Persistent=true` таймеров (§7).

## 2. Аппаратура, ОС, сеть

### 2.1. ОС и ресурсы

| Параметр | Факт | Команда/источник |
|---|---|---|
| ОС | Ubuntu 26.04.1 LTS (Resolute Raccoon) | `/etc/os-release` |
| Ядро | Linux 7.0.0-48-generic x86_64 | `uname -a` |
| Время | `Etc/UTC`, NTP active, synchronized | `timedatectl` |
| CPU | Xeon E5-2680 v4, 28 logical CPUs, 1 socket, NUMA 0 | `lscpu` |
| RAM | 61 GiB total, 58 GiB available, used 3.5 GiB, buff/cache 8.7 GiB | `free -h` |
| Swap | 8.0 GiB `/swap.img`, использовано 0 | `swapon --show`, `free -h` |
| Root FS | `/dev/mapper/ubuntu--vg-ubuntu--lv` 466G, used 20G, avail 427G (5%) | `df -hT` |

Температура CPU (lm-sensors): package `+31.0°C`, ядра `+25…+27°C`
(`sensors`); в Netdata — `sensors.temperature_coretemp-isa-0000_temp1_Package_id_0_input`
≈ 31.2°C на момент аудита.

### 2.2. Диски и SMART

| Диск | Модель/размер | Разметка/монтирование | SMART | Температура | Примечание |
|---|---|---|---|---|---|
| `sda` | KINGSTON SKC400S, 476.9G | `sda1` vfat `/boot/efi`, `sda2` ext4 `/boot`, `sda3` LVM → `/` | PASSED | 33°C | Power_On_Hours 20637; Reallocated_Event_Count 0 |
| `sdb` | ST2000VX008-2DM1, 1.8T | `sdb1` NTFS, **не смонтирован** | PASSED | 32°C | Power_On_Hours ~1h; Reallocated 0, Current_Pending 0, Offline_Uncorrectable 0 |

Команды: `lsblk -o NAME,SIZE,FSTYPE,MOUNTPOINTS,MODEL`, `df -hT`,
`sudo smartctl -H /dev/sda`, `sudo smartctl -A /dev/sda` (аналогично для `sdb`).
Диск `sdb` в рамках работ не монтировался, не форматировался и в бэкапы не
входит.

### 2.3. Сеть, UFW, слушающие порты

- Интерфейс: `enp9s0`, `192.168.0.28/24`, default gateway `192.168.0.1`
  (DHCP); Docker-бриджи `172.18.0.0/16`, `172.19.0.0/16`, `172.20.0.0/16`,
  `172.21.0.0/16`, `docker0` DOWN.
- UFW: `active`; правила только для LAN `192.168.0.0/24`:
  `22/tcp`, `19998/tcp` (Caddy → Netdata), `8080/tcp` (Ocenka web).
- Фактические слушатели (на момент аудита, `sudo ss -ltnp`):
  - `127.0.0.1:19999` — Netdata; `127.0.0.1:2019` — Caddy admin;
  - `*:19998` — Caddy (basic auth, reverse proxy на Netdata);
  - `192.168.0.28:8080` — `docker-proxy` (ocenka-web), **только LAN IP**
    (`OCENKA_BIND_ADDR=192.168.0.28`); `0.0.0.0`/`[::]` для 8080 больше нет;
  - `127.0.0.1:8081–8086` — шесть прикладных сервисов; `127.0.0.1:5432`
    (Postgres), `8123/9001` (ClickHouse), `9100` (MinIO), `5672/15672`
    (RabbitMQ), `5556` (Dex), `22` (sshd).
- Проверка доступа (хост `192.168.0.12` в той же LAN и сам сервер):
  - `19998`: без пароля → 401; с `admin` + пароль из
    `/home/igor/ocenka-secrets.txt` → 200 (Netdata `v2.13.0`); снаружи LAN не
    проверялось.
  - `19999`: прямой запрос на `192.168.0.28:19999` → connection refused;
    `Test-NetConnection 192.168.0.28 -Port 19999` → `False`; порт слушает
    только loopback.
  - `8080`: доступен из LAN; `19998` доступен из LAN.

> **Docker/UFW (обновлено после `9bfacf4`).** Раньше web публиковался на
> `0.0.0.0`/`[::]`, и Docker DNAT/`DOCKER`-цепочка принимала трафик к
> `172.18.0.9:8080` в обход INPUT-правил UFW (`DOCKER-USER` пуст). Теперь
> `OCENKA_BIND_ADDR=192.168.0.28`: `docker-proxy` слушает только
> `192.168.0.28:8080`, nftables DNAT — только для `ip daddr 192.168.0.28`,
> UFW по-прежнему разрешает 8080/tcp только из `192.168.0.0/24`. Внешняя
> доступность из-за пределов LAN не проверялась, но на других интерфейсах
> порт больше не слушается. **Не сбрасывать `OCENKA_BIND_ADDR` в `0.0.0.0`**
> (значение по умолчанию в `.env.example`); для defense-in-depth желательно
> также правило в `DOCKER-USER`. Netdata (19999 loopback, 19998 Caddy) от
> этого не страдает.

## 3. Пакеты и версии

| Компонент | Версия | Пакет/источник |
|---|---|---|
| Docker Engine | 29.1.3 | `docker.io 29.1.3-0ubuntu4.1`; server 29.1.3, overlayfs, cgroup systemd, live-restore=true |
| Docker Compose | 2.40.3 | `docker-compose-v2 2.40.3+ds1-0ubuntu1` |
| Go | 1.26.8 | `golang-go 2:1.26~1` |
| make | 4.4.1 | `make 4.4.1-3` |
| smartmontools | 7.5 | `smartmontools 7.5-2` |
| lm-sensors | 3.6.2 | `lm-sensors 1:3.6.2-2build1` |
| Netdata | 2.13.0 | `netdata 2.13.0` (native, `binpkg-deb`) |
| Caddy | 2.6.2 | `caddy 2.6.2-14` |
| curl | 8.18.0 | `curl 8.18.0-1ubuntu2.8` |
| jq | 1.8.1 | `jq 1.8.1-4ubuntu2.2` |
| UFW | 0.36.2 | `ufw 0.36.2-9build1` |

## 4. Docker и развёрнутый стек

`/etc/docker/daemon.json`:

```json
{
  "log-driver": "json-file",
  "log-opts": { "max-size": "10m", "max-file": "3" },
  "live-restore": true
}
```

`docker info`: `server=29.1.3`, `driver=overlayfs`, `cgroup=systemd`,
`live_restore=true`, `logging=json-file`, `root=/var/lib/docker`.
Все 12 контейнеров имеют `restart=unless-stopped`.

| Контейнер | Сервис | Образ | Порт(ы) | Состояние |
|---|---|---|---|---|
| `ocenka-web` | web (Caddy) | `caddy:2.8-alpine` | `192.168.0.28:8080->8080` | healthy |
| `ocenka-core` | core | `ocenka/core:local` | `127.0.0.1:8081` | healthy |
| `ocenka-control` | control | `ocenka/control:local` | `127.0.0.1:8082` | healthy |
| `ocenka-market` | market | `ocenka/market:local` | `127.0.0.1:8083` | healthy |
| `ocenka-valuation` | valuation | `ocenka/valuation:local` | `127.0.0.1:8084` | healthy |
| `ocenka-intelligence` | intelligence | `ocenka/intelligence:local` | `127.0.0.1:8085` | healthy |
| `ocenka-report` | report | `ocenka/report:local` | `127.0.0.1:8086` | healthy |
| `ocenka-postgres` | postgres | `postgis/postgis:16-3.4` | `127.0.0.1:5432` | healthy |
| `ocenka-clickhouse` | clickhouse | `clickhouse/clickhouse-server:24.8-alpine` | `127.0.0.1:8123`, `9001` | healthy |
| `ocenka-minio` | minio | `bitnamilegacy/minio:latest` | `127.0.0.1:9100` | healthy |
| `ocenka-rabbitmq` | rabbitmq | `rabbitmq:3.13-management-alpine` | `127.0.0.1:5672`, `15672` | healthy |
| `ocenka-dex` | dex | `ghcr.io/dexidp/dex:v2.41.1` | `127.0.0.1:5556` | healthy |

Проверенные URL и ответы:

| URL | Ожидание | Факт |
|---|---|---|
| `http://192.168.0.28:8080/healthz` | 200 | 200, `text/plain` |
| `http://192.168.0.28:8080/dex/.well-known/openid-configuration` | 200 | 200, JSON |
| `http://192.168.0.28:8080/api/v1/me` | 401 (без сессии) | 401, JSON |
| `http://192.168.0.28:19998/` | 401 без basic auth | 401 |
| `http://192.168.0.28:19998/api/v1/info` с `admin` | 200 | 200, `v2.13.0` |

`make smoke` и E2E в рамках этой задачи не перезапускались; проверены
healthz/OIDC/`/api/v1/me`, статусы и healthcheck всех контейнеров.
`docker compose logs --tail=2 core` работает (JSON-логи приложения).

ADS-импорт (коммиты `49cc2a1`, `0c593bb`, `9e8de28`, `ee4cfd1`): в
`ocenka_market` 13 таблиц `ads_*`; в ClickHouse `market` — ADS-строки
(`source_code LIKE 'ads:%'`), агрегаты/измерения заполняются. Воркер ADS
работает, `market /metrics` отдаёт `market_ads_*` (см. §5.4). Числа на
момент проверки: `ads_listings` 27 918, `ads_versions` 24 906,
`ads_actual_checks` 3 015, `ads_price_history` 25 147,
`ads_import_intervals` 153, `ads_import_jobs` 12, `ads_api_requests` 121
(в бэкапе 14:39 UTC; production продолжает расти).

## 5. Мониторинг (Netdata + Caddy)

### 5.1. Доступ и хранение

- Netdata 2.13.0 нативно; `/etc/netdata/netdata.conf`: `[web] bind to =
  127.0.0.1:19999`, `allow connections/dashboard/mcp from = localhost`.
- Caddy 2.6.2: `/etc/caddy/Caddyfile` **не изменялся**; существующий маршрут
  `:19998` с `basicauth /*` (логин `admin`) проксирует `127.0.0.1:19999`.
  Пароль — `/home/igor/ocenka-secrets.txt` (chmod 600), в документе не
  приводится. `caddy validate` → `Valid configuration`.
- Retention Netdata: tier 0 — 2 GiB / 14d, tier 1 — 1 GiB / 90d, tier 2 —
  1 GiB / 1y; `health log retention = 5d`.
- Health: `enabled` (по умолчанию yes; в логе `health enabled`); на 14:44 UTC
  — **317 normal / 0 warning / 0 critical**, активных алертов нет.

### 5.2. Коллекторы: что реально собирается

Проверка: `curl -sS http://127.0.0.1:19999/api/v1/charts` и
`/api/v1/data?chart=...&after=-180&points=...`.

| Область | Коллектор / chart | Подтверждение |
|---|---|---|
| CPU | `system.cpu` (utilization), `system.load`, `cpu.core_throttling`, `cpu.cpufreq`; `system.uptime` | chart присутствуют; `system.cpu` обновляется |
| Температура CPU | `sensors.temperature_coretemp-isa-0000_temp1_Package_id_0_input` (debugfs/sensors) | ≈31.2°C; `sensors` показывает package 31°C, ядра 25–27°C |
| RAM / swap | `system.ram`, `mem.swap`, `mem.swapio`, `mem.available`, `mem.reclaiming` | Netdata: free ≈50.4 GiB, used ≈3.1 GiB, cached ≈7.9 GiB; `free -h`: total 61Gi, used 3.5Gi, free 51Gi, buff/cache 8.7Gi, available 58Gi; swap free 8192 MiB, used 0 |
| Диски: место | `disk_space./` (+ `/boot`, `/run`, `/tmp`) | avail ≈426–428 GiB, used ≈19.5–20 GiB (на 14:44 UTC), reserved ≈20 GiB |
| Диски: скорость/IOPS | `disk.sda` (KiB/s), `disk_ops.sda` (ops/s), `disk_iotime.sda`, `disk_await.sda`, `disk_avgsz.sda`, `disk_busy.sda`; аналогично `sdb` и `dm-0` | chart присутствуют; `sda` reads/writes обновляются |
| SMART / температура / статус | go.d `smartctl`: `smartctl.device_sda_type_sat_smart_status`, `..._temperature`, `..._power_on_time`, атрибуты; то же для `sdb` | sda: passed=1, 33°C; sdb: passed=1, 32°C; 92 chart smartctl; отдельный `smartctl.conf` не потребовался — stock-job `smartctl` работает |
| Сеть | `net.enp9s0` (received/sent), `net_*` по docker-бриджам/veth, `net_packets.*`, `net_errors.*`, `net_drops.*` | chart присутствуют, обновляются |
| Docker: контейнеры | go.d `docker`, job `local`: `docker_local.containers_state`, `healthy_containers`, `images_count`, `images_size`, `container_<name>_state`, `container_<name>_health_status` | 12 контейнеров; state/health обновляются; labels: `container_name`, `image`, `_collect_job` |
| Docker: ресурсы | cgroups: `cgroup_ocenka-<service>.cpu`, `.mem`, `.io`, `.net_*`, pressure | 12 контейнеров, 30 docker-chart + cgroup-chart |
| Docker: рестарты | **нет в stock go.d/docker**; добавлен supplemental StatsD-таймер (см. §5.3) | `ocenka_docker.restarts.*` → 13 gauge-чартов; значения 0; `docker inspect` RestartCount=0 у всех 12 |
| systemd | go.d `systemdunits`, job `service-units` (192 chart): `systemdunits_service-units.unit_<unit>_service_state`; `logind`; функции `systemd-list-units`, `systemd-services` | есть chart для `caddy`, `docker`, `netdata`, `ocenka-backup`, `ocenka-docker-restarts` |
| Логи systemd | плагин `systemd-journal.plugin` (процесс запущен; функция `systemd-journal` в `/api/v3/functions`) | см. §5.5 |
| HTTP-проверки | go.d `httpcheck`, job'ы `ocenka_*` | 4 job × 6 chart; success=1 у всех; см. §5.4 |
| PostgreSQL | go.d `postgres`, job `ocenka_postgres` | 128 chart; 7 БД, connections, размеры БД; см. §5.4 |
| Prometheus `/metrics` | go.d `prometheus`, 6 явных job'ов + авто `caddy_local` | HTTP/доменные метрики; ADS: 15 графиков `prometheus_ocenka_market.market_ads_*`; см. §5.4 |
| ADS-импорт | `market /metrics` → job `ocenka_market` | `market_ads_listings_total` растёт (19 078 → 24 946 в Netdata; raw 25 939), `market_ads_success_rate_24h`=100, `market_ads_queue_pending` 0–6, `import_paused`=0, `queue_failed`=0; 15 chart; обновляются каждые 10 с |
| Caddy | авто-обнаружение `prometheus_caddy_local` (net_listeners, профиль `process_runtime`) | chart `prometheus_caddy_local.*` обновляются |

> В Netdata знак «write/sent» отрицательный **по дизайну** (bipolar-графики:
> read/received положительные, write/sent отрицательные). Это не ошибка
> сбора; при экспорте в Prometheus это описано в
> [Netdata docs](https://learn.netdata.cloud/docs/exporting-metrics/prometheus#negative-values-in-exported-metrics).
> Например, `disk.sda`: reads ≈0, writes ≈−259 KiB/s; `net.enp9s0`:
> received ≈4.4 kbit/s, sent ≈−8.3 kbit/s — знаки соответствуют конвенции.

Специально **отключено** Docker service discovery: `/etc/netdata/go.d/sd/docker.conf`
содержит `disabled: yes`. Причина: stock-правила создавали
`docker_ocenka-postgres` и `docker_ocenka-rabbitmq` с дефолтными
`netdata:postgres`/`netdata` и падали с ошибками аутентификации/портов.
Net_listeners discovery оставлен (находит Caddy и chrony); явные job'ы —
в `go.d/postgres.conf`, `go.d/prometheus.conf`, `go.d/httpcheck.conf`.
После изменения конфигурации Netdata перезапускался.

### 5.3. Docker restart counters (дополнение к stock-коллектору)

Stock-коллектор `docker` не отдаёт `RestartCount`. Для закрытия требования
«Docker: рестарты» добавлены:

- `scripts/server/netdata-docker-restarts.sh` (на сервере:
  `/opt/ocenka/scripts/server/netdata-docker-restarts.sh`);
- systemd `ocenka-docker-restarts.service` + `.timer` (`OnCalendar=*:*:00`,
  каждую минуту);
- скрипт читает `RestartCount` всех контейнеров проекта `ocenka` и отправляет
  gauge в Netdata StatsD `127.0.0.1:8125`: `ocenka.docker.restarts.<container>`
  и `ocenka.docker.restarts_total`.

Факт: 13 частных gauge-chart (`statsd_ocenka.docker.restarts.*_gauge`),
значения 0; `docker inspect` подтверждает RestartCount=0 у всех 12
контейнеров. Это supplemental metric; штатные алерты `docker_container_down`
и `docker_container_unhealthy` (stock, по labels `container_name`) также
активны.

### 5.4. HTTP-проверки, PostgreSQL, Prometheus

**HTTP-проверки** (`/etc/netdata/go.d/httpcheck.conf`, 0644 root:root):

| Job | URL | Ожидаемый статус | Факт (success/статус) | response_time |
|---|---|---|---|---|
| `ocenka_web_healthz` | `http://192.168.0.28:8080/healthz` | 200 | success=1 | ≈0.33–1.0 ms |
| `ocenka_oidc_discovery` | `http://192.168.0.28:8080/dex/.well-known/openid-configuration` | 200 | success=1 | ≈1.8 ms |
| `ocenka_api_me` | `http://192.168.0.28:8080/api/v1/me` | **401** (норма без сессии) | success=1 | ≈1.4 ms |
| `ocenka_netdata_local` | `http://127.0.0.1:19999/api/v1/info` | 200 | success=1 | ≈7 ms |

`/api/v1/me` намеренно принимает 401 как здоровый результат; иные коды дадут
`bad_status`.

**PostgreSQL** (`/etc/netdata/go.d/postgres.conf`, 0640 root:netdata):

- Создана роль `netdata_monitor`: `LOGIN`, **не** superuser, member of
  `pg_monitor` (`rolsuper=f`, `rolcanlogin=t`, `pg_has_role(...)=t`).
  Пароль сгенерирован (`openssl rand -hex 24`); открытый пароль хранится
  только в DSN этого файла (в документе и логах отсутствует; хеш роли
  попадает в `pg_dumpall` при бэкапе).
- Job `ocenka_postgres`, DSN на `127.0.0.1:5432`, `sslmode=disable`,
  `collect_databases_matching: '*'`, `max_db_tables: 50`, `max_db_indexes: 250`,
  `update_every: 10`.
- Факт: 128 chart; `databases_count=7` (6 прикладных + `postgres`).
  Размеры БД на 14:44 UTC: `ocenka_market` **233 MB** (ADS), `ocenka_core`
  9.3 MB, `ocenka_control` 9.0 MB, `ocenka_intelligence` 8.1 MB,
  `ocenka_report` 7.9 MB, `ocenka_valuation` 8.0 MB. Также собираются
  connections, checkpoints, buffers, WAL, locks, deadlocks, cache hit ratio,
  время запросов и т.д.

**Prometheus-метрики** (`/etc/netdata/go.d/prometheus.conf`, 0644 root:root):
явные job'ы для всех шести сервисов (`127.0.0.1:8081–8086/metrics`,
`update_every: 10`). Chart'ов на момент аудита: core 87, control 48, market 50,
valuation 42, intelligence 13, report 26 (включая runtime-метрики; плюс
авто-обнаруженный `caddy_local`). HTTP-метрики прикладного API:

| Сервис | `http_requests_total` + `http_request_duration_seconds` | Примечание |
|---|---|---|
| core (8081) | да, `http_requests_total{method,route,status}` + histogram | generic middleware |
| control (8082) | да, `http_requests_total{method,route,status}` + histogram | generic middleware |
| intelligence (8085) | да, `intelligence_http_requests_total`, `intelligence_http_request_duration_seconds` | префикс сервиса |
| report (8086) | да, `report_http_requests_total`, `report_http_request_duration_seconds` | префикс сервиса |
| market (8083) | **нет** generic HTTP-метрик; есть `market_*`, **`market_ads_*`** (15 метрик: листинги, очередь, paused, success rate, история, API latency/requests), Go runtime, `promhttp_*` | метрики ADS уже собираются job'ом `ocenka_market`; новые метрики подхватываются автоматически |
| valuation (8084) | **нет** generic HTTP-метрик; только Go runtime/process/promhttp | при необходимости добавить middleware в сервис |

**ADS-метрики в Netdata** (job `ocenka_market`, `update_every: 10`). 15
графиков `prometheus_ocenka_market.market_ads_*`:

- `market_ads_listings_total` — 19 078 → 23 109 → 24 946 в Netdata
  (14:28 → 14:43 UTC); raw `/metrics` на 14:44 — 25 939; обновляется.
- `market_ads_listings_new_total`, `market_ads_listings_updated_total`,
  `market_ads_listings_skipped_total` — счётчики ADS.
- `market_ads_import_paused` — 0 (активен); `market_ads_queue_failed` — 0;
  `market_ads_queue_pending` — 0–6 (колеблется, живой импорт).
- `market_ads_success_rate_24h` — 100%; `market_ads_history_progress_percent`
  — 71–100% (прогресс исторической задачи; колеблется при перезапусках
  импорта); `market_ads_last_success_timestamp_seconds` — свежий;
  `market_ads_rate_limit_interval_seconds` — 6.
- `market_ads_api_requests_total{method="listings",outcome="ok"}` и
  `market_ads_api_request_duration_seconds{method="listings"}` (histogram) —
  запросы/задержки к ADS API.
- `market_ads_import_paused`/`queue_failed` — основа health-алертов (§5.6).

Отдельного счётчика `http_request_errors_total` в текущей ревизии нет; доля
ошибок выводится из `status`-label там, где есть `http_requests_total`.
Prometheus/Grafana (compose-профиль `compose.monitoring.yaml`) **не
запускались**: для single-host достаточно Netdata; отдельный Prometheus не
требуется.

### 5.5. Логи и journald

- `/etc/systemd/journald.conf.d/ocenka.conf` (0644 root:root):
  `SystemMaxUse=500M`, `SystemMaxFileSize=50M`, `MaxRetentionSec=14day`.
  `systemctl restart systemd-journald` выполнен; `journald` active.
  `systemd-analyze cat-config systemd/journald.conf` подтверждает параметры;
  `journalctl --disk-usage` — 16M (на момент аудита).
- Netdata Logs: плагин `systemd-journal.plugin` запущен, функция
  `systemd-journal` присутствует в `/api/v3/functions`. Прямой вызов
  `/api/v3/function?function=systemd-journal` с localhost возвращает
  **HTTP 412** «You need to be authenticated via Netdata Cloud Single-Sign-On
  (SSO)»: функция помечена как `sensitive-data` и требует входа в Netdata
  Cloud. Netdata Cloud не настраивался (нет внешних кредов), поэтому
  локальный просмотр логов через Netdata Logs UI без SSO недоступен.
  Системные логи смотрятся через `journalctl` (включая namespace `netdata`:
  `sudo journalctl --namespace=netdata`). Это ограничение зафиксировано, а не
  обойдено.
- Логи контейнеров: Docker logging driver **остался `json-file`**
  (10m × 3 на контейнер). Проверено: `docker compose logs --tail=2 core`
  показывает структурированные JSON-логи приложения.
  - Оценка перехода на `journald`: в тесте на Docker 29.1.3 одноразовый
    контейнер с `--log-driver journald` отправлял строку в journal, и
    `docker logs` её прочитал (т.е. в этой версии `docker logs` не сломался).
    Однако глобальное переключение требует правки `daemon.json`, перезапуска
    Docker и пересоздания контейнеров; `docker compose logs` под journald
    отдельно не проверялся. Netdata Logs всё равно требует SSO, а `json-file`
    даёт предсказуемый лимит 30 MB на контейнер и работает с
    `docker compose logs`. Решение: **не переключать**; логи приложения —
    `docker compose logs -f <service>`, системные — journald/`journalctl`.
- Для алертов Netdata включён syslog (`local6`, реальные алерты попадают в
  namespace `netdata`: `journalctl --namespace=netdata`), см. §5.6.

### 5.6. Health-алерты и уведомления

- `/etc/netdata/health_alarm_notify.conf`: все внешние каналы `SEND_*`
  отключены (`NO`); включены только `SEND_SYSLOG="YES"` и
  `SEND_CUSTOM="YES"` (`DEFAULT_RECIPIENT_SYSLOG="netdata"`,
  `DEFAULT_RECIPIENT_CUSTOM="file"`). Исходный конфиг сохранён в
  `/var/backups/ocenka-monitoring/health_alarm_notify.conf.before-20261216`.
- `custom_sender()` переопределён в конце конфига: пишет строку в
  `/var/backups/ocenka-alerts/alerts.log` (каталог `root:netdata 0770`, файл
  `root:netdata 0660` — health-уведомления выполняются от пользователя
  `netdata`; ротация файла при >5 MiB в `alerts.log.1`). Содержимое — только
  имя/статус алерта, chart, значения и info; секретов нет.
- Проверка каналов: `sudo /usr/libexec/netdata/plugins.d/alarm-notify.sh test`
  → WARNING/CRITICAL/CLEAR, `exit=0`, 3 строки в файле и 3 сообщения в
  syslog (при ручном запуске от root — в основном journal).
- Сквозные проверки health-движка (временные алерты удалены, Netdata
  перезапущен; изменения `health.d` подхватываются только после рестарта):
  - ранее `ocenka_selftest_warning` на `system.load` — WARNING, доставка в
    `/var/backups/ocenka-alerts/alerts.log` и syslog
    (`journalctl --namespace=netdata`);
  - ADS: `ocenka_ads_selftest_direct` (`calc: $market_ads_import_paused + 1`) и
    `ocenka_ads_selftest_lookup` (`lookup: max -20s unaligned of
    market_ads_import_paused`) на chart ID `prometheus_ocenka_market.market_ads_import_paused`
    поднялись в WARNING; доставка подтверждена: записи в `alerts.log`
    (14:37:14/14:37:24 UTC) и syslog (`netdata WARNING ... market_ads_import_paused
    1 status` / `0 status`).
- **ADS health-алерты** (`/etc/netdata/health.d/ocenka-ads.conf`, 0644):

  | Алерт | Chart ID (`on:`) | Условие | every / delay | Получатель |
  |---|---|---|---|---|
  | `ocenka_ads_import_paused` | `prometheus_ocenka_market.market_ads_import_paused` | `calc: $market_ads_import_paused`; `warn: $this > 0` | 10s / up 30s, down 1m | `sysadmin` → syslog + custom file |
  | `ocenka_ads_queue_failed` | `prometheus_ocenka_market.market_ads_queue_failed` | `calc: $market_ads_queue_failed`; `warn: $this > 0` | 10s / up 30s, down 2m | `sysadmin` → syslog + custom file |

  Фактические значения на 14:44 UTC: `market_ads_import_paused=0`,
  `market_ads_queue_failed=0`; оба алерта загружены и в `/api/v1/alarm_log`
  имеют `CLEAR` (14:38:12 UTC), активных нет. Для **chartengine-графиков**
  Prometheus `on:` обязан быть **chart ID** (`prometheus_ocenka_market.*`);
  вариант с context (`prometheus.ocenka_market.*`) не привязывается —
  проверено: self-test с context не появился в `/api/v1/alarms`, с chart ID —
  сработал. Это важно при добавлении новых ADS-алертов.
- **WARNING `postgres_db_transactions_rollback_ratio` — разобран и устранён.**
  - До фикса (14:16 UTC): `ocenka_report` — `xact_commit=2941`,
    `xact_rollback=2782` (~48.6%); в `pg_stat_activity` — idle-сессия с query
    `ROLLBACK`; в логах report ошибок нет, контейнер healthy; алерт
    `WARNING` ~49.5% (stock-порог >2%).
  - **Причина:** `OutboxRelay.run` (`services/report/app/events.py:345-391`,
    poll `outbox_poll_seconds=0.5` в `config.py:92`) каждые 0.5 с вызывает
    `SqlRepository.pending_events()` (`repository.py:341-358` до фикса),
    который открывал read-only SQLAlchemy-сессию, делал SELECT и возвращался
    без commit. При закрытии сессии SQLAlchemy откатывал транзакцию, и
    PostgreSQL учитывал это как `xact_rollback` (~2/с). Outbox пуст
    (`outbox` 0 строк, `n_tup_ins=0`), т.е. это был чистый read-only polling,
    а не ошибки приложения. Аналогично `message_seen()` (`repository.py:385-389`
    до фикса) — для consumer.
  - **Оценка:** функционально безопасно (read-only, без потери данных, блокировок
    и дедлоков; deadlocks 0), но stock-порог 2% для такого polling-профиля
    слишком строгий, алерт был шумным.
  - **Исправление (коммит `9bfacf4`, применено ведущим):** в
    `repository.py` добавлен `session.commit()` после read-only SELECT —
    сейчас `repository.py:364` (`pending_events`) и `repository.py:397`
    (`message_seen`). Report перезапущен 14:32:33 UTC; `xact_rollback`
    остановился (4758 → 4761, единичные), `xact_commit` растёт; значение
    алерта упало 49.5% → 0.2%, 14:38:12 UTC — `CLEAR`; активных алертов нет.
    Текущий `xact_rollback` — накопленный исторический счётчик, его
    соотношение с `xact_commit` не отражает текущую скорость.
  - На будущее: семантически более чистый вариант — отдельное read-only
    autocommit-соединение для polling; текущий `session.commit()` для
    read-only запроса приемлем и решает проблему. Порог stock-алерта менять
    не потребовалось; алерт оставлен как индикатор регрессии.
- `alarm-notify.sh test` и реальный алерт пишут в разные journal namespace:
  ручной запуск от root — в основной journal; алерты, отправленные сервисом
  Netdata, — в `journalctl --namespace=netdata`. Поиск:
  `sudo journalctl --namespace=netdata --since '1 hour ago' | grep -E 'ALERT|netdata (WARNING|CRITICAL|CLEAR)'`.
  CLEAR-уведомление при переходе, вызванном перезапуском Netdata
  (`old_status=UNINITIALIZED`), stock-скриптом не отправляется
  (`clear_alarm_always` по умолчанию NO); штатный переход WARNING→CLEAR
  уведомляется, что подтверждено `alarm-notify.sh test`.

## 6. Бэкапы (кратко)

- Скрипт: `scripts/server/backup.sh` (на сервере
  `/opt/ocenka/scripts/server/backup.sh`, 0755); systemd:
  `ocenka-backup.service` + `ocenka-backup.timer` (enabled).
- Расписание: `OnCalendar=*-*-* 03:00:00 Europe/Moscow`; сервер в UTC, это
  `00:00 UTC`; `Persistent=true`. Следующий запуск на момент аудита:
  `2026-12-17 00:00 UTC` (03:00 MSK).
- Хранение: `/opt/backups/ocenka/{daily,weekly}/<UTC timestamp>/`,
  `root:root 0700`, файлы `0600`; 7 daily и 4 weekly (weekly — по воскресеньям).
- Бэкапы после ADS: `20261216T143054Z` (60M, 24 с) и последний
  `20261216T143919Z` (67M, 26 с, commit `ee4cfd1`); `SHA256SUMS` проверен.
  В последнем: PostgreSQL 37 820 908 B gz (6 БД, 14 ролей, 97 таблиц),
  ClickHouse Native — history 27 151 724 B / current 1 602 470 B /
  observation 2 208 777 B / aggregates 301 137 B / dimensions 35 304 B,
  MinIO 19 246 B (170 записей), `secrets/env` 5 395 B (ADS-креды и
  `OCENKA_BIND_ADDR`). `daily` — 3, `weekly` — 0 (первый weekly — 2026-12-20
  00:00 UTC), `/opt/backups/ocenka` — 126M. `ingest_staging` исключён.
- Восстановление проверено: PostgreSQL — 97 таблиц / 96 точных row-count +
  `spatial_ref_sys` (PostGIS, 8 500), 14 ролей, 17–18 с; ClickHouse — 5
  непустых таблиц (restored physical=FINAL: 24 906 / 27 870 / 24 906 / 2 736 /
  243); MinIO — только целостность архива. Детали, нюансы `ReplacingMergeTree`
  и ограничения — [SERVER_BACKUP.md](../runbooks/SERVER_BACKUP.md).

## 7. Автозапуск после перезагрузки

Ребут на момент подготовки документа **не выполнялся** (ведущий планирует
проверку в ближайшее время). Факты готовности:

| Юнит/свойство | Статус |
|---|---|
| `docker` | `enabled`; `docker.socket` enabled; `containerd` enabled |
| `netdata` | `enabled` |
| `caddy` | `enabled` |
| `ufw` | `enabled` (правила 22/19998/8080 from LAN) |
| `smartmontools` | `enabled` |
| `ocenka-backup.timer` | `enabled`; next run 2026-12-17 00:00 UTC; `Persistent=true` |
| `ocenka-docker-restarts.timer` | `enabled`; срабатывает каждую минуту |
| Docker restart policy | у всех 12 контейнеров `unless-stopped` |
| Netdata/Caddy | оба `enabled`; bind/маршруты сохранены в конфигах |
| systemd-journald | active; drop-in применён |

Порядок запуска: Docker/Compose поднимает контейнеры с `unless-stopped`;
Netdata и Caddy стартуют как systemd-сервисы; таймеры — `timers.target`.

## 8. Ограничения и риски

1. **Нет off-host копии бэкапов.** `/opt/backups/ocenka` лежит на том же SSD
   (`/`); потеря сервера/диска уничтожит и данные, и бэкапы. Нужна
   репликация в внешнее хранилище и шифрование; внешних ресурсов сейчас нет.
2. **Секреты в бэкапах.** `secrets/env` (включая `ADS_API_TOKEN`,
   `ADS_API_USER`, `ADS_API_BASE_URL`, `OCENKA_BIND_ADDR`),
   `secrets/dex-config.generated.yaml`, `pg_dumpall` (хеши паролей ролей) и
   MinIO-архив (`.minio.sys`, `.root_user`, `.root_password`) требуют режима
   root-only и защищённого off-host хранения; не коммитить и не пересылать в
   открытом виде.
3. **Docker-published 8080 / UFW — риск снижен.** После `9bfacf4`
   `OCENKA_BIND_ADDR=192.168.0.28`: web слушает только `192.168.0.28:8080`,
   DNAT — только на этот IP; UFW разрешает 8080 из LAN. Не сбрасывать
   `OCENKA_BIND_ADDR` в `0.0.0.0` (дефолт `.env.example`); `DOCKER-USER` пуст
   — для defense-in-depth желательно добавить правило. Внешняя доступность
   из-за пределов LAN не проверялась.
4. **HTTP без TLS.** Web (8080) и Netdata (19998) работают по HTTP; basic auth
   Netdata передаётся в LAN открытым текстом. Рекомендуется TLS (Caddy
   `tls internal`/сертификат) или доступ только через SSH-туннель/VPN.
5. **Netdata Logs требует Netdata Cloud SSO.** Локальный `systemd-journal`
   function возвращает 412; логи смотреть через `journalctl`. Docker-логи не
   попадают в Netdata (используется `json-file`); переключение на journald
   отложено (см. §5.5).
6. **Rollback WARNING `ocenka_report` — устранён.** Причина и фикс `9bfacf4`
   описаны в §5.6; активных алертов нет (317 normal / 0 warning / 0 critical
   на 14:44 UTC). Для будущих регрессий алерт оставлен; stock-порог 2% не
   менялся. Если появятся другие read-only polling-паттерны, использовать
   autocommit/read-only соединение, а не `session.commit()` после SELECT.
7. **`sdb` 1.8T NTFS не смонтирован.** Данные на нём (если есть) не
   используются и не бэкапятся; в `/etc/fstab` отсутствует. Решение о
   монтировании/использовании — отдельная задача; в этих работах диск не
   трогали.
8. **RPO до 24 часов.** Бэкап раз в сутки; WAL/непрерывная репликация не
   настроены. Для критичных данных нужен более частый RPO/реплика.
9. **Проверка восстановления:** PostgreSQL — полный тест на временном
   контейнере с ADS-данными (97 таблиц, все row counts); ClickHouse —
   восстановление пяти непустых таблиц в тестовую БД (без полного кластера и
   замера RTO); MinIO — только целостность архива, полное восстановление не
   проверялось. См. [SERVER_BACKUP.md](../runbooks/SERVER_BACKUP.md).
10. **Мониторинговые конфиги не входят в бэкап.** `/etc/netdata/go.d/*`,
    `/etc/netdata/health.d/ocenka-ads.conf`, `/etc/caddy/Caddyfile`, systemd
    units не копируются скриптом (копируются только `.env` и Dex config); при
    восстановлении их нужно восстанавливать из репозитория/документации.
    Стоит добавить в бэкап или IaC.
11. **ADS: покрытие алертами.** Настроены только `import_paused > 0` и
    `queue_failed > 0`. Нет алертов на `market_ads_success_rate_24h < 90`,
    устаревание `market_ads_last_success_timestamp_seconds`, рост
    `market_ads_queue_pending` и падение `history_progress_percent`; при
    необходимости добавить (по chart ID, см. §5.6).
12. **Метрики market/valuation.** У market есть ADS- и доменные метрики, но
    нет generic HTTP-метрик; у valuation — только runtime. При необходимости
    добавить middleware.
13. **ClickHouse-бэкап не атомарен между таблицами** (последовательное
    чтение при активном ADS-импорте); PG-дамп консистентен. `row-counts.tsv`
    хранит физический count до дампа (для `ReplacingMergeTree` не равен
    `FINAL`); для сверки использовать `FINAL`. См. SERVER_BACKUP.
14. **SMART-алерты.** SMART-статус и температура собираются, но отдельные
    кастомные пороги/алерты на SMART не настраивались; доступны stock-алерты
    и дашборд. При росте критичности стоит добавить явные алерты на
    Reallocated/Pending/температуру.
15. **Netdata configs и health.d** изменяются вне репозитория; при обновлении
    Netdata/восстановлении сервера их нужно восстанавливать. Health.d changes
    требуют перезапуска Netdata.
16. **Ребут ещё не проверялся** (на момент документа); ведущий планирует
    тест. После reboot проверить контейнеры, Netdata, Caddy, таймеры,
    SMART-сбор и веб-порт (только `192.168.0.28:8080`).

## 9. Следующие шаги

1. Настроить TLS для web/Netdata (Caddy); сохранять
   `OCENKA_BIND_ADDR=192.168.0.28`, добавить defense-in-depth правило в
   `DOCKER-USER`; проверить доступ из внешней сети.
2. Настроить off-host репликацию `/opt/backups/ocenka` (шифрование,
   ротация, отдельные креды) и оповещение о неуспешном бэкапе/устаревании.
3. Report fix `9bfacf4` проверен: rollback остановился, алерт CLEAR. На
   будущее — предпочитать autocommit/read-only соединение для read-only
   polling; следить за `xact_rollback` после изменений в report.
4. ADS: добавить алерты на `market_ads_success_rate_24h < 90`, устаревание
   `last_success_timestamp`, рост `queue_pending`/`history_progress`; после
   завершения импорта проверить `market_aggregates`/`market_dimensions` и
   графики `market_ads_*`. При необходимости — HTTP-метрики в market/valuation.
5. Провести плановый reboot-тест (ведущий планирует) и проверить
   восстановление стека, Netdata, Caddy, таймеров, SMART-сбора, веб-порта
   (только `192.168.0.28:8080`) и ADS-импорта после перезагрузки.
6. Добавить в бэкап (или IaC) конфиги `/etc/netdata`, `/etc/caddy`,
   systemd units, `health.d/ocenka-ads.conf`; провести полный restore-drill
   MinIO/ClickHouse на отдельном стенде и зафиксировать RTO.
7. В `row-counts.tsv` добавить логический `FINAL`-счётчик для
   `ReplacingMergeTree`; проверить полный restore ClickHouse в отдельный
   кластер (сейчас проверены пять таблиц в тестовой БД) и MinIO end-to-end.
8. При необходимости — переключить Docker logging driver на journald в
   окне обслуживания (после проверки `docker compose logs` под journald) или
   настроить отдельный log-shipper; без Netdata Cloud SSO логи всё равно
   смотреть через `journalctl`/`docker compose logs`.

## 10. Быстрые команды проверки

```bash
# Доступ к Netdata через Caddy (пароль не печатать)
PW=$(sudo awk -F': ' '/^password:/{print $2; exit}' /home/igor/ocenka-secrets.txt)
curl -s -o /dev/null -w '%{http_code}\n' http://192.168.0.28:19998/
curl -s -u "admin:$PW" -o /dev/null -w '%{http_code}\n' http://192.168.0.28:19998/api/v1/info
ss -ltnp | grep -E ':19999|:19998|:8080'

# Коллекторы и алерты
curl -sS http://127.0.0.1:19999/api/v1/info | jq '{alarms, collectors: (.collectors|length)}'
curl -sS http://127.0.0.1:19999/api/v1/charts | jq -r '.charts|keys[]' | grep -E '^(docker_local|smartctl|postgres_ocenka_postgres|httpcheck_ocenka|prometheus_ocenka|systemdunits)'
curl -sS http://127.0.0.1:19999/api/v1/charts | jq -r '.charts|keys[]' | grep '^prometheus_ocenka_market\.market_ads_' | wc -l  # 15
curl -sS http://127.0.0.1:19999/api/v1/alarms | jq '.alarms'
sudo journalctl --namespace=netdata --since '1 hour ago' | grep -E 'ocenka_ads_|ALERT|netdata (WARNING|CRITICAL|CLEAR)'

# ADS: живые значения
curl -sS http://127.0.0.1:8083/metrics | grep -E '^market_ads_(import_paused|queue_failed|queue_pending|listings_total|success_rate_24h|history_progress_percent) '
curl -sS --get 'http://127.0.0.1:19999/api/v1/data' \
  --data-urlencode 'chart=prometheus_ocenka_market.market_ads_listings_total' \
  --data-urlencode 'after=-120' --data-urlencode 'points=4' --data-urlencode 'format=json' | jq '.data'

# Веб-порт должен слушать только LAN IP
ss -ltnp | grep ':8080'
nft list ruleset 2>/dev/null | grep -E '8080' | head -5

# Бэкапы и таймеры
systemctl list-timers --all --no-pager | grep -E 'ocenka|NEXT'
sudo journalctl -u ocenka-backup.service -n 50 --no-pager
find /opt/backups/ocenka -maxdepth 3 -type f -printf '%s %p\n' | sort -k2

# Логи
sudo journalctl --namespace=netdata --since '1 hour ago' | grep -E 'ALERT|netdata (WARNING|CRITICAL|CLEAR)'
cd /opt/ocenka && docker compose logs -f --tail=100 core
```
