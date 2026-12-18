package queue

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"ocenka/services/market/internal/domain"
	"ocenka/services/market/internal/search"
)

func TestCandidateFromHitIncludesSelectionAttributes(t *testing.T) {
	price := decimal.RequireFromString("23000000")
	area := decimal.RequireFromString("57")
	ppm := decimal.RequireFromString("403508.77")
	rooms, floor, floorsTotal, yearBuilt := 2, 16, 24, 2005
	o := domain.Observation{
		ObservationID: "ads_test", ListingID: "ads:5:1", SourceCode: "ads:sob",
		SourceURL: "https://example.test/1", ObservedAt: time.Date(2026, 12, 16, 15, 30, 3, 0, time.UTC),
		Price: &price, Currency: "RUB", PriceKind: "offer", DealType: "sale",
		AreaM2: &area, PricePerM2: &ppm, Address: "г. Москва, ул. Тестовая, 1",
		Rooms: &rooms, Floor: &floor, FloorsTotal: &floorsTotal, YearBuilt: &yearBuilt,
		WallMaterial: "brick", Condition: "good", QualityScore: 85,
		QualityFlags: []string{"price_per_m2_anomaly"},
	}
	hit := domain.SearchHit{
		Observation: o, Score: 0.9,
		Explanation: domain.Explanation{AlgorithmVersion: search.AlgorithmVersion, Score: 0.9},
	}
	c := candidateFromHit(o, hit)
	require.Equal(t, "ads_test", c.ObservationID)
	require.NotNil(t, c.Rooms)
	require.Equal(t, 2, *c.Rooms)
	require.NotNil(t, c.Floor)
	require.Equal(t, 16, *c.Floor)
	require.NotNil(t, c.FloorsTotal)
	require.Equal(t, 24, *c.FloorsTotal)
	require.NotNil(t, c.YearBuilt)
	require.Equal(t, 2005, *c.YearBuilt)
	require.Equal(t, "brick", c.WallMaterial)
	require.Equal(t, "good", c.Condition)
	require.NotNil(t, c.QualityScore)
	require.Equal(t, 85, *c.QualityScore)
	require.Equal(t, []string{"price_per_m2_anomaly"}, c.QualityFlags)

	raw, err := json.Marshal(c)
	require.NoError(t, err)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(raw, &decoded))
	require.Equal(t, float64(2), decoded["rooms"])
	require.Equal(t, float64(16), decoded["floor"])
	require.Equal(t, float64(24), decoded["floors_total"])
	require.Equal(t, float64(2005), decoded["year_built"])
	require.Equal(t, search.AlgorithmVersion, decoded["explanation"].(map[string]any)["algorithm_version"])
}
