package objectcard

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// ---- ссылки на объект ----

// RefKind — способ, которым клиент адресовал объект.
type RefKind string

const (
	RefListing     RefKind = "listing_id"
	RefObservation RefKind = "observation_id"
)

// Ref — разобранный идентификатор из пути/query.
type Ref struct {
	Kind          RefKind
	SourceID      int
	Avitoid       string
	ObservationID string
	Raw           string
	ListingID     string
}

// ErrInvalidRef — идентификатор не соответствует поддерживаемому формату.
var ErrInvalidRef = errors.New("invalid object id")

// ParseListingID разбирает listing_id вида ads:<source_id>:<avitoid>.
func ParseListingID(raw string) (sourceID int, avitoid, canonical string, ok bool) {
	id := strings.TrimSpace(raw)
	if !strings.HasPrefix(id, "ads:") || len(id) > 128 {
		return 0, "", "", false
	}
	parts := strings.SplitN(id, ":", 3)
	if len(parts) != 3 || parts[0] != "ads" {
		return 0, "", "", false
	}
	src, err := strconv.Atoi(parts[1])
	if err != nil || src <= 0 || src > 1_000_000 {
		return 0, "", "", false
	}
	av := parts[2]
	if av == "" || len(av) > 64 || strings.ContainsAny(av, " \t\r\n/:") {
		return 0, "", "", false
	}
	for _, r := range av {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_' || r == '-' || r == '.') {
			return 0, "", "", false
		}
	}
	return src, av, fmt.Sprintf("ads:%d:%s", src, av), true
}

func validObservationID(id string) bool {
	if len(id) < 3 || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_' || r == '-' || r == '.') {
			return false
		}
	}
	return true
}

func looksLikeObservationID(id string) bool {
	if strings.HasPrefix(id, "ads_") && len(id) > 8 {
		return true
	}
	if len(id) == 64 {
		for _, r := range id {
			if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
				return false
			}
		}
		return true
	}
	return false
}

// ParseRef разбирает вход карточки. observationIDQuery (query-параметр
// observation_id) имеет приоритет над path id. Поддерживаются:
//   - ads:<source_id>:<avitoid> — listing_id;
//   - obs:<observation_id> — observation_id с префиксом;
//   - observation_id вида ads_<hex> / 64 hex;
//   - ?observation_id=... при любом path id (например, /objects/_?observation_id=...).
func ParseRef(pathID, observationIDQuery string) (Ref, error) {
	if obs := strings.TrimSpace(observationIDQuery); obs != "" {
		obs = strings.TrimPrefix(obs, "obs:")
		if !validObservationID(obs) {
			return Ref{}, fmt.Errorf("%w: observation_id has invalid format", ErrInvalidRef)
		}
		return Ref{Kind: RefObservation, ObservationID: obs, Raw: obs}, nil
	}
	id := strings.TrimSpace(pathID)
	if id == "" {
		return Ref{}, fmt.Errorf("%w: object id is required", ErrInvalidRef)
	}
	if len(id) > 128 {
		return Ref{}, fmt.Errorf("%w: object id is too long", ErrInvalidRef)
	}
	if strings.HasPrefix(id, "obs:") {
		obs := strings.TrimSpace(strings.TrimPrefix(id, "obs:"))
		if !validObservationID(obs) {
			return Ref{}, fmt.Errorf("%w: observation_id has invalid format", ErrInvalidRef)
		}
		return Ref{Kind: RefObservation, ObservationID: obs, Raw: obs}, nil
	}
	if src, av, canonical, ok := ParseListingID(id); ok {
		return Ref{Kind: RefListing, SourceID: src, Avitoid: av, ListingID: canonical, Raw: canonical}, nil
	}
	if looksLikeObservationID(id) {
		return Ref{Kind: RefObservation, ObservationID: id, Raw: id}, nil
	}
	return Ref{}, fmt.Errorf("%w: expected listing_id ads:<source>:<avitoid>, obs:<observation_id> or observation_id", ErrInvalidRef)
}

// ---- форматирование ----

func jsonTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func jsonTimePtr(t *time.Time) *string {
	if t == nil || t.IsZero() {
		return nil
	}
	s := jsonTime(*t)
	return &s
}

func apiIsActualBool(v *int) *bool {
	if v == nil {
		return nil
	}
	b := *v == 1 || *v == 11
	return &b
}

