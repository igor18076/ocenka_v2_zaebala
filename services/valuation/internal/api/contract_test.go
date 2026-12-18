package api_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

// contractPath возвращает путь к OpenAPI-контракту сервиса.
func contractPath(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	dir := filepath.Dir(file)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return filepath.Join(dir, "contracts", "openapi", "internal", "valuation.v1.yaml")
		}
		parent := filepath.Dir(dir)
		require.NotEqual(t, dir, parent, "go.mod not found")
		dir = parent
	}
}

func loadContract(t *testing.T) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(contractPath(t))
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, yaml.Unmarshal(raw, &doc))
	return doc
}

// TestOpenAPIPathsMatchRouter проверяет, что контракт описывает ровно те
// маршруты, которые обслуживает сервис (SERVICE_CONVENTIONS §9: контрактные тесты).
func TestOpenAPIPathsMatchRouter(t *testing.T) {
	doc := loadContract(t)
	require.Equal(t, "3.1.0", doc["openapi"])

	paths, ok := doc["paths"].(map[string]any)
	require.True(t, ok)

	expected := map[string][]string{
		"/methods":              {"get"},
		"/methods/{code}":       {"get"},
		"/calculations":         {"post"},
		"/calculations/{id}":    {"get"},
		"/calculations/verify":  {"post"},
		"/validate":             {"post"},
		"/ncs/tables":           {"get"},
		"/ncs/tables/{tableID}": {"get"},
	}
	require.Len(t, paths, len(expected), "контракт должен описывать ровно 8 маршрутов")
	for path, methods := range expected {
		item, ok := paths[path].(map[string]any)
		require.True(t, ok, "нет пути %s", path)
		for _, method := range methods {
			_, ok := item[method]
			require.True(t, ok, "нет операции %s %s", method, path)
		}
	}

	security, ok := doc["security"].([]any)
	require.True(t, ok)
	require.NotEmpty(t, security, "внутренний API обязан требовать служебный токен")

	components, ok := doc["components"].(map[string]any)
	require.True(t, ok)
	_, ok = components["securitySchemes"].(map[string]any)["serviceToken"]
	require.True(t, ok)
}

// TestOpenAPIAllRefsResolve проверяет, что каждая ссылка $ref указывает на
// существующую схему/ответ/параметр.
func TestOpenAPIAllRefsResolve(t *testing.T) {
	doc := loadContract(t)
	require.Contains(t, doc, "components")

	var walk func(node any, path string)
	walk = func(node any, path string) {
		switch v := node.(type) {
		case map[string]any:
			for key, child := range v {
				if key == "$ref" {
					ref, _ := child.(string)
					require.True(t, strings.HasPrefix(ref, "#/components/"), "внешняя ссылка недопустима: %s", ref)
					parts := strings.Split(strings.TrimPrefix(ref, "#/"), "/")
					var cur any = doc
					for _, p := range parts {
						m, ok := cur.(map[string]any)
						require.True(t, ok, "неразрешимая ссылка %s (%s)", ref, path)
						cur, ok = m[p]
						require.True(t, ok, "неразрешимая ссылка %s (%s)", ref, path)
					}
					continue
				}
				walk(child, path+"/"+key)
			}
		case []any:
			for i, child := range v {
				walk(child, path)
				_ = i
			}
		}
	}
	walk(doc, "")
}

// TestOpenAPICalculationRequestMatchesDTO — обязательные поля контракта совпадают
// с тем, что принимает сервис; неизвестные поля запрещены.
func TestOpenAPICalculationRequestMatchesDTO(t *testing.T) {
	doc := loadContract(t)
	schemas := doc["components"].(map[string]any)["schemas"].(map[string]any)

	req, ok := schemas["CalculationRequest"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, false, req["additionalProperties"], "additionalProperties должно быть false")

	required := toStrings(req["required"])
	require.ElementsMatch(t, []string{"method_code", "input"}, required)

	props := req["properties"].(map[string]any)
	require.Contains(t, props, "method_code")
	require.Contains(t, props, "method_version")
	require.Contains(t, props, "project_id")
	require.Contains(t, props, "input")

	input, ok := schemas["CalculationInput"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, false, input["additionalProperties"])
	inputProps := input["properties"].(map[string]any)
	for _, field := range []string{
		"subject_area_m2", "currency", "valuation_date", "weights", "applied",
		"comparable_rows", "income", "cost", "ncs",
	} {
		require.Contains(t, inputProps, field, "во входе нет поля %s", field)
	}

	// Значения из каталога методик должны быть допустимы enum-ами контракта.
	method := schemas["Method"].(map[string]any)["properties"].(map[string]any)
	approaches := toStrings(method["approach"].(map[string]any)["enum"])
	require.ElementsMatch(t, []string{"comparative", "income", "cost", "combined"}, approaches)

	rounding := schemas["Rounding"].(map[string]any)["properties"].(map[string]any)
	require.Equal(t, "half_up_ties_towards_positive_infinity", rounding["mode"].(map[string]any)["const"])

	verifyRequired := toStrings(schemas["VerifyRequest"].(map[string]any)["required"])
	require.ElementsMatch(t, []string{"calculation_id"}, verifyRequired)

	// Validate: тело совпадает с DTO (method_code + input), project_id не принимается.
	validateReq, ok := schemas["ValidateRequest"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, false, validateReq["additionalProperties"])
	require.ElementsMatch(t, []string{"method_code", "input"}, toStrings(validateReq["required"]))
	validateReqProps := validateReq["properties"].(map[string]any)
	require.Contains(t, validateReqProps, "method_version")
	require.NotContains(t, validateReqProps, "project_id")

	validateResp, ok := schemas["ValidateResponse"].(map[string]any)
	require.True(t, ok)
	require.ElementsMatch(t,
		[]string{"valid", "method_code", "method_version", "warnings"},
		toStrings(validateResp["required"]))
}

func toStrings(v any) []string {
	items, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		s, _ := item.(string)
		out = append(out, s)
	}
	return out
}
