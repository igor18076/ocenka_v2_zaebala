package objectcard

import (
	"bytes"
	"encoding/json"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// rawParsed — результат разбора санитизированного raw последней версии ADS.
// raw уже не содержит ключей phone/person/contactname (см. ads.sanitizeRaw),
// но карточка дополнительно фильтрует контактные ключи и маскирует телефоны
// в значениях параметров: требование ТЗ — не отдавать контакты/телефоны.
type rawParsed struct {
	ok          bool
	title       string
	description string
	address     string
	url         string
	metro       string
	region      string
	city        string
	category    string
	lat         *float64
	lon         *float64
	isActual    *int
	timeCreated *time.Time
	timeUpdated *time.Time

	photos []string

	// attrs — человекочитаемые параметры из params / params2 / gk_params.
	attrs []Attribute
	// additional — плоский полный список пар ключ-значение из тех же источников
	// плюс верхнеуровневые param_* коды.
	additional []Param
	// lookup — значения параметров по нижнему регистру ключа (для производных
	// полей: срок аренды, стена, состояние).
	lookup map[string]string

	wallMaterial string
	condition    string
}

// sensitiveKeyRe — ключи, которые нельзя отдавать в attributes /
// additional_params: контакты, телефоны, персональные данные продавца.
// Специально не матчим «Телевизор»/«Телевидение» (там нет "телефон").
var sensitiveKeyRe = regexp.MustCompile(`(?i)(phone|телефон|тел[.:]|contact|контакт|e-?mail|почт|whatsapp|telegram|viber|person|персон|фио|собственник|владел|звон|nickname|skype|мессенджер|соцсет)`)

// phoneValueRe — российские телефонные номера в свободном тексте параметров.
// Применяется только к значениям параметров (не к description/title).
var phoneValueRe = regexp.MustCompile(`(?:\+7|8)[\s\-()]{0,3}\d{3}[\s\-()]{0,3}\d{3}[\s\-]{0,2}\d{2}[\s\-]{0,2}\d{2}`)

func isSensitiveKey(key string) bool {
	return sensitiveKeyRe.MatchString(strings.TrimSpace(key))
}

func maskPhones(s string) string {
	if s == "" {
		return s
	}
	return phoneValueRe.ReplaceAllString(s, "[телефон скрыт]")
}

func lookupKey(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func scalarString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(x)
	case json.Number:
		return x.String()
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(x), 'f', -1, 32)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case bool:
		if x {
			return "true"
		}
		return "false"
	case []any:
		parts := make([]string, 0, len(x))
		for _, it := range x {
			if s := scalarString(it); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ", ")
	default:
		return ""
	}
}

func intOK(v any) (int, bool) {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return int(i), true
		}
		if f, err := x.Float64(); err == nil {
			return int(f), true
		}
	case float64:
		return int(x), true
	case int:
		return x, true
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return 0, false
		}
		if i, err := strconv.Atoi(s); err == nil {
			return i, true
		}
		if f, err := strconv.ParseFloat(strings.ReplaceAll(s, ",", "."), 64); err == nil {
			return int(f), true
		}
	}
	return 0, false
}

func floatOK(v any) (float64, bool) {
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case float64:
		return x, true
	case string:
		s := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(x, " ", ""), ",", "."))
		if s == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		return f, err == nil
	}
	return 0, false
}

