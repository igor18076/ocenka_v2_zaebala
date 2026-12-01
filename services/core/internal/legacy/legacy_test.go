package legacy

import (
	"strings"
	"testing"
)

const validExport = `{
  "schema": "ocenka.legacy.v1",
  "source_db": "legacy.sqlite",
  "counts": {"objects": 2},
  "data": {
    "objects": [
      {"id": 1, "title": "Квартира на Ленина", "address": "г. Москва, ул. Ленина, 1",
       "type": "Квартира", "area": 54.3, "floors": 5, "year": 1998, "cadastral": "77:01:0001001:1",
       "purpose": "жилое", "client": "Иванов", "cond": "хорошее"},
      {"id": 2, "title": "Дом в Барвихе", "address": "МО, Барвиха", "type": "Жилой дом",
       "area": 220, "year": 2015, "cadastral": "50:20:0010203:1245"}
    ],
    "analogs": [{"id": 1}],
    "object_documents": [{"object_id": 1, "name": "выписка.pdf", "size": 1024}]
  }
}`

func TestParseValidExport(t *testing.T) {
	exp, sha, errs := Parse([]byte(validExport))
	if len(errs) != 0 {
		t.Fatalf("неожиданные ошибки: %v", errs)
	}
	if exp.Schema != SchemaV1 {
		t.Fatalf("схема: %q", exp.Schema)
	}
	if len(sha) != 64 {
		t.Fatalf("sha256 длиной %d", len(sha))
	}
}

func TestParseRejectsWrongSchema(t *testing.T) {
	_, _, errs := Parse([]byte(`{"schema":"legacy.v0","data":{"objects":[{}]}}`))
	if len(errs) == 0 || !strings.Contains(errs[0], "схема") {
		t.Fatalf("ожидалась ошибка схемы, получено: %v", errs)
	}
}

func TestParseRejectsBrokenJSON(t *testing.T) {
	_, _, errs := Parse([]byte(`{"schema":`))
	if len(errs) == 0 {
		t.Fatal("ожидалась ошибка JSON")
	}
}

func TestParseRejectsEmpty(t *testing.T) {
	if _, _, errs := Parse(nil); len(errs) == 0 {
		t.Fatal("ожидалась ошибка пустого файла")
	}
}

func TestBuildPreviewConvertsObjects(t *testing.T) {
	exp, sha, errs := Parse([]byte(validExport))
	if len(errs) != 0 {
		t.Fatalf("ошибки: %v", errs)
	}
	preview := BuildPreview(exp, sha, map[string]bool{})
	if !preview.Valid {
		t.Fatal("предпросмотр должен быть валидным")
	}
	if preview.ProjectCount != 2 {
		t.Fatalf("проектов: %d", preview.ProjectCount)
	}
	first := preview.Projects[0]
	if first.Code != "LEG-1" {
		t.Fatalf("код: %q", first.Code)
	}
	if first.Title != "Квартира на Ленина" {
		t.Fatalf("название: %q", first.Title)
	}
	if first.Asset.Kind != "apartment" {
		t.Fatalf("вид объекта: %q", first.Asset.Kind)
	}
	if first.Asset.AreaM2 != "54.30" && first.Asset.AreaM2 != "54.3" {
		t.Fatalf("площадь: %q", first.Asset.AreaM2)
	}
	second := preview.Projects[1]
	if second.Asset.Kind != "residential_house" {
		t.Fatalf("вид второго объекта: %q", second.Asset.Kind)
	}
	if preview.Unsupported["analogs"] != 1 {
		t.Fatalf("неподдерживаемые сущности: %v", preview.Unsupported)
	}
	if preview.DocumentsCount != 1 {
		t.Fatalf("документы: %d", preview.DocumentsCount)
	}
}

func TestBuildPreviewDetectsConflicts(t *testing.T) {
	exp, sha, _ := Parse([]byte(validExport))
	preview := BuildPreview(exp, sha, map[string]bool{"LEG-1": true})
	if preview.ProjectCount != 1 {
		t.Fatalf("проектов после конфликта: %d", preview.ProjectCount)
	}
	if len(preview.Conflicts) != 1 || preview.Conflicts[0] != "LEG-1" {
		t.Fatalf("конфликты: %v", preview.Conflicts)
	}
}

func TestNormalizeKind(t *testing.T) {
	cases := map[string]string{
		"Квартира":          "apartment",
		"Жилой дом":         "residential_house",
		"Земельный участок": "land",
		"Офис":              "commercial",
		"":                  "other",
		"apartment":         "apartment",
		"unknown":           "other",
	}
	for input, want := range cases {
		if got := normalizeKind(input); got != want {
			t.Errorf("normalizeKind(%q)=%q, ожидалось %q", input, got, want)
		}
	}
}

func TestSanitizeCode(t *testing.T) {
	if got := sanitizeCode("12/34"); got != "12-34" {
		t.Fatalf("sanitizeCode: %q", got)
	}
	if got := sanitizeCode(""); got == "" {
		t.Fatal("пустой код должен заменяться")
	}
}
