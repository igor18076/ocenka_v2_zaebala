// Package token — генерация и хеширование сессионных токенов.
//
// Токен — 32 случайных байта в base64url (256 бит энтропии). В БД хранится
// только sha256-хеш (bytea); открытый токен возвращается один раз при создании
// сессии и больше не может быть восстановлен из БД.
package token

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strings"
	"time"
)

// TokenBytes — длина случайной части токена.
const TokenBytes = 32

// Generate создаёт новый токен и его хеш.
func Generate() (token string, hash []byte, err error) {
	buf := make([]byte, TokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", nil, fmt.Errorf("generate session token: %w", err)
	}
	raw := base64.RawURLEncoding.EncodeToString(buf)
	return raw, Hash(raw), nil
}

// Hash считает sha256 токена. Хеш детерминирован: по нему ищется сессия.
func Hash(raw string) []byte {
	sum := sha256.Sum256([]byte(raw))
	out := make([]byte, len(sum))
	copy(out, sum[:])
	return out
}

// Equal сравнивает два хеша за постоянное время.
func Equal(a, b []byte) bool { return subtle.ConstantTimeCompare(a, b) == 1 }

// Normalize удаляет пробелы и префикс "Bearer " из предъявленного токена.
func Normalize(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) > 7 && strings.EqualFold(raw[:7], "Bearer ") {
		raw = strings.TrimSpace(raw[7:])
	}
	return raw
}

// CheckShape проверяет базовый формат токена, не обращаясь к БД:
// непустой, допустимая длина, только base64url-символы.
func CheckShape(raw string) bool {
	if raw == "" || len(raw) < 20 || len(raw) > 200 {
		return false
	}
	for _, r := range raw {
		switch {
		case r >= 'A' && r <= 'Z':
		case r >= 'a' && r <= 'z':
		case r >= '0' && r <= '9':
		case r == '-' || r == '_':
		default:
			return false
		}
	}
	return true
}

// Expiry считает момент истечения сессии.
func Expiry(now time.Time, ttl time.Duration) time.Time {
	if ttl <= 0 {
		ttl = 8 * time.Hour
	}
	return now.Add(ttl).UTC().Truncate(time.Microsecond)
}