func validCoords(lat, lon float64) bool {
	return lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180 && !(lat == 0 && lon == 0)
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedStringKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// leafPath — значение-лист из вложенного params2/gk_params.
type leafPath struct {
	Path  []string
	Value string
}

// flattenLeaves обходит map/array и возвращает скалярные листья с путём.
// Массивы скаляров склеиваются через ", " (как в params2 «Техника»).
func flattenLeaves(prefix []string, v any, out *[]leafPath) {
	switch x := v.(type) {
	case map[string]any:
		for _, k := range sortedKeys(x) {
			flattenLeaves(append(append([]string{}, prefix...), k), x[k], out)
		}
	case []any:
		allScalar := true
		for _, it := range x {
			switch it.(type) {
			case map[string]any, []any:
				allScalar = false
			}
		}
		if allScalar {
			if s := scalarString(x); s != "" {
				*out = append(*out, leafPath{Path: append([]string{}, prefix...), Value: s})
			}
			return
		}
		for i, it := range x {
			flattenLeaves(append(append([]string{}, prefix...), strconv.Itoa(i+1)), it, out)
		}
	default:
		if s := scalarString(x); s != "" {
			*out = append(*out, leafPath{Path: append([]string{}, prefix...), Value: s})
		}
	}
}

func pathSensitive(path []string) bool {
	for _, p := range path {
		if isSensitiveKey(p) {
			return true
		}
	}
	return false
}

var gkKeyNames = map[string]string{
	"title":     "Название",
	"address":   "Адрес",
	"url":       "Ссылка",
	"time":      "Время",
	"city":      "Город",
	"developer": "Застройщик",
	"price":     "Цена",
	"class":     "Класс",
}

// gkSkip — служебные/тяжёлые ключи gk_params, не попадающие в параметры.
var gkSkip = map[string]struct{}{
	"images": {}, "description": {}, "coords": {}, "avitoid": {}, "source_id": {},
}

// validPhotoURL пропускает только абсолютные http(s)-ссылки: javascript:,
// data: и прочие схемы в карточку не попадают.
func validPhotoURL(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 2048 {
		return false
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || (strings.ToLower(u.Scheme) != "http" && strings.ToLower(u.Scheme) != "https") {
		return false
	}
	return true
}

func parseRawPhotos(v any) []string {
	out := make([]string, 0)
	seen := map[string]struct{}{}
	var add func(s string)
	add = func(s string) {
		s = strings.TrimSpace(s)
		if !validPhotoURL(s) {
			return
		}
		if _, ok := seen[s]; ok {
			return
		}
		seen[s] = struct{}{}
		if len(out) < 200 {
			out = append(out, s)
		}
	}
	var walk func(x any)
	walk = func(x any) {
		switch arr := x.(type) {
		case nil:
			return
		case string:
			// Некоторые источники могут отдать images JSON-строкой.
			trimmed := strings.TrimSpace(arr)
			if strings.HasPrefix(trimmed, "[") {
				var nested []any
				if json.Unmarshal([]byte(trimmed), &nested) == nil {
					walk(nested)
					return
				}
			}
			add(arr)
		case []any:
			for _, it := range arr {
				switch el := it.(type) {
				case string:
					add(el)
				case map[string]any:
					// Элемент {imgurl}; запасные варианты — url/src/image.
					for _, k := range sortedKeys(el) {
						lk := strings.ToLower(strings.TrimSpace(k))
						if lk != "imgurl" && lk != "url" && lk != "src" && lk != "image" && lk != "imageurl" {
							continue
						}
						if s, ok := el[k].(string); ok {
							add(s)
							break
						}
					}
				}
			}
		}
	}
	walk(v)
	return out
}

func parseMSKTime(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	msk := time.FixedZone("MSK", 3*3600)
	for _, layout := range []string{
		"2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02 15:04", "2006-01-02",
		time.RFC3339, "2006-01-02 15:04:05 -07:00",
	} {
		if t, err := time.ParseInLocation(layout, s, msk); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

// parseRaw разбирает raw последней версии. Ошибка разбора не фатальна: карточка
// строится по нормализованным колонкам PG, а в warnings попадёт пометка.
func parseRaw(raw []byte) rawParsed {
	out := rawParsed{
		photos:     make([]string, 0),
		attrs:      make([]Attribute, 0),
		additional: make([]Param, 0),
		lookup:     map[string]string{},
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return out
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var root map[string]any
	if err := dec.Decode(&root); err != nil || len(root) == 0 {
		return out
	}
	out.ok = true

	out.title = scalarString(root["title"])
	out.description = scalarString(root["description"])
	out.address = scalarString(root["address"])
	out.url = scalarString(root["url"])
	out.metro = firstNonEmpty(scalarString(root["metro_only"]), scalarString(root["metro"]))
	out.region = scalarString(root["region"])
	out.city = firstNonEmpty(scalarString(root["city1"]), scalarString(root["city"]))
	out.category = firstNonEmpty(scalarString(root["cat2"]), scalarString(root["cat1"]))
	out.photos = parseRawPhotos(root["images"])
	if coords, ok := root["coords"].(map[string]any); ok {
		lat, lok := floatOK(coords["lat"])
		lon, ook := floatOK(coords["lng"])
		if !ook {
			lon, ook = floatOK(coords["lon"])
		}
		if lok && ook && validCoords(lat, lon) {
			out.lat, out.lon = &lat, &lon
		}
	}
	if v, ok := intOK(root["is_actual"]); ok {
		out.isActual = &v
	}
	if t, ok := parseMSKTime(scalarString(root["time_source_created"])); ok {
		out.timeCreated = &t
	}
	if t, ok := parseMSKTime(scalarString(root["time_source_updated"])); ok {
		out.timeUpdated = &t
	}

	// params: плоские человекочитаемые параметры.
	if params, ok := root["params"].(map[string]any); ok {
		for _, key := range sortedKeys(params) {
			if isSensitiveKey(key) {
				continue
			}
			var leaves []leafPath
			flattenLeaves(nil, params[key], &leaves)
			for _, lf := range leaves {
				val := maskPhones(lf.Value)
				if val == "" {
					continue
				}
				k := key
				if len(lf.Path) > 0 {
					k = key + " / " + strings.Join(lf.Path, " / ")
				}
				out.attrs = append(out.attrs, Attribute{Key: k, Value: val})
				out.additional = append(out.additional, Param{Key: k, Value: val})
				out.lookup[lookupKey(k)] = val
				setLookupFirst(out.lookup, lookupKey(key), val)
			}
		}
	}

	// params2: вложенные группы («О квартире», «О доме», ...).
	if params2, ok := root["params2"].(map[string]any); ok {
		for _, top := range sortedKeys(params2) {
			if isSensitiveKey(top) {
				continue
			}
			v := params2[top]
			if _, isMap := v.(map[string]any); !isMap {
				// Плоское значение params2.
				val := maskPhones(scalarString(v))
				if val == "" {
					continue
				}
				out.attrs = append(out.attrs, Attribute{Key: top, Value: val})
				out.additional = append(out.additional, Param{Key: top, Value: val})
				setLookupFirst(out.lookup, lookupKey(top), val)
				continue
			}
			var leaves []leafPath
			flattenLeaves(nil, v, &leaves)
			for _, lf := range leaves {
				if pathSensitive(lf.Path) {
					continue
				}
				val := maskPhones(lf.Value)
				if val == "" {
					continue
				}
				key := strings.Join(lf.Path, " / ")
				full := top + " / " + key
				out.attrs = append(out.attrs, Attribute{Key: key, Value: val, Group: top})
				out.additional = append(out.additional, Param{Key: full, Value: val})
				setLookupFirst(out.lookup, lookupKey(key), val)
				setLookupFirst(out.lookup, lookupKey(full), val)
			}
		}
	}

	// gk_params: параметры ЖК (Яндекс.Недвижимость, новостройки).
	if gk, ok := root["gk_params"].(map[string]any); ok {
		for _, top := range sortedKeys(gk) {
			if isSensitiveKey(top) {
				continue
			}
			if _, skip := gkSkip[strings.ToLower(top)]; skip {
				continue
			}
			leaves := make([]leafPath, 0, 4)
			flattenLeaves(nil, gk[top], &leaves)
			for _, lf := range leaves {
				if pathSensitive(lf.Path) {
					continue
				}
				v := maskPhones(lf.Value)
				if v == "" || len(v) > 500 {
					continue
				}
				key := strings.Join(lf.Path, " / ")
				if name, ok := gkKeyNames[strings.ToLower(top)]; ok {
					key = name
					if len(lf.Path) > 1 {
						key += " / " + strings.Join(lf.Path[1:], " / ")
					}
				} else if top != key {
					key = top + " / " + key
				}
				out.attrs = append(out.attrs, Attribute{Key: key, Value: v, Group: "ЖК"})
				out.additional = append(out.additional, Param{Key: "ЖК / " + key, Value: v})
				setLookupFirst(out.lookup, lookupKey(key), v)
				setLookupFirst(out.lookup, lookupKey("ЖК / "+key), v)
			}
		}
	}

	// Верхнеуровневые коды параметров (param_12721 и т.п.) — только в полный
	// список additional_params: в attributes они дублируют params.
	for _, key := range sortedKeys(root) {
		if !strings.HasPrefix(key, "param_") || isSensitiveKey(key) {
			continue
		}
		val := scalarString(root[key])
		if val == "" {
			continue
		}
		val = maskPhones(val)
		out.additional = append(out.additional, Param{Key: key, Value: val})
		setLookupFirst(out.lookup, lookupKey(key), val)
	}

	// Производные «стена»/«состояние» из параметров (если CH-колонки пусты).
	out.wallMaterial = lookupFirst(out.lookup,
		"тип дома", "материал стен", "материал дома", "стены", "тип здания", "материал")
	out.condition = lookupFirst(out.lookup,
		"состояние", "ремонт", "отделка")
	return out
}

func lookupFirst(m map[string]string, keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(m[k]); v != "" {
			return v
		}
	}
	return ""
}

// setLookupFirst сохраняет первое встреченное значение ключа: params (плоские
// человекочитаемые) приоритетнее вложенных params2/gk_params.
func setLookupFirst(m map[string]string, key, val string) {
	if key == "" || val == "" {
		return
	}
	if _, ok := m[key]; !ok {
		m[key] = val
	}
}

// BuildAttributes собирает человекочитаемый список параметров: сначала
// params/params2/gk_params из raw, затем полезные CH attributes, которых нет в
// raw (без description, «map[...]»-мусора и контактных ключей).
func BuildAttributes(raw rawParsed, chAttrs map[string]string) []Attribute {
	out := make([]Attribute, 0, len(raw.attrs)+len(chAttrs))
	seen := map[string]struct{}{}
	seenValue := map[string]struct{}{}
	for _, a := range raw.attrs {
		key := lookupKey(a.Key)
		if key == "" || a.Value == "" || isSensitiveKey(a.Key) {
			continue
		}
		pair := key + "\x00" + a.Value
		if _, ok := seenValue[pair]; ok {
			continue
		}
		seenValue[pair] = struct{}{}
		seen[key] = struct{}{}
		out = append(out, a)
	}
	for _, key := range sortedStringKeys(chAttrs) {
		val := strings.TrimSpace(chAttrs[key])
		if key == "" || val == "" || isSensitiveKey(key) {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(key), "description") {
			continue
		}
		// normalize v2 сваливает вложенные params2 в Go-строку "map[...]" —
		// такие значения бесполезны и в карточку не попадают.
		if strings.HasPrefix(val, "map[") || strings.HasPrefix(val, "[map[") {
			continue
		}
		if len(val) > 500 {
			continue
		}
		lk := lookupKey(key)
		if _, ok := seen[lk]; ok {
			continue
		}
		seen[lk] = struct{}{}
		out = append(out, Attribute{Key: key, Value: maskPhones(val), Group: "CH"})
	}
	return out
}

// BuildAdditionalParams — полный плоский список пар ключ-значение:
// params, params2, gk_params, верхнеуровневые param_* и CH attributes.
// Контактные ключи исключены, телефоны в значениях замаскированы.
func BuildAdditionalParams(raw rawParsed, chAttrs map[string]string) []Param {
	out := make([]Param, 0, len(raw.additional)+len(chAttrs))
	seenKey := map[string]struct{}{}
	seenPair := map[string]struct{}{}
	add := func(p Param) {
		lk := lookupKey(p.Key)
		if lk == "" || p.Value == "" || isSensitiveKey(p.Key) {
			return
		}
		pair := lk + "\x00" + p.Value
		if _, ok := seenPair[pair]; ok {
			return
		}
		seenPair[pair] = struct{}{}
		seenKey[lk] = struct{}{}
		out = append(out, p)
	}
	for _, p := range raw.additional {
		add(p)
	}
	for _, key := range sortedStringKeys(chAttrs) {
		val := strings.TrimSpace(chAttrs[key])
		if key == "" || val == "" || isSensitiveKey(key) {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(key), "description") {
			continue
		}
		if strings.HasPrefix(val, "map[") || strings.HasPrefix(val, "[map[") {
			continue
		}
		if len(val) > 500 {
			continue
		}
		if _, ok := seenKey[lookupKey(key)]; ok {
			continue
		}
		add(Param{Key: key, Value: maskPhones(val)})
	}
	return out
}
