package store

import (
	"testing"

	"ocenka/libs/go/httpx"
)

func TestMethodRequirementsAreIndependent(t *testing.T) {
	cases := []struct {
		code   string
		known  bool
		reqCmp bool
		minCmp int
		area   bool
	}{
		{MethodComparative, true, true, 1, true},
		{MethodIncome, true, false, 0, false},
		{MethodCost, true, false, 0, false},
		{MethodCombined, true, false, 1, true},
		{"comparative_market", true, true, 1, true},
		{"no.such.method", false, false, 0, false},
	}
	for _, c := range cases {
		t.Run(c.code, func(t *testing.T) {
			req, ok := MethodRequirementsFor(c.code)
			if ok != c.known {
				t.Fatalf("known = %v, want %v", ok, c.known)
			}
			if !ok {
				return
			}
			if req.RequiresComparables != c.reqCmp || req.MinComparables != c.minCmp || req.RequiresSubjectArea != c.area {
				t.Fatalf("requirements = %+v, want reqCmp=%v min=%d area=%v", req, c.reqCmp, c.minCmp, c.area)
			}
			if req.RequirementsVersion == "" {
				t.Fatal("requirements_version must be set")
			}
		})
	}
}

func TestCombinedComparablesAreConditional(t *testing.T) {
	// applied.comp=true → аналоги обязательны (min 1)
	req, min, _ := comparablesRequirement(MethodCombined, map[string]any{
		"applied": map[string]any{"comp": true, "income": false, "cost": true},
	})
	if !req || min != 1 {
		t.Fatalf("applied.comp=true: required=%v min=%d, want true/1", req, min)
	}
	// applied.comp=false → аналоги не требуются, даже если в проекте их нет
	req, min, _ = comparablesRequirement(MethodCombined, map[string]any{
		"applied": map[string]any{"comp": false, "income": false, "cost": true},
	})
	if req || min != 0 {
		t.Fatalf("applied.comp=false: required=%v min=%d, want false/0", req, min)
	}
	// Строковые bool из HTML-формы ("false") не должны трактоваться как true.
	req, _, _ = comparablesRequirement(MethodCombined, map[string]any{
		"applied": map[string]any{"comp": "false"},
	})
	if req {
		t.Fatal(`applied.comp="false" must not require comparables`)
	}
	// cost/income — никогда не требуют аналогов.
	for _, code := range []string{MethodCost, MethodIncome} {
		req, min, _ := comparablesRequirement(code, map[string]any{"cost": map[string]any{"n": 1, "m": 1}})
		if req || min != 0 {
			t.Fatalf("%s: comparables required=%v min=%d, want false/0", code, req, min)
		}
	}
}

func TestMissingMethodParams(t *testing.T) {
	cases := []struct {
		name   string
		code   string
		params map[string]any
		want   []string
	}{
		{"cost empty", MethodCost, map[string]any{}, []string{"cost.n", "cost.m"}},
		{"cost ok", MethodCost, map[string]any{"cost": map[string]any{"n": 56820, "m": 54}}, []string{}},
		{"income empty", MethodIncome, map[string]any{}, []string{"income.area_m2", "income.rent_per_m2_month", "income.vacancy_pct", "income.opex_pct", "income.cap_rate_pct"}},
		{"income partial", MethodIncome, map[string]any{"income": map[string]any{"area_m2": 54, "vacancy_pct": 0, "rent_per_m2_month": 1200}}, []string{"income.opex_pct", "income.cap_rate_pct"}},
		{"combined applied cost only", MethodCombined, map[string]any{
			"weights": map[string]any{"comp": 0, "income": 0, "cost": 100},
			"applied": map[string]any{"comp": false, "income": false, "cost": true},
		}, []string{"cost.n", "cost.m"}},
		{"combined all applied", MethodCombined, map[string]any{
			"weights": map[string]any{"comp": 50, "income": 20, "cost": 30},
			"applied": map[string]any{"comp": true, "income": true, "cost": true},
			"income":  map[string]any{"area_m2": 54, "rent_per_m2_month": 1200, "vacancy_pct": 10, "opex_pct": 20, "cap_rate_pct": 8},
			"cost":    map[string]any{"n": 56820, "m": 54},
		}, []string{}},
		{"comparative needs no overrides", MethodComparative, map[string]any{}, []string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := missingMethodParams(c.code, c.params)
			if len(got) != len(c.want) {
				t.Fatalf("missing = %v, want %v", got, c.want)
			}
			for i := range got {
				if got[i] != c.want[i] {
					t.Fatalf("missing = %v, want %v", got, c.want)
				}
			}
		})
	}
}

