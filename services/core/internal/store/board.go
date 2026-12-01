package store

import (
	"context"

	"github.com/jackc/pgx/v5"

	"ocenka/services/core/internal/domain"
)

// BoardColumn — колонка канбан-доски (legacy CTL-01).
type BoardColumn struct {
	Key      string    `json:"key"`
	Title    string    `json:"title"`
	Statuses []string  `json:"statuses"`
	Total    int       `json:"total"`
	Items    []Project `json:"items"`
}

// ProjectBoard — доска из шести колонок по этапам оценки.
//
// Десять статусов workflow сгруппированы в шесть колонок, чтобы доска читалась
// человеком; полный статус каждой карточки остаётся в поле status.
func (s *Store) ProjectBoard(ctx context.Context, p Principal, perColumn int) ([]BoardColumn, error) {
	if perColumn <= 0 {
		perColumn = 50
	}
	columns := []BoardColumn{
		{Key: "draft", Title: "Черновик", Statuses: []string{string(domain.StatusDraft)}},
		{Key: "review", Title: "Проверка", Statuses: []string{
			string(domain.StatusEvidenceReview), string(domain.StatusComparableReview)}},
		{Key: "calculation", Title: "Расчёт", Statuses: []string{
			string(domain.StatusCalculating), string(domain.StatusCalculationReview)}},
		{Key: "report", Title: "Отчёт", Statuses: []string{
			string(domain.StatusDrafting), string(domain.StatusValidating)}},
		{Key: "finalization", Title: "Финализация", Statuses: []string{
			string(domain.StatusReportReview), string(domain.StatusFinalizing)}},
		{Key: "done", Title: "Завершён", Statuses: []string{
			string(domain.StatusFinalized), string(domain.StatusArchived)}},
	}

	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		// Счётчики по всем статусам — доска не должна врать про «+N ещё».
		totals := map[string]int{}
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
			totals[status] = n
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		for i := range columns {
			total := 0
			for _, status := range columns[i].Statuses {
				total += totals[status]
			}
			columns[i].Total = total

			items, err := tx.Query(ctx, `SELECT `+projectColumns+` FROM projects
				WHERE tenant_id = $1 AND status = ANY($2)
				ORDER BY updated_at DESC LIMIT $3`, p.TenantID, columns[i].Statuses, perColumn)
			if err != nil {
				return err
			}
			for items.Next() {
				project, err := scanProject(items)
				if err != nil {
					items.Close()
					return err
				}
				columns[i].Items = append(columns[i].Items, *project)
			}
			items.Close()
			if err := items.Err(); err != nil {
				return err
			}
			if columns[i].Items == nil {
				columns[i].Items = []Project{}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return columns, nil
}
