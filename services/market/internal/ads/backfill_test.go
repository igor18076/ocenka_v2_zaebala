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

func TestBackfillPlanPriorityRegion(t *testing.T) {
	w := &Worker{cfg: Config{
		BackfillCategoryOrder:  []int{5, 2, 4},
		BackfillPriorityRegion: "Иркутская область",
		BackfillCategories:     []int{2, 3},
	}}
	plan := w.backfillPlan()
	require.Len(t, plan, 6)
	require.Equal(t, BackfillPlanItem{CategoryID: 5, Region: "Иркутская область", Priority: 1}, plan[0])
	require.Equal(t, BackfillPlanItem{CategoryID: 2, Region: "Иркутская область", Priority: 2}, plan[1])
	require.Equal(t, BackfillPlanItem{CategoryID: 4, Region: "Иркутская область", Priority: 3}, plan[2])
	require.Equal(t, BackfillPlanItem{CategoryID: 5, Region: "", Priority: 100}, plan[3])
	require.Equal(t, BackfillPlanItem{CategoryID: 4, Region: "", Priority: 102}, plan[5])
}

func TestBackfillPlanWithoutRegion(t *testing.T) {
	w := &Worker{cfg: Config{BackfillCategoryOrder: []int{5, 2}}}
	plan := w.backfillPlan()
	require.Len(t, plan, 2)
	require.Equal(t, BackfillPlanItem{CategoryID: 5, Region: "", Priority: 1}, plan[0])
	require.Equal(t, BackfillPlanItem{CategoryID: 2, Region: "", Priority: 2}, plan[1])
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
