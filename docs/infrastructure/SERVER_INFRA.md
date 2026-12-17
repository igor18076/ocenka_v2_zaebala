# Инфраструктура сервера Ocenka (SERVER_INFRA)

> Аудит и настройка выполнены 2026-12-16 (UTC); разделы о HDD, переносе
> PostgreSQL, бэкапах, disk-guard и полной выгрузке ADS обновлены 16:40 UTC
> после переезда PG на `/mnt/ocenka-data` и запуска backfill (~199,45 млн
> версий). Все значения ниже — фактические результаты команд на сервере
> `serverjoski`; там, где значение может меняться, указано «на момент аудита».
> Пароли и токены в документ не включены.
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
- Диски: SSD `sda` 476.9G (KINGSTON), LVM root 466G, занято 26G, свободно
  421G (6%). Второй диск `sdb` 1.8T (ST2000VX008) отформатирован в **ext4**,
  смонтирован в `/mnt/ocenka-data` (`rw,noatime`, fstab UUID
  `67c87210-ec4d-4a99-9ad5-c9e035370f4f`), занято 1,8G, свободно 1,7T (1%).
  На HDD перенесён PostgreSQL (`POSTGRES_DATA_DIR=/mnt/ocenka-data/postgres`,
  bind в контейнер); старый том `ocenka_pgdata` (608M, SSD) сохранён.
- Ocenka развёрнута в `/opt/ocenka` (ветка `main`, commit `3bde5de`); 12
  контейнеров Docker Compose, все `healthy`. ADS-импорт задеплоен; **идёт
  полная выгрузка через `startid`**: на 16:32 UTC категория 2, 157 страниц /
  157 000 строк из ожидаемых 199 450 000 (≈0,08%), ETA ~3–3,5 недели
  (подробно §5.8). PostgreSQL вырос: `ocenka_market` 1 123 MB, весь кластер
  ~1,7 GB на диске; ClickHouse `market` 2,4 GB (SSD). В PG 13 таблиц `ads_*`
  + `ads_backfill_scans`/`ads_version_extras`; в CH данные растут
  (`listings_history` 113 982 строки / 89,66 MiB на 16:15 UTC).
- Web: <http://192.168.0.28:8080> (Caddy) и с 18:05 UTC
  <https://192.168.0.28:8443> (Caddy `tls internal`, `default_sni
  192.168.0.28`, сертификат на IP; корневой CA — `/home/igor/ocenka-web-ca.crt`);
  слушает **только LAN IP** `192.168.0.28` (`OCENKA_BIND_ADDR=192.168.0.28`;
  коммит `9bfacf4`). HTTP 8080 сохранён для совместимости. Проверено:
  `/healthz` → 200 по HTTP и HTTPS, OIDC discovery → 200, `/api/v1/me` без
  сессии → 401 (ожидаемо).
- Вход по HTTPS: core выбирает `redirect_uri` по `X-Forwarded-Proto`
  (`OIDC_REDIRECT_URL_HTTPS=https://192.168.0.28:8443/api/v1/auth/callback`);
  Dex разрешает оба redirect URI (HTTP и HTTPS); `state`-cookie подписана,
  callback принимает только настроенные redirect. Полный вход проверен:
  HTTPS-старт → Dex (HTTP) → callback HTTPS → `/api/v1/me` 200, дашборд
  загружается; HTTP-вход по-прежнему работает (route-sweep 18/18).
- Netdata 2.13.0: нативно, `127.0.0.1:19999`; с LAN — только через Caddy на
  <http://192.168.0.28:19998> с basic auth (`admin`; пароль —
  `/home/igor/ocenka-secrets.txt`, в документе не приводится). С 18:00 UTC
  также доступен HTTPS: <https://192.168.0.28:19997> (Caddy `tls internal`,
  сертификат на IP 192.168.0.28, тот же basic auth; корневой CA —
  `/home/igor/ocenka-netdata-ca.crt`; HTTP 19998 сохранён для совместимости).
- Бэкапы: **tiered на HDD** `/mnt/ocenka-data/backups/ocenka`: daily core
  (PG без bulk ADS-данных + MinIO + секреты + конфиги + CH schema, 488K, 7
  daily) и weekly full PG (все данные + MinIO/секреты/конфиги + CH schema,
  133M, 2 weekly). `ocenka-backup.timer` — 03:00 MSK (00:00 UTC);
  `ocenka-backup-full.timer` — вс 04:00 MSK (01:00 UTC). RPO: операционные
  данные ≤24 ч, bulk ADS ≤7 дней (или повторный импорт), CH данные не
  бэкапятся (проекция). Восстановление core и full PostgreSQL проверено
  16:29–16:30 UTC; детали и ограничения — [SERVER_BACKUP.md](../runbooks/SERVER_BACKUP.md).
  Legacy `/opt/backups/ocenka` (219M, 4 daily старого формата с CH Native)
  сохранён и не обновляется.
- Мониторинг ADS: 15 графиков `prometheus_ocenka_market.market_ads_*`
  + 7 новых `market_ads_backfill_*` (`active`, `pages`, `rows_received`,
  `progress_percent`, `categories_done`, `categories_total`, `failed`);
  значения обновляются; на 17:35 UTC backfill active=1, pages=487,
  done=0/14, failed=0. Health-алерты `ocenka_ads_import_paused`,
  `ocenka_ads_queue_failed` (§5.6), `ocenka_ads_backfill_stalled`,
  `ocenka_ads_backfill_failed`, `ocenka_ads_backfill_inactive_incomplete`
  (§5.8).
- Добавлены и проверены storage-алерты (`/` и `/mnt/ocenka-data` 80/90%,
  SMART `sdb`, backup failed/stale — §5.7), heartbeat бэкапов и disk-guard:
  при >85% любого из `/` или `/mnt/ocenka-data` ADS ставится на паузу через
  внутренний control API (без перезапуска market; resume вручную). Live-тест
  pause/no-op/resume 16:28 UTC прошёл; подробности §5.7.
- Алерты на 16:37 UTC: **активных нет** (`warning` 0, `critical` 0).
  WARNING по rollback-ratio `ocenka_report` устранён фиксом `9bfacf4`;
  WARNING httpcheck 16:06–16:11 UTC был следствием кратковременного рестарта
  стека при переносе PG и снялся. Ребут сервера выполнен 15:16 UTC
  (uptime/boot), стек поднят; PG после рестарта 16:06 UTC работает с HDD (§7).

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
| `sdb` | ST2000VX008-2DM1, 1.8T | `sdb1` **ext4**, `/mnt/ocenka-data` (`rw,noatime`) | PASSED | 34°C | Power_On_Hours ~3h; Reallocated 0, Current_Pending 0, Offline_Uncorrectable 0, UDMA_CRC 0 |

