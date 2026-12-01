# ADR-0007: ClickHouse — основное хранилище рынка; PostgreSQL — метаданные

**Статус:** принято  
**Дата:** 2026-11-25

**Контекст:** ТЗ §4.3.1–4.3.3 требует ClickHouse как обязательное основное
хранилище рыночных наблюдений и аналитики, PostGIS — справочные геометрии,
S3+Parquet — Data Lake, PostgreSQL — только источники/партии/checkpoints/
манифесты/outbox. Полный массив наблюдений в PostgreSQL дублировать нельзя.

**Решение:**
1. `listings_history` (наблюдения), `listings_current` (последняя опубликованная
   версия объявления), `market_aggregates` (витрины), `ingest_staging`
   (неопубликованные данные) — в ClickHouse, БД `market`.
2. Партиционирование `toYYYYMM(observed_at)`, сортировка по
   `(scope_key, region_id, city_id, property_type, deal_type, observed_at, listing_id, observation_id)`
   как стартовая гипотеза; окончательный выбор подтверждается EXPLAIN и
   бенчмарком (см. `docs/performance/MARKET_BENCHMARK.md`).
3. `observation_id` — детерминированный sha256 от канонической идентичности
   источника и версии наблюдения, а не random UUID: повторная обработка того же
   наблюдения даёт тот же ID (устойчиво к окну дедупликации ClickHouse).
4. Публикация партии: staging → сверка счётчиков → манифест/watermark в
   PostgreSQL → видимость в поиске. Неопубликованные партии исключены из выдачи
   фильтром по batch/watermark (без тяжёлого JOIN на каждый запрос).
5. Доступ: отдельные роли `market_migrator` (DDL/GRANT) и `market_app`
   (SELECT/INSERT, лимиты памяти/времени/строк). Наружу ClickHouse не публикуется.

**Следствия:** другие сервисы получают рыночные данные только через Market API
и события; прямых подключений к ClickHouse из core/valuation/intelligence нет.
