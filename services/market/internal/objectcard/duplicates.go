package objectcard

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Эвристика потенциальных дублей:
//   - кандидаты предфильтруются в SQL по индексу ads_listings_city_idx:
//     тот же город + property_type + deal_type + площадь ±tol (tol = max(3 м², 10%));
//   - в Go scoring по нормализованному адресу, расстоянию (<=150 м),
//     площади, комнатам, этажу и цене;
//   - дубль попадает в выдачу, только если есть «сильный» признак: совпал
//     нормализованный адрес (достаточно специфичный), адрес похож (Jaccard
//     или containment токенов >= 0.75), либо координаты <=100 м.
//     Совпадение только «площадь+комнаты+цена» без адреса/гео НЕ считается
//     дублем: в Москве это давало 10 случайных квартир в разных районах.
//   - лимит 10, исключение самого объявления; это эвристика, не подтверждение.
const (
	DuplicateMaxDistanceM = 100.0
	DuplicateLimit        = 10
	duplicateMinScore     = 0.25
)

type dupSelf struct {
	ListingID  string
	SourceCode string
	Address    string
	Lat        *float64
	Lon        *float64
	AreaM2     *float64
	Rooms      *int
	Floor      *int
	Price      *float64
}

func parseFloatPtr(s *string) *float64 {
	if s == nil {
		return nil
	}
	t := strings.TrimSpace(*s)
	if t == "" {
		return nil
	}
	f, err := strconv.ParseFloat(t, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return nil
	}
	return &f
}

func selfFromObject(o Object) dupSelf {
	return dupSelf{
		ListingID:  o.ListingID,
		SourceCode: o.SourceCode,
		Address:    o.Address,
		Lat:        o.Lat,
		Lon:        o.Lon,
		AreaM2:     parseFloatPtr(o.AreaM2),
		Rooms:      o.Rooms,
		Floor:      o.Floor,
		Price:      parseFloatPtr(o.Price),
	}
}

var (
	addressNonAlnumRe = regexp.MustCompile(`[^a-zа-я0-9]+`)
	addressStopWords  = map[string]struct{}{
		"россия": {}, "рф": {}, "область": {}, "край": {}, "район": {}, "город": {},
		"г": {}, "ул": {}, "улица": {}, "дом": {}, "д": {}, "кв": {}, "квартира": {},
		"с": {}, "пос": {}, "п": {}, "муниципальное": {}, "образование": {},
		"го": {}, "о": {}, "обл": {}, "респ": {}, "республика": {}, "мкр": {}, "микрорайон": {},
	}
)

// normalizeAddress — нижний регистр, ё→е, пунктуация → пробел, пробелы схлопнуты.
func normalizeAddress(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "ё", "е")
	s = addressNonAlnumRe.ReplaceAllString(s, " ")
	return strings.Join(strings.Fields(s), " ")
}

func addressTokens(norm string) map[string]struct{} {
	out := map[string]struct{}{}
	for _, tok := range strings.Fields(norm) {
		// Номера домов значимы даже из одной цифры («дом 7»), короткие буквы — нет.
		numeric := true
		for _, r := range tok {
			if r < '0' || r > '9' {
				numeric = false
				break
			}
		}
		if len([]rune(tok)) < 2 && !numeric {
			continue
		}
		if _, stop := addressStopWords[tok]; stop {
			continue
		}
		out[tok] = struct{}{}
	}
	return out
}

func numericAddressTokens(tokens map[string]struct{}) map[string]struct{} {
	out := map[string]struct{}{}
	for tok := range tokens {
		numeric := true
		for _, r := range tok {
			if r < '0' || r > '9' {
				numeric = false
				break
			}
		}
		if numeric {
			out[tok] = struct{}{}
		}
	}
	return out
}

func sameTokenSet(a, b map[string]struct{}) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if _, ok := b[k]; !ok {
			return false
		}
	}
	return true
}

func jaccard(a, b map[string]struct{}) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for k := range a {
		if _, ok := b[k]; ok {
			inter++
		}
	}
	union := len(a) + len(b) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

