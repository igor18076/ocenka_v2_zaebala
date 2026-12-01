package store

import (
	"context"

	"github.com/jackc/pgx/v5"

	"ocenka/services/core/internal/domain"
)

// ProjectStats — KPI дашборда (legacy CTL-13) и последние проекты.
type ProjectStats struct {
	Total     int            `json:"total"`
	Active    int            `json:"active"`
	InReview  int            `json:"in_review"`
	Finalized int            `json:"finalized"`
	Archived  int            `json:"archived"`
	ByStatus  map[string]int `json:"by_status"`
	Recent    []Project      `json:"recent"`
}

// ProjectStats считает счётчики проектов тенанта и отдаёт последние 5.
// Счётчики считаются SQL-ом (а не по странице списка), чтобы дашборд не врал
// при большом числе проектов.
func (s *Store) ProjectStats(ctx context.Context, p Principal) (*ProjectStats, error) {
	stats := &ProjectStats{ByStatus: map[string]int{}, Recent: []Project{}}
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT status, count(*) FROM projects WHERE tenant_id = $1 GROUP BY status`, p.TenantID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var status string
			var n int
			if err := rows.Scan(&status, &n); err != nil {
				rows.Close()
				return err
			}
			stats.ByStatus[status] = n
			stats.Total += n
			switch domain.Status(status) {
			case domain.StatusFinalized:
				stats.Finalized += n
			case domain.StatusArchived:
				stats.Archived += n
			case domain.StatusEvidenceReview, domain.StatusComparableReview,
				domain.StatusCalculationReview, domain.StatusReportReview, domain.StatusValidating:
				stats.InReview += n
				stats.Active += n
			default:
				stats.Active += n
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		recent, err := tx.Query(ctx, `SELECT `+projectColumns+` FROM projects
			WHERE tenant_id = $1 ORDER BY updated_at DESC LIMIT 5`, p.TenantID)
		if err != nil {
			return err
		}
		defer recent.Close()
		for recent.Next() {
			project, err := scanProject(recent)
			if err != nil {
				return err
			}
			stats.Recent = append(stats.Recent, *project)
		}
		return recent.Err()
	})
	if err != nil {
		return nil, err
	}
	return stats, nil
}
