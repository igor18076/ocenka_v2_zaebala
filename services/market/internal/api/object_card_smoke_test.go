//go:build objectcard_smoke

// Smoke-тест карточки объекта на РЕАЛЬНЫХ данных (read-only).
//
// Запуск (обычно через ssh-туннель к home):
//
//	MARKET_SMOKE_PG_DSN=postgres://... \
//	MARKET_SMOKE_CH_ADDR=127.0.0.1:19000 \
//	MARKET_SMOKE_CH_USER=... MARKET_SMOKE_CH_PASSWORD=... \
//	go test -tags=objectcard_smoke ./services/market/internal/api -run TestObjectCardSmoke -v -count=1
//
// Тест только читает PG/CH (SELECT) и НЕ входит в обычный прогон go test.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"ocenka/services/market/internal/chstore"
	"ocenka/services/market/internal/config"
	"ocenka/services/market/internal/objectcard"
	"ocenka/services/market/internal/pgstore"
	"ocenka/services/market/internal/search"
)

type smokeEnv struct {
	api *API
	pg  *pgstore.Store
}

func newSmokeEnv(t *testing.T) *smokeEnv {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("MARKET_SMOKE_PG_DSN"))
	if dsn == "" {
		t.Skip("MARKET_SMOKE_PG_DSN is not set — smoke test skipped")
	}
	addr := strings.TrimSpace(os.Getenv("MARKET_SMOKE_CH_ADDR"))
	chUser := strings.TrimSpace(os.Getenv("MARKET_SMOKE_CH_USER"))
	chPass := os.Getenv("MARKET_SMOKE_CH_PASSWORD")
	chDB := os.Getenv("MARKET_SMOKE_CH_DB")
	if chDB == "" {
		chDB = "market"
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pg, err := pgstore.Open(ctx, dsn, 8, log)
	if err != nil {
		t.Fatalf("pgstore.Open: %v", err)
	}
	t.Cleanup(pg.Close)
	var ch *chstore.Store
	if addr != "" {
		ch, err = chstore.Open(chstore.Options{
			Addrs: []string{addr}, Database: chDB, User: chUser, Password: chPass,
			QueryTimeout: 10 * time.Second, MaxOpenConns: 4,
		}, log)
		if err != nil {
			t.Fatalf("chstore.Open: %v", err)
		}
		t.Cleanup(func() { _ = ch.Close() })
	}
	cfg := config.Config{InternalToken: "smoke-token", QueryTimeout: 20 * time.Second}
	api := New(Deps{Cfg: cfg, Log: log, PG: pg, CH: ch, Search: search.New(cfg, ch, pg)})
	return &smokeEnv{api: api, pg: pg}
}

func (e *smokeEnv) do(t *testing.T, method, target, body string) (int, []byte, time.Duration) {
	t.Helper()
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, target, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, target, nil)
	}
	req.Header.Set("Authorization", "Bearer smoke-token")
	req.Header.Set("X-Tenant-Id", "11111111-1111-1111-1111-111111111111")
	req.Header.Set("X-Actor-Id", "22222222-2222-2222-2222-222222222222")
	req.Header.Set("X-Permissions", "market.read")
	rec := httptest.NewRecorder()
	start := time.Now()
	e.api.Router().ServeHTTP(rec, req)
	elapsed := time.Since(start)
	return rec.Code, rec.Body.Bytes(), elapsed
}

func (e *smokeEnv) getCard(t *testing.T, id string) (objectcard.Card, int, []byte, time.Duration) {
	t.Helper()
	code, body, d := e.do(t, http.MethodGet, "/internal/v1/objects/"+id, "")
	var card objectcard.Card
	if code == http.StatusOK {
		if err := json.Unmarshal(body, &card); err != nil {
			t.Fatalf("card %s: invalid JSON: %v; body=%.400s", id, err, body)
		}
	}
	return card, code, body, d
}

// assertNoContacts проверяет, что в JSON нет контактных ключей/телефонов.
func assertNoContacts(t *testing.T, body []byte) {
	t.Helper()
	s := string(body)
	for _, bad := range []string{`"phone`, `"person_type"`, `"person"`, "count_ads_same_phone", `"contact`, `"email"`, "phone_protected", "phone_region"} {
		if strings.Contains(s, bad) {
			t.Errorf("response contains forbidden contact fragment %q", bad)
		}
	}
}

