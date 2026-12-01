package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/shopspring/decimal"

	"ocenka/libs/go/httpx"
	"ocenka/services/control/internal/db"
	"ocenka/services/control/internal/model"
)

var operationPattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,119}$`)

const maxQuotaUnits = 1e15

// Reserve атомарно резервирует квоту по операции. Повтор с тем же
// idempotency_key не списывает дважды и возвращает исходное резервирование.
func (s *Service) Reserve(ctx context.Context, in ReserveInput) (*ReservationView, error) {
	tenantID, err := db.UUID(in.TenantID)
	if err != nil {
		return nil, unprocessable("validation_error", "Некорректный tenant_id",
			[]httpx.FieldError{fieldError("tenant_id", "invalid_uuid", "Ожидается UUID")})
	}
	operation := strings.TrimSpace(in.Operation)
	if !operationPattern.MatchString(operation) {
		return nil, unprocessable("validation_error", "Некорректная операция квоты",
			[]httpx.FieldError{fieldError("operation", "invalid", "Ожидается имя операции вида market.import.rows")})
	}
	key := strings.TrimSpace(in.IdempotencyKey)
	if len(key) < 8 || len(key) > 200 {
		return nil, unprocessable("validation_error", "Некорректный idempotency_key",
			[]httpx.FieldError{fieldError("idempotency_key", "invalid", "Длина ключа — от 8 до 200 символов")})
	}
	units, err := parseUnits(in.Units, "units")
	if err != nil {
		return nil, err
	}

	return db.InTenantValue(ctx, s.pool, tenantID, in.ActorID, func(ctx context.Context, tx pgx.Tx) (*ReservationView, error) {
		// Сериализация резервирований по (tenant, operation): проверка лимита и
		// вставка выполняются под одним advisory-lock, гонки за остаток нет.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
			tenantID+":"+operation); err != nil {
			return nil, internalErr(fmt.Errorf("acquire quota lock: %w", err))
		}

		existing, err := s.reservationByKey(ctx, tx, tenantID, key)
		switch {
		case err == nil:
			quotaOperations.WithLabelValues("reserve", "replay").Inc()
			return s.reservationView(ctx, tx, tenantID, *existing, true)
		case !errors.Is(err, db.ErrNotFound):
			return nil, internalErr(err)
		}

		limits, periodStart, periodEnd, err := s.loadPlanQuota(ctx, tx, tenantID)
		if errors.Is(err, db.ErrNotFound) {
			return nil, conflict("subscription_required", "У организации нет активной подписки")
		}
		if err != nil {
			return nil, internalErr(err)
		}
		quota, ok := limits[operation]
		if !ok {
			return nil, unprocessable("unknown_quota_operation",
				"Операция отсутствует в тарифе организации",
				[]httpx.FieldError{fieldError("operation", "unknown", "Тариф не задаёт лимит для этой операции")})
		}
		used, reserved, err := s.usageForOperation(ctx, tx, tenantID, operation, periodStart, periodEnd)
		if err != nil {
			return nil, internalErr(err)
		}
		if quotaExceeded(quota.Limit, used, reserved, units) {
			quotaOperations.WithLabelValues("reserve", "exceeded").Inc()
			return nil, conflict("quota_exceeded", fmt.Sprintf(
				"Превышен лимит квоты %s: лимит %s, использовано %s, зарезервировано %s, запрошено %s",
				operation, quota.Limit.String(), used.String(), reserved.String(), units.String()))
		}

		var r model.Reservation
		if err := tx.QueryRow(ctx, `
			INSERT INTO quota_reservations (tenant_id, operation, units, idempotency_key, state)
			VALUES ($1::uuid, $2, $3::numeric, $4, 'reserved')
			RETURNING id::text, tenant_id::text, operation, units::text, idempotency_key, state, created_at`,
			tenantID, operation, units.String(), key).
			Scan(&r.ID, &r.TenantID, &r.Operation, &r.Units, &r.IdempotencyKey, &r.State, &r.CreatedAt); err != nil {
			if db.IsUniqueViolation(err) {
				// Конкурентный повтор с тем же ключом: возвращаем исходное.
				again, ferr := s.reservationByKey(ctx, tx, tenantID, key)
				if ferr == nil {
					quotaOperations.WithLabelValues("reserve", "replay").Inc()
					return s.reservationView(ctx, tx, tenantID, *again, true)
				}
			}
			return nil, internalErr(fmt.Errorf("insert reservation: %w", err))
		}
		if err := s.appendLedger(ctx, tx, tenantID, operation, units, r.ID, "reserve", in.ActorID); err != nil {
			return nil, internalErr(err)
		}
		if err := s.writeAudit(ctx, tx, AuditEntry{
			TenantID: tenantID, ActorID: in.ActorID, Action: "quota.reserve",
			TargetType: "quota_reservation", TargetID: r.ID, Result: model.AuditSuccess,
			Metadata: map[string]any{
				"operation": operation, "units": units.String(),
				"idempotency_key": key,
			},
		}); err != nil {
			return nil, internalErr(err)
		}
		quotaOperations.WithLabelValues("reserve", "ok").Inc()
		return s.reservationView(ctx, tx, tenantID, r, false)
	})
}

// Commit подтверждает резервирование (полностью или частично).
func (s *Service) Commit(ctx context.Context, in CommitInput) (*ReservationView, error) {
	tenantID, err := db.UUID(in.TenantID)
	if err != nil {
		return nil, unprocessable("validation_error", "Некорректный tenant_id",
			[]httpx.FieldError{fieldError("tenant_id", "invalid_uuid", "Ожидается UUID")})
	}
	reservationID, err := db.UUID(in.ReservationID)
	if err != nil {
		return nil, unprocessable("validation_error", "Некорректный reservation_id",
			[]httpx.FieldError{fieldError("reservation_id", "invalid_uuid", "Ожидается UUID")})
	}
	var units *decimal.Decimal
	if strings.TrimSpace(in.Units) != "" {
		u, err := parseUnits(in.Units, "units")
		if err != nil {
			return nil, err
		}
		units = &u
	}
	if tenantID == model.SystemTenantID {
		return nil, forbidden("system_tenant_protected", "Системная организация не использует квоты")
	}

	return db.InTenantValue(ctx, s.pool, tenantID, in.ActorID, func(ctx context.Context, tx pgx.Tx) (*ReservationView, error) {
		r, err := s.lockReservation(ctx, tx, tenantID, reservationID)
		if errors.Is(err, db.ErrNotFound) {
			return nil, notFound("reservation_not_found", "Резервирование не найдено")
		}
		if err != nil {
			return nil, internalErr(err)
		}
		switch r.State {
		case model.StateCommitted:
			quotaOperations.WithLabelValues("commit", "replay").Inc()
			return s.reservationView(ctx, tx, tenantID, *r, true)
		case model.StateReleased:
			return nil, conflict("reservation_released", "Резервирование уже освобождено")
		}
		commitUnits := r.Units
		if units != nil {
			if units.GreaterThan(r.Units) {
				return nil, unprocessable("units_exceed_reserved", "Нельзя подтвердить больше, чем зарезервировано",
					[]httpx.FieldError{fieldError("units", "too_large", "units превышает зарезервированное количество")})
			}
			commitUnits = *units
		}
		if _, err := tx.Exec(ctx, `
			UPDATE quota_reservations
			SET state = 'committed', committed_units = $2::numeric, settled_at = now()
			WHERE id = $1::uuid AND state = 'reserved'`, reservationID, commitUnits.String()); err != nil {
			return nil, internalErr(fmt.Errorf("commit reservation: %w", err))
		}
		if err := s.appendLedger(ctx, tx, tenantID, r.Operation, commitUnits, reservationID, "commit", in.ActorID); err != nil {
			return nil, internalErr(err)
		}
		if err := s.writeAudit(ctx, tx, AuditEntry{
			TenantID: tenantID, ActorID: in.ActorID, Action: "quota.commit",
			TargetType: "quota_reservation", TargetID: reservationID, Result: model.AuditSuccess,
			Metadata: map[string]any{
				"operation": r.Operation, "units": commitUnits.String(),
				"reserved_units": r.Units.String(),
			},
		}); err != nil {
			return nil, internalErr(err)
		}
		quotaOperations.WithLabelValues("commit", "ok").Inc()
		updated, err := s.lockReservation(ctx, tx, tenantID, reservationID)
		if err != nil {
			return nil, internalErr(err)
		}
		return s.reservationView(ctx, tx, tenantID, *updated, false)
	})
}

// Release освобождает резервирование при окончательной ошибке.
func (s *Service) Release(ctx context.Context, in ReleaseInput) (*ReservationView, error) {
	tenantID, err := db.UUID(in.TenantID)
	if err != nil {
		return nil, unprocessable("validation_error", "Некорректный tenant_id",
			[]httpx.FieldError{fieldError("tenant_id", "invalid_uuid", "Ожидается UUID")})
	}
	reservationID, err := db.UUID(in.ReservationID)
	if err != nil {
		return nil, unprocessable("validation_error", "Некорректный reservation_id",
			[]httpx.FieldError{fieldError("reservation_id", "invalid_uuid", "Ожидается UUID")})
	}
	return db.InTenantValue(ctx, s.pool, tenantID, in.ActorID, func(ctx context.Context, tx pgx.Tx) (*ReservationView, error) {
		r, err := s.lockReservation(ctx, tx, tenantID, reservationID)
		if errors.Is(err, db.ErrNotFound) {
			return nil, notFound("reservation_not_found", "Резервирование не найдено")
		}
		if err != nil {
			return nil, internalErr(err)
		}
		switch r.State {
		case model.StateReleased:
			quotaOperations.WithLabelValues("release", "replay").Inc()
			return s.reservationView(ctx, tx, tenantID, *r, true)
		case model.StateCommitted:
			return nil, conflict("reservation_committed", "Резервирование уже подтверждено и не может быть освобождено")
		}
		if _, err := tx.Exec(ctx, `
			UPDATE quota_reservations SET state = 'released', settled_at = now()
			WHERE id = $1::uuid AND state = 'reserved'`, reservationID); err != nil {
			return nil, internalErr(fmt.Errorf("release reservation: %w", err))
		}
		if err := s.appendLedger(ctx, tx, tenantID, r.Operation, r.Units, reservationID, "release", in.ActorID); err != nil {
			return nil, internalErr(err)
		}
		if err := s.writeAudit(ctx, tx, AuditEntry{
			TenantID: tenantID, ActorID: in.ActorID, Action: "quota.release",
			TargetType: "quota_reservation", TargetID: reservationID, Result: model.AuditSuccess,
			Metadata: map[string]any{"operation": r.Operation, "units": r.Units.String()},
		}); err != nil {
			return nil, internalErr(err)
		}
		quotaOperations.WithLabelValues("release", "ok").Inc()
		updated, err := s.lockReservation(ctx, tx, tenantID, reservationID)
		if err != nil {
			return nil, internalErr(err)
		}
		return s.reservationView(ctx, tx, tenantID, *updated, false)
	})
}

// ---------------------------------------------------------------- helpers

func (s *Service) reservationByKey(ctx context.Context, q db.Querier, tenantID, key string) (*model.Reservation, error) {
	return s.scanReservation(ctx, q, `
		SELECT id::text, tenant_id::text, operation, units::text,
		       coalesce(committed_units, 0)::text, idempotency_key, state, created_at, settled_at
		FROM quota_reservations
		WHERE tenant_id = $1::uuid AND idempotency_key = $2`, tenantID, key)
}

func (s *Service) lockReservation(ctx context.Context, q db.Querier, tenantID, id string) (*model.Reservation, error) {
	return s.scanReservation(ctx, q, `
		SELECT id::text, tenant_id::text, operation, units::text,
		       coalesce(committed_units, 0)::text, idempotency_key, state, created_at, settled_at
		FROM quota_reservations
		WHERE tenant_id = $1::uuid AND id = $2::uuid
		FOR UPDATE`, tenantID, id)
}

func (s *Service) scanReservation(ctx context.Context, q db.Querier, query string, args ...any) (*model.Reservation, error) {
	var (
		r         model.Reservation
		units     string
		committed string
		settled   pgtype.Timestamptz
	)
	err := q.QueryRow(ctx, query, args...).Scan(
		&r.ID, &r.TenantID, &r.Operation, &units,
		&committed, &r.IdempotencyKey, &r.State, &r.CreatedAt, &settled)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, db.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("load reservation: %w", err)
	}
	r.Units = db.Dec(units)
	r.CommittedUnits = db.Dec(committed)
	r.SettledAt = db.Time(settled)
	return &r, nil
}

func (s *Service) reservationView(ctx context.Context, q db.Querier, tenantID string, r model.Reservation, replay bool) (*ReservationView, error) {
	quota, err := s.quotaForOperation(ctx, q, tenantID, r.Operation)
	if err != nil {
		return nil, err
	}
	v := &ReservationView{
		ReservationID:    r.ID,
		TenantID:         r.TenantID,
		Operation:        r.Operation,
		Units:            r.Units.String(),
		State:            r.State,
		IdempotencyKey:   r.IdempotencyKey,
		IdempotentReplay: replay,
		Quota:            quota,
		CreatedAt:        r.CreatedAt,
		SettledAt:        r.SettledAt,
	}
	if !r.CommittedUnits.IsZero() {
		v.CommittedUnits = r.CommittedUnits.String()
	}
	return v, nil
}

// quotaForOperation отдаёт текущий срез лимита по одной операции.
func (s *Service) quotaForOperation(ctx context.Context, q db.Querier, tenantID, operation string) (QuotaView, error) {
	out := QuotaView{Operation: operation, Limit: "0", Used: "0", Reserved: "0", Remaining: "0"}
	limits, periodStart, periodEnd, err := s.loadPlanQuota(ctx, q, tenantID)
	if err != nil && !errors.Is(err, db.ErrNotFound) {
		return out, err
	}
	limit := decimal.Zero
	if l, ok := limits[operation]; ok {
		limit = l.Limit
	}
	used, reserved, err := s.usageForOperation(ctx, q, tenantID, operation, periodStart, periodEnd)
	if err != nil {
		return out, err
	}
	remaining := quotaRemaining(limit, used, reserved)
	out.Limit = limit.String()
	out.Used = used.String()
	out.Reserved = reserved.String()
	out.Remaining = remaining.String()
	out.PeriodStart = periodStart
	out.PeriodEnd = periodEnd
	return out, nil
}

// quotaExceeded сообщает, выходит ли запрос за лимит с учётом уже
// подтверждённого потребления и активных резервирований.
func quotaExceeded(limit, used, reserved, requested decimal.Decimal) bool {
	return used.Add(reserved).Add(requested).GreaterThan(limit)
}

// quotaRemaining считает остаток лимита (не меньше нуля).
func quotaRemaining(limit, used, reserved decimal.Decimal) decimal.Decimal {
	rem := limit.Sub(used).Sub(reserved)
	if rem.IsNegative() {
		return decimal.Zero
	}
	return rem
}

// usageForOperation считает подтверждённое потребление за период и
// зарезервированное (ещё не подтверждённое) количество.
func (s *Service) usageForOperation(ctx context.Context, q db.Querier, tenantID, operation string, periodStart, periodEnd time.Time) (decimal.Decimal, decimal.Decimal, error) {
	var usedRaw, reservedRaw string
	err := q.QueryRow(ctx, `
		SELECT
			(SELECT coalesce(sum(units), 0)::text
			 FROM usage_ledger
			 WHERE tenant_id = $1::uuid AND operation = $2 AND event = 'commit'
			   AND created_at >= $3 AND created_at < $4),
			(SELECT coalesce(sum(units), 0)::text
			 FROM quota_reservations
			 WHERE tenant_id = $1::uuid AND operation = $2 AND state = 'reserved')`,
		tenantID, operation, periodStart, periodEnd).Scan(&usedRaw, &reservedRaw)
	if err != nil {
		return decimal.Zero, decimal.Zero, fmt.Errorf("quota usage: %w", err)
	}
	return db.Dec(usedRaw), db.Dec(reservedRaw), nil
}

func (s *Service) appendLedger(ctx context.Context, tx pgx.Tx, tenantID, operation string, units decimal.Decimal, reservationID, event, actorID string) error {
	if _, err := tx.Exec(ctx, `
		INSERT INTO usage_ledger (tenant_id, operation, units, reservation_id, event, actor_id)
		VALUES ($1::uuid, $2, $3::numeric, $4::uuid, $5, nullif($6::text, '')::uuid)`,
		tenantID, operation, units.String(), reservationID, event, actorID); err != nil {
		return fmt.Errorf("append usage ledger: %w", err)
	}
	return nil
}

// parseUnits разбирает decimal-строку количества и проверяет границы.
func parseUnits(raw, field string) (decimal.Decimal, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return decimal.Zero, unprocessable("validation_error", "Количество обязательно",
			[]httpx.FieldError{fieldError(field, "required", "Укажите количество в units")})
	}
	d, err := decimal.NewFromString(raw)
	if err != nil {
		return decimal.Zero, unprocessable("validation_error", "Некорректное количество",
			[]httpx.FieldError{fieldError(field, "invalid", "Ожидается десятичное число")})
	}
	d = d.Round(3)
	if !d.IsPositive() {
		return decimal.Zero, unprocessable("validation_error", "Количество должно быть больше нуля",
			[]httpx.FieldError{fieldError(field, "out_of_range", "units > 0")})
	}
	if d.GreaterThan(decimal.NewFromFloat(maxQuotaUnits)) {
		return decimal.Zero, unprocessable("validation_error", "Слишком большое количество",
			[]httpx.FieldError{fieldError(field, "out_of_range", "units слишком велико")})
	}
	return d, nil
}