`/etc/fstab`: `UUID=67c87210-ec4d-4a99-9ad5-c9e035370f4f /mnt/ocenka-data
ext4 defaults,noatime 0 2`; `findmnt --verify` — без ошибок; `blkid` UUID
совпадает. На HDD: `/mnt/ocenka-data/postgres` (PG data dir, 1,7G на 16:31 UTC)
и `/mnt/ocenka-data/backups/ocenka` (134M). Раньше `sdb` был пустым NTFS без
mount; ведущий отформатировал его в ext4, перенёс PG и запустил бэкапы.
Старый том `ocenka_pgdata` (608M) оставлен на SSD как резерв; не удалять.

Команды: `lsblk -o NAME,SIZE,FSTYPE,MOUNTPOINTS,MODEL`, `findmnt -T
/mnt/ocenka-data -o SOURCE,FSTYPE,OPTIONS,TARGET`, `df -hT`, `sudo smartctl -H
/dev/sdb`, `sudo smartctl -A /dev/sdb`, `sudo findmnt --verify --verbose`.
SMART-алерты на `sdb` — §5.7.

### 2.3. Сеть, UFW, слушающие порты

- Интерфейс: `enp9s0`, `192.168.0.28/24`, default gateway `192.168.0.1`
  (DHCP); Docker-бриджи `172.18.0.0/16`, `172.19.0.0/16`, `172.20.0.0/16`,
  `172.21.0.0/16`, `docker0` DOWN.
- UFW: `active`; правила только для LAN `192.168.0.0/24`:
  `22/tcp`, `19998/tcp` (Caddy → Netdata HTTP), `19997/tcp` (Caddy → Netdata
  HTTPS, 18:00 UTC), `8080/tcp` (Ocenka web HTTP), `8443/tcp` (Ocenka web
  HTTPS, 18:05 UTC).
- Фактические слушатели (на момент аудита, `sudo ss -ltnp`):
  - `127.0.0.1:19999` — Netdata; `127.0.0.1:2019` — Caddy admin;
  - `*:19998` — Caddy (basic auth, reverse proxy на Netdata, HTTP);
  - `*:19997` — Caddy (basic auth, reverse proxy на Netdata, TLS internal);
  - `192.168.0.28:8080` — `docker-proxy` (ocenka-web), **только LAN IP**
    (`OCENKA_BIND_ADDR=192.168.0.28`); `0.0.0.0`/`[::]` для 8080 больше нет;
  - `192.168.0.28:8443` — `docker-proxy` (ocenka-web HTTPS, Caddy `tls
    internal`);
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
  - `19997` (HTTPS Netdata): без пароля → 401; с `admin` → 200; проверено
    `curl --cacert /home/igor/ocenka-netdata-ca.crt` (и с LAN-машины с
    `--ssl-no-revoke`); сертификат: issuer `Caddy Local Authority - ECC
    Intermediate`, SAN `IP Address:192.168.0.28`. HTTP 19998 продолжает
    работать.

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

### 4.1. PostgreSQL на HDD (перенос 16:06 UTC)

- В `.env`: `POSTGRES_DATA_DIR=/mnt/ocenka-data/postgres`; `compose.yaml`
  монтирует `${POSTGRES_DATA_DIR:-pgdata}:/var/lib/postgresql/data`
  (bind `/mnt/ocenka-data/postgres`, `rw=true`). Внутри контейнера `PGDATA` —
  `/var/lib/postgresql/data`, `df` показывает `/dev/sdb1`; `data_directory` —
  `/var/lib/postgresql/data`.
- После рестарта стека 16:06:18 UTC PG поднялась с HDD; 12 контейнеров
  `healthy`; старый том `ocenka_pgdata` (608M) и его данные не удалялись.
  Проверка без reboot: `docker inspect` mount + `df` в контейнере +
  `pg_postmaster_start_time()`; после reboot 15:16 UTC стек/том поднялись,
  PG на HDD (см. §7).
- Ёмкость: HDD 1,8T; сейчас PG ~1,7G и 1,7T свободно; при 199,45 млн строк
  ADS ожидается PG **1,2–1,6 TB** (`ads_versions` уже 1 123 MB БД при 157 тыс.
  строк; линейная оценка ~1,4 TB), свободного места под бэкапы останется
  мало — см. §6 и SERVER_BACKUP §4.5. Auto-pause ADS при 85% HDD — §5.7.

### 4.2. ADS-импорт и полная выгрузка

ADS-импорт (коммиты `49cc2a1`, `0c593bb`, `9e8de28`, `ee4cfd1`, `3bde5de`):
в `ocenka_market` 13 таблиц `ads_*` + `ads_backfill_scans`/`ads_version_extras`;
в ClickHouse `market` — ADS-строки (`source_code LIKE 'ads:%'`), агрегаты/
измерения заполняются. Воркер ADS работает, `market /metrics` отдаёт
`market_ads_*` (см. §5.4). На 16:32 UTC: `market_ads_listings_total` 66 083,
`success_rate_24h` 98,6%, `import_paused`=0, `queue_failed`=0,
`queue_pending`=0. Идёт полная выгрузка `startid` (категория 2), прогресс/ETA
и команды — §5.8; на 16:32 UTC `ocenka_market` 1 123 MB, `ads_versions` уже
140 205+ строк (бэкап 16:23 UTC), CH 2,4 GB.

## 5. Мониторинг (Netdata + Caddy)

### 5.1. Доступ и хранение

- Netdata 2.13.0 нативно; `/etc/netdata/netdata.conf`: `[web] bind to =
  127.0.0.1:19999`, `allow connections/dashboard/mcp from = localhost`.
- Caddy 2.6.2: `/etc/caddy/Caddyfile` (резервная копия до изменения —
  `/etc/caddy/Caddyfile.bak-20261216`) содержит два маршрута:
  - `:19998` — HTTP + `basicauth /*` (логин `admin`), reverse_proxy на
    `127.0.0.1:19999` (как было);
  - `https://192.168.0.28:19997` — то же самое + `tls internal` (Caddy Local
    Authority, сертификат на IP 192.168.0.28). Добавлен 18:00 UTC.
  Пароль — `/home/igor/ocenka-secrets.txt` (chmod 600), в документе не
  приводится. `caddy validate` → `Valid configuration`; при изменении health
  Netdata перезапускается, Caddy — `systemctl reload caddy`.
