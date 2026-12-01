// Package ratelimit — потокобезопасный лимитер по ключу с фиксированным окном.
// Используется для ограничения попыток внутренних операций входа. Состояние
// in-memory: при нескольких репликах лимит действует на реплику, поэтому
// неудачные попытки дополнительно журналируются в БД (login_failures).
package ratelimit

import (
	"sync"
	"time"
)

// Limiter хранит счётчики попыток в окне.
type Limiter struct {
	max    int
	window time.Duration
	now    func() time.Time

	mu      sync.Mutex
	buckets map[string]*bucket
}

type bucket struct {
	count int
	reset time.Time
}

// New создаёт лимитер. max <= 0 или window <= 0 отключают ограничение.
func New(max int, window time.Duration) *Limiter {
	return &Limiter{
		max:     max,
		window:  window,
		now:     time.Now,
		buckets: map[string]*bucket{},
	}
}

// WithClock подменяет часы (для тестов).
func (l *Limiter) WithClock(now func() time.Time) *Limiter {
	l.now = now
	return l
}

// Allow фиксирует попытку и сообщает, разрешена ли она. Возвращает также
// сколько ждать до сброса окна (для Retry-After).
func (l *Limiter) Allow(key string) (allowed bool, retryAfter time.Duration) {
	if l == nil || l.max <= 0 || l.window <= 0 {
		return true, 0
	}
	now := l.now()

	l.mu.Lock()
	defer l.mu.Unlock()

	b, ok := l.buckets[key]
	if !ok || !now.Before(b.reset) {
		b = &bucket{count: 0, reset: now.Add(l.window)}
		l.buckets[key] = b
	}
	if b.count >= l.max {
		return false, b.reset.Sub(now)
	}
	b.count++
	return true, 0
}

// Reset сбрасывает счётчик ключа (например, после успешного входа).
func (l *Limiter) Reset(key string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.buckets, key)
}

// Keys — число ключей в памяти (для метрик и защиты от роста).
func (l *Limiter) Keys() int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}

// Sweep удаляет истёкшие окна, чтобы карта не росла бесконечно.
func (l *Limiter) Sweep() {
	if l == nil {
		return
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, b := range l.buckets {
		if !now.Before(b.reset) {
			delete(l.buckets, k)
		}
	}
}
