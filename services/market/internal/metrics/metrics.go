// Package metrics — метрики Market Data Service (Prometheus).
//
// Покрывают требования §4.3.5: rows/sec, bytes/sec, reject/duplicate counts,
// checkpoint lag, активные parts, p95 запросов, ошибки, очередь.
package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	// RowsTotal — обработанные строки по итогу (accepted/rejected/duplicate).
	RowsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "market_rows_total",
		Help: "Market rows processed by outcome.",
	}, []string{"outcome"})

	// BytesTotal — прочитанные/записанные байты по виду (raw/parquet/quarantine).
	BytesTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "market_bytes_total",
		Help: "Market bytes moved by kind.",
	}, []string{"kind", "direction"})

	// RejectsTotal — отклонённые строки по коду ошибки.
	RejectsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "market_rejects_total",
		Help: "Rejected market rows by error code.",
	}, []string{"code"})

	// DuplicatesTotal — логические дубли.
	DuplicatesTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "market_duplicates_total",
		Help: "Logical duplicate observations skipped.",
	})

	// ImportDuration — длительность импорта партии.
	ImportDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "market_import_duration_seconds",
		Help:    "Batch import duration by final status.",
		Buckets: []float64{1, 5, 15, 30, 60, 120, 300, 600, 1800},
	}, []string{"status"})

	// ImportRowsPerSecond — скорость импорта (гистограмма, не среднее).
	ImportRowsPerSecond = promauto.NewHistogram(prometheus.HistogramOpts{
		Name:    "market_import_rows_per_second",
		Help:    "Batch import throughput (rows/sec at batch end).",
		Buckets: []float64{100, 500, 1000, 5000, 10000, 20000, 50000, 100000},
	})

	// CheckpointLag — возраст самой старой незавершённой партии.
	CheckpointLag = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "market_checkpoint_lag_seconds",
		Help: "Age of the oldest unfinished import batch.",
	})

	// ActiveParts — активные части listings_history.
	ActiveParts = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "market_active_parts",
		Help: "Active ClickHouse parts in listings_history.",
	})

	// QueryDuration — задержка запросов по операции.
	QueryDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "market_query_duration_seconds",
		Help:    "Market query latency by operation.",
		Buckets: []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 30},
	}, []string{"op"})

	// QueryRowsRead — строки, прочитанные запросами (для оценки стоимости).
	QueryRowsRead = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "market_query_rows_read_total",
		Help: "Rows read by market queries.",
	}, []string{"op"})

	// Errors — ошибки операций.
	Errors = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "market_errors_total",
		Help: "Market operation errors.",
	}, []string{"op"})

	// QueueDepth — длина in-process очереди импорта.
	QueueDepth = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "market_import_queue_depth",
		Help: "Import queue depth.",
	})

	// LeasesLost — потерянные lease/fencing (конкурирующие worker'ы).
	LeasesLost = promauto.NewCounter(prometheus.CounterOpts{
		Name: "market_lease_lost_total",
		Help: "Import leases lost to competing workers.",
	})

	// PublishTotal — опубликованные партии.
	PublishTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "market_publish_total",
		Help: "Published batches by scope kind.",
	}, []string{"scope_kind", "result"})
)

// ---------------------------------------------------------------------------
// ADS API импорт (ads-api.ru).

var (
	// ADSApiRequestsTotal — запросы к внешнему API по методу/исходу.
	ADSApiRequestsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "market_ads_api_requests_total",
		Help: "ADS API requests by method and outcome.",
	}, []string{"method", "outcome"})

	// ADSApiRequestDuration — длительность запросов ADS API.
	ADSApiRequestDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "market_ads_api_request_duration_seconds",
		Help:    "ADS API request duration by method.",
		Buckets: []float64{0.1, 0.25, 0.5, 1, 2, 5, 10, 30, 60},
	}, []string{"method"})

	// ADSListingsNewTotal — новые объявления.
	ADSListingsNewTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "market_ads_listings_new_total",
		Help: "ADS listings created.",
	})
	// ADSListingsUpdatedTotal — обновлённые версии.
	ADSListingsUpdatedTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "market_ads_listings_updated_total",
		Help: "ADS listing versions updated/created for existing listings.",
	})
	// ADSListingsSkippedTotal — пропущенные идентичные версии.
	ADSListingsSkippedTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "market_ads_listings_skipped_total",
		Help: "ADS listing versions skipped as duplicates.",
	})
	// ADSListingsTotal — объявлений в базе.
	ADSListingsTotal = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "market_ads_listings_total",
		Help: "ADS listings with data.",
	})
	// ADSImportPaused — импорт на паузе (1/0).
	ADSImportPaused = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "market_ads_import_paused",
		Help: "ADS import paused (1) or active (0).",
	})
	// ADSQueuePending — интервалов в очереди.
	ADSQueuePending = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "market_ads_queue_pending",
		Help: "ADS import intervals pending.",
	})
	// ADSQueueFailed — неуспешных интервалов.
	ADSQueueFailed = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "market_ads_queue_failed",
		Help: "ADS import intervals failed/incomplete.",
	})
	// ADSLastSuccessTimestamp — время последнего успешного запроса (unix).
	ADSLastSuccessTimestamp = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "market_ads_last_success_timestamp_seconds",
		Help: "Timestamp of last successful ADS API request.",
	})
	// ADSSuccessRate24h — доля успешных запросов за 24 часа.
	ADSSuccessRate24h = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "market_ads_success_rate_24h",
		Help: "ADS API success rate over 24h, percent.",
	})
	// ADSRateLimitInterval — текущий интервал лимитера (секунды).
	ADSRateLimitInterval = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "market_ads_rate_limit_interval_seconds",
		Help: "Current ADS rate limiter interval in seconds.",
	})
	// ADSHistoryProgress — прогресс последней исторической загрузки, %.
	ADSHistoryProgress = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "market_ads_history_progress_percent",
		Help: "Progress of the latest historical import job, percent.",
	})
	// ADSBackfillProgress — прогресс полной выгрузки истории (startid), %.
	ADSBackfillProgress = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "market_ads_backfill_progress_percent",
		Help: "Progress of the full ADS history backfill (startid), percent.",
	})
	// ADSBackfillActive — полная выгрузка активна (1/0).
	ADSBackfillActive = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "market_ads_backfill_active",
		Help: "Full ADS backfill has pending/running categories (1) or not (0).",
	})
	// ADSBackfillPages — обработано страниц полной выгрузки.
	ADSBackfillPages = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "market_ads_backfill_pages",
		Help: "Pages processed by the full ADS backfill.",
	})
	// ADSBackfillRowsReceived — строк получено полной выгрузкой.
	ADSBackfillRowsReceived = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "market_ads_backfill_rows_received",
		Help: "Rows received by the full ADS backfill.",
	})
	// ADSBackfillCategoriesDone — завершено категорий полной выгрузки.
	ADSBackfillCategoriesDone = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "market_ads_backfill_categories_done",
		Help: "Categories completed by the full ADS backfill.",
	})
	// ADSBackfillCategoriesTotal — всего задач полной выгрузки (категория+регион).
	ADSBackfillCategoriesTotal = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "market_ads_backfill_categories_total",
		Help: "Total tasks in the full ADS backfill plan.",
	})
	// ADSBackfillFailed — задачи полной выгрузки в статусе failed.
	ADSBackfillFailed = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "market_ads_backfill_failed",
		Help: "Failed tasks in the full ADS backfill plan.",
	})
)
