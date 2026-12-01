package api_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"ocenka/services/valuation/internal/api"
	"ocenka/services/valuation/internal/methodology"
	"ocenka/services/valuation/internal/numeric"
	"ocenka/services/valuation/internal/store"
)

const (
	testToken   = "test-service-token"
	testTenant  = "11111111-1111-1111-1111-111111111111"
	otherTenant = "22222222-2222-2222-2222-222222222222"
)

// fixtureInputJSON читает seed-снимок входа из tests/fixtures/valuation.
func fixtureInputJSON(t *testing.T) []byte {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	dir := filepath.Dir(file)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			raw, err := os.ReadFile(filepath.Join(dir, "tests", "fixtures", "valuation", "seed-input.json"))
			require.NoError(t, err)
			return raw
		}
		parent := filepath.Dir(dir)
		require.NotEqual(t, dir, parent, "go.mod not found")
		dir = parent
	}
}

type testEnv struct {
	handler http.Handler
	engine  *methodology.Engine
	store   *store.Memory
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	engine, err := methodology.NewEngine()
	require.NoError(t, err)
	mem := store.NewMemory(engine.Catalog())
	srv := api.New(api.Options{
		Engine:       engine,
		Store:        mem,
		ServiceToken: testToken,
		MaxBodyBytes: 1 << 20,
	})
	return &testEnv{handler: srv.Handler(), engine: engine, store: mem}
}

func (e *testEnv) request(t *testing.T, method, path, tenant, permissions string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		reader = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("X-Caller-Service", "core")
	req.Header.Set("X-Request-Id", uuid.NewString())
	if tenant != "" {
		req.Header.Set("X-Tenant-Id", tenant)
	}
	if permissions != "" {
		req.Header.Set("X-Permissions", permissions)
	}
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

func calculationBody(t *testing.T, methodCode string, extra string) []byte {
	t.Helper()
	body := fmt.Sprintf(`{"method_code":%q%s,"input":%s}`, methodCode, extra, string(fixtureInputJSON(t)))
	var buf bytes.Buffer
	require.NoError(t, json.Compact(&buf, []byte(body)))
	return buf.Bytes()
}

// decodeProblem проверяет формат RFC 9457.
func decodeProblem(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var p map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &p))
	require.Contains(t, p, "title")
	require.Contains(t, p, "code")
	require.Contains(t, p, "status")
	return p
}

func TestAuthRequired(t *testing.T) {
	env := newTestEnv(t)

	req := httptest.NewRequest(http.MethodGet, "/internal/v1/methods", nil)
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)

	req = httptest.NewRequest(http.MethodGet, "/internal/v1/methods", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	rec = httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)

	// Каталог доступен с валидным токеном без tenant-контекста.
	rec = env.request(t, http.MethodGet, "/internal/v1/methods", "", "", nil)
	require.Equal(t, http.StatusOK, rec.Code)
}

