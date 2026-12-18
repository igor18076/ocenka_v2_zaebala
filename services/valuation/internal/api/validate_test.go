package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"ocenka/services/valuation/internal/api"
	"ocenka/services/valuation/internal/methodology"
	"ocenka/services/valuation/internal/store"
)

// countingStore оборачивает store.Store и считает записи. Нужен, чтобы
// доказать: validate не сохраняет расчёт и не пишет события outbox.
type countingStore struct {
	store.Store
	saves  int
	events int
}

func (s *countingStore) Save(ctx context.Context, req store.SaveRequest) (store.CalculationRecord, bool, error) {
	s.saves++
	return s.Store.Save(ctx, req)
}

func (s *countingStore) EnqueueEvent(ctx context.Context, tenantID uuid.UUID, e store.Event) error {
	s.events++
	return s.Store.EnqueueEvent(ctx, tenantID, e)
}

type validateResponseJSON struct {
	Valid         bool     `json:"valid"`
	MethodCode    string   `json:"method_code"`
	MethodVersion int      `json:"method_version"`
	Warnings      []string `json:"warnings"`
}

type problemJSON struct {
	Status int    `json:"status"`
	Code   string `json:"code"`
	Detail string `json:"detail"`
	Fields []struct {
		Field   string `json:"field"`
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"field_errors"`
}

// validateBody собирает тело POST /internal/v1/validate; extra — дополнительные
// поля верхнего уровня (например, `,"method_version":1`).
func validateBody(t *testing.T, methodCode, extra, inputJSON string) []byte {
	t.Helper()
	raw := fmt.Sprintf(`{"method_code":%q%s,"input":%s}`, methodCode, extra, inputJSON)
	var buf bytes.Buffer
	require.NoError(t, json.Compact(&buf, []byte(raw)))
	return buf.Bytes()
}

func decodeValidateOK(t *testing.T, rec *httptest.ResponseRecorder) validateResponseJSON {
	t.Helper()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var resp validateResponseJSON
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp), rec.Body.String())
	return resp
}

func decodeValidateProblem(t *testing.T, rec *httptest.ResponseRecorder) problemJSON {
	t.Helper()
	var p problemJSON
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &p), rec.Body.String())
	require.Equal(t, rec.Code, p.Status)
	require.NotEmpty(t, p.Code)
	return p
}

func requireValidateFieldError(t *testing.T, p problemJSON, field, code string) {
	t.Helper()
	for _, fe := range p.Fields {
		if fe.Field == field && fe.Code == code {
			return
		}
	}
	require.Failf(t, "field error not found",
		"нет ошибки поля %q с кодом %q; получено: %+v", field, code, p.Fields)
}

// TestValidateComparativeValid — валидный сравнительный вход из seed-фикстуры:
// 200, valid=true, активная версия резолвится и при omit, и при 0.
func TestValidateComparativeValid(t *testing.T) {
	env := newTestEnv(t)

	// method_version опущен → активная версия.
	rec := env.request(t, http.MethodPost, "/internal/v1/validate", testTenant, "calculation.run",
		calculationBody(t, methodology.MethodComparative, ""))
	resp := decodeValidateOK(t, rec)
	require.True(t, resp.Valid)
	require.Equal(t, methodology.MethodComparative, resp.MethodCode)
	require.Equal(t, 1, resp.MethodVersion)
	require.NotNil(t, resp.Warnings, "warnings должен быть массивом, а не null")
	require.Empty(t, resp.Warnings, "seed-вход сравнительного подхода валиден без предупреждений")

	// method_version: 0 → та же активная версия.
	rec = env.request(t, http.MethodPost, "/internal/v1/validate", testTenant, "calculation.run",
		calculationBody(t, methodology.MethodComparative, `,"method_version":0`))
	resp = decodeValidateOK(t, rec)
	require.True(t, resp.Valid)
	require.Equal(t, 1, resp.MethodVersion)

	// Явная версия 1.
	rec = env.request(t, http.MethodPost, "/internal/v1/validate", testTenant, "calculation.run",
		calculationBody(t, methodology.MethodComparative, `,"method_version":1`))
	resp = decodeValidateOK(t, rec)
	require.True(t, resp.Valid)
	require.Equal(t, 1, resp.MethodVersion)
}

// TestValidateRejectsInvalidComparative — 422 Problem Details с code и
// field_errors: нет subject_area_m2 / нет comparable_rows.
func TestValidateRejectsInvalidComparative(t *testing.T) {
	env := newTestEnv(t)

	cases := []struct {
		name  string
		input string
		field string
	}{
		{
			name:  "нет subject_area_m2",
			input: `{"comparable_rows":[{"price":"100","area_m2":"10"}]}`,
			field: "subject_area_m2",
		},
		{
			name:  "нет comparable_rows",
			input: `{"subject_area_m2":"100"}`,
			field: "comparable_rows",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := env.request(t, http.MethodPost, "/internal/v1/validate", testTenant, "calculation.run",
				validateBody(t, methodology.MethodComparative, "", c.input))
			require.Equal(t, http.StatusUnprocessableEntity, rec.Code, rec.Body.String())
			problem := decodeValidateProblem(t, rec)
			require.Equal(t, "invalid_comparative_input", problem.Code)
			requireValidateFieldError(t, problem, c.field, "required")
		})
	}
}

// TestValidateApproachesWithoutComparables — cost/income/combined без аналогов
// валидны, если заполнены обязательные поля соответствующего подхода.
func TestValidateApproachesWithoutComparables(t *testing.T) {
	env := newTestEnv(t)

	cases := []struct {
		name       string
		method     string
		input      string
		warnSubstr string
	}{
		{
			name:   "затратный: только cost.n и cost.m, без аналогов",
			method: methodology.MethodCost,
			input:  `{"cost":{"n":"95000","m":"214.6"}}`,
		},
		{
			name:   "доходный: без rent_analogs и без аналогов",
			method: methodology.MethodIncome,
			input: `{"income":{"area_m2":"214.6","rent_per_m2_month":"800",` +
				`"vacancy_pct":"12","opex_pct":"35","cap_rate_pct":"9"}}`,
		},
		{
			name:   "согласование: applied.comp=false, только затратный, аналогов нет",
			method: methodology.MethodCombined,
			input: `{"subject_area_m2":"214.6",` +
				`"weights":{"comp":"0","income":"0","cost":"100"},` +
				`"applied":{"comp":false,"income":false,"cost":true},` +
				`"cost":{"n":"95000","m":"214.6"}}`,
			warnSubstr: "approach_disabled",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := env.request(t, http.MethodPost, "/internal/v1/validate", testTenant, "calculation.run",
				validateBody(t, c.method, "", c.input))
			resp := decodeValidateOK(t, rec)
			require.True(t, resp.Valid)
			require.Equal(t, c.method, resp.MethodCode)
			require.Equal(t, 1, resp.MethodVersion)
			require.NotNil(t, resp.Warnings)
			if c.warnSubstr != "" {
				require.Contains(t, strings.Join(resp.Warnings, "\n"), c.warnSubstr)
			}
		})
	}
}

// TestValidateCombinedStillRequiresComparablesWhenCompApplied — контроль к
// предыдущему тесту: если applied.comp=true, отсутствие comparable_rows —
// ошибка invalid_combined_input, а не тихий пропуск подхода.
func TestValidateCombinedStillRequiresComparablesWhenCompApplied(t *testing.T) {
	env := newTestEnv(t)
	var in map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(fixtureInputJSON(t), &in))
	delete(in, "comparable_rows")
	raw, err := json.Marshal(in)
	require.NoError(t, err)

	rec := env.request(t, http.MethodPost, "/internal/v1/validate", testTenant, "calculation.run",
		validateBody(t, methodology.MethodCombined, "", string(raw)))
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code, rec.Body.String())
	problem := decodeValidateProblem(t, rec)
	require.Equal(t, "invalid_combined_input", problem.Code)
	requireValidateFieldError(t, problem, "comparable_rows", "required")
}

// TestValidateUnknownMethodAndVersion — неизвестная методика → 404
// method_not_found; неподдерживаемая версия → 422 unsupported_method_version.
func TestValidateUnknownMethodAndVersion(t *testing.T) {
	env := newTestEnv(t)

	rec := env.request(t, http.MethodPost, "/internal/v1/validate", testTenant, "calculation.run",
		[]byte(`{"method_code":"no.such.v1","input":{}}`))
	require.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	problem := decodeValidateProblem(t, rec)
	require.Equal(t, "method_not_found", problem.Code)

	rec = env.request(t, http.MethodPost, "/internal/v1/validate", testTenant, "calculation.run",
		calculationBody(t, methodology.MethodComparative, `,"method_version":7`))
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code, rec.Body.String())
	problem = decodeValidateProblem(t, rec)
	require.Equal(t, "unsupported_method_version", problem.Code)
	requireValidateFieldError(t, problem, "method_version", "unsupported_method_version")
}

// TestValidateAuthRequirements — validate использует ту же внутреннюю
// авторизацию, что и POST /calculations: tenant + calculation.run.
func TestValidateAuthRequirements(t *testing.T) {
	env := newTestEnv(t)
	body := calculationBody(t, methodology.MethodComparative, "")

	// Без служебного токена — 401 (InternalAuth покрывает и новый маршрут).
	req := httptest.NewRequest(http.MethodPost, "/internal/v1/validate", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)

	rec = env.request(t, http.MethodPost, "/internal/v1/validate", "", "calculation.run", body)
	require.Equal(t, http.StatusForbidden, rec.Code)
	require.Equal(t, "tenant_required", decodeValidateProblem(t, rec).Code)

	rec = env.request(t, http.MethodPost, "/internal/v1/validate", testTenant, "", body)
	require.Equal(t, http.StatusForbidden, rec.Code)
	require.Equal(t, "permission_denied", decodeValidateProblem(t, rec).Code)

	// Пустой method_code — 422 с field_errors, как у создания расчёта.
	rec = env.request(t, http.MethodPost, "/internal/v1/validate", testTenant, "calculation.run",
		[]byte(`{"method_code":"","input":{}}`))
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	problem := decodeValidateProblem(t, rec)
	require.Equal(t, "invalid_input", problem.Code)
	requireValidateFieldError(t, problem, "method_code", "required")
}

// TestValidateDoesNotWriteToStore — validate (валидный, невалидный и
// неизвестная методика) не вызывает store.Save и не пишет события outbox.
func TestValidateDoesNotWriteToStore(t *testing.T) {
	engine, err := methodology.NewEngine()
	require.NoError(t, err)
	mem := store.NewMemory(engine.Catalog())
	spy := &countingStore{Store: mem}
	srv := api.New(api.Options{
		Engine:       engine,
		Store:        spy,
		ServiceToken: testToken,
		MaxBodyBytes: 1 << 20,
	})
	env := &testEnv{handler: srv.Handler(), engine: engine, store: mem}

	// Валидный вход.
	rec := env.request(t, http.MethodPost, "/internal/v1/validate", testTenant, "calculation.run",
		calculationBody(t, methodology.MethodCombined, ""))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// Невалидный вход и неизвестная методика тоже ничего не пишут.
	rec = env.request(t, http.MethodPost, "/internal/v1/validate", testTenant, "calculation.run",
		validateBody(t, methodology.MethodComparative, "", `{"subject_area_m2":"100"}`))
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	rec = env.request(t, http.MethodPost, "/internal/v1/validate", testTenant, "calculation.run",
		[]byte(`{"method_code":"no.such.v1","input":{}}`))
	require.Equal(t, http.StatusNotFound, rec.Code)

	require.Zero(t, spy.saves, "validate не должен вызывать store.Save")
	require.Zero(t, spy.events, "validate не должен писать события outbox")

	// Контроль: тот же spy считает запись при обычном POST /calculations.
	rec = env.request(t, http.MethodPost, "/internal/v1/calculations", testTenant, "calculation.run",
		calculationBody(t, methodology.MethodCombined, ""))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	require.Equal(t, 1, spy.saves)
}
