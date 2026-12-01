package token

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestGenerateAndHash(t *testing.T) {
	first, hash, err := Generate()
	require.NoError(t, err)
	require.True(t, CheckShape(first))
	require.Len(t, hash, 32)
	require.Equal(t, hash, Hash(first))

	second, _, err := Generate()
	require.NoError(t, err)
	require.NotEqual(t, first, second, "tokens must be unique")

	// Хеш необратим: другой токен даёт другой хеш.
	require.False(t, Equal(hash, Hash(second)))
	require.True(t, Equal(hash, Hash(first)))
}

func TestCheckShape(t *testing.T) {
	require.False(t, CheckShape(""))
	require.False(t, CheckShape("short"))
	require.False(t, CheckShape("has spaces in the token value 123"))
	require.False(t, CheckShape("c2VjcmV0+/=c2VjcmV0+/=c2VjcmV0"))
	require.True(t, CheckShape("9xJ8s0dQ2mK5vN1pT4rW7yB3cF6hL0aZ"))
}

func TestNormalize(t *testing.T) {
	require.Equal(t, "abc", Normalize("  abc "))
	require.Equal(t, "abc", Normalize("Bearer abc"))
	require.Equal(t, "abc", Normalize("bearer abc"))
	require.Equal(t, "", Normalize(""))
}

func TestExpiry(t *testing.T) {
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	require.Equal(t, now.Add(8*time.Hour), Expiry(now, 8*time.Hour))
	// Нулевой/отрицательный TTL трактуется как 8 часов по умолчанию.
	require.Equal(t, now.Add(8*time.Hour), Expiry(now, 0))
	require.Equal(t, now.Add(8*time.Hour), Expiry(now, -time.Minute))
}

func TestHashesAreFixedSize(t *testing.T) {
	// sha256 всегда 32 байта — bytea-колонка token_hash хранит фиксированный размер.
	require.Len(t, Hash(""), 32)
	require.Len(t, Hash("любой юникод"), 32)
}