func percentile(ds []time.Duration, p float64) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	cp := append([]time.Duration{}, ds...)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	idx := int(float64(len(cp)-1) * p)
	return cp[idx]
}

func logCard(t *testing.T, label string, c objectcard.Card, code int, body []byte, d time.Duration) {
	t.Helper()
	if code != http.StatusOK {
		t.Fatalf("%s: HTTP %d: %.500s", label, code, body)
	}
	t.Logf("%s: %d ms, body=%d B, history=%d, price_history=%d, changes=%d, duplicates=%d, attrs=%d, add=%d, photos=%d, wall=%q, condition=%q, actuality=%s, warnings=%d",
		label, d.Milliseconds(), len(body), len(c.History), len(c.PriceHistory), len(c.Changes), len(c.Duplicates),
		len(c.Object.Attributes), len(c.Object.AdditionalParams), len(c.Object.Photos),
		c.Object.WallMaterial, c.Object.Condition, c.Actuality.Status, len(c.Meta.Warnings))
}

func TestObjectCardSmokeKnownListings(t *testing.T) {
	env := newSmokeEnv(t)
	ids := []string{
		"ads:1:1021192411",               // Витязево, аренда: 15 версий, 4+ года истории
		"ads:1:8565442273",               // СПб, продажа: свежая версия 18.12.2026
		"ads:1:8672282681",               // Москва, продажа 54 м²: много кандидатов в дубли
		"ads:6:6b1f9c177cf1c52020032334", // Youla: 74 внутримесячных extras
		"ads:1:2585821740",               // земля: 18 версий, unit_price за сотку
	}
	for _, id := range ids {
		card, code, body, d := env.getCard(t, id)
		logCard(t, id, card, code, body, d)
		assertNoContacts(t, body)
		if d > 1500*time.Millisecond {
			t.Errorf("%s: too slow: %v", id, d)
		}
		switch id {
		case "ads:1:1021192411":
			if len(card.History) != 15 {
				t.Errorf("%s: history=%d, want 15 (как в CH)", id, len(card.History))
			}
			if card.Meta.PriceStats == nil {
				t.Fatalf("%s: price_stats nil", id)
			}
			if card.Meta.PriceStats.Changes != 11 || card.Meta.PriceStats.Cuts != 5 {
				t.Errorf("%s: price_stats changes/cuts = %d/%d, want 11/5 (сверено с listing_lifecycle)", id, card.Meta.PriceStats.Changes, card.Meta.PriceStats.Cuts)
			}
			if card.Meta.PriceStats.MaxCutPct < 42.85 || card.Meta.PriceStats.MaxCutPct > 42.87 {
				t.Errorf("%s: max_cut_pct = %v, want ~42.86", id, card.Meta.PriceStats.MaxCutPct)
			}
			if len(card.Changes) == 0 || len(card.PriceHistory) == 0 {
				t.Errorf("%s: changes/price_history empty", id)
			}
			if card.Object.DealType != "rent" || card.Object.RentPeriod != "daily" {
				t.Errorf("%s: deal/rent_period = %q/%q, want rent/daily", id, card.Object.DealType, card.Object.RentPeriod)
			}
			if card.Object.PriceUnit != "RUB_PER_DAY" || card.Object.UnitPrice == nil {
				t.Errorf("%s: unit price = %v / %q, want price / RUB_PER_DAY", id, card.Object.UnitPrice, card.Object.PriceUnit)
			}
			if len(card.Object.Photos) == 0 || len(card.Object.Attributes) == 0 || len(card.Object.AdditionalParams) == 0 {
				t.Errorf("%s: photos/attrs/additional empty", id)
			}
			if card.Object.WallMaterial == "" {
				t.Logf("%s: wall_material empty in PG raw (CH disabled by default)", id)
			}
		case "ads:1:8565442273":
			if card.Object.ListingID != "ads:1:8565442273" || card.Object.WallMaterial != "Кирпичный" || card.Object.Condition != "требует ремонта" {
				t.Errorf("%s: listing/wall/condition = %q/%q/%q", id, card.Object.ListingID, card.Object.WallMaterial, card.Object.Condition)
			}
			if len(card.Object.Photos) < 3 {
				t.Errorf("%s: photos=%d, want >=3", id, len(card.Object.Photos))
			}
			if card.Actuality.Status != "api_flag_active" {
				t.Errorf("%s: actuality=%q, want api_flag_active", id, card.Actuality.Status)
			}
		case "ads:6:6b1f9c177cf1c52020032334":
			hasExtras := false
			for _, w := range card.Meta.Warnings {
				if strings.Contains(w, "ads_version_extras") {
					hasExtras = true
				}
			}
			if !hasExtras {
				t.Errorf("%s: expected ads_version_extras warning, got %v", id, card.Meta.Warnings)
			}
		case "ads:1:2585821740":
			if card.Object.PriceUnit != "RUB_PER_SOTKA" {
				t.Errorf("%s: price_unit = %q, want RUB_PER_SOTKA", id, card.Object.PriceUnit)
			}
			if card.Object.UnitPrice == nil || card.Object.Price == nil || card.Object.AreaM2 == nil {
				t.Errorf("%s: land unit/price/area empty", id)
			}
		}
	}
}

