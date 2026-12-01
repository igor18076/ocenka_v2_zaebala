package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"ocenka/services/market/internal/config"
)

// openAPIDoc — минимальная проекция contracts/openapi/internal/market.v1.yaml.
type openAPIDoc struct {
	OpenAPI string                          `yaml:"openapi"`
	Paths   map[string]map[string]yaml.Node `yaml:"paths"`
}

func loadMarketOpenAPI(t *testing.T) openAPIDoc {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for i := 0; i < 6; i++ {
		candidate := filepath.Join(dir, "contracts", "openapi", "internal", "market.v1.yaml")
		if _, err := os.Stat(candidate); err == nil {
			raw, err := os.ReadFile(candidate)
			if err != nil {
				t.Fatalf("read contract: %v", err)
			}
			var doc openAPIDoc
			if err := yaml.Unmarshal(raw, &doc); err != nil {
				t.Fatalf("parse contract: %v", err)
			}
			return doc
		}
		dir = filepath.Dir(dir)
	}
	t.Fatalf("market.v1.yaml not found from %s", dir)
	return openAPIDoc{}
}

// TestEveryRouteIsInContract проверяет, что каждый зарегистрированный маршрут
// описан в контракте: дрейф контракта ловится тестом.
func TestEveryRouteIsInContract(t *testing.T) {
	doc := loadMarketOpenAPI(t)
	api := New(Deps{Cfg: config.Config{InternalToken: "test-token"}})
	for _, rt := range api.routes() {
		item, ok := doc.Paths[rt.path]
		if !ok {
			t.Errorf("маршрут %s %s отсутствует в контракте", rt.method, rt.path)
			continue
		}
		if _, ok := item[toLower(rt.method)]; !ok {
			t.Errorf("метод %s не описан для %s", rt.method, rt.path)
		}
	}
}

// TestEveryContractOperationIsImplemented ловит обратный дрейф: операция в
// контракте есть, а маршрута в коде нет.
func TestEveryContractOperationIsImplemented(t *testing.T) {
	doc := loadMarketOpenAPI(t)
	api := New(Deps{Cfg: config.Config{InternalToken: "test-token"}})
	known := map[string]struct{}{}
	for _, rt := range api.routes() {
		known[rt.method+" "+rt.path] = struct{}{}
	}
	for path, operations := range doc.Paths {
		for method := range operations {
			switch method {
			case "get", "post", "put", "patch", "delete":
			default:
				continue
			}
			if _, ok := known[toUpper(method)+" "+path]; !ok {
				t.Errorf("операция %s %s описана в контракте, но не реализована", toUpper(method), path)
			}
		}
	}
}

func toLower(s string) string { return strings.ToLower(s) }
func toUpper(s string) string { return strings.ToUpper(s) }
