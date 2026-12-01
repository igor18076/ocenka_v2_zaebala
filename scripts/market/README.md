# scripts/market — генерация, benchmark, replay

Вспомогательные скрипты Market Data Service. Все они работают из корня
репозитория и выставляют Go-кеши в `.cache/` (как `scripts/dev/goenv.ps1`).

| Файл | Назначение |
|---|---|
| `generate.ps1` | синтетические данные (`services/market/cmd/gen`): SCALE, SEED, CONCURRENCY, формат, региональный перекос, дубли, ошибки, repeat-партии |
| `benchmark.ps1` | импорт сгенерированных файлов через внутренний API + benchmark профилей (`services/market/cmd/bench`) с сохранением JSON |
| `explain.sql` | `EXPLAIN indexes=1` для профилей поиска/аналитики, current и реестра + bytes/row по `system.parts` |
| `replay.ps1` | повторное проигрывание партии из Parquet-манифестов (`market replay`) |

Примеры:

```powershell
.\scripts\market\generate.ps1 -Scale 100000 -Seed 42 -Format csv -Batches 10
.\scripts\market\generate.ps1 -Scale 100000 -Seed 43 -Format parquet -Batches 10

$env:INTERNAL_SERVICE_TOKEN = '...'
.\scripts\market\benchmark.ps1 -Tenant <uuid> `
  -ImportDir .cache/market-gen/scale-100000-seed-42 -Iterations 50 -Scale 100k

docker compose exec -T clickhouse clickhouse-client --multiquery < scripts/market/explain.sql

.\scripts\market\replay.ps1 -BatchId <uuid> -TenantId <uuid>
```

Правила:

- большие масштабы (160 млн/1 млрд) — только с `-AllowLarge`, на выделенной
  среде, после проверки свободного диска и разрешения владельца ресурсов;
- числа benchmark относятся только к фактически загруженному масштабу; не
  выдавать прогон на 100 тыс. за приёмку на 160 млн;
- данные синтетические (`GEN-*`, справочник `SYN-*`), не эквивалентны
  production.