func TestObjectCardSmokeMoscowDuplicates(t *testing.T) {
	env := newSmokeEnv(t)
	// Москва, Лукинская ул., 7, 54 м², 2 комнаты, 10/17 эт., 20 млн ₽.
	// В окне ±10% площади других объявлений по этому адресу нет (проверено SQL:
	// 36 записей ровно 54 м², ни одной Лукинской). Кандидаты возможны только
	// по числовым признакам (площадь/комнаты/цена) — эвристика обязана их
	// помечать и не падать по таймауту.
	card, code, body, d := env.getCard(t, "ads:1:8672282681")
	logCard(t, "moscow-duplicates", card, code, body, d)
	if code != http.StatusOK {
		t.Fatalf("HTTP %d: %s", code, body)
	}
	t.Logf("Moscow duplicates: %d, warnings=%v", len(card.Duplicates), card.Meta.Warnings)
	for _, du := range card.Meta.Warnings {
		if strings.Contains(du, "дубли") || strings.Contains(du, "Дубли") {
			t.Errorf("duplicates warning (timeout?): %q", du)
		}
	}
	for i, du := range card.Duplicates {
		t.Logf("  dup[%d]: %s score=%.3f dist=%v area=%v rooms=%v address=%q reason=%q",
			i, du.ListingID, du.Score, du.DistanceM, derefS(du.AreaM2), du.Rooms, du.Address, du.Reason)
	}
	if len(card.Duplicates) != 0 {
		for _, du := range card.Duplicates {
			if strings.Contains(du.Reason, "совпадает нормализованный адрес") {
				t.Errorf("SQL says there is no other listing at Лукинская in this area window, but reason claims address match: %+v", du)
			}
		}
	}

	// Витязево, 50 м², аренда: в окне ±10% есть другие объявления; ожидаем
	// хотя бы одного кандидата (в реальных данных найдено 1).
	vc, vcode, vbody, vd := env.getCard(t, "ads:1:1021192411")
	if vcode != http.StatusOK {
		t.Fatalf("vityazevo: HTTP %d: %s", vcode, vbody)
	}
	t.Logf("Vityazevo duplicates=%d in %d ms: %+v", len(vc.Duplicates), vd.Milliseconds(), vc.Duplicates)
	for i, du := range vc.Duplicates {
		if du.ListingID == "ads:1:1021192411" {
			t.Errorf("self in duplicates")
		}
		if du.Score <= 0 || du.Score > 1 || du.Reason == "" {
			t.Errorf("duplicate[%d] invalid: %+v", i, du)
		}
		t.Logf("  vityazevo dup[%d]: %s score=%.3f address=%q reason=%q", i, du.ListingID, du.Score, du.Address, du.Reason)
	}
	// Кандидаты с другим номером дома на той же улице не должны попадать
	// (проверено unit-тестом TestAddressHouseNumberConflictAndGenericLocality).
	for _, du := range vc.Duplicates {
		if strings.Contains(du.Reason, "похожий адрес") || strings.Contains(du.Reason, "совпадает нормализованный адрес") {
			t.Errorf("Vityazevo: неожиданное совпадение адреса с другим домом: %+v", du)
		}
	}
}