func intStringPtr(v *int) *string {
	if v == nil {
		return nil
	}
	s := strconv.Itoa(*v)
	return &s
}

func cleanText(s string) string {
	s = strings.ReplaceAll(s, "\u00a0", " ")
	return strings.Join(strings.Fields(s), " ")
}

func nonEmptyPtr(s string) *string {
	s = cleanText(s)
	if s == "" {
		return nil
	}
	return &s
}

func parseDec(s *string) (decimal.Decimal, bool) {
	if s == nil {
		return decimal.Zero, false
	}
	t := strings.TrimSpace(*s)
	if t == "" {
		return decimal.Zero, false
	}
	d, err := decimal.NewFromString(t)
	if err != nil {
		return decimal.Zero, false
	}
	return d, true
}

// ObservationID повторяет формулу ADS-наблюдения (ads.Normalized.ObservationID):
// sha256("ads:<source_id>:<avitoid>:<YYYY-MM>")[:32] с префиксом "ads_".
func ObservationID(sourceID int, avitoid string, versionMonth time.Time) string {
	if sourceID <= 0 || avitoid == "" || versionMonth.IsZero() {
		return ""
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("ads:%d:%s:%s", sourceID, avitoid, versionMonth.Format("2006-01"))))
	return "ads_" + hex.EncodeToString(sum[:16])
}

func versionObservationID(listing Listing, v Version) string {
	src := v.SourceID
	if src == 0 {
		src = listing.SourceID
	}
	av := v.Avitoid
	if av == "" {
		av = listing.Avitoid
	}
	month := v.VersionMonth
	if month.IsZero() && !v.ObservedAt.IsZero() {
		t := v.ObservedAt.In(time.FixedZone("MSK", 3*3600))
		month = time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
	}
	return ObservationID(src, av, month)
}

func sourceCodeString(listing Listing, ch *CHObservation) string {
	base := strings.TrimSpace(listing.SourceCode)
	if base == "" && listing.SourceID > 0 {
		base = fmt.Sprintf("source_%d", listing.SourceID)
	}
	if base == "" && ch != nil {
		return strings.TrimSpace(ch.SourceCode)
	}
	if strings.HasPrefix(base, "ads:") {
		return base
	}
	return "ads:" + base
}

// ---- производные поля ----

var rentPeriodKeys = []string{"срок аренды", "срок аренды (параметр)"}

func deriveRentPeriod(dealType string, lookup map[string]string) string {
	if strings.ToLower(strings.TrimSpace(dealType)) != "rent" {
		return ""
	}
	val := strings.ToLower(lookupFirst(lookup, rentPeriodKeys...))
	switch {
	case strings.Contains(val, "посуточ") || strings.Contains(val, "сутк"):
		return "daily"
	case strings.Contains(val, "длительн") || strings.Contains(val, "месяц"):
		return "long"
	default:
		return "unknown"
	}
}

// rentPeriodFromMetric — фолбэк по raw/ads_versions.price_metric, когда
// «Срок аренды» в params отсутствует (встречается у старых версий Avito:
// «₽ за сутки» / «₽ в месяц»).
func rentPeriodFromMetric(metric string) string {
	m := strings.ToLower(strings.TrimSpace(metric))
	switch {
	case m == "":
		return ""
	case strings.Contains(m, "сутк") || strings.Contains(m, "сут.") || strings.Contains(m, "за день") || strings.Contains(m, "в день") || strings.Contains(m, "/день"):
		return "daily"
	case strings.Contains(m, "месяц") || strings.Contains(m, "мес.") || strings.Contains(m, "в месяц") || strings.Contains(m, "/мес"):
		return "long"
	default:
		return ""
	}
}

