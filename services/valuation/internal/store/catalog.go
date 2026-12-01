package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"ocenka/services/valuation/internal/methodology"
)

// SyncCatalog приводит каталог в БД к определениям кода сервиса.
//
// Требует DSN владельца схемы (MIGRATE_DB_URL), потому что runtime-роль не имеет
// INSERT на methods/method_versions. Версии неизменяемы: если версия уже есть и
// её checksum отличается, синхронизация завершается ошибкой — это защита от
// тихой подмены формулы (нужна новая версия методики).
func SyncCatalog(ctx context.Context, ownerDSN string, defs []methodology.Definition) (int, error) {
	conn, err := pgx.Connect(ctx, ownerDSN)
	if err != nil {
		return 0, fmt.Errorf("connect for catalog sync: %w", err)
	}
	defer func() { _ = conn.Close(context.Background()) }()

	tx, err := conn.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()

	inserted := 0
	for _, def := range defs {
		if _, err := tx.Exec(ctx, `
INSERT INTO methods (code, name, domain, approach, status)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (code) DO UPDATE
SET name = EXCLUDED.name, domain = EXCLUDED.domain, approach = EXCLUDED.approach, status = EXCLUDED.status`,
			def.Code, def.Name, def.Domain, def.Approach, def.Status); err != nil {
			return 0, fmt.Errorf("upsert method %s: %w", def.Code, err)
		}

		var existingChecksum string
		err := tx.QueryRow(ctx, `
SELECT checksum FROM method_versions WHERE method_code = $1 AND version = $2`,
			def.Code, def.Version).Scan(&existingChecksum)
		switch {
		case err == nil:
			if existingChecksum != def.Checksum {
				return 0, fmt.Errorf(
					"method %s v%d already exists with checksum %s, code provides %s: изменилась формула без новой версии",
					def.Code, def.Version, existingChecksum, def.Checksum)
			}
			continue
		case !errors.Is(err, pgx.ErrNoRows):
			return 0, fmt.Errorf("check method version %s v%d: %w", def.Code, def.Version, err)
		}

		spec, err := json.Marshal(def.Spec)
		if err != nil {
			return 0, fmt.Errorf("marshal spec %s: %w", def.Code, err)
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO method_versions (id, method_code, version, spec, source_note, checksum)
VALUES ($1, $2, $3, $4::jsonb, $5, $6)`,
			uuid.New(), def.Code, def.Version, string(spec), def.SourceNote, def.Checksum); err != nil {
			return 0, fmt.Errorf("insert method version %s v%d: %w", def.Code, def.Version, err)
		}
		inserted++
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return inserted, nil
}