func TestSanitizeAndMergeParameters(t *testing.T) {
	base := map[string]any{
		"income":  map[string]any{"area_m2": 54.0, "rent_per_m2_month": 1200.0, "vacancy_pct": 10.0, "opex_pct": 20.0, "cap_rate_pct": 8.0},
		"cost":    map[string]any{"n": 56820.0, "m": 54.0},
		"weights": map[string]any{"comp": 50.0, "income": 20.0, "cost": 30.0},
		"evil":    "drop me",
	}
	merged := mergeMethodParameters(base, map[string]any{
		"cost": map[string]any{"n": 60000.0, "k_reg": 1.05},
		"hack": true,
	})
	if _, ok := merged["evil"]; ok {
		t.Fatal("unknown top-level key must be dropped")
	}
	if _, ok := merged["hack"]; ok {
		t.Fatal("unknown override key must be dropped")
	}
	cost := merged["cost"].(map[string]any)
	if cost["n"].(float64) != 60000 || cost["m"].(float64) != 54 || cost["k_reg"].(float64) != 1.05 {
		t.Fatalf("cost merge unexpected: %#v", cost)
	}
	inc := merged["income"].(map[string]any)
	if inc["rent_per_m2_month"].(float64) != 1200 || inc["cap_rate_pct"].(float64) != 8 {
		t.Fatalf("base income must be preserved: %#v", inc)
	}
}

func TestApplyValuationValidation(t *testing.T) {
	r := CalculationReadiness{Ready: true, Warnings: []string{}, Conditions: []ReadinessCondition{}}
	err := httpx.NewWithFields(422, "invalid_comparative_input", "вход сравнительного подхода не прошёл проверку",
		[]httpx.FieldError{
			{Field: "comparable_rows[0].price", Code: "required", Message: "цена аналога обязательна"},
			{Field: "subject_area_m2", Code: "required", Message: "обязательное поле отсутствует"},
			{Field: "income.cap_rate_pct", Code: "required", Message: "обязательное поле отсутствует"},
		})
	ApplyValuationValidation(&r, false, nil, err)
	if r.Ready {
		t.Fatal("readiness must become false after validation error")
	}
	if !r.ValidationPerformed || r.ValidationError == "" {
		t.Fatal("validation metadata must be set")
	}
	if len(r.DataErrors) != 3 {
		t.Fatalf("data_errors = %v, want 3", r.DataErrors)
	}
	if len(r.MissingCharacteristics) < 2 {
		t.Fatalf("missing_characteristics = %v, want subject area + income field", r.MissingCharacteristics)
	}
	foundInputCondition := false
	for _, c := range r.Conditions {
		if c.Key == "method_inputs_valid" && !c.OK && c.Blocking {
			foundInputCondition = true
		}
	}
	if !foundInputCondition {
		t.Fatal("method_inputs_valid condition must be added")
	}
}

func TestApplyValuationValidationSuccessKeepsWarnings(t *testing.T) {
	r := CalculationReadiness{Ready: true, Warnings: []string{}}
	ApplyValuationValidation(&r, true, []string{"предупреждение"}, nil)
	if !r.Ready || !r.ValidationPerformed {
		t.Fatalf("ready=%v performed=%v", r.Ready, r.ValidationPerformed)
	}
	if len(r.Warnings) == 0 {
		t.Fatal("warnings must be appended")
	}
}

func TestBulkTargetStatusTransitions(t *testing.T) {
	cases := []struct {
		action, current, want string
		allowed               bool
	}{
		{"approve", "proposed", "approved", true},
		{"approve", "excluded", "approved", true},
		{"reject", "approved", "rejected", true},
		{"select", "proposed", "selected", true},
		{"unapprove", "approved", "selected", true},
		{"unapprove", "proposed", "", false},
		{"exclude", "approved", "excluded", true},
		{"exclude", "rejected", "", false},
		{"restore", "excluded", "proposed", true},
		{"restore", "rejected", "proposed", true},
		{"restore", "approved", "", false},
		{"not_used", "proposed", "not_used", true},
		{"not_used", "selected", "not_used", true},
		{"not_used", "approved", "", false},
	}
	for _, c := range cases {
		got, ok := bulkTargetStatus(c.action, c.current)
		if ok != c.allowed || got != c.want {
			t.Errorf("%s %s → %q/%v, want %q/%v", c.action, c.current, got, ok, c.want, c.allowed)
		}
	}
}

func TestComparableSnapshotValid(t *testing.T) {
	for _, ok := range []map[string]any{
		{"price": 6800000.0, "area_m2": 54.0},
		{"price": "6800000", "area_m2": "54,5"},
	} {
		_, _, valid := comparableSnapshotValid(ok)
		if !valid {
			t.Errorf("snapshot %v must be valid", ok)
		}
	}
	for _, bad := range []map[string]any{
		{"price": 0.0, "area_m2": 54.0},
		{"price": 100.0, "area_m2": -1.0},
		{"price": 100.0},
		{},
	} {
		if _, _, valid := comparableSnapshotValid(bad); valid {
			t.Errorf("snapshot %v must be invalid", bad)
		}
	}
}

func TestResolveMethodDefaultsAndAlias(t *testing.T) {
	p := &Project{SelectedMethodCode: MethodIncome, SelectedMethodVersion: 1}
	if code, ver := resolveMethod(p, "", 0); code != MethodIncome || ver != 1 {
		t.Fatalf("saved method not used: %s v%d", code, ver)
	}
	if code, ver := resolveMethod(p, "comparative_market", 0); code != MethodComparative || ver != 1 {
		t.Fatalf("legacy alias: %s v%d", code, ver)
	}
	if code, ver := resolveMethod(&Project{}, "", 0); code != MethodComparative || ver != 1 {
		t.Fatalf("default: %s v%d", code, ver)
	}
}