// deriveUnitPrice повторяет семантику analytics v2 (listings_latest):
// sale → цена за м² (земля — за сотку); rent → цена за период аренды.
// Возвращает unit_price, price_unit и price_per_m2-фолбэк.
func deriveUnitPrice(dealType, propertyType, rentPeriod string, price, area, ppm *string) (unit *string, unitCode string, ppmOut *string) {
	priceD, hasPrice := parseDec(price)
	areaD, hasArea := parseDec(area)
	if hasArea && areaD.LessThanOrEqual(decimal.Zero) {
		hasArea = false
	}
	dt := strings.ToLower(strings.TrimSpace(dealType))
	pt := strings.ToLower(strings.TrimSpace(propertyType))

	// price_per_m2: из PG, а если пусто — считаем из цены и площади.
	ppmOut = ppm
	if (ppmOut == nil || strings.TrimSpace(*ppmOut) == "") && hasPrice && hasArea {
		s := priceD.Div(areaD).Round(2).StringFixed(2)
		ppmOut = &s
	} else if ppmOut != nil && strings.TrimSpace(*ppmOut) == "" {
		ppmOut = nil
	}

	switch {
	case dt == "sale" && pt == "land":
		unitCode = "RUB_PER_SOTKA"
		if hasPrice && hasArea {
			s := priceD.Div(areaD.Div(decimal.NewFromInt(100))).Round(2).StringFixed(2)
			unit = &s
		}
	case dt == "sale":
		unitCode = "RUB_PER_M2"
		if hasPrice && hasArea {
			s := priceD.Div(areaD).Round(2).StringFixed(2)
			unit = &s
		}
	case dt == "rent" && rentPeriod == "long":
		unitCode = "RUB_PER_MONTH"
		if hasPrice {
			s := priceD.Round(2).StringFixed(2)
			unit = &s
		}
	case dt == "rent" && rentPeriod == "daily":
		unitCode = "RUB_PER_DAY"
		if hasPrice {
			s := priceD.Round(2).StringFixed(2)
			unit = &s
		}
	default:
		unitCode = ""
	}
	return unit, unitCode, ppmOut
}

func propertyTypeCategory(pt string) string {
	switch strings.ToLower(strings.TrimSpace(pt)) {
	case "apartment":
		return "Квартиры"
	case "room":
		return "Комнаты"
	case "house":
		return "Дома, дачи, коттеджи"
	case "land":
		return "Земельные участки"
	case "garage":
		return "Гаражи и машиноместа"
	case "commercial":
		return "Коммерческая недвижимость"
	case "car", "vehicle":
		return "Транспорт"
	default:
		return ""
	}
}

// ---- актуальность ----

func confirmedStatus(active bool) string {
	if active {
		return "confirmed_active"
	}
	return "confirmed_inactive"
}

func apiStatus(active bool) string {
	if active {
		return "api_flag_active"
	}
	return "api_flag_inactive"
}

func activeWord(active bool) string {
	if active {
		return "активно"
	}
	return "не активно"
}

