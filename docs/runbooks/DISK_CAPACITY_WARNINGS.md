# Disk capacity warnings и ранние предупреждения (17.12.2026)

Связанные документы:
- [CAPACITY_FORECAST_20261217.md](../audit/CAPACITY_FORECAST_20261217.md) — прогноз до 210/250/300 млн версий;
- [PG_CH_CONSISTENCY_20261217.md](../audit/PG_CH_CONSISTENCY_20261217.md) — сверка PostgreSQL ↔ ClickHouse.

## Что установлено на сервере

| Компонент | Файл | Расписание |
|---|---|---|
| Прогноз ёмкости (read-only) | `scripts/server/ocenka-capacity-forecast.sh` → `state/capacity-forecast.env` | `ocenka-capacity-forecast.timer` — hourly |
| Disk guard + ранние алерты | `scripts/server/ocenka-disk-guard.sh` | `ocenka-disk-guard.timer` — каждые 5 мин |
| Netdata alarms (6) | `scripts/server/ocenka-capacity.health.conf` → `/etc/netdata/health.d/ocenka-capacity.conf` | `netdatacli reload-health` |
| Существующие disk alarms | `/etc/netdata/health.d/ocenka-storage.conf` (80/90% на `disk_space`) | Netdata |
| Пауза импорта при 85% | `ocenka-disk-guard.sh` (порог 85%, resume только вручную) | каждые 5 мин |

State-файлы (root, 0600): `/mnt/ocenka-data/backups/ocenka/state/capacity-forecast.env`,
`.../state/disk-guard/*.last` (cooldown 6 ч).

## Пороги и поведение

- **Ранние предупреждения по текущей ФС:** `OCENKA_DISK_EARLY_WARN="70 80"` — WARNING в
  `/var/backups/ocenka-alerts/alerts.log` + syslog; cooldown 6 ч на порог/ФС; импорт **не**
  останавливается (пауза — только guard при >85%).
- **Netdata (по текущему использованию):** `ocenka_disk_early_root` / `ocenka_disk_early_hdd`:
  warn >70%, crit >85%; плюс существующие `ocenka_disk_root_usage` / `_data_usage` 80/90%.
- **Netdata (прогноз на 210M):**
  - `ocenka_capacity_forecast_root_210m`: warn >75%, crit >85% (узкое место — `/`);
  - `ocenka_capacity_forecast_hdd_210m` и `_hdd_peak_210m`: warn >85%, crit >95%;
  - `ocenka_capacity_unsafe_210m`: warn, если `SAFE=0`.
- **Forecast WARNING в journal/alerts.log** (`ocenka_capacity_forecast_warning`): `SAFE=0`
  или HDD/peak >85% или `/` >75% на 210M (cooldown 6 ч).
- Gauges: `ocenka.disk.root_used_pct`, `ocenka.disk.hdd_used_pct`,
  `ocenka.capacity.hdd_forecast_pct_210m`, `..._peak_...`, `...root_forecast_pct_210m`,
  `...hdd_free_gb_210m`, `...full_backup_gb_210m`, `...safe`.

## Текущий прогноз (снимок 18:20:39 UTC, версий 8 612 170)

- **210M: SAFE=1** — PG 728.5 GiB; full 111.93 GiB (2 weekly = 223.9); CH volume 270.4 GiB;
  HDD **52.08%** (peak 58.18%), free 878.3 GiB, preflight 189.9 GiB; `/` **75.79%**;
  после очистки Docker reclaimable (65.34 GiB) `/` = 61.76%.
- **Узкое место — `/`**, не HDD: 85% на `/` без очистки достигается на **~244.5M** версий,
  после очистки — на **~297M**; на 250M `/` 86.47% → SAFE=0; на 300M HDD ещё 74.23%
  (peak 82.95%), но `/` 99.83%.
- HDD 85% порог: steady ~343.8M, peak full ~307.4M, preflight ~343.0M.
- Off-host `D:` 150.3 GiB free не вместит финальные full (5×~112 GiB ≈ 560 GiB):
  нужен внешний диск ≥500–600 GiB либо CoreOnly/AutoCoreFallback.

**Текущее состояние алертов после установки (18:25–18:27 UTC):**
- 6/6 capacity alarms загружены; `ocenka_capacity_forecast_root_210m` = **WARNING (75.79%)** —
  ожидаемое раннее предупреждение по узкому месту `/`; `unsafe` и HDD-алерты — CLEAR.
- 5/5 ADS alarms (stall, failed, inactive_incomplete, finalize_failed, completion_pending) — CLEAR.
- `alerts.log`: `ocenka_capacity_forecast_warning` записан 18:25:56 UTC.
- Docker cleanup **не выполнялся** (решение владельца); данные не удалялись.

## Проверка

```bash
# на сервере
sudo /opt/ocenka/scripts/server/ocenka-capacity-forecast.sh | tail -8
sudo /opt/ocenka/scripts/server/ocenka-disk-guard.sh
curl -s 'http://127.0.0.1:19999/api/v1/alarms?all' | grep -o 'ocenka_[a-z0-9_]*' | sort -u
systemctl list-timers ocenka-capacity-forecast.timer ocenka-disk-guard.timer

# синтетическая проверка ранних порогов/cooldown (без пауз/изменений; state в /tmp)
sudo env OCENKA_ALERT_LOG=/tmp/disk-early-test.log \
  OCENKA_DISK_EARLY_STATE_DIR=/tmp/disk-early-state OCENKA_DISK_GUARD_DRY_RUN=1 \
  OCENKA_DISK_EARLY_WARN="1 2" OCENKA_CAPACITY_FORECAST_FILE=/tmp/test-forecast.env \
  OCENKA_STATSD_PORT=18125 bash scripts/server/ocenka-disk-guard.sh
# Проверено 17.12 18:18 UTC: 5 предупреждений (4 по порогам + forecast), повторный запуск
# в пределах cooldown не добавил строк (5 → 5). Временные файлы удалены.
```

## Действия при срабатывании

1. `ocenka_capacity_forecast_root_210m` WARNING (сейчас): до подхода к ~220–240M очистить
   Docker reclaimable (volumes ~52.7 GiB, images ~8.9, cache ~3.7) **после проверки**, что
   тома не нужны (старые restore/тестовые); либо перенести CH volume на HDD/расширить `/`.
2. `SAFE=0` / WARNING >85%: не останавливать импорт вручную без необходимости — guard сам
   поставит паузу при 85% текущего usage; при этом resume только вручную после очистки.
3. HDD >70/80%: проверить бэкапы (`scripts/server/backup.sh` preflight), `du` состояния,
   план внешнего диска; off-host full требует ≥500–600 GiB.
4. После очистки/изменений перезапустить `ocenka-capacity-forecast.sh` (или дождаться
   hourly timer) и убедиться, что алерты вернулись в CLEAR.

## Ограничения

- Прогноз — линейная экстраполяция по текущей категорийной смеси (±15–20%); не измерение
  на 210M.
- Ранние WARNING по `/` — прогнозные (75.79% на 210M), не текущая нехватка места
  (сейчас `/` ≈20%, HDD ≈2.2%).
- Автоматическая очистка не реализована намеренно: удаление Docker-томов необратимо.
