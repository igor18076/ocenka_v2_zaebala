# Приёмка AC29: SLO на 160 млн наблюдений

Документ описывает, как провести приёмочный прогон и какие числа считать
проходными. **Прогон не выполнялся**: на dev-стенде 16 ГБ RAM и 245 ГБ диска,
160M туда не помещаются. AC29 остаётся `blocked`, пока этот сценарий не будет
выполнен на выделенном стенде.

## Предусловия

| Ресурс | Минимум | Рекомендуется |
|---|---|---|
| CPU | 16 vCPU | 32 vCPU |
| RAM | 64 GiB | 128 GiB |
| Диск | 1.5 TB NVMe | 3 TB NVMe |
| ClickHouse | single-node | 2–3 узла, шардирование по региону |
| Компоуз | этот репозиторий, профиль prod | + мониторинг (Prometheus/Grafana) |

Подготовка:

```bash
cp .env.example .env && $EDITOR .env      # пароли, OIDC_DEV_USER_PASSWORD
make bootstrap && make up
docker compose run --rm -e MIGRATE_DB_URL="postgres://ocenka_market_owner:...@postgres:5432/ocenka_market?sslmode=disable" market migrate
```

## Preflight

```bash
bash scripts/stand-preflight.sh        # проверки ресурсов/секретов/миграций
bash scripts/stand-preflight.sh --run  # проверки + прогон 160M
```

Preflight не запускает прогон, если стенд заведомо не подходит (ядра, RAM, диск,
секреты, здоровье контейнеров, версия ClickHouse, применённые миграции).
Топология, варианты шардирования и разбор сбоев — `docs/runbooks/STAND_160M.md`.

## Прогон

```bash
# 160M строк, 50 итераций бенчмарка, отчёт в docs/performance
bash scripts/market-scale-test.sh \
  --scale 160000000 --seed 42 --iterations 50 \
  --report docs/performance/market-scale-160m.json
```

Скрипт: генерация → импорт партиями (backpressure, resume при 503) → ожидание
публикации → бенчмарк 6 профилей → JSON-отчёт (партии, принятые строки,
скорость, парты, партиции, размер).

Дополнительно снять:

```sql
-- размеры и парты по таблицам
SELECT table, sum(rows) rows, formatReadableSize(sum(bytes_on_disk)) on_disk
FROM system.parts WHERE database='market' AND active GROUP BY table;
-- состояние merge/партов
SELECT count() parts, count(DISTINCT partition) partitions FROM system.parts
WHERE database='market' AND table='listings_history' AND active;
-- память и время запросов за прогон
SELECT max(memory_usage), round(avg(query_duration_ms)) FROM system.query_log
WHERE type='QueryFinish' AND event_time > now() - INTERVAL 2 HOUR
  AND query LIKE '%market.listings_history%' AND query NOT LIKE '%system%';
```

## Критерии приёмки

| AC | Метрика | Порог | Как измеряется |
|---|---|---|---|
| AC25 | поиск p95 (профили narrow/wide/geo/as_of) | **≤ 2 000 мс** | `market-bench` в отчёте прогона |
| AC28 | импорт 160M без ошибок, `failed=0` | 100 % партий published | JSON-отчёт |
| AC28 | память запросов поиска | **≤ 8 ГиБ** (лимит 10 ГиБ) | `system.query_log.memory_usage` |
| AC29 | аналитика по витрине p95 | **≤ 5 000 мс** | `/analytics/aggregated` в бенчмарке |
| AC29 | отсутствие OOM/рестартов | 0 рестартов market/clickhouse | `docker compose ps`, логи |
| AC29 | деградация партов | нет роста > 10 000 активных партов | `system.parts` |

Ориентиры с прогонов 13.7M и 43.5M (для сравнения, не норматив):

```text
                       13.7M      43.5M
search_narrow           416 мс     858 мс (p95 1 139)
search_wide             479 мс    1 272 мс (p95 1 501)
search_geo              491 мс    1 038 мс (p95 1 135)
search_historical_asof  412 мс      944 мс (p95 1 037)
analytics (история)     3.8 с      10.1 с
память запросов поиска  max 214 МиБ
районы (витрина)         —          55–102 мс
CSV-экспорт (витрина)    —          ~0.1 с
импорт                   ~15 тыс/с  ~8.3 тыс/с (4 воркера, 12 ядер)
```

Рост объёма ×3.2 дал рост задержки ×1.8–2.7 (сублинейно). Если экстраполировать
на 160M при концентрации в одном регионе, narrow ≈ 3–4 с — SLO 2 с не
выполняется. При сегментации 160M по 160 регионам (≈1M на регион) ожидается
200–900 мс — SLO выполняется. Это гипотеза для стенда.

### Нижняя граница: 103.6M (query-level, §22)

```text
search_narrow   1376 мс (p95 1473)
search_wide     1642 мс (p95 1831)   <- худший p95, SLO <= 2 с выполняется
search_geo      1473 мс (p95 1728)
search_as_of    1355 мс (p95 1518)
analytics       10.1 с (история, не для дашбордов)
```

Данные: 43.5M через ETL + 60M вставлены `INSERT ... SELECT` из `numbers()`
(источник `syn100`) — проверка именно запросов, не импорта. Рост 43.5M→103.6M
(×2.4 объёма) дал ×1.22 задержки. Значит для 160M ожидаемый диапазон
**1.8–2.2 с** при той же схеме; на стенде он либо подтвердит SLO, либо покажет
необходимость региональной сегментации.

## Что считается провалом

- p95 поиска > 2 с хотя бы на одном профиле при 160M;
- память запросов > 10 ГиБ (лимит ClickHouse-соединения) или OOM;
- число активных партов растёт без merge (нужен контроль `parts_to_throw_insert`);
- ошибки импорта (failed>0) или потеря партий (проверить `import_queue` пуст,
  `published` = числу загруженных);
- аналитика по витрине > 5 с.

## Если провал

1. Сегментация: увеличить число регионов в генераторе (сейчас 5) и убедиться,
   что время ∝ объёму региона, а не всего массива (`MARKET_BENCHMARK.md` §12).
2. Шардирование ClickHouse по региону (`docs/runbooks/MARKET_SCALE_TEST.md`).
3. Для аналитики — только витрина (`/analytics/aggregated`), история — с
   обязательным региональным фильтром.

## Ссылки

- `scripts/market-scale-test.sh` — сценарий прогона;
- `docs/performance/MARKET_BENCHMARK.md` §11–17 — замеры и выводы;
- `docs/adr/ADR-0011-region-partitioning.md` — партиционирование;
- `docs/runbooks/MARKET_SCALE_TEST.md` — требования к стенду и оценка диска.
> **Примечание.** Сгенерированные артефакты тестовых прогонов (JSON-отчёты и образцы отчётов) удалены из репозитория по требованию владельца: данные будут загружаться из реального источника. Числа и методика в этом документе сохранены как исторические результаты тестового стенда.