// buildActuality сводит ads_listings.is_actual / last_check_at и историю
// ads_actual_checks в честный статус. Отсутствие проверки не трактуется как
// снятие объявления.
func buildActuality(listing Listing, latest Version, checks []ActualCheck) (Actuality, *time.Time, []string) {
	a := Actuality{
		Status: "unknown",
		Source: "none",
		Checks: make([]CheckItem, 0, len(checks)),
	}
	var warnings []string

	sorted := append([]ActualCheck{}, checks...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].CheckedAt.After(sorted[j].CheckedAt) })
	for _, c := range sorted {
		a.Checks = append(a.Checks, CheckItem{CheckedAt: jsonTime(c.CheckedAt), IsActual: c.IsActual})
	}
	var latestCheck *ActualCheck
	if len(sorted) > 0 {
		lc := sorted[0]
		latestCheck = &lc
	}

	lastChecked := listing.LastCheckAt
	if latestCheck != nil && (lastChecked == nil || latestCheck.CheckedAt.After(*lastChecked)) {
		t := latestCheck.CheckedAt
		lastChecked = &t
	}

	apiFlag := apiIsActualBool(latest.APIIsActual)

	// Проверка авторитетна, если она не старше состояния ads_listings
	// (last_check_at), а для непривязанных проверок — не старше последнего
	// наблюдения. Иначе это лишь исторический факт: статус берём из флага
	// последней версии, а проверку оставляем в actuality.checks.
	checkAuthoritative := false
	if latestCheck != nil {
		switch {
		case listing.LastCheckAt != nil:
			checkAuthoritative = !latestCheck.CheckedAt.Before(*listing.LastCheckAt)
		case !latest.ObservedAt.IsZero():
			checkAuthoritative = !latestCheck.CheckedAt.Before(latest.ObservedAt)
		default:
			checkAuthoritative = true
		}
	}
	staleChecksNote := ""
	if latestCheck != nil && !checkAuthoritative {
		staleChecksNote = " Найденные проверки ads_actual_checks старше последнего наблюдения и для статуса не использованы."
	}

	switch {
	case checkAuthoritative:
		b := latestCheck.IsActual
		a.IsActive = &b
		a.Status = confirmedStatus(b)
		a.Source = "ads_actual_checks"
		if listing.LastCheckAt == nil {
			a.Note = fmt.Sprintf("Актуальность подтверждена проверкой ads_actual_checks от %s (проверка найдена по source_id+avitoid; в ads_listings.last_check_at не отражена): объявление %s.",
				jsonTime(latestCheck.CheckedAt), activeWord(b))
			warnings = append(warnings, "Проверка актуальности найдена в ads_actual_checks, но ads_listings.last_check_at не обновлён — использован результат последней проверки.")
		} else {
			a.Note = fmt.Sprintf("Актуальность подтверждена проверкой ads_actual_checks от %s: объявление %s.", jsonTime(latestCheck.CheckedAt), activeWord(b))
		}
	case listing.LastCheckAt != nil && listing.IsActual != nil:
		b := *listing.IsActual
		a.IsActive = &b
		a.Status = confirmedStatus(b)
		a.Source = "ads_actual_checks"
		a.Note = fmt.Sprintf("Актуальность подтверждена проверкой (ads_listings.last_check_at=%s): объявление %s.", jsonTime(*listing.LastCheckAt), activeWord(b))
	case listing.IsActual != nil:
		b := *listing.IsActual
		a.IsActive = &b
		a.Status = apiStatus(b)
		a.Source = "ads_listings"
		a.Note = "Проверка актуальности (ads_actual_checks) не проводилась: is_active — флаг is_actual последней версии ADS API (11/1 = активно), не подтверждён независимой проверкой." + staleChecksNote
	case apiFlag != nil:
		b := *apiFlag
		a.IsActive = &b
		a.Status = apiStatus(b)
		a.Source = "ads_versions"
		a.Note = "Проверка актуальности (ads_actual_checks) не проводилась: is_active взят из api_is_actual последней версии (ads_versions.api_is_actual)." + staleChecksNote
	default:
		a.Note = "Актуальность неизвестна: источник не передал is_actual, проверок ads_actual_checks нет." + staleChecksNote
	}
	a.LastCheckedAt = jsonTimePtr(lastChecked)
	return a, lastChecked, warnings
}

// ---- история, цены, изменения ----

type historyData struct {
	Versions      []Version
	Items         []HistoryItem
	PriceHistory  []PricePoint
	Changes       []Change
	PriceStats    *PriceStats
	FirstObserved *time.Time
	LastObserved  *time.Time
}

// PriceStats — сводка изменений цены по истории версий.
type PriceStats struct {
	Changes   int     `json:"changes"`
	Cuts      int     `json:"cuts"`
	Ups       int     `json:"ups"`
	MaxCutPct float64 `json:"max_cut_pct"`
	MinPrice  *string `json:"min_price"`
	MaxPrice  *string `json:"max_price"`
}

func sortVersionsAsc(in []Version, latest Version) []Version {
	vs := append([]Version{}, in...)
	sort.SliceStable(vs, func(i, j int) bool {
		if !vs[i].ObservedAt.Equal(vs[j].ObservedAt) {
			return vs[i].ObservedAt.Before(vs[j].ObservedAt)
		}
		if !vs[i].VersionMonth.Equal(vs[j].VersionMonth) {
			return vs[i].VersionMonth.Before(vs[j].VersionMonth)
		}
		return vs[i].ID < vs[j].ID
	})
	hasLatest := false
	for _, v := range vs {
		if latest.ID != "" && v.ID == latest.ID {
			hasLatest = true
			break
		}
		if v.VersionMonth.Equal(latest.VersionMonth) && v.ObservedAt.Equal(latest.ObservedAt) {
			hasLatest = true
			break
		}
	}
	if !hasLatest {
		vs = append(vs, latest)
		sort.SliceStable(vs, func(i, j int) bool {
			if !vs[i].ObservedAt.Equal(vs[j].ObservedAt) {
				return vs[i].ObservedAt.Before(vs[j].ObservedAt)
			}
			return vs[i].VersionMonth.Before(vs[j].VersionMonth)
		})
	}
	return vs
}

