package ads

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBackfillNext(t *testing.T) {
	t.Run("full page continues from last id", func(t *testing.T) {
		next, done := backfillNext(1, 260560, 1000)
		require.False(t, done)
		require.Equal(t, int64(260560), next)
	})
	t.Run("partial page finishes category", func(t *testing.T) {
		next, done := backfillNext(316350, 316350, 500)
		require.True(t, done)
		require.Equal(t, int64(316351), next)
	})
	t.Run("empty page finishes", func(t *testing.T) {
		next, done := backfillNext(700000000, 0, 0)
		require.True(t, done)
		require.Equal(t, int64(700000000), next)
	})
	t.Run("no numeric id advances to avoid loop", func(t *testing.T) {
		next, done := backfillNext(100, 0, 1000)
		require.False(t, done)
		require.Equal(t, int64(101), next)
	})
}

func TestMaxProviderID(t *testing.T) {
	rows := []json.RawMessage{
		json.RawMessage(`{"id": "260560", "time": "2023-06-11 05:27:54"}`),
		json.RawMessage(`{"id": 316350, "time": "2022-11-18 05:18:58"}`),
		json.RawMessage(`{"id": "not-a-number"}`),
		json.RawMessage(`{}`),
	}
	require.Equal(t, int64(316350), maxProviderID(rows))
	require.Equal(t, int64(0), maxProviderID(nil))
}
