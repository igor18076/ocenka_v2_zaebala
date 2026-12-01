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