func buildHistoryData(listing Listing, latest Version, hist []Version) historyData {
	versions := sortVersionsAsc(hist, latest)
	hd := historyData{Versions: versions}
	hd.Items = make([]HistoryItem, 0, len(versions))
	for _, v := range versions {
		hd.Items = append(hd.Items, HistoryItem{
			ObservationID: versionObservationID(listing, v),
			ObservedAt:    jsonTime(v.ObservedAt),
			Price:         v.Price,
			AreaM2:        v.AreaM2,
			Rooms:         v.Rooms,
			Floor:         v.Floor,
			Title:         v.Title,
			Address:       v.Address,
			IsActive:      apiIsActualBool(v.APIIsActual),
			SourceURL:     v.URL,
		})
	}
	if len(versions) > 0 {
		first := versions[0].ObservedAt
		last := versions[len(versions)-1].ObservedAt
		hd.FirstObserved = &first
		hd.LastObserved = &last
	}
	hd.PriceHistory = buildPriceHistory(versions)
	hd.Changes = buildChanges(versions)
	hd.PriceStats = buildPriceStats(versions)
	return hd
}

func sameStrPtr(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func buildPriceHistory(versions []Version) []PricePoint {
	out := make([]PricePoint, 0, len(versions))
	var prevPrice, prevPPM *string
	var prevCurrency string
	have := false
	for _, v := range versions {
		if v.Price == nil && v.PricePerM2 == nil {
			continue
		}
		if have && sameStrPtr(v.Price, prevPrice) && sameStrPtr(v.PricePerM2, prevPPM) && v.Currency == prevCurrency {
			continue
		}
		out = append(out, PricePoint{Date: jsonTime(v.ObservedAt), Price: v.Price, PricePerM2: v.PricePerM2})
		prevPrice, prevPPM, prevCurrency = v.Price, v.PricePerM2, v.Currency
		have = true
	}
	return out
}

func valuesEqual(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	ca, cb := cleanText(*a), cleanText(*b)
	if strings.EqualFold(ca, cb) {
		return true
	}
	da, oka := parseDec(a)
	db, okb := parseDec(b)
	return oka && okb && da.Equal(db)
}

// changeValuePtr очищает строку для сравнения, но сохраняет исходное значение
// (числовые строки — как в PG, текст — без лишних пробелов).
func changeValuePtr(s string) *string {
	s = cleanText(s)
	if s == "" {
		return nil
	}
	return &s
}

func buildChanges(versions []Version) []Change {
	out := make([]Change, 0)
	if len(versions) < 2 {
		return out
	}
	type fieldDef struct {
		name string
		get  func(Version) *string
	}
	fields := []fieldDef{
		{"price", func(v Version) *string { return v.Price }},
		{"area_m2", func(v Version) *string { return v.AreaM2 }},
		{"rooms", func(v Version) *string { return intStringPtr(v.Rooms) }},
		{"floor", func(v Version) *string { return intStringPtr(v.Floor) }},
		{"floors_total", func(v Version) *string { return intStringPtr(v.FloorsTotal) }},
		{"year_built", func(v Version) *string { return intStringPtr(v.YearBuilt) }},
		{"address", func(v Version) *string { return changeValuePtr(v.Address) }},
		{"title", func(v Version) *string { return changeValuePtr(v.Title) }},
		{"deal_type", func(v Version) *string { return changeValuePtr(v.DealType) }},
		{"property_type", func(v Version) *string { return changeValuePtr(v.PropertyType) }},
		{"region", func(v Version) *string { return changeValuePtr(v.Region) }},
		{"city", func(v Version) *string { return changeValuePtr(v.City) }},
		{"district", func(v Version) *string { return changeValuePtr(v.District) }},
	}
	for i := 1; i < len(versions); i++ {
		prev, cur := versions[i-1], versions[i]
		for _, f := range fields {
			from, to := f.get(prev), f.get(cur)
			if valuesEqual(from, to) {
				continue
			}
			out = append(out, Change{
				Field:      f.name,
				From:       from,
				To:         to,
				ObservedAt: jsonTime(cur.ObservedAt),
			})
		}
	}
	return out
}

func buildPriceStats(versions []Version) *PriceStats {
	ps := &PriceStats{}
	var minD, maxD decimal.Decimal
	haveMin, haveMax := false, false
	var prevD decimal.Decimal
	havePrev := false
	prevCur := ""
	for _, v := range versions {
		d, ok := parseDec(v.Price)
		if !ok {
			continue
		}
		if !haveMin || d.LessThan(minD) {
			minD, haveMin = d, true
		}
		if !haveMax || d.GreaterThan(maxD) {
			maxD, haveMax = d, true
		}
		if havePrev && prevCur == v.Currency {
			switch {
			case d.GreaterThan(prevD):
				ps.Changes++
				ps.Ups++
			case d.LessThan(prevD):
				ps.Changes++
				ps.Cuts++
				if prevD.GreaterThan(decimal.Zero) {
					pct := prevD.Sub(d).Div(prevD).Mul(decimal.NewFromInt(100))
					f, _ := pct.Float64()
					if f > ps.MaxCutPct {
						ps.MaxCutPct = f
					}
				}
			}
		}
		prevD, prevCur, havePrev = d, v.Currency, true
	}
	ps.MaxCutPct = round2(ps.MaxCutPct)
	if haveMin {
		s := minD.Round(2).StringFixed(2)
		ps.MinPrice = &s
	}
	if haveMax {
		s := maxD.Round(2).StringFixed(2)
		ps.MaxPrice = &s
	}
	if !haveMin && !haveMax {
		return nil
	}
	return ps
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

// ---- сборка карточки ----

// Build собирает Card из заранее загруженных данных. Функция чистая: не
// обращается к БД и не скачивает ресурсы.
func Build(in Input) Card {
	fetchedAt := in.FetchedAt
	if fetchedAt.IsZero() {
		fetchedAt = time.Now().UTC()
	}
	raw := parseRaw(in.Latest.Raw)
	ch := in.CH
	var chAttrs map[string]string
	var chWall, chCond string
	if ch != nil {
		chAttrs = ch.Attributes
		chWall = strings.TrimSpace(ch.WallMaterial)
		chCond = strings.TrimSpace(ch.Condition)
	}

	attrs := BuildAttributes(raw, chAttrs)
	additional := BuildAdditionalParams(raw, chAttrs)

	lookup := raw.lookup
	if lookup == nil {
		lookup = map[string]string{}
	}
	for k, v := range chAttrs {
		lk := lookupKey(k)
		if _, ok := lookup[lk]; !ok {
			lookup[lk] = strings.TrimSpace(v)
		}
	}

	lat, lon := in.Latest.Lat, in.Latest.Lon
	if (lat == nil || lon == nil) && raw.lat != nil && raw.lon != nil {
		lat, lon = raw.lat, raw.lon
	}
	if (lat == nil || lon == nil) && ch != nil && ch.Lat != nil && ch.Lon != nil {
		lat, lon = ch.Lat, ch.Lon
	}

	title := firstNonEmpty(in.Latest.Title, raw.title)
	description := firstNonEmpty(in.Latest.Description, raw.description, func() string {
		if ch != nil {
			return ch.Description
		}
		return ""
	}())
	address := firstNonEmpty(in.Latest.Address, raw.address, func() string {
		if ch != nil {
			return ch.Address
		}
		return ""
	}())
	region := firstNonEmpty(in.Latest.Region, raw.region)
	city := firstNonEmpty(in.Latest.City, raw.city, func() string {
		if ch != nil {
			return ch.City
		}
		return ""
	}())
	district := firstNonEmpty(in.Latest.District, func() string {
		if ch != nil {
			return ch.District
		}
		return ""
	}())
	sourceURL := firstNonEmpty(in.Latest.URL, raw.url, func() string {
		if ch != nil {
			return ch.SourceURL
		}
		return ""
	}())
	propertyType := firstNonEmpty(in.Latest.PropertyType, func() string {
		if ch != nil {
			return ch.PropertyType
		}
		return ""
	}())
	dealType := firstNonEmpty(in.Latest.DealType, func() string {
		if ch != nil {
			return ch.DealType
		}
		return ""
	}())
	currency := firstNonEmpty(in.Latest.Currency, func() string {
		if ch != nil {
			return strings.TrimSpace(ch.Currency)
		}
		return ""
	}(), "RUB")

	publishedAt := in.Latest.SourceCreatedAt
	if publishedAt == nil {
		publishedAt = raw.timeCreated
	}
	if publishedAt == nil && ch != nil {
		publishedAt = ch.PublishedAt
	}
	observedAt := in.Latest.ObservedAt
	if observedAt.IsZero() && ch != nil {
		observedAt = ch.ObservedAt
	}
	if observedAt.IsZero() {
		observedAt = fetchedAt
	}
	updatedAt := observedAt
	if in.Latest.SourceUpdatedAt != nil {
		updatedAt = *in.Latest.SourceUpdatedAt
	} else if raw.timeUpdated != nil {
		updatedAt = *raw.timeUpdated
	}

	observedID := versionObservationID(in.Listing, in.Latest)
	if observedID == "" && ch != nil {
		observedID = ch.ObservationID
	}

	rentPeriod := deriveRentPeriod(dealType, lookup)
	if rentPeriod == "unknown" {
		if p := rentPeriodFromMetric(in.Latest.PriceMetric); p != "" {
			rentPeriod = p
		}
	}
	unitPrice, priceUnit, ppm := deriveUnitPrice(dealType, propertyType, rentPeriod,
		in.Latest.Price, in.Latest.AreaM2, in.Latest.PricePerM2)
	price := in.Latest.Price

	actuality, _, actWarnings := buildActuality(in.Listing, in.Latest, in.Checks)

	category := firstNonEmpty(raw.category, propertyTypeCategory(propertyType))

	obj := Object{
		ListingID:        fmt.Sprintf("ads:%d:%s", in.Listing.SourceID, in.Listing.Avitoid),
		ObservationID:    observedID,
		SourceCode:       sourceCodeString(in.Listing, ch),
		SourceURL:        sourceURL,
		Title:            title,
		Description:      description,
		Price:            price,
		PricePerM2:       ppm,
		UnitPrice:        unitPrice,
		PriceUnit:        priceUnit,
		Currency:         currency,
		PropertyType:     propertyType,
		DealType:         dealType,
		RentPeriod:       rentPeriod,
		Category:         category,
		Address:          address,
		Region:           region,
		City:             city,
		District:         district,
		Lat:              lat,
		Lon:              lon,
		PublishedAt:      jsonTimePtr(publishedAt),
		ObservedAt:       jsonTime(observedAt),
		UpdatedAt:        jsonTime(updatedAt),
		IsActive:         actuality.IsActive,
		LastCheckedAt:    actuality.LastCheckedAt,
		Floor:            in.Latest.Floor,
		FloorsTotal:      in.Latest.FloorsTotal,
		Rooms:            in.Latest.Rooms,
		AreaM2:           in.Latest.AreaM2,
		YearBuilt:        in.Latest.YearBuilt,
		WallMaterial:     firstNonEmpty(chWall, raw.wallMaterial),
		Condition:        firstNonEmpty(chCond, raw.condition),
		Photos:           raw.photos,
		Attributes:       attrs,
		AdditionalParams: additional,
	}
	if obj.ListingID == "ads:0:" {
		obj.ListingID = ""
	}
	if obj.Photos == nil {
		obj.Photos = make([]string, 0)
	}
	if obj.Attributes == nil {
		obj.Attributes = make([]Attribute, 0)
	}
	if obj.AdditionalParams == nil {
		obj.AdditionalParams = make([]Param, 0)
	}

	hd := buildHistoryData(in.Listing, in.Latest, in.History)
	if hd.Items == nil {
		hd.Items = make([]HistoryItem, 0)
	}
	if hd.PriceHistory == nil {
		hd.PriceHistory = make([]PricePoint, 0)
	}
	if hd.Changes == nil {
		hd.Changes = make([]Change, 0)
	}

	self := selfFromObject(obj)
	dups := make([]Duplicate, 0)
	if in.DuplicatesChecked {
		dups = RankDuplicates(self, in.Duplicates, 10)
	}

	// ---- warnings ----
	warnings := make([]string, 0, len(in.Warnings)+8)
	warnings = append(warnings, in.Warnings...)
	warnings = append(warnings, actWarnings...)
	if len(in.Latest.Raw) > 0 && !raw.ok {
		warnings = append(warnings, "raw последней версии не разобран как JSON-объект: photos и параметры могут отсутствовать.")
	}
	if len(obj.Photos) == 0 {
		warnings = append(warnings, "Фотографии отсутствуют: в raw последней версии нет валидных images[].imgurl.")
	}
	if obj.Lat == nil || obj.Lon == nil {
		warnings = append(warnings, "Координаты не указаны: расстояние для потенциальных дублей не рассчитывалось.")
	}
	if len(hd.Items) <= 1 {
		warnings = append(warnings, "Доступна только одна версия объявления — история изменений пуста.")
	}
	if strings.TrimSpace(obj.Description) == "" {
		warnings = append(warnings, "Описание отсутствует.")
	}
	if len(obj.Attributes) == 0 {
		warnings = append(warnings, "Параметры объекта отсутствуют: raw.params / params2 / gk_params и CH attributes пусты.")
	}
	if in.ExtrasCount > 0 {
		warnings = append(warnings, fmt.Sprintf("В ads_version_extras найдено %d внутримесячных снимков; история и изменения построены по каноническим версиям ads_versions.", in.ExtrasCount))
	}
	switch actuality.Status {
	case "api_flag_active", "api_flag_inactive":
		warnings = append(warnings, "Проверка актуальности (ads_actual_checks) не проводилась: is_active — флаг источника (ADS API), не подтверждён независимой проверкой.")
	case "unknown":
		warnings = append(warnings, "Актуальность неизвестна: нет ни флага is_actual, ни проверок ads_actual_checks.")
	}
	if !observedAt.IsZero() && fetchedAt.Sub(observedAt) > 45*24*time.Hour {
		warnings = append(warnings, fmt.Sprintf("Последнее наблюдение было %d дней назад; актуальность цены и статуса не гарантируется.", int(fetchedAt.Sub(observedAt).Hours()/24)))
	}
	if in.DuplicateSkipReason != "" {
		warnings = append(warnings, in.DuplicateSkipReason)
	}

	sources := make([]string, 0, len(in.DataSources)+3)
	seenSrc := map[string]struct{}{}
	addSrc := func(s string) {
		if s == "" {
			return
		}
		if _, ok := seenSrc[s]; ok {
			return
		}
		seenSrc[s] = struct{}{}
		sources = append(sources, s)
	}
	if len(in.DataSources) == 0 {
		addSrc("postgres:ads_listings")
		addSrc("postgres:ads_versions")
		addSrc("postgres:ads_actual_checks")
	}
	for _, s := range in.DataSources {
		addSrc(s)
	}
	if in.ExtrasCount > 0 {
		addSrc("postgres:ads_version_extras")
	}
	if in.CH != nil {
		addSrc("clickhouse:listings_history")
	}

	meta := Meta{
		FetchedAt:       jsonTime(fetchedAt),
		DataSources:     sources,
		Warnings:        dedupeStrings(warnings),
		PhotoPolicy:     PhotoPolicy,
		Disclaimer:      Disclaimer,
		FirstObservedAt: jsonTimePtr(hd.FirstObserved),
		LastObservedAt:  jsonTimePtr(hd.LastObserved),
		VersionsCount:   len(hd.Items),
		RequestedID:     in.RequestedID,
		ResolvedBy:      in.ResolvedBy,
		PriceStats:      hd.PriceStats,
	}
	if meta.Warnings == nil {
		meta.Warnings = make([]string, 0)
	}

	return Card{
		Object:       obj,
		History:      hd.Items,
		PriceHistory: hd.PriceHistory,
		Changes:      hd.Changes,
		Actuality:    actuality,
		Duplicates:   dups,
		Meta:         meta,
	}
}

func dedupeStrings(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]struct{}{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

// ---- батч ----

// BuildBatchItem преобразует строку PG в краткую карточку.
func BuildBatchItem(row BatchRow) BatchItem {
	isActive := row.IsActual
	if isActive == nil {
		isActive = apiIsActualBool(row.APIIsActual)
	}
	var mainPhoto *string
	if row.MainPhoto != nil {
		u := strings.TrimSpace(*row.MainPhoto)
		if validPhotoURL(u) {
			mainPhoto = &u
		}
	}
	obs := row.ObservedAt
	return BatchItem{
		ListingID:    fmt.Sprintf("ads:%d:%s", row.SourceID, row.Avitoid),
		Title:        row.Title,
		Price:        row.Price,
		PricePerM2:   row.PricePerM2,
		AreaM2:       row.AreaM2,
		Rooms:        row.Rooms,
		Floor:        row.Floor,
		Address:      row.Address,
		Region:       row.Region,
		City:         row.City,
		District:     row.District,
		Lat:          row.Lat,
		Lon:          row.Lon,
		SourceCode:   sourceCodeString(Listing{SourceID: row.SourceID, SourceCode: row.SourceCode}, nil),
		SourceURL:    row.SourceURL,
		PublishedAt:  jsonTimePtr(row.PublishedAt),
		ObservedAt:   jsonTime(obs),
		IsActive:     isActive,
		MainPhoto:    mainPhoto,
		PhotoCount:   row.PhotoCount,
		PropertyType: row.PropertyType,
		DealType:     row.DealType,
	}
}