- Корневой CA Caddy скопирован в `/home/igor/ocenka-netdata-ca.crt` (chmod
  600, владелец igor); для доверия в браузере/ОС импортировать его (или
  использовать SSH-туннель/VPN). Проверка без доверия: `curl -k`; с доверием:
  `curl --cacert /home/igor/ocenka-netdata-ca.crt` (Windows curl:
  `--ssl-no-revoke`). Сертификат хранится в
  `/var/lib/caddy/.local/share/caddy/certificates/local/192.168.0.28/`.
- Retention Netdata: tier 0 — 2 GiB / 14d, tier 1 — 1 GiB / 90d, tier 2 —
  1 GiB / 1y; `health log retention = 5d`.
- Health: `enabled` (по умолчанию yes; в логе `health enabled`); на 16:37 UTC
  - **0 warning / 0 critical**, активных алертов нет (`normal` меняется при
  рестартах health; смотреть `warning`/`critical`).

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

### 5.7. Storage/SMART/backup-алерты и disk-guard

Файл `/etc/netdata/health.d/ocenka-storage.conf` (0644, требует рестарта
Netdata). Все алерты — `to: sysadmin` → syslog + `alerts.log`.

| Алерт | Chart ID (`on:`) | Условие | every / delay |
|---|---|---|---|
| `ocenka_disk_root_usage` | `disk_space./` | warn `>=80%`, crit `>=90%` | 1m / up 5m, down 15m |
| `ocenka_disk_data_usage` | `disk_space./mnt/ocenka-data` | warn `>=80%`, crit `>=90%` | 1m / up 5m, down 15m |
| `ocenka_sdb_smart_status` | `smartctl.device_sdb_type_sat_smart_status` | `$failed > 0` (crit) | 1m / up 1m, down 5m |
| `ocenka_sdb_smart_temperature` | `smartctl.device_sdb_type_sat_temperature` | warn `>=50°C`, crit `>=55°C` | 1m / up 5m, down 15m |
| `ocenka_sdb_smart_pending` | `...smart_attr_current_pending_sector` | `$current_pending_sector > 0` | 5m / up 5m, down 15m |
| `ocenka_sdb_smart_reallocated` | `...smart_attr_reallocated_sector_ct` | `$reallocated_sector_ct > 0` | 5m / up 5m, down 15m |
| `ocenka_sdb_smart_offline_uncorrectable` | `...smart_attr_offline_uncorrectable` | `$offline_uncorrectable > 0` | 5m / up 5m, down 15m |
| `ocenka_backup_core_failed` | `statsd_ocenka.backup.core_last_status_gauge` | `$gauge < 1` | 1m / up 2m, down 5m |
| `ocenka_backup_stale` | `...core_age_seconds_gauge` | warn `>93600` (26ч), crit `>172800` (48ч) | 5m / up 5m, down 15m |
| `ocenka_backup_full_failed` | `...full_last_status_gauge` | `$gauge < 1` (failed/skipped_space) | 5m / up 5m, down 15m |
| `ocenka_backup_full_stale` | `...full_age_seconds_gauge` | warn `>777600` (9д), crit `>1382400` (16д) | 5m / up 30m, down 2h |

- Формула диска: `$used*100/($avail+$used)` (как stock). Stock
  `disk_space_usage` на `disk.space` тоже остаётся (первый warning 90%,
  гистерезис 80%, crit 98%+avail<5G); на 90% возможны два уведомления.
- SMART: `sdb` PASSED, 34–35°C, Reallocated/Pending/Offline/CRC = 0
  (`smartctl -H/-A /dev/sdb`); chart-иды проверены. Backup-метрики приходят
  от `netdata-backup-status.sh` (`ocenka-backup-status.timer`, раз в минуту) из
  `/mnt/ocenka-data/backups/ocenka/state/status.env`; значения на 16:32 UTC:
  core age ~1m, status 1; full age ~3m, status 1 — все четыре `CLEAR`.
- **Проверка доставки:** временный `zz-ocenka-storage-selftest.conf` с
  forced-WARNING на тех же chart ID (диск `/`, HDD, SMART status/temp,
  backup core status/age) поднял 6 WARNING; доставка в `alerts.log` и syslog
  подтверждена (16:25–16:26 UTC); selftest удалён, Netdata перезапущен,
  активных алертов нет (warning 0, critical 0 на 16:37 UTC).
  Важно: selftest-файл должен содержать `every:` — без него алерты не
  оцениваются (первая попытка не сработала).
- **Disk guard** (`/opt/ocenka/scripts/server/ocenka-disk-guard.sh`,
  `ocenka-disk-guard.timer` каждые 5 минут): при использовании `/` **или**
  `/mnt/ocenka-data` **>85%** (`OCENKA_DISK_GUARD_THRESHOLD`, default 85)
  читает `GET /internal/v1/ads/overview` (service token + tenant UUID;
  curl-config во временном 0600-файле, токен не в argv/логах):
  - `import.paused == true` → no-op (без записи в `alerts.log`);
  - иначе `POST /internal/v1/ads/control {"action":"pause"}` → проверяет
    `paused=true`, пишет причину (`name=ocenka_disk_guard`, `value="/=…%,
    /mnt/ocenka-data=…%"`) в `/var/backups/ocenka-alerts/alerts.log` + syslog;
  - **resume только вручную** (админ-панель/`POST control {"action":"start"}`);
    guard никогда не возобновляет импорт. Пока >85%, после ручного старта
    снова поставит паузу.
  - API/ошибка → `status=ERROR` в `alerts.log`, exit 1, повтор через 5 мин.
  85% согласовано с алертами 80/90 и запасом под full (~0,27 TB на 85% HDD).
- **Live-тест (согласован с ведущим), 16:28:35–16:28:38 UTC:** принудительный
  порог 0% → guard поставил паузу (`paused=true`, `pause_reason=manual`,
  запись в `alerts.log`); повторный запуск — `already paused; no-op`, новых
  записей нет; затем `{"action":"start"}` → `paused=false`,
  `ads_state.paused=false`, `pages 131→132`, `worker_heartbeat` обновился,
  импорт продолжился. `market` не перезапускался. Штатный запуск 16:30 UTC:
  `/` 5.30%, HDD 0.10% — без действий. Строка в `alerts.log` от теста имеет
  `above 0%` (тестовый порог).

### 5.8. Полная выгрузка ADS (`startid`): прогресс, проверка, ETA

