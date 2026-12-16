package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"ocenka/services/core/internal/domain"
)

var httpMethods = map[string]bool{
	"get": true, "post": true, "put": true, "patch": true, "delete": true, "head": true, "options": true,
}

// TestRoutesAreUniqueAndWellFormed проверяет таблицу маршрутов.
func TestRoutesAreUniqueAndWellFormed(t *testing.T) {
	seen := map[string]bool{}
	for _, route := range (&Server{}).routes() {
		if !strings.HasPrefix(route.Path, "/api/v1/") {
			t.Fatalf("маршрут %s не относится к внешнему API /api/v1", route.Path)
		}
		key := route.Method + " " + route.Path
		if seen[key] {
			t.Fatalf("маршрут %s зарегистрирован дважды", key)
		}
		seen[key] = true
		if route.Handler == nil {
			t.Fatalf("у маршрута %s нет обработчика", key)
		}
		if route.Public && route.Perm != "" {
			t.Fatalf("публичный маршрут %s не должен требовать разрешение", key)
		}
	}
}

// TestPermissionsAreKnown проверяет, что маршруты ссылаются только на
// объявленные разрешения (deny by default).
func TestPermissionsAreKnown(t *testing.T) {
	known := map[string]bool{
		domain.PermProfileRead: true, domain.PermProfileWrite: true,
		domain.PermClientRead: true, domain.PermClientWrite: true,
		domain.PermProjectRead: true, domain.PermProjectWrite: true,
		domain.PermDocumentWrite: true, domain.PermEvidenceWrite: true,
		domain.PermEvidenceApprove: true, domain.PermComparableWrite: true,
		domain.PermComparableApprove: true, domain.PermCalculationRun: true,
		domain.PermCalculationApprove: true, domain.PermDraftWrite: true,
		domain.PermValidationRun: true, domain.PermReportFinalize: true,
		domain.PermReportRead: true, domain.PermOrgManage: true,
		domain.PermLicenseManage: true, domain.PermMarketImport: true,
		domain.PermMarketRead: true, domain.PermMarketAds: true, domain.PermKnowledgeManage: true,
		domain.PermAuditRead: true, domain.PermPlatformAdmin: true,
	}
	for _, route := range (&Server{}).routes() {
		if route.Perm == "" {
			continue
		}
		if !known[route.Perm] {
			t.Fatalf("маршрут %s %s требует неизвестное разрешение %q",
				route.Method, route.Path, route.Perm)
		}
	}
}

// TestExpensiveOperationsRequireIdempotencyKey проверяет, что длительные
// операции защищены X-Idempotency-Key.
func TestExpensiveOperationsRequireIdempotencyKey(t *testing.T) {
	required := map[string]bool{
		"POST /api/v1/projects/{id}/documents/{document_id}/extract": true,
		"POST /api/v1/projects/{id}/comparables/search":              true,
		"POST /api/v1/projects/{id}/calculations":                    true,
		"POST /api/v1/projects/{id}/drafts":                          true,
		"POST /api/v1/projects/{id}/validations":                     true,
		"POST /api/v1/projects/{id}/reviews/finalize":                true,
		"POST /api/v1/projects/{id}/reports":                         true,
	}
	for _, route := range (&Server{}).routes() {
		key := route.Method + " " + route.Path
		if required[key] && route.Idem != idemRequired {
			t.Fatalf("дорогая операция %s должна требовать X-Idempotency-Key", key)
		}
	}
}

// openAPIDoc — минимальная проекция contracts/openapi/core.v1.yaml.
type openAPIDoc struct {
	OpenAPI string                    `yaml:"openapi"`
	Paths   map[string]map[string]any `yaml:"paths"`
}

func loadOpenAPI(t *testing.T) openAPIDoc {
	t.Helper()
	path := filepath.Join("..", "..", "..", "..", "contracts", "openapi", "core.v1.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("не удалось прочитать OpenAPI-контракт %s: %v", path, err)
	}
	var doc openAPIDoc
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("OpenAPI не разбирается как YAML: %v", err)
	}
	return doc
}

// TestEveryRegisteredRouteIsInOpenAPI — contract-тест: каждый зарегистрированный
// маршрут обязан быть описан в contracts/openapi/core.v1.yaml.
func TestEveryRegisteredRouteIsInOpenAPI(t *testing.T) {
	doc := loadOpenAPI(t)
	declared := map[string]bool{}
	for path, operations := range doc.Paths {
		for method := range operations {
			method = strings.ToLower(method)
			if !httpMethods[method] {
				continue
			}
			declared[strings.ToUpper(method)+" /api/v1"+path] = true
		}
	}
	if len(declared) == 0 {
		t.Fatal("в OpenAPI не найдено ни одной операции")
	}
	for _, route := range (&Server{}).routes() {
		key := route.Method + " " + route.Path
		if !declared[key] {
			t.Fatalf("маршрут %s отсутствует в contracts/openapi/core.v1.yaml", key)
		}
	}
}

// TestEveryOpenAPIOperationIsImplemented — обратная проверка: в контракте нет
// маршрутов, которых нет в реализации.
func TestEveryOpenAPIOperationIsImplemented(t *testing.T) {
	doc := loadOpenAPI(t)
	registered := map[string]bool{}
	for _, route := range (&Server{}).routes() {
		registered[route.Method+" "+route.Path] = true
	}
	for path, operations := range doc.Paths {
		for method := range operations {
			method = strings.ToLower(method)
			if !httpMethods[method] {
				continue
			}
			key := strings.ToUpper(method) + " /api/v1" + path
			if !registered[key] {
				t.Fatalf("операция %s описана в OpenAPI, но не реализована", key)
			}
		}
	}
}

// TestOpenAPIIsVersion31 проверяет версию контракта.
func TestOpenAPIIsVersion31(t *testing.T) {
	doc := loadOpenAPI(t)
	if !strings.HasPrefix(doc.OpenAPI, "3.1") {
		t.Fatalf("контракт должен быть OpenAPI 3.1, получено %q", doc.OpenAPI)
	}
}
