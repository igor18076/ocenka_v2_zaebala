package chstore

import (
	"context"
	"fmt"
	"time"

	"ocenka/services/market/internal/domain"
)

// StreamObservations читает наблюдения потоково и отдаёт их по одному
// колбэку — для экспорта ML-датасетов и Parquet-выгрузок без загрузки выборки
// в память.
//
// ВНИМАНИЕ: экспорт сознательно не сортирует по score и не использует keyset:
// это batch-операция, ограниченная maxRows. Порядок — observed_at,
// observation_id (детерминированный).
func (s *Store) StreamObservations(ctx context.Context, req domain.SearchRequest, maxRows int64, fn func(domain.Observation) error) (int64, error) {
	fb, err := BuildFilter(req)
	if err != nil {
		return 0, err
	}
	where, args := fb.Where()
	if maxRows <= 0 {
		maxRows = 10_000_000
	}
	query := fmt.Sprintf(`SELECT %s, attributes, description
		FROM market.listings_history FINAL WHERE %s
		ORDER BY observed_at, observation_id
		LIMIT %d`, searchColumns, where, maxRows)
	rows, err := s.conn.Query(ctx, query, args...)
	if err != nil {
		return 0, fmt.Errorf("stream observations: %w", err)
	}
	defer rows.Close()
	var n int64
	for rows.Next() {
		o, err := scanObservation(rows, true, true)
		if err != nil {
			return n, err
		}
		if err := fn(o); err != nil {
			return n, err
		}
		n++
	}
	return n, rows.Err()
}

// CutoffFilter применяет cutoff к запросу экспорта: наблюдения позже cutoff не
// попадают в датасет (защита от leakage при temporal split).
func CutoffFilter(req *domain.SearchRequest, cutoff time.Time) {
	if cutoff.IsZero() {
		return
	}
	asOf := cutoff.UTC()
	req.Filters.AsOf = &asOf
}
