// Package envx читает конфигурацию только из переменных окружения.
// Секретов в коде нет: отсутствие обязательной переменной — ошибка старта.
package envx

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Get возвращает значение переменной или fallback.
func Get(name, fallback string) string {
	if v, ok := os.LookupEnv(name); ok && strings.TrimSpace(v) != "" {
		return v
	}
	return fallback
}

// MustGet возвращает значение или паникует (используется при старте сервиса).
func MustGet(name string) string {
	v, ok := os.LookupEnv(name)
	if !ok || strings.TrimSpace(v) == "" {
		panic(fmt.Sprintf("required environment variable %s is not set", name))
	}
	return v
}

// GetInt читает целое с fallback и границами.
func GetInt(name string, fallback, min, max int) int {
	raw, ok := os.LookupEnv(name)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback
	}
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < min || n > max {
		return fallback
	}
	return n
}

// GetInt64 читает int64 с fallback и границами.
func GetInt64(name string, fallback, min, max int64) int64 {
	raw, ok := os.LookupEnv(name)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback
	}
	n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || n < min || n > max {
		return fallback
	}
	return n
}

// GetBool читает булево значение.
func GetBool(name string, fallback bool) bool {
	raw, ok := os.LookupEnv(name)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}

// GetDuration читает длительность (например "30s").
func GetDuration(name string, fallback time.Duration) time.Duration {
	raw, ok := os.LookupEnv(name)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback
	}
	d, err := time.ParseDuration(strings.TrimSpace(raw))
	if err != nil || d <= 0 {
		return fallback
	}
	return d
}