// TestObjectCardSmokePhases разбирает задержку карточки по фазам (PG-запросы).
func TestObjectCardSmokePhases(t *testing.T) {
	env := newSmokeEnv(t)
	ctx := context.Background()
	log := func(label string, d time.Duration, err error) {
		t.Logf("  %-28s %4d ms  err=%v", label, d.Milliseconds(), err)
	}
	for _, id := range []string{"ads:1:1021192411", "ads:1:2585821740", "ads:1:8565442273"} {
		src, av, _, _ := objectcard.ParseListingID(id)
		t.Logf("phases for %s", id)
		t0 := time.Now()
		l, err := env.pg.ObjectCardListing(ctx, src, av)
		log("listing", time.Since(t0), err)
		if err != nil {
			t.Fatal(err)
		}
		t0 = time.Now()
		v, err := env.pg.ObjectCardVersion(ctx, *l.CurrentVersionID)
		log("latest version (raw)", time.Since(t0), err)
		if err != nil {
			t.Fatal(err)
		}
		t0 = time.Now()
		h, err := env.pg.ObjectCardHistory(ctx, l.ID)
		log(fmt.Sprintf("history (%d rows)", len(h)), time.Since(t0), err)
		log(fmt.Sprintf("extras count (%d, in listing)", l.ExtrasCount), 0, nil)
		t0 = time.Now()
		checks, err := env.pg.ObjectCardChecks(ctx, l.SourceID, l.Avitoid, 20)
		log(fmt.Sprintf("actual checks (%d)", len(checks)), time.Since(t0), err)
		if v.City != "" && v.AreaM2 != nil {
			area, _ := strconv.ParseFloat(*v.AreaM2, 64)
			if area > 0 {
				t0 = time.Now()
				cands, err := env.pg.ObjectCardDuplicateCandidates(ctx, pgstore.ObjectCardDuplicateQuery{
					ExcludeListingID: l.ID, City: v.City, PropertyType: v.PropertyType, DealType: v.DealType,
					AreaM2: area, ToleranceM2: math.Max(3, area*0.10), TargetPrice: v.Price,
					ExactLimit: 8, NearLimit: 4,
				})
				log(fmt.Sprintf("dup candidates (%d)", len(cands)), time.Since(t0), err)
			}
		}
		t0 = time.Now()
		card, code, _, d := env.getCard(t, id)
		log("full card handler", d, nil)
		if code != http.StatusOK {
			t.Fatalf("card %s: HTTP %d", id, code)
		}
		t.Logf("  warnings: %v", card.Meta.Warnings)
	}
}

func firstDup(ds []objectcard.Duplicate) any {
	if len(ds) == 0 {
		return nil
	}
	return ds[0]
}