- **Где смотреть:** админ-панель «Администрирование → Импорт объявлений»
  (`apps/web/js/components/import-panel.jsx`, автообновление 10 с); она
  использует `GET /api/v1/market/ads/overview` (core proxy), поле `backfill`:
  `enabled`, `status` (`running|pending|done|failed`), `progress_percent`,
  `pages`, `rows_received`, `expected_rows`, `scans[]` по категориям. Внутри
  market — `GET /internal/v1/ads/overview` (нужны service token, tenant,
  `market.ads`); на 16:37 UTC `progress_percent≈0,095%` (189 000 / 199 450 000).
  `progress_percent` считается по строкам (`rows_received/expected_rows×100`,
  не по ID — ID-пространство неравномерно); для `done` — 100%.
- **Новые метрики/графики market (задеплоены ведущим):**
  `market_ads_backfill_progress_percent`, `market_ads_backfill_active`,
  `market_ads_backfill_pages`, `market_ads_backfill_rows_received`,
  `market_ads_backfill_categories_done`. go.d/prometheus автоматически собрал
  5 chart ID `prometheus_ocenka_market.market_ads_backfill_*` (проверено на
  16:34 UTC; значения: active=1, pages=168, rows=168000, progress=0.084,
  categories_done=0). Отдельная настройка графика не требуется — смотреть в
  Netdata (`prometheus_ocenka_market.market_ads_backfill_*`); для stall-алерта
  добавлен производный watchdog (ниже).
- **SQL-проверка** (безопасно, таблица маленькая):

```bash
cd /opt/ocenka; set -a; . ./.env; set +a
docker compose exec -T postgres psql -U "$POSTGRES_SUPERUSER" -d ocenka_market -c \
 "SELECT category_id,status,pages,rows_received,rows_new,rows_updated,rows_skipped,next_start_id,last_error,started_at,updated_at FROM ads_backfill_scans ORDER BY category_id"
docker compose exec -T postgres psql -U "$POSTGRES_SUPERUSER" -d ocenka_market -Atc \
 "SELECT key,value FROM ads_state WHERE key IN ('paused','pause_reason','backfill_expected_rows','backfill_upper_id','worker_heartbeat') ORDER BY key"
```

- **Состояние на 16:32 UTC:** категория 2 — `running`; 157 страниц /
  157 000 строк / 1 514,5 с; `rows_new` 21 141, `rows_updated` 133 704,
  `rows_skipped` 2 155; `next_start_id` 183 634 023; `backfill_upper_id`
  690 916 446; `backfill_expected_rows` 199 450 000; `paused=false`; heartbeat
  16:32:01 UTC; категории 3–8 — `pending`. В `ads_backfill_scans` 7 строк.
  На 16:37 UTC: 189 страниц / 189 000 строк, 1 833,3 с; `paused=false`;
  heartbeat 16:37:20 UTC; `ads_backfill_scans` по-прежнему 7 строк.
- **ETA.** 1000 строк/страница → всего ~199 450 страниц. Наблюдаемая скорость:
  5,2–7,5 стр/мин; средняя с 16:06:47 — 6,2 стр/мин (≈8,95 млн строк/сутки).
  - при 6,2 стр/мин: всего ≈ **22,3 суток**; категория 2 (≈70% строк,
    ~139,6 млн) — ~15,6 суток; категории 3–8 — ~6,7 суток;
  - при 7,0–7,5 стр/мин: всего ≈18,5–19,8 суток; при 5,2 — ~26,6 суток.
  Оценка 14–18 суток предполагала 5–6 с/страницу; фактически ~8–12 с/страница
  (`ADS_MIN_INTERVAL_SECONDS=6` + запись). **Ориентир: ~3–3,5 недели всего,
  категория 2 — ~2–2,5 недели**; обновлять по `ads_backfill_scans`/админке.
  Рост PG: с 578 MB (16:15) до 1 123 MB (16:32); следить за HDD/`/`.
- **Stall-алерт «active, но progress/pages не растут».** Так как Netdata
  health не может объединить `active` и `pages` из разных chart ID, добавлен
  производный watchdog:
  - `scripts/server/netdata-ads-backfill-watch.sh` +
    `ocenka-ads-backfill-watch.service/.timer` (каждую минуту, root, :15 с);
    читает `/metrics`, ведёт state
    `/mnt/ocenka-data/backups/ocenka/state/ads-backfill-watch.env`, считает
    `stall_seconds` **только при `active=1` и `progress<100`**; при паузе/
    завершении/росте pages сбрасывает в 0 (ложных срабатываний на паузе нет).
    Пишет StatsD: `ocenka.ads.backfill_stall_seconds`,
    `...active`, `...pages`, `...progress_percent`, `...failed`,
    `...inactive_incomplete` → chart ID
    `statsd_ocenka.ads.backfill_*_gauge`; на 17:35 UTC активны, pages=487,
    done=0/14, failed=0, inactive_incomplete=0, stall=0.
  - Health `/etc/netdata/health.d/ocenka-backfill.conf` (в репозитории —
    `scripts/server/ocenka-backfill.health.conf`):
    - `ocenka_ads_backfill_stalled` на
      `statsd_ocenka.ads.backfill_stall_seconds_gauge`; warn `> 1800` (30 мин),
      crit `> 3600` (60 мин); every 1m; delay up 2m/down 5m;
    - `ocenka_ads_backfill_failed` на
      `statsd_ocenka.ads.backfill_failed_gauge`; warn/crit `> 0`, delay up 2m;
    - `ocenka_ads_backfill_inactive_incomplete` на
      `statsd_ocenka.ads.backfill_inactive_incomplete_gauge`; warn `> 0`,
      delay up 5m — ловит ситуацию `active=0`, но `done<total` (failed-задача
      или пустой/неполный план);
    - `ocenka_ads_backfill_finalize_failed` на
      `statsd_ocenka.ads.finalize_failed_gauge`; warn/crit `> 0`, delay up 2m —
      таймер `ocenka-backfill-finalize.timer` не active или последний
      `ocenka-backfill-finalize.service` = failed (автофинализация после 16/16).
      Watcher также публикует `ocenka.ads.finalize_status` (0/1/2).
      Проверено 17.12 05:00 UTC: все 4 backfill-алерта `CLEAR`, health
      перезагружен; при добавлении нового алерта важно, чтобы `on:` совпадал с
      chart ID (`statsd_ocenka.ads.finalize_failed_gauge`, без `backfill_`);
    - `ocenka_ads_backfill_completion_pending` (17.12 11:50 UTC) на
      `statsd_ocenka.ads.completion_pending_seconds_gauge`; warn `> 3600`
      (1 ч), crit `> 7200` (2 ч), delay up 2m/down 5m — ловит ситуацию
      «план done=16, active=0, но `finalize_status != 2`» (зависла пересборка
      всех витрин/verify-after/incremental/core-бэкап; `finalize_failed` такой
      случай не видит). Watcher хранит `PLAN_DONE_EPOCH` и
      `COMPLETION_PENDING_SECONDS` в state. Mock-тесты: plan done → pending
      растёт, success → 0, ENV_APPLIED=1 → растёт, active=1 → 0; установлено,
      health перезагружен, **5/5** backfill-алертов CLEAR.
    Все `to: sysadmin`; причина/значение в `alerts.log`+syslog; при активном
    stall смотреть `ads_backfill_scans`/админку/логи market. Во время паузы
    `active=0` — stall=0; пауза покрывается `ocenka_ads_import_paused`/guard.
  - **Исправление watcher (17.12 04:50–05:00 UTC):** `rows_received` при
    ≥1e6 приходит в экспоненциальной записи (`4.121139e+06`); прежний
    `is_num` её не принимал → watcher падал `metric rows missing/invalid`,
    state застыл на 21:13 UTC, три алерта не публиковались ~7,5 ч. Теперь
    regex принимает `e/E`, счётчики нормализуются `as_int`; watcher снова
    публикует метрики (state обновлён), добавлены finalize-gauges/алерт.
  - **Тест алерта finalize (05:03–05:11 UTC):** watcher-таймер остановлен,
    mock `systemctl` (`inactive`/`failed`) → `finalize_failed=1` → alarm
    `ocenka_ads_backfill_finalize_failed` **CRITICAL 1** через ~130 с; после
    восстановления watcher/таймера (`finalize_failed=0`, down-delay 5 мин) —
    **CLEAR 0**; mock удалён, оба таймера active, сервис Result=success.
  - Проверка: selftest stall на том же chart ID (16:36:22 UTC) → WARNING,
    `alerts.log`+syslog подтверждены; selftest удалён, Netdata перезапущен,
    боевой `ocenka_ads_backfill_stalled` `CLEAR` (0 с); симуляция state с
    `LAST_CHANGE_EPOCH=now-4000` (UDP в discard-порт, без влияния на боевые
    метрики) дала `stall=4000s`. После добавления failed/inactive-алертов
    (17:35 UTC) health установлен, Netdata перезапущен, watcher опубликовал
    `failed=0`, `inactive_incomplete=0`; все три backfill-алерта `CLEAR`,
    всего активных WARNING/CRITICAL нет.