// containmentAdresses — доля токенов меньшего адреса, найденных в большем.
// Используется ТОЛЬКО когда в обоих адресах есть одинаковый номер дома:
// «Иркутская обл., Усть-Илимск, ул. Карла Маркса, 59» ⊃ «ул. Карла Маркса,
// 59» — один объект; а «Краснодарский край, Анапа, Витязево» ⊂ любого адреса
// села — ещё не совпадение (там нет номера дома).
func containmentAddress(a, b map[string]struct{}) float64 {
	minLen := len(a)
	if len(b) < minLen {
		minLen = len(b)
	}
	if minLen == 0 {
		return 0
	}
	inter := 0
	for k := range a {
		if _, ok := b[k]; ok {
			inter++
		}
	}
	return float64(inter) / float64(minLen)
}

func haversineM(lat1, lon1, lat2, lon2 float64) float64 {
	const earthR = 6371000.0
	rad := math.Pi / 180
	dLat := (lat2 - lat1) * rad
	dLon := (lon2 - lon1) * rad
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1*rad)*math.Cos(lat2*rad)*math.Sin(dLon/2)*math.Sin(dLon/2)
	if a > 1 {
		a = 1
	}
	return 2 * earthR * math.Asin(math.Sqrt(a))
}

func pctDiff(a, b float64) float64 {
	m := math.Max(math.Abs(a), math.Abs(b))
	if m == 0 {
		return 0
	}
	return math.Abs(a-b) / m * 100
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }
func round3(v float64) float64 { return math.Round(v*1000) / 1000 }

func adsSourceCode(code string) string {
	code = strings.TrimSpace(code)
	if code == "" {
		return ""
	}
	if strings.HasPrefix(code, "ads:") {
		return code
	}
	return "ads:" + code
}

type scoredDuplicate struct {
	item   Duplicate
	score  float64
	dist   float64
	hasGeo bool
}

