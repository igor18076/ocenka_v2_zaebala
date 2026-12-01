package ratelimit

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAllowWithinWindow(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	l := New(3, time.Minute).WithClock(func() time.Time { return now })

	for i := 0; i < 3; i++ {
		allowed, retry := l.Allow("appraiser@ocenka.local|127.0.0.1")
		require.True(t, allowed)
		require.Zero(t, retry)
	}
	allowed, retry := l.Allow("appraiser@ocenka.local|127.0.0.1")
	require.False(t, allowed)
	require.Positive(t, retry)

	// Другой ключ не ограничен.
	allowed, _ = l.Allow("reviewer@ocenka.local|127.0.0.1")
	require.True(t, allowed)
}

func TestWindowResets(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	l := New(1, time.Minute).WithClock(func() time.Time { return now })

	allowed, _ := l.Allow("k")
	require.True(t, allowed)
	allowed, _ = l.Allow("k")
	require.False(t, allowed)

	now = now.Add(61 * time.Second)
	allowed, _ = l.Allow("k")
	require.True(t, allowed)
}

func TestResetAndSweep(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	l := New(2, time.Minute).WithClock(func() time.Time { return now })

	allowed, _ := l.Allow("a")
	require.True(t, allowed)
	l.Reset("a")
	require.Equal(t, 0, l.Keys())

	allowed, _ = l.Allow("b")
	require.True(t, allowed)
	require.Equal(t, 1, l.Keys())
	now = now.Add(2 * time.Minute)
	l.Sweep()
	require.Equal(t, 0, l.Keys())
}

func TestDisabledLimiter(t *testing.T) {
	l := New(0, 0)
	for i := 0; i < 10; i++ {
		allowed, _ := l.Allow("k")
		require.True(t, allowed)
	}
	allowed, _ := (*Limiter)(nil).Allow("x")
	require.True(t, allowed, "nil limiter must not block")
	require.Equal(t, 0, (*Limiter)(nil).Keys())
}