- **Риски выгрузки:** 429/сеть/ошибки авторизации могут замедлить или
  поставить паузу (`paused=true`, `pause_reason`); permanent-ошибка помечает
  задачу `failed` → срабатывает `ocenka_ads_backfill_failed` (и
  `ocenka_ads_backfill_inactive_incomplete`, если других активных задач не
  осталось); stall активного backfill ловит `ocenka_ads_backfill_stalled`
  (30/60 мин); при ошибке `auth` воркер может встать на паузу —
  `ocenka_ads_import_paused` сработает. Полная выгрузка не должна
  пересекаться с перезапуском market; при 85% диска guard остановит её.
  После завершения проверить `status=done` у всех 16 задач (8+8, включая
  транспорт 22), `scripts/server/ocenka-backfill-verify.sh` (должен быть
  `COMPLETE`), размеры PG/CH, `ads_versions`/`ads_listings` и бэкапы.

## 6. Бэкапы (кратко)

- **Новая tiered-схема** (с 16:22–16:28 UTC): корень
  **`/mnt/ocenka-data/backups/ocenka`** на HDD (`root:root 0700`, файлы 0600).
  - **daily core** (`ocenka-backup.timer`, 03:00 MSK = 00:00 UTC): PostgreSQL
    `pg_dumpall` **без данных bulk ADS** (`ads_versions`, `ads_listings`,
    `ads_price_history`, `ads_version_extras`, `ads_actual_checks`,
    `ads_api_requests` — схемы и ADS-метаданные остаются) + MinIO + секреты +
    36 конфигов + CH schema-only; **7 daily**; `20261216T162807Z` — 488K,
    PG dump 123 257 B; 17 с.
  - **weekly full** (`ocenka-backup-full.timer`, вс 04:00 MSK = 01:00 UTC):
    полный `pg_dumpall` (включая bulk ADS) + MinIO + секреты + конфиги + CH
    schema-only; **2 weekly**; `20261216T162314Z` — 133M, PG dump
    138 647 228 B; 34 с; preflight `prev×1.25+50GB`, минимум 180GB, при
    нехватке удаляет старые weekly и может пропустить full (алерты
    `full_failed`/`full_stale`).
  - **ClickHouse данные не бэкапятся** — проекция PG/ADS; только `schema.sql`
    + `tables.tsv`. **RPO:** операционные данные ≤24 ч; bulk ADS ≤7 дней (или
    повторный импорт ~3–3,5 недели); CH — из PG/ADS.
  - **Проверено:** core restore (7 с; 99 таблиц, 6 ADS bulk=0, метаданные и
    14 ролей совпали); full restore (49 с; 98 non-extension таблиц точно,
    295 974 строки, ADS 140 205/60 481/79 611, 14 ролей); SHA/gzip OK.
    MinIO — только целостность архива; CH data restore не тестировался.
  - Legacy `/opt/backups/ocenka` (SSD, 219M, 4 daily с CH Native) сохранён и
    не обновляется; старый том `ocenka_pgdata` (608M) не удалён.
- Алерты: backup failed/stale, диск 80/90, SMART sdb (§5.7); heartbeat
  `ocenka-backup-status.timer` каждую минуту; все `CLEAR` на 16:32 UTC.
- Детали, preflight/ёмкость, restore-команды, риски и ETA —
  [SERVER_BACKUP.md](../runbooks/SERVER_BACKUP.md).

## 7. Автозапуск после перезагрузки

**Ребут выполнен 15:16 UTC** (`uptime -s` = `2026-12-16 15:16:00`, `who -b` =
`system boot 2026-12-16 15:16`; на 16:32 UTC uptime 1:15). После ребута стек
и том поднялись; в **16:06 UTC** стек был перезапущен для переноса PostgreSQL
на HDD (PG `pg_postmaster_start_time()` = 16:06:18 UTC; 12 контейнеров
`healthy`). Во время рестарта стека httpcheck-алерты (`web_healthz`,
`oidc_discovery`, `api_me`) были WARNING 16:06:14 → CLEAR 16:11:24 UTC —
ожидаемое поведение, не сбой. Mount/fstab проверены без нового ребута:
`findmnt` `/dev/sdb1 ext4 rw,noatime /mnt/ocenka-data`, `findmnt --verify` OK;
PG data dir реально на HDD; старый `ocenka_pgdata` сохранён.

