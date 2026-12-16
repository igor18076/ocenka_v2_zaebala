package ads

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// rateLimitKey — единственная строка лимитера.
const rateLimitKey = "ads-api"

// Limiter — централизованный rate limiter для всех методов ADS API.
//
// Требование поставщика: не чаще одного запроса в 5 секунд для пользователя.
// Лимит общий для всех процессов и ретраев, поэтому он хранится в PostgreSQL:
// перед каждым запросом транзакция блокирует строку FOR UPDATE, проверяет
// next_allowed_at и переносит его на interval_seconds вперёд. Это исключает
// превышение лимита даже при нескольких экземплярах воркера.
type Limiter struct {
	db     *pgxpool.Pool
	base   time.Duration
	max    time.Duration
	safety time.Duration
}

// NewLimiter создаёт лимитер. base не может быть меньше 5 секунд.
func NewLimiter(db *pgxpool.Pool, base time.Duration) *Limiter {
	if base < 5*time.Second {
		base = 5 * time.Second
	}
	return &Limiter{db: db, base: base, max: 120 * time.Second, safety: 200 * time.Millisecond}
}

// Ensure создаёт строку лимитера и синхронизирует базовый интервал.
func (l *Limiter) Ensure(ctx context.Context) error {
	base := int(l.base / time.Second)
	if base < 5 {
		base = 5
	}
	_, err := l.db.Exec(ctx, `
		INSERT INTO ads_rate_limit (key, next_allowed_at, interval_seconds)
		VALUES ($1, now(), $2)
		ON CONFLICT (key) DO UPDATE
		SET interval_seconds = CASE
				WHEN ads_rate_limit.interval_seconds < EXCLUDED.interval_seconds
				THEN EXCLUDED.interval_seconds
				ELSE ads_rate_limit.interval_seconds
			END,
			updated_at = now()`, rateLimitKey, base)
	if err != nil {
		return fmt.Errorf("ensure rate limit: %w", err)
	}
	return nil
}

// Acquire блокирует вызов до разрешённого момента и резервирует следующий слот.
func (l *Limiter) Acquire(ctx context.Context) error {
	for {
		var wait time.Duration
		var acquired bool
		tx, err := l.db.Begin(ctx)
		if err != nil {
			return fmt.Errorf("rate limit begin: %w", err)
		}
		var next time.Time
		var interval int
		var dbNow time.Time
		err = tx.QueryRow(ctx, `
			SELECT next_allowed_at, interval_seconds, now()
			FROM ads_rate_limit WHERE key = $1 FOR UPDATE`, rateLimitKey).Scan(&next, &interval, &dbNow)
		if err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("rate limit select: %w", err)
		}
		if interval < 5 {
			interval = 5
		}
		if next.After(dbNow) {
			wait = next.Sub(dbNow)
		} else {
			slot := dbNow.Add(time.Duration(interval) * time.Second)
			if _, err := tx.Exec(ctx, `
				UPDATE ads_rate_limit
				SET next_allowed_at = $2, updated_at = now()
				WHERE key = $1`, rateLimitKey, slot); err != nil {
				_ = tx.Rollback(ctx)
				return fmt.Errorf("rate limit update: %w", err)
			}
			acquired = true
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("rate limit commit: %w", err)
		}
		if acquired {
			return nil
		}
		if wait < 0 {
			wait = 0
		}
		timer := time.NewTimer(wait + l.safety)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// Penalize вызывается при 429: увеличивает интервал (до 120 с) и сдвигает
// следующий слот. Не освобождает ограничение и не даёт обойти поставщика.
func (l *Limiter) Penalize(ctx context.Context) (time.Duration, error) {
	var newInterval int
	err := l.db.QueryRow(ctx, `
		UPDATE ads_rate_limit
		SET interval_seconds = LEAST(interval_seconds * 2, 120),
			next_allowed_at = GREATEST(now(), next_allowed_at) + make_interval(secs => LEAST(interval_seconds * 2, 120)),
			updated_at = now()
		WHERE key = $1
		RETURNING interval_seconds`, rateLimitKey).Scan(&newInterval)
	if err != nil {
		return 0, fmt.Errorf("rate limit penalize: %w", err)
	}
	return time.Duration(newInterval) * time.Second, nil
}

// Success вызывается после успешного ответа: плавно возвращает интервал к
// базовому (не чаще, чем раз в запрос, и не ниже base).
func (l *Limiter) Success(ctx context.Context) error {
	base := int(l.base / time.Second)
	if base < 5 {
		base = 5
	}
	_, err := l.db.Exec(ctx, `
		UPDATE ads_rate_limit
		SET interval_seconds = GREATEST($2, (interval_seconds * 3) / 4),
			updated_at = now()
		WHERE key = $1`, rateLimitKey, base)
	if err != nil {
		return fmt.Errorf("rate limit success: %w", err)
	}
	return nil
}

// Interval возвращает текущий интервал лимитера.
func (l *Limiter) Interval(ctx context.Context) (time.Duration, error) {
	var interval int
	err := l.db.QueryRow(ctx, `SELECT interval_seconds FROM ads_rate_limit WHERE key = $1`, rateLimitKey).Scan(&interval)
	if err != nil {
		return 0, fmt.Errorf("rate limit interval: %w", err)
	}
	return time.Duration(interval) * time.Second, nil
}

// Base возвращает базовый интервал из конфигурации.
func (l *Limiter) Base() time.Duration { return l.base }