func derefS(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

func TestObjectCardSmokeObservationInput(t *testing.T) {
	env := newSmokeEnv(t)
	// Диагностика резолва observation_id (CH без FINAL): scope + ошибка, если есть.
	{
		ctx := context.Background()
		scopes, serr := env.api.Search.VisibleScopes(ctx, uuid.MustParse("11111111-1111-1111-1111-111111111111"))
		t.Logf("VisibleScopes: %v, err=%v", scopes, serr)
		if serr == nil {
			t0 := time.Now()
			lid, rerr := env.api.CH.ObjectCardResolveObservation(ctx, scopes, "ads_bb82c55479f5dcfb37cbe8c4e532fd62")
			t.Logf("ResolveObservation: %q, err=%v, %d ms", lid, rerr, time.Since(t0).Milliseconds())
			t0 = time.Now()
			chrow, cherr := env.api.CH.ObjectCardObservation(ctx, scopes, "ads_bb82c55479f5dcfb37cbe8c4e532fd62")
			t.Logf("ObjectCardObservation: wall=%q attrs=%d, err=%v, %d ms", chrow.WallMaterial, len(chrow.Attributes), cherr, time.Since(t0).Milliseconds())
		}
	}
	// observation_id старой версии ads:1:1021192411 (2024-10) → карточка всё равно по последней версии.
	obs := "obs:ads_bb82c55479f5dcfb37cbe8c4e532fd62"
	card, code, body, d := env.getCard(t, obs)
	logCard(t, obs, card, code, body, d)
	if code != http.StatusOK {
		t.Fatalf("HTTP %d: %s", code, body)
	}
	if card.Object.ListingID != "ads:1:1021192411" || card.Object.ObservationID != "ads_bb82c55479f5dcfb37cbe8c4e532fd62" {
		t.Errorf("listing/obs = %q/%q", card.Object.ListingID, card.Object.ObservationID)
	}
	if card.Meta.RequestedID != "ads_bb82c55479f5dcfb37cbe8c4e532fd62" || card.Meta.ResolvedBy != "observation_id" {
		t.Errorf("meta requested/resolved = %q/%q", card.Meta.RequestedID, card.Meta.ResolvedBy)
	}
	hasCHSource := false
	for _, s := range card.Meta.DataSources {
		if s == "clickhouse:listings_history" {
			hasCHSource = true
		}
	}
	if !hasCHSource {
		t.Errorf("resolved-by-observation card must list clickhouse:listings_history: %v", card.Meta.DataSources)
	}

	// query-вариант ?observation_id= для свежего СПб.
	code, body, d = env.do(t, http.MethodGet, "/internal/v1/objects/_?observation_id=ads_0bb953a716de92a8591cfa691db2cbb4", "")
	var card2 objectcard.Card
	if code != http.StatusOK {
		t.Fatalf("query obs: HTTP %d: %s", code, body)
	}
	if err := json.Unmarshal(body, &card2); err != nil {
		t.Fatal(err)
	}
	t.Logf("query observation_id: %d ms, listing=%s, obs=%s, resolved_by=%s", d.Milliseconds(), card2.Object.ListingID, card2.Object.ObservationID, card2.Meta.ResolvedBy)
	if card2.Object.ListingID != "ads:1:8565442273" || card2.Meta.ResolvedBy != "observation_id" {
		t.Errorf("query obs resolved to %q / %q", card2.Object.ListingID, card2.Meta.ResolvedBy)
	}

	// Несуществующие id → 404.
	for _, target := range []string{
		"/internal/v1/objects/obs:ads_ffffffffffffffffffffffffffffffff",
		"/internal/v1/objects/ads:999:does-not-exist",
	} {
		code, body, d = env.do(t, http.MethodGet, target, "")
		if code != http.StatusNotFound {
			t.Errorf("%s: status=%d, want 404; body=%.200s", target, code, body)
		}
		t.Logf("%s → %d in %d ms", target, code, d.Milliseconds())
	}

	// Некорректный id → 400.
	code, body, _ = env.do(t, http.MethodGet, "/internal/v1/objects/not-an-id", "")
	if code != http.StatusBadRequest {
		t.Errorf("invalid id: status=%d, want 400; body=%s", code, body)
	}
}

func TestObjectCardSmokeIncludeCH(t *testing.T) {
	env := newSmokeEnv(t)
	for _, id := range []string{"ads:1:1021192411", "ads:1:8565442273"} {
		card, _, _, d := env.getCard(t, id)
		baseWall := card.Object.WallMaterial
		cardCH, codeCH, bodyCH, dCH := env.getCard(t, id+"?include_ch=1")
		logCard(t, id+"?include_ch=1", cardCH, codeCH, bodyCH, dCH)
		if codeCH != http.StatusOK {
			t.Fatalf("%s include_ch: HTTP %d: %s", id, codeCH, bodyCH)
		}
		if dCH > 1500*time.Millisecond {
			t.Errorf("%s include_ch too slow: %v", id, dCH)
		}
		hasCH := false
		for _, s := range cardCH.Meta.DataSources {
			if s == "clickhouse:listings_history" {
				hasCH = true
			}
		}
		if !hasCH {
			t.Errorf("%s include_ch: clickhouse not in data_sources: %v (warnings=%v)", id, cardCH.Meta.DataSources, cardCH.Meta.Warnings)
		}
		chTimedOut := false
		for _, w := range cardCH.Meta.Warnings {
			if strings.Contains(w, "CH-обогащение") && strings.Contains(w, "150 мс") {
				chTimedOut = true
			}
		}
		t.Logf("%s include_ch: base wall=%q, CH wall=%q, ch_timed_out=%v, delta=%d ms", id, baseWall, cardCH.Object.WallMaterial, chTimedOut, (dCH - d).Milliseconds())
		if id == "ads:1:8565442273" {
			// CH wall_material нормализован: «Кирпичный»; condition пуст в CH → raw fallback.
			if cardCH.Object.WallMaterial != "Кирпичный" {
				t.Errorf("include_ch wall = %q", cardCH.Object.WallMaterial)
			}
		}
	}
}

func TestObjectCardSmokeBatch(t *testing.T) {
	env := newSmokeEnv(t)
	ctx := context.Background()
	rows, err := env.pg.Pool().Query(ctx, `
		SELECT 'ads:' || source_id || ':' || avitoid
		FROM ads_listings
		WHERE current_version_id IS NOT NULL
		  AND NOT (source_id = 1 AND avitoid IN ('8565442273', '1021192411', '8672282681'))
		LIMIT 45`)
	if err != nil {
		t.Fatalf("select ids: %v", err)
	}
	ids := []string{"ads:1:8565442273", "ads:1:1021192411", "ads:1:8672282681", "ads:999:missing-1", "not-an-id"}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	// 50 обрабатываемых id (48 найденных + 2 невалидных) + 3 в unprocessed.
	ids = append(ids, "ads:1:2585821740", "ads:1:111", "ads:1:222")
	body, _ := json.Marshal(map[string]any{"ids": ids, "limit": 50})
	var lastDur time.Duration
	var lastBody []byte
	for i := 0; i < 3; i++ {
		code, resp, d := env.do(t, http.MethodPost, "/internal/v1/objects/batch", string(body))
		lastDur, lastBody = d, resp
		if code != http.StatusOK {
			t.Fatalf("batch: HTTP %d: %.500s", code, resp)
		}
		var out objectcard.BatchResponse
		if err := json.Unmarshal(resp, &out); err != nil {
			t.Fatalf("batch invalid JSON: %v", err)
		}
		t.Logf("batch run %d: %d ms, bytes=%d, items=%d, missing=%d, truncated=%v, unprocessed=%d",
			i, d.Milliseconds(), len(resp), len(out.Items), len(out.Missing), out.Truncated, len(out.Unprocessed))
		if i == 0 {
			if len(out.Items) != 48 {
				t.Errorf("items = %d, want 48", len(out.Items))
			}
			if len(out.Missing) != 2 || len(out.Unprocessed) != 3 || !out.Truncated {
				t.Errorf("missing=%v unprocessed=%v truncated=%v, want missing=2 unprocessed=3 truncated=true", out.Missing, out.Unprocessed, out.Truncated)
			}
			withPhoto, totalPhotos := 0, 0
			for _, it := range out.Items {
				if it.ListingID == "" || it.ObservedAt == "" {
					t.Errorf("item missing identity/time: %+v", it)
				}
				if it.MainPhoto != nil {
					withPhoto++
				}
				totalPhotos += it.PhotoCount
			}
			t.Logf("batch items: with main_photo=%d/%d, total photo_count=%d", withPhoto, len(out.Items), totalPhotos)
			if withPhoto == 0 {
				t.Error("no main_photo in 50 real listings — raw->images extraction broken?")
			}
			// Проверка, что в батче нет description/истории/дублей.
			if strings.Contains(string(resp), `"description"`) || strings.Contains(string(resp), `"duplicates"`) || strings.Contains(string(resp), `"history"`) {
				t.Error("batch response must not contain description/history/duplicates")
			}
			assertNoContacts(t, resp)
			// Ищем конкретный свежий СПб item.
			for _, it := range out.Items {
				if it.ListingID == "ads:1:8565442273" {
					t.Logf("batch item 8565442273: %+v", it)
					if it.MainPhoto == nil || *it.MainPhoto == "" || it.PhotoCount == 0 {
						t.Errorf("expected main_photo for 8565442273: %+v", it)
					}
				}
			}
		}
	}
	if lastDur > 1000*time.Millisecond {
		t.Errorf("batch too slow: %v; body=%d B", lastDur, len(lastBody))
	}

	// Конкретный запрос с известными id и невалидными.
	code, resp, d := env.do(t, http.MethodPost, "/internal/v1/objects/batch", `{"ids":["ads:1:8565442273","ads:1:1021192411","bad-id","ads:999:missing"]}`)
	if code != http.StatusOK {
		t.Fatalf("small batch: HTTP %d: %s", code, resp)
	}
	var small objectcard.BatchResponse
	if err := json.Unmarshal(resp, &small); err != nil {
		t.Fatal(err)
	}
	t.Logf("small batch: %d ms, items=%d, missing=%v", d.Milliseconds(), len(small.Items), small.Missing)
	if len(small.Items) != 2 || len(small.Missing) != 2 {
		t.Errorf("small batch items=%d missing=%v", len(small.Items), small.Missing)
	}
	for _, it := range small.Items {
		if it.ListingID == "ads:1:8565442273" {
			if it.Title == "" || it.Price == nil || it.MainPhoto == nil || it.PhotoCount == 0 || it.Address == "" || it.City != "Санкт-Петербург" {
				t.Errorf("known batch item incomplete: %+v", it)
			}
		}
	}
}

// TestObjectCardSmokeDuplicateTiming измеряет фактическую стоимость индексного
// запроса кандидатов в дубли для случайной выборки свежих объявлений и
// сравнивает пулы 24+8+8 и 8+4+4. Помогает выбрать лимит/таймаут.
func TestObjectCardSmokeDuplicateTiming(t *testing.T) {
	env := newSmokeEnv(t)
	ctx := context.Background()
	rows, err := env.pg.Pool().Query(ctx, `
		SELECT id::text, current_city, current_property_type, current_deal_type,
		       current_area_m2::float8, current_price::text
		FROM ads_listings
		WHERE current_version_id IS NOT NULL AND current_city <> '' AND current_area_m2 > 0
		ORDER BY first_seen_at DESC
		LIMIT 20`)
	if err != nil {
		t.Fatal(err)
	}
	type qrow struct {
		id, city, ptype, deal, price string
		area                         float64
	}
	var qs []qrow
	for rows.Next() {
		var q qrow
		if err := rows.Scan(&q.id, &q.city, &q.ptype, &q.deal, &q.area, &q.price); err != nil {
			t.Fatal(err)
		}
		qs = append(qs, q)
	}
	rows.Close()

	run := func(label string, exact, near int, exactIDs int) {
		var durs []time.Duration
		var counts []int
		slow := 0
		for _, q := range qs {
			dctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			t0 := time.Now()
			cands, cerr := env.pg.ObjectCardDuplicateCandidates(dctx, pgstore.ObjectCardDuplicateQuery{
				ExcludeListingID: q.id, City: q.city, PropertyType: q.ptype, DealType: q.deal,
				AreaM2: q.area, ToleranceM2: math.Max(3, q.area*0.10),
				TargetPrice: &q.price, ExactLimit: exact, NearLimit: near,
			})
			d := time.Since(t0)
			cancel()
			if cerr != nil {
				t.Logf("  %s: %s ERR=%v", label, q.id, cerr)
				continue
			}
			durs = append(durs, d)
			counts = append(counts, len(cands))
			if d > 150*time.Millisecond {
				slow++
			}
			_ = exactIDs
		}
		if len(durs) == 0 {
			return
		}
		sort.Slice(durs, func(i, j int) bool { return durs[i] < durs[j] })
		total := 0
		for _, c := range counts {
			total += c
		}
		t.Logf("dup timing %s (%d runs): min=%dms p50=%dms p95=%dms max=%dms; >150ms: %d; avg candidates=%.1f",
			label, len(durs), durs[0].Milliseconds(), percentile(durs, 0.5).Milliseconds(), percentile(durs, 0.95).Milliseconds(),
			durs[len(durs)-1].Milliseconds(), slow, float64(total)/float64(len(durs)))
	}
	run("exact24+near8", 24, 8, 0)
	run("exact12+near4", 12, 4, 0)
	run("exact8+near4", 8, 4, 0)
	run("exact24+near8 (warm)", 24, 8, 0)
	run("exact8+near4 (warm)", 8, 4, 0)
}

func TestObjectCardSmokeUstIlimskAndTimingSample(t *testing.T) {
	env := newSmokeEnv(t)
	ctx := context.Background()

	// Кейс аудитора: Усть-Илимск, продажа, ~79 м². Берём реальное объявление
	// из окна 71.1–86.9 (само объявление — площадь ниже target, но дубли
	// считаются относительно его собственной площади).
	var id string
	err := env.pg.Pool().QueryRow(ctx, `
		SELECT 'ads:' || source_id || ':' || avitoid
		FROM ads_listings
		WHERE current_city = 'Усть-Илимск' AND current_property_type = 'apartment'
		  AND current_deal_type = 'sale' AND current_area_m2 BETWEEN 71.1 AND 86.9
		ORDER BY abs(current_area_m2 - 79)
		LIMIT 1`).Scan(&id)
	if err != nil {
		t.Fatalf("select Ust-Ilimsk listing: %v", err)
	}
	// Прогрев соединений/кэшей.
	_, _, _, _ = env.getCard(t, "ads:1:1021192411")
	card, code, body, d := env.getCard(t, id)
	logCard(t, "ust-ilimsk "+id, card, code, body, d)
	if code != http.StatusOK {
		t.Fatalf("HTTP %d: %s", code, body)
	}
	for _, w := range card.Meta.Warnings {
		if strings.Contains(w, "дубли") || strings.Contains(w, "Дубли") {
			t.Errorf("Ust-Ilimsk duplicates warning: %q (timed out?)", w)
		}
	}
	t.Logf("Ust-Ilimsk duplicates=%d, duration=%d ms", len(card.Duplicates), d.Milliseconds())
	if d > 1000*time.Millisecond {
		t.Errorf("Ust-Ilimsk card too slow: %v", d)
	}
	// Усть-Илимск, 79 м², 3,35 млн: в базе несколько объявлений по одному
	// адресу «ул. Карла Маркса, 59» (в т.ч. cross-source cian/avito) — эвристика
	// должна их найти.
	if len(card.Duplicates) == 0 {
		t.Errorf("Ust-Ilimsk: expected same-address duplicates, got none; warnings=%v", card.Meta.Warnings)
	}
	addrFound := false
	for i, du := range card.Duplicates {
		t.Logf("  ust dup[%d]: %s score=%.3f address=%q reason=%q", i, du.ListingID, du.Score, du.Address, du.Reason)
		if strings.Contains(du.Address, "Карла Маркса, 59") && strings.Contains(du.Reason, "адрес") {
			addrFound = true
		}
		if du.ListingID == id {
			t.Errorf("self in duplicates")
		}
	}
	if !addrFound {
		t.Errorf("Ust-Ilimsk: same-address (Карла Маркса, 59) duplicate not found in top-%d", len(card.Duplicates))
	}

	// Выборка 20 карточек разных городов/категорий для p50/p95.
	rows, err := env.pg.Pool().Query(ctx, `
		SELECT 'ads:' || l.source_id || ':' || l.avitoid
		FROM ads_listings l
		WHERE l.current_version_id IS NOT NULL AND l.current_city <> ''
		ORDER BY l.first_seen_at DESC
		LIMIT 20`)
	if err != nil {
		t.Fatalf("select sample: %v", err)
	}
	var sampleIDs []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		sampleIDs = append(sampleIDs, s)
	}
	rows.Close()

	// Первая (холодная) карточка отдельно, затем 20 замеров подряд.
	durs := make([]time.Duration, 0, len(sampleIDs))
	dupTimeouts := 0
	for _, sid := range sampleIDs {
		c, sc, b, dd := env.getCard(t, sid)
		if sc != http.StatusOK {
			t.Errorf("%s: HTTP %d: %.200s", sid, sc, b)
			continue
		}
		_, _, canonical, ok := objectcard.ParseListingID(sid)
		if !ok {
			t.Fatalf("bad sample listing id %q", sid)
		}
		if len(c.History) == 0 || c.Object.ListingID != canonical {
			t.Errorf("%s: incomplete card", sid)
		}
		for _, w := range c.Meta.Warnings {
			if strings.Contains(w, "дубли") || strings.Contains(w, "Дубли") {
				dupTimeouts++
				t.Logf("sample %s: duplicate warning: %q", sid, w)
			}
		}
		if dd >= 100*time.Millisecond {
			t.Logf("sample slow: %s %d ms city=%q area=%s dups=%d warnings=%v", sid, dd.Milliseconds(), c.Object.City, derefS(c.Object.AreaM2), len(c.Duplicates), c.Meta.Warnings)
		}
		durs = append(durs, dd)
	}
	if len(durs) > 0 {
		all := append([]time.Duration{}, durs...)
		sort.Slice(all, func(i, j int) bool { return all[i] < all[j] })
		p50 := percentile(durs, 0.50)
		p95 := percentile(durs, 0.95)
		t.Logf("timing sample (%d cards): min=%dms p50=%dms p95=%dms max=%dms",
			len(durs), all[0].Milliseconds(), p50.Milliseconds(), p95.Milliseconds(), all[len(all)-1].Milliseconds())
		t.Logf("timing sample: duplicate timeout warnings = %d/%d", dupTimeouts, len(durs))
		if p95 > 1000*time.Millisecond {
			t.Errorf("p95 card latency = %v, want < 1s", p95)
		}
		for _, dd := range durs {
			if dd > 1500*time.Millisecond {
				t.Logf("slow sample card: %d ms", dd.Milliseconds())
			}
		}
	}
}