| Юнит/свойство | Статус на 17.12 02:15 UTC |
|---|---|
| `docker` | `enabled`; `docker.socket` enabled; `containerd` enabled |
| `netdata` | `enabled`; активен, health перезапускался для применения алертов |
| `caddy` | `enabled`; слушает только `192.168.0.28:8080` |
| `ufw` | `enabled` (правила 22/19998/8080 from LAN) |
| `smartmontools` | `enabled`; SMART `sdb` собирается |
| `ocenka-backup.timer` | enabled; next 2026-12-17 00:00 UTC; `Persistent=true` |
| `ocenka-backup-full.timer` | enabled; next 2026-12-20 01:00 UTC |
| `ocenka-backup-status.timer` | enabled; каждую минуту |
| `ocenka-disk-guard.timer` | enabled; каждые 5 минут; последний 16:30 UTC |
| `ocenka-ads-backfill-watch.timer` | enabled; каждую минуту (:15); stall/heartbeat ADS |
| `ocenka-backfill-finalize.timer` | enabled 17.12 02:10 UTC; каждые 5 минут (:00); автофинализация после 16/16 (до завершения — no-op; next 02:15 UTC); state/логи — `/mnt/ocenka-data/backups/ocenka/state/finalize/` |
| `ocenka-docker-restarts.timer` | enabled; каждую минуту |
| Docker restart policy | у всех 12 контейнеров `unless-stopped` |
| `/etc/fstab` | запись `/mnt/ocenka-data` с UUID; смонтирован после ребута |
| systemd-journald | active; drop-in применён |

Порядок запуска: Docker/Compose поднимает контейнеры с `unless-stopped`;
Netdata и Caddy стартуют как systemd-сервисы; таймеры — `timers.target`.
После перезагрузки проверять: `findmnt /mnt/ocenka-data`, `docker compose ps`,
PG mount (`/mnt/ocenka-data/postgres`), Netdata alarms, таймеры, ADS pause
state и продолжение backfill.

## 8. Ограничения и риски

1. **Нет off-host копии бэкапов.** Новые бэкапы лежат на том же HDD
   `/mnt/ocenka-data`, что и PostgreSQL; потеря HDD/сервера уничтожит и данные,
   и бэкапы. Legacy `/opt/backups/ocenka` (219M, до 15:16 UTC) — на SSD, но
   это старый снимок и не замена. Нужен внешний носитель/S3/сеть + шифрование;
   внешних ресурсов сейчас нет.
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
4. **TLS (частично закрыто, 18:05 UTC).** Web доступен по HTTP (8080) и
   HTTPS (8443, Caddy `tls internal`, `default_sni 192.168.0.28`, сертификат
   на IP; CA — `/home/igor/ocenka-web-ca.crt`); Netdata — HTTP (19998) и
   HTTPS (19997; CA — `/home/igor/ocenka-netdata-ca.crt`). Оба CA —
   самоподписанные внутренние, требуют импорта в доверенные на клиенте;
   HTTP оставлен для совместимости. Ограничения: сертификаты не публичные
   (нет домена/ACME), `SESSION_COOKIE_SECURE=false` (cookie работают в обеих
   схемах, но могут уйти по HTTP на том же хосте), доступ только из LAN;
   для внешнего доступа нужны домен + публичный сертификат, `Secure`-cookie
   и/или VPN/reverse-proxy. Держать `OCENKA_BIND_ADDR=192.168.0.28`.
5. **Netdata Logs требует Netdata Cloud SSO.** Локальный `systemd-journal`
   function возвращает 412; логи смотреть через `journalctl`. Docker-логи не
   попадают в Netdata (используется `json-file`); переключение на journald
   отложено (см. §5.5).
6. **Rollback WARNING `ocenka_report` — устранён.** Причина и фикс `9bfacf4`
   описаны в §5.6; активных алертов нет (warning 0 / critical 0 на 16:37 UTC;
   WARNING httpcheck 16:06–16:11 был от рестарта стека).
   Для будущих регрессий алерт оставлен; stock-порог 2% не менялся. Если
   появятся другие read-only polling-паттерны, использовать autocommit/
   read-only соединение, а не `session.commit()` после SELECT.
7. **HDD заполнится под PG/бэкапы.** PG при 199,45 млн строк ~1,2–1,6 TB;
   HDD 1,8 TB, из них ~0,2–0,35 TB нужен на full-дамп, а два weekly-full могут
   не поместиться уже при PG ~1,2–1,4 TB. Guard остановит ADS на 85%
   (~1,53 TB), но full может быть пропущен; нужен off-host/расширение HDD.
   См. SERVER_BACKUP §4.5. Не удалять `ocenka_pgdata`/legacy-бэкапы.
8. **RPO:** операционные данные — до 24 ч; bulk ADS — до 7 дней (weekly full)
   или повторный импорт (~3–3,5 недели); CH данные не бэкапятся. WAL/PITR и
   репликации нет. Full weekly конкурирует с backfill за HDD I/O.
9. **Проверка восстановления:** core и full PostgreSQL проверены на временных
   контейнерах (16:29–16:30 UTC; 7 с и 49 с; row counts/роли; см. §6 и
   SERVER_BACKUP); на 199 млн строк restore не измерялся. ClickHouse: данные
   не бэкапятся, rebuild из PG/ADS end-to-end не проверялся; MinIO — только
   целостность архива, полный restore не проверялся. Полный DR на реальном
   стеке не выполнялся.
10. **Конфиги теперь входят в бэкап** (`configs/`, 45–46 файлов: системный
    Caddy для Netdata и `caddy/ocenka-web.Caddyfile` для web, netdata,
    health, go.d, systemd, compose, scripts), но их restore на чистый хост не
    проверялся; `configs/` содержат секреты (DSN, Caddy hash), root-only.
    `health.d`/netdata-конфиги по-прежнему меняются вне репозитория.
11. **ADS: покрытие алертами.** Есть `import_paused`, `queue_failed` (§5.6),
    `ocenka_ads_backfill_stalled` (active, но нет роста 30/60 мин; §5.8),
    disk/SMART/backup (§5.7), guard 85%. Нет алертов на
    `success_rate_24h < 90`, устаревание `last_success_timestamp_seconds`,
    рост `queue_pending`, падение `history_progress_percent`, `backfill.status
    failed`; смотреть админку/SQL (§5.8), при необходимости добавить по chart
    ID. Guard не заменяет алерты: он только ставит паузу.
12. **Метрики market/valuation.** У market есть ADS- и доменные метрики, но
    нет generic HTTP-метрик; у valuation — только runtime. При необходимости
    добавить middleware.
