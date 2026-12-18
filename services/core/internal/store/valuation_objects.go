package store

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"ocenka/libs/go/httpx"
)

// ProjectAssetGeom — ревизия проекта и координаты объекта оценки (для карточки
// объекта и расстояния до аналога). Read-only.
func (s *Store) ProjectAssetGeom(ctx context.Context, p Principal, projectID uuid.UUID) (int, *float64, *float64, error) {
	var revision int
	var lat, lon *float64
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		project, err := readProject(ctx, tx, p.TenantID, projectID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return httpx.NotFound("project_not_found", "Проект не найден")
			}
			return err
		}
		revision = project.Revision
		asset, err := primaryAsset(ctx, tx, p.TenantID, project.ID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return err
		}
		lat, lon = asset.Lat, asset.Lon
		return nil
	})
	return revision, lat, lon, err
}