func TestMethodsCatalog(t *testing.T) {
	env := newTestEnv(t)
	rec := env.request(t, http.MethodGet, "/internal/v1/methods", "", "", nil)
	require.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		Items []struct {
			Code          string `json:"code"`
			Approach      string `json:"approach"`
			ActiveVersion int    `json:"active_version"`
			Versions      []struct {
				Version  int             `json:"version"`
				Checksum string          `json:"checksum"`
				Spec     json.RawMessage `json:"spec"`
			} `json:"versions"`
		} `json:"items"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Len(t, resp.Items, 4)

	codes := map[string]bool{}
	for _, item := range resp.Items {
		codes[item.Code] = true
		require.Equal(t, 1, item.ActiveVersion)
		require.Len(t, item.Versions, 1)
		require.Len(t, item.Versions[0].Checksum, 64)
		var spec methodology.Spec
		require.NoError(t, json.Unmarshal(item.Versions[0].Spec, &spec))
		require.Equal(t, methodology.ReviewStatusRequired, spec.ReviewStatus)
		require.NotEmpty(t, spec.Formula)
		require.NotEmpty(t, spec.SourceRefs)
	}
	require.True(t, codes[methodology.MethodComparative])
	require.True(t, codes[methodology.MethodIncome])
	require.True(t, codes[methodology.MethodCost])
	require.True(t, codes[methodology.MethodCombined])

	rec = env.request(t, http.MethodGet, "/internal/v1/methods/"+methodology.MethodCombined, "", "", nil)
	require.Equal(t, http.StatusOK, rec.Code)

	rec = env.request(t, http.MethodGet, "/internal/v1/methods/no.such.v1", "", "", nil)
	require.Equal(t, http.StatusNotFound, rec.Code)
	problem := decodeProblem(t, rec)
	require.Equal(t, "method_not_found", problem["code"])
}

func TestNCSRoutes(t *testing.T) {
	env := newTestEnv(t)
	rec := env.request(t, http.MethodGet, "/internal/v1/ncs/tables", "", "", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var list struct {
		Items []struct {
			Key         string `json:"key"`
			TargetField string `json:"target_field"`
			RowCount    int    `json:"row_count"`
		} `json:"items"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list.Items, 6)

	rec = env.request(t, http.MethodGet, "/internal/v1/ncs/tables/ncsBaseRates2025", "", "", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var table struct {
		Key      string     `json:"key"`
		Rows     [][]string `json:"rows"`
		RowCount int        `json:"row_count"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &table))
	require.Equal(t, "ncsBaseRates2025", table.Key)
	require.Len(t, table.Rows, 52)

	rec = env.request(t, http.MethodGet, "/internal/v1/ncs/tables/unknown", "", "", nil)
	require.Equal(t, http.StatusNotFound, rec.Code)
}

func TestCreateCalculationAndIdempotency(t *testing.T) {
	env := newTestEnv(t)
	body := calculationBody(t, methodology.MethodCombined, "")

	rec := env.request(t, http.MethodPost, "/internal/v1/calculations", testTenant, "calculation.run", body)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	require.Empty(t, rec.Header().Get("X-Idempotent-Replay"))

	var created struct {
		ID            string   `json:"id"`
		Status        string   `json:"status"`
		Value         string   `json:"value"`
		InputHash     string   `json:"input_hash"`
		MethodCode    string   `json:"method_code"`
		MethodVersion int      `json:"method_version"`
		Warnings      []string `json:"warnings"`
		Steps         []struct {
			StepNo  int    `json:"step_no"`
			Code    string `json:"code"`
			Formula string `json:"formula"`
		} `json:"steps"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))
	require.Equal(t, "25267216", created.Value)
	require.Equal(t, "computed", created.Status)
	require.Equal(t, methodology.MethodCombined, created.MethodCode)
	require.Equal(t, 1, created.MethodVersion)
	require.Len(t, created.InputHash, 64)
	require.NotEmpty(t, created.Steps)

	// Повтор того же снимка: 200, тот же id, без новой записи.
	rec2 := env.request(t, http.MethodPost, "/internal/v1/calculations", testTenant, "calculation.run", body)
	require.Equal(t, http.StatusOK, rec2.Code)
	require.Equal(t, "true", rec2.Header().Get("X-Idempotent-Replay"))
	var repeated struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal(rec2.Body.Bytes(), &repeated))
	require.Equal(t, created.ID, repeated.ID)

	// GET по id.
	rec3 := env.request(t, http.MethodGet, "/internal/v1/calculations/"+created.ID, testTenant, "", nil)
	require.Equal(t, http.StatusOK, rec3.Code)

	// Другой тенант не видит расчёт.
	rec4 := env.request(t, http.MethodGet, "/internal/v1/calculations/"+created.ID, otherTenant, "", nil)
	require.Equal(t, http.StatusNotFound, rec4.Code)

	// Тот же вход другим тенантом — отдельный расчёт.
	rec5 := env.request(t, http.MethodPost, "/internal/v1/calculations", otherTenant, "calculation.run", body)
	require.Equal(t, http.StatusCreated, rec5.Code)
	var other struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal(rec5.Body.Bytes(), &other))
	require.NotEqual(t, created.ID, other.ID)
}

func TestCreateCalculationRequiresTenantAndPermission(t *testing.T) {
	env := newTestEnv(t)
	body := calculationBody(t, methodology.MethodComparative, "")

	rec := env.request(t, http.MethodPost, "/internal/v1/calculations", "", "calculation.run", body)
	require.Equal(t, http.StatusForbidden, rec.Code)
	problem := decodeProblem(t, rec)
	require.Equal(t, "tenant_required", problem["code"])

	rec = env.request(t, http.MethodPost, "/internal/v1/calculations", testTenant, "", body)
	require.Equal(t, http.StatusForbidden, rec.Code)
	problem = decodeProblem(t, rec)
	require.Equal(t, "permission_denied", problem["code"])
}