13. **ClickHouse:** данные не бэкапятся (проекция); CH на SSD растёт (2,4 GB
    на 16:32 UTC; прогноз на 199 млн строк — десятки–сотни GB), контролируется
    алертами `/` и guard 85%. Старые Native-снимки CH — только в legacy
    `/opt/backups/ocenka` (до 15:16 UTC). Восстановление CH — через PG/ADS и
    пересборку; полный rebuild не проверялся.
14. **SMART-алерты настроены** (`sdb`: статус, температура 50/55°C, pending/
    reallocated/offline); текущие 34–35°C, все счётчики 0, PASSED. Порог 50°C
    выбран для HDD; при необходимости калибровать. Алерты требуют рестарта
    Netdata после изменения `health.d`.
15. **Netdata configs/health.d** меняются вне репозитория; теперь копируются
    в бэкап (`configs/`), но восстанавливать их нужно вручную. Health.d
    changes требуют перезапуска Netdata; selftest-файл без `every:` не
    оценивается (проверено).
16. **Ребут проверен 15:16 UTC** (uptime/boot; стек/том поднялись; PG после
    рестарта 16:06 UTC — на HDD; 12 healthy). Осталось проверить после
    следующего планового ребута: fstab/mount, PG на HDD, таймеры, Netdata,
    Caddy, ADS и disk-guard.
17. **Auto-pause ADS:** guard ставит паузу при >85% и не возобновляет;
    resume вручную. Возможны ложные срабатывания при кратком всплеске; после
    очистки — проверить `alerts.log`/журнал и запустить импорт. Guard зависит
    от market API/service token/tenant; при ошибке — ERROR в `alerts.log` и
    повтор через 5 мин. Отключение guard — остановить
    `ocenka-disk-guard.timer` (осознанно, с контролем свободного места).
18. **Full preflight / ёмкость:** full может быть пропущен при нехватке места
    (`full_failed`/`full_stale`); это защита от переполнения. В `full`-дампе
    все ADS-данные + хеши ролей + MinIO-маркеры; только root/0600, шифровать
    при выносе. Время/место full на 1,2–1,6 TB не измерялись.
19. **Core — не полный бэкап ADS:** после core-restore ADS bulk пуст;
    `ads_backfill_scans`/`ads_state` из снимка могут продолжить старый курсор —
    проверить/сбросить. Для полного восстановления ADS нужен weekly full или
    повторный импорт.
20. **Скрипты/units/docs не закоммичены** (коммит — ведущий); legacy
    `/opt/backups/ocenka` (219M) и `ocenka_pgdata` (608M) сохранены; не
    удалять без решения.

## 9. Следующие шаги

1. **Off-host бэкапы** до приближения PG к ~1,2–1,4 TB: внешний диск/S3/сеть +
   шифрование; проверить restore full на целевом объёме. Сейчас PG и бэкапы
   на одном HDD.
2. **WAL/PITR** (pgBackRest/WAL-G, `archive_mode=on`, base backup на отдельный
   носитель) — для RPO < 24 ч и защиты от сбоя между full; требует перезапуска
   PG и места; отдельная задача.
3. **ADS backfill:** следить за `ads_backfill_scans`/админкой (§5.8); после
   завершения всех 16 задач (недвижимость 2–8 + транспорт 22, Иркутск и все
   регионы) проверить `status=done`, размеры PG/CH, прогнать full restore на
   актуальном объёме и пересчитать бюджет HDD (транспорт добавляет ~8–10M
   строк; expected_rows=210M — оценка).
4. **Disk-guard:** после первых реальных срабатываний проверить причину,
   освободить место/вынести бэкапы и вручную запустить ADS; не оставлять
   импорт на паузе без разбора. При необходимости отключить timer — осознанно.
5. **ClickHouse rebuild** из PG/ADS на отдельном стенде с замером RTO; при
   необходимости — бэкап только малых таблиц (`market_aggregates`,
   `market_dimensions`) или отказ от CH-бэкапа как сейчас.
6. **MinIO и configs restore-drill** на чистом хосте: распаковка MinIO-архива,
   восстановление `configs/` (Caddy, netdata, systemd); зафиксировать RTO.
7. **TLS** для web/Netdata; сохранять `OCENKA_BIND_ADDR=192.168.0.28`,
   добавить defense-in-depth в `DOCKER-USER`; проверить доступ из внешней сети.
8. **Наблюдаемость ADS:** stall-алерт `ocenka_ads_backfill_stalled` и
   графики `market_ads_backfill_*` добавлены (§5.8); осталось добавить
   алерты на `success_rate_24h < 90`, устаревание
   `last_success_timestamp_seconds`, `queue_pending`, `history_progress_percent`,
   `backfill` `failed`; HTTP-метрики market/valuation при необходимости.
   Полный набор backup/disk/SMART-алертов уже есть (§5.7).
9. **Report:** фикс `9bfacf4` проверен; следить за `xact_rollback`; для
   read-only polling предпочитать autocommit/read-only соединение.
10. **Плановый ребут:** предыдущий ребут 15:16 UTC и рестарт 16:06 UTC прошли;
    при следующем — проверить fstab/mount, PG на HDD, таймеры, Netdata, Caddy,
    ADS pause/backfill и disk-guard.
11. **Docker logging:** при необходимости переключить на journald в окне
    обслуживания или настроить log-shipper; без Netdata Cloud SSO логи всё
    равно смотреть через `journalctl`/`docker compose logs`.

## 10. Быстрые команды проверки