// RankDuplicates считает эвристику дублей и возвращает не более limit
// кандидатов, отсортированных по score (убыв.), затем по расстоянию.
func RankDuplicates(self dupSelf, candidates []DuplicateCandidate, limit int) []Duplicate {
	if limit <= 0 || limit > DuplicateLimit {
		limit = DuplicateLimit
	}
	out := make([]scoredDuplicate, 0, len(candidates))
	selfAddr := normalizeAddress(self.Address)
	selfTokens := addressTokens(selfAddr)
	selfAddrSpecific := len([]rune(selfAddr)) >= 12 || strings.ContainsAny(selfAddr, "0123456789")
	selfArea, selfPrice := self.AreaM2, self.Price

	for _, c := range candidates {
		if c.ListingID == "" || c.ListingID == self.ListingID {
			continue
		}
		cAddr := normalizeAddress(c.Address)
		cTokens := addressTokens(cAddr)
		addrExact := selfAddr != "" && selfAddr == cAddr
		sim := jaccard(selfTokens, cTokens)
		// Номер дома — самый различающий признак: «Комаровa, 7» и «Комарова, 46»
		// не «похожий адрес», даже если остальные токены совпали (Jaccard 0.8).
		numSelf, numCand := numericAddressTokens(selfTokens), numericAddressTokens(cTokens)
		numbersConflict := len(numSelf) > 0 && len(numCand) > 0 && !sameTokenSet(numSelf, numCand)
		if numbersConflict {
			addrExact = false
			sim = 0
		} else if len(numSelf) > 0 && len(numCand) > 0 {
			// Одинаковый номер дома + один адрес с префиксом региона.
			if c := containmentAddress(selfTokens, cTokens); c > sim {
				sim = c
			}
		}
		tokensEnough := len(selfTokens) >= 2 && len(cTokens) >= 2
		addrStrong := (addrExact && selfAddrSpecific) || (tokensEnough && sim >= 0.75)

		var distM *float64
		geoStrong := false
		if self.Lat != nil && self.Lon != nil && c.Lat != nil && c.Lon != nil &&
			validCoords(*self.Lat, *self.Lon) && validCoords(*c.Lat, *c.Lon) {
			d := haversineM(*self.Lat, *self.Lon, *c.Lat, *c.Lon)
			distM = &d
			geoStrong = d <= DuplicateMaxDistanceM
		}

		cArea, cPrice := parseFloatPtr(c.AreaM2), parseFloatPtr(c.Price)
		var areaPct, pricePct *float64
		if selfArea != nil && cArea != nil && *selfArea > 0 && *cArea > 0 {
			p := pctDiff(*selfArea, *cArea)
			areaPct = &p
		}
		if selfPrice != nil && cPrice != nil && *selfPrice > 0 && *cPrice > 0 {
			p := pctDiff(*selfPrice, *cPrice)
			pricePct = &p
		}

		roomsEq := self.Rooms != nil && c.Rooms != nil && *self.Rooms == *c.Rooms
		roomsBoth := self.Rooms != nil && c.Rooms != nil
		floorEq := self.Floor != nil && c.Floor != nil && *self.Floor == *c.Floor
		floorBoth := self.Floor != nil && c.Floor != nil

		// Только адрес или близкие координаты. Одного совпадения
		// площадь+комнаты+цена недостаточно (см. комментарий выше).
		if !(addrStrong || geoStrong) {
			continue
		}

		score := 0.0
		reasons := make([]string, 0, 8)
		switch {
		case addrExact && selfAddrSpecific:
			score += 0.40
			reasons = append(reasons, "совпадает нормализованный адрес")
		case addrExact:
			score += 0.08
			reasons = append(reasons, "совпадает адрес (короткий, низкая специфичность)")
		case tokensEnough && sim >= 0.75:
			score += 0.15 + 0.20*((sim-0.75)/0.25)
			reasons = append(reasons, fmt.Sprintf("похожий адрес (совпадение %.0f%%)", sim*100))
		}
		if distM != nil {
			switch {
			case *distM <= DuplicateMaxDistanceM:
				score += 0.30 + 0.10*(1-*distM/DuplicateMaxDistanceM)
				reasons = append(reasons, fmt.Sprintf("координаты в %.0f м", *distM))
			case *distM <= 300:
				score += 0.08
			}
		}
		if areaPct != nil {
			switch {
			case *areaPct <= 2:
				score += 0.14
			case *areaPct <= 5:
				score += 0.10
			case *areaPct <= 10:
				score += 0.05
			}
			if *areaPct <= 10 {
				reasons = append(reasons, fmt.Sprintf("площадь отличается на %.1f%%", *areaPct))
			}
		}
		if roomsEq {
			score += 0.10
			reasons = append(reasons, "комнаты совпадают")
		} else if roomsBoth {
			score -= 0.05
			reasons = append(reasons, fmt.Sprintf("комнат: %d и %d", *self.Rooms, *c.Rooms))
		}
		if floorEq {
			score += 0.06
			reasons = append(reasons, "этаж совпадает")
		} else if floorBoth {
			score -= 0.02
			reasons = append(reasons, fmt.Sprintf("этаж: %d и %d", *self.Floor, *c.Floor))
		}
		if pricePct != nil {
			switch {
			case *pricePct <= 5:
				score += 0.10
			case *pricePct <= 15:
				score += 0.07
			case *pricePct <= 30:
				score += 0.03
			}
			if *pricePct <= 30 {
				reasons = append(reasons, fmt.Sprintf("цена отличается на %.1f%%", *pricePct))
			}
		}
		if score < 0 {
			score = 0
		}
		if score > 1 {
			score = 1
		}
		if score < duplicateMinScore {
			continue
		}
		candSrc := adsSourceCode(c.SourceCode)
		if candSrc != "" && candSrc != self.SourceCode {
			reasons = append(reasons, "другой источник ("+candSrc+")")
		}
		if len(reasons) == 0 {
			reasons = append(reasons, "совпадение по площади, комнатам и цене")
		}
		item := Duplicate{
			ListingID:  c.ListingID,
			Title:      c.Title,
			Price:      c.Price,
			AreaM2:     c.AreaM2,
			Rooms:      c.Rooms,
			Address:    c.Address,
			SourceCode: candSrc,
			Reason:     strings.Join(reasons, "; "),
			Score:      round3(score),
		}
		if distM != nil {
			d := round1(*distM)
			item.DistanceM = &d
		}
		sd := scoredDuplicate{item: item, score: score}
		if distM != nil {
			sd.dist = *distM
			sd.hasGeo = true
		}
		out = append(out, sd)
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].score != out[j].score {
			return out[i].score > out[j].score
		}
		if out[i].hasGeo != out[j].hasGeo {
			return out[i].hasGeo
		}
		if out[i].hasGeo && out[i].dist != out[j].dist {
			return out[i].dist < out[j].dist
		}
		return out[i].item.ListingID < out[j].item.ListingID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	res := make([]Duplicate, 0, len(out))
	for _, s := range out {
		res = append(res, s.item)
	}
	return res
}