func TestCreateCalculationValidation(t *testing.T) {
	env := newTestEnv(t)

	// Пустой method_code.
	rec := env.request(t, http.MethodPost, "/internal/v1/calculations", testTenant, "calculation.run",
		[]byte(`{"method_code":"","input":{}}`))
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	problem := decodeProblem(t, rec)
	fields, _ := problem["field_errors"].([]any)
	require.NotEmpty(t, fields)

	// Неизвестная методика.
	rec = env.request(t, http.MethodPost, "/internal/v1/calculations", testTenant, "calculation.run",
		[]byte(`{"method_code":"no.such.v1","input":{}}`))
	require.Equal(t, http.StatusNotFound, rec.Code)

	// Неподдерживаемая версия.
	rec = env.request(t, http.MethodPost, "/internal/v1/calculations", testTenant, "calculation.run",
		calculationBody(t, methodology.MethodComparative, `,"method_version":7`))
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	problem = decodeProblem(t, rec)
	require.Equal(t, "unsupported_method_version", problem["code"])

	// Некорректный вход: нулевая площадь объекта.
	body := fmt.Sprintf(`{"method_code":%q,"input":{"subject_area_m2":"0","comparable_rows":[{"price":"100","area_m2":"10"}]}}`,
		methodology.MethodComparative)
	rec = env.request(t, http.MethodPost, "/internal/v1/calculations", testTenant, "calculation.run", []byte(body))
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	problem = decodeProblem(t, rec)
	require.Equal(t, "invalid_comparative_input", problem["code"])

	// Неизвестное поле в теле — строгий разбор.
	rec = env.request(t, http.MethodPost, "/internal/v1/calculations", testTenant, "calculation.run",
		[]byte(`{"method_code":"comparative.real_estate.v1","input":{},"unexpected":1}`))
	require.Equal(t, http.StatusBadRequest, rec.Code)

	// Невалидный UUID проекта.
	rec = env.request(t, http.MethodPost, "/internal/v1/calculations", testTenant, "calculation.run",
		calculationBody(t, methodology.MethodComparative, `,"project_id":"not-a-uuid"`))
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
}

func TestVerifyMatchAndMismatch(t *testing.T) {
	env := newTestEnv(t)
	rec := env.request(t, http.MethodPost, "/internal/v1/calculations", testTenant, "calculation.run",
		calculationBody(t, methodology.MethodCost, ""))
	require.Equal(t, http.StatusCreated, rec.Code)
	var created struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &created))

	verifyBody := []byte(fmt.Sprintf(`{"calculation_id":%q}`, created.ID))
	rec = env.request(t, http.MethodPost, "/internal/v1/calculations/verify", testTenant, "calculation.run", verifyBody)
	require.Equal(t, http.StatusOK, rec.Code)
	var verified struct {
		Match            bool   `json:"match"`
		StoredValue      string `json:"stored_value"`
		RecomputedValue  string `json:"recomputed_value"`
		Differences      []any  `json:"differences"`
		StoredResultHash string `json:"stored_result_hash"`
		RecompResultHash string `json:"recomputed_result_hash"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &verified))
	require.True(t, verified.Match)
	require.Equal(t, "28577982", verified.StoredValue)
	require.Equal(t, verified.StoredValue, verified.RecomputedValue)
	require.Empty(t, verified.Differences)
	require.Equal(t, verified.StoredResultHash, verified.RecompResultHash)

	// Несуществующий расчёт.
	rec = env.request(t, http.MethodPost, "/internal/v1/calculations/verify", testTenant, "calculation.run",
		[]byte(fmt.Sprintf(`{"calculation_id":%q}`, uuid.NewString())))
	require.Equal(t, http.StatusNotFound, rec.Code)
}

func TestCalculateOtherMethodsGolden(t *testing.T) {
	env := newTestEnv(t)
	cases := map[string]string{
		methodology.MethodComparative: "25640792",
		methodology.MethodIncome:      "13093461",
		methodology.MethodCost:        "28577982",
		methodology.MethodCombined:    "25267216",
	}
	for code, want := range cases {
		t.Run(code, func(t *testing.T) {
			rec := env.request(t, http.MethodPost, "/internal/v1/calculations", testTenant, "calculation.run",
				calculationBody(t, code, ""))
			require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
			var resp struct {
				Value  string `json:"value"`
				Result struct {
					Value numeric.Dec `json:"value"`
				} `json:"result"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
			require.Equal(t, want, resp.Value)
			require.Equal(t, want, resp.Result.Value.String())
		})
	}
}