```bash
# HDD / PG / ёмкость
findmnt -T /mnt/ocenka-data -o SOURCE,FSTYPE,OPTIONS,TARGET
df -hT / /mnt/ocenka-data
sudo docker inspect ocenka-postgres --format '{{range .Mounts}}{{.Source}} -> {{.Destination}}{{"\n"}}{{end}}'
docker volume inspect ocenka_pgdata --format '{{.Name}} {{.Mountpoint}}'   # сохранён, не удалять
sudo du -sh /mnt/ocenka-data/postgres /mnt/ocenka-data/backups/ocenka /opt/backups/ocenka 2>/dev/null

# Доступ к Netdata через Caddy (пароль не печатать)
PW=$(sudo awk -F': ' '/^password:/{print $2; exit}' /home/igor/ocenka-secrets.txt)
curl -s -o /dev/null -w '%{http_code}\n' http://192.168.0.28:19998/
curl -s -u "admin:$PW" -o /dev/null -w '%{http_code}\n' http://192.168.0.28:19998/api/v1/info
ss -ltnp | grep -E ':19999|:19998|:8080'

# Коллекторы и алерты
curl -sS http://127.0.0.1:19999/api/v1/info | jq '{alarms, collectors: (.collectors|length)}'
curl -sS http://127.0.0.1:19999/api/v1/alarms | jq '.alarms'
curl -sS http://127.0.0.1:19999/api/v1/alarm_log | jq -c '.[]|select(.name|test("^ocenka_(ads|disk|sdb|backup)"))'
curl -sS http://127.0.0.1:19999/api/v1/charts | jq -r '.charts|keys[]' | grep -E '^(disk_space\.|smartctl\.device_sdb|statsd_ocenka\.backup)' | head -20
sudo journalctl --namespace=netdata --since '1 hour ago' | grep -E 'netdata (WARNING|CRITICAL|CLEAR)|ocenka_(backup|disk|sdb)'

# ADS: живые значения
curl -sS http://127.0.0.1:8083/metrics | grep -E '^market_ads_(import_paused|queue_failed|queue_pending|listings_total|success_rate_24h|history_progress_percent) '

# ADS backfill: SQL и админка (см. §5.8)
cd /opt/ocenka; set -a; . ./.env; set +a
docker compose exec -T postgres psql -U "$POSTGRES_SUPERUSER" -d ocenka_market -c \
 "SELECT category_id,status,pages,rows_received,next_start_id,updated_at FROM ads_backfill_scans ORDER BY category_id"
# браузер: http://192.168.0.28:8080 → Администрирование → Импорт объявлений
# API: GET /api/v1/market/ads/overview (нужна сессия/право market.ads)
# метрики/графики: curl -sS http://127.0.0.1:8083/metrics | grep '^market_ads_backfill_'
# Netdata: prometheus_ocenka_market.market_ads_backfill_*; stall:
curl -sS http://127.0.0.1:19999/api/v1/alarms | jq '.alarms'
sudo cat /mnt/ocenka-data/backups/ocenka/state/ads-backfill-watch.env
sudo journalctl -u ocenka-ads-backfill-watch.service -n 10 --no-pager

# Disk guard: dry-run (ничего не меняет) и журнал
sudo OCENKA_DISK_GUARD_DRY_RUN=1 OCENKA_DISK_GUARD_THRESHOLD=0 /opt/ocenka/scripts/server/ocenka-disk-guard.sh
sudo journalctl -u ocenka-disk-guard.service -n 20 --no-pager
sudo tail -5 /var/backups/ocenka-alerts/alerts.log
# Ручной resume после разбора (админка → старт; или через control API с токеном/tenant)

# Веб-порт должен слушать только LAN IP
ss -ltnp | grep ':8080'
nft list ruleset 2>/dev/null | grep -E '8080' | head -5

# Бэкапы, heartbeat, таймеры
systemctl list-timers --all --no-pager | grep -E 'ocenka|NEXT'
sudo journalctl -u ocenka-backup.service -n 50 --no-pager
sudo journalctl -u ocenka-backup-full.service -n 50 --no-pager
sudo cat /mnt/ocenka-data/backups/ocenka/state/status.env
DC=$(sudo find /mnt/ocenka-data/backups/ocenka/daily -mindepth 1 -maxdepth 1 -type d -name '20*T*Z' | sort | tail -1)
(cd "$DC" && sudo sha256sum -c SHA256SUMS)
sudo find /mnt/ocenka-data/backups/ocenka -maxdepth 3 -type f -printf '%s %p\n' | sort -k2

# Логи
sudo journalctl --namespace=netdata --since '1 hour ago' | grep -E 'ALERT|netdata (WARNING|CRITICAL|CLEAR)'
cd /opt/ocenka && docker compose logs -f --tail=100 core
```

## Доведение до ideal (17.12 12:40–13:35 UTC)

- **PostgreSQL tuning (12:48 UTC):** `shared_buffers=4GB`, `effective_cache_size=24GB`,
  `work_mem=16MB`, `maintenance_work_mem=1GB`, `max_wal_size=4GB`,
  `checkpoint_timeout=15min` (ALTER SYSTEM, auto.conf); compose postgres:
  `shm_size: 1gb`, `stop_grace_period: 60s`. Пересоздание 86 с
  (12:48:25–12:49:51 UTC, recovery-checkpoint 70 с), backfill продолжился,
  failed=0; `disk_backlog.sdb` снизился 6 159→~4 490 мс, PG cache-warning
  очистились; затем full backup снова поднял I/O (~6,5 с).
- **Market image (12:53, 13:19 UTC):** таймаут пересборки месяца 2→10 мин и
  лог длительности; CLI `market rebuild-analytics [YYYY-MM ...]`; rebuild всех
  51 месяца — 44,03 с, failed=0; покрытие aggregates 51/51, dimensions 51/51.
- **PG migration 0010:** `ads_versions_listing_idx` на `ads_versions(listing_id)`
  для FK ON DELETE CASCADE; создан CONCURRENTLY (12 с, 96 МБ), миграция
  применена; без индекса каскадное удаление 2 939 orphan listings упиралось в
  statement_timeout.
- **CH migrate clean:** checksum 0016 исправлен с CRLF-версии (28d4…) на
  repo LF-версию (8472a113…); `market migrate` — PG 0 pending, CH 0 pending.
- **Orphan cleanup (13:22 UTC):** 2 939 listings экспортированы в
  `state/orphans/orphans-20261217T130436Z.csv` (SHA256 `d6ce557c…`) и удалены
  после fresh full+core; orphans 0; listings 1 842 445; DQ 13:22.
- **Бэкапы:** full `125256Z` (dump 3 735 673 981 Б, 12 мин 33 с), core
  `130634Z`, off-host `132219Z` (3 683 807 840 Б, sha `b8dacabe…`);
  core restore 130634Z — PASSED 7 с; full restore 125256Z — см. FINAL_REPORT §12.

- **Query hardening (13:55–13:59 UTC):** после PG-тюнинга/restore
  `renormalizeBatch` и `updateBackfillUpper` ушли в параллельный seq scan
  ads_versions (10+ мин; backfill встал 13:43–13:54). Исправлено:
  `updateBackfillUpper` — `MAX(provider_id::numeric)` + частичный индекс
  `ads_versions_provider_num_idx` (миграция **0011**, CONCURRENTLY; план
  0,128 мс); `renormalizeBatch` — 3 селективные `UNION ALL`-ветки + 60 с
  timeout; образ 13:56 UTC (`7b0cd523`); backfill продолжился (3 950 стр. на
  13:59, stall=0). Полный restore 125256Z — PASSED 1 173 с; core restore
  130634Z — PASSED 7 с.
