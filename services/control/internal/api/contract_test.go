package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type controlContract struct {
	OpenAPI string                          `yaml:"openapi"`
	Paths   map[string]map[string]yaml.Node `yaml:"paths"`
}

func loadControlContract(t *testing.T) controlContract {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for i := 0; i < 7; i++ {
		candidate := filepath.Join(dir, "contracts", "openapi", "internal", "control.v1.yaml")
		if _, err := os.Stat(candidate); err == nil {
			raw, err := os.ReadFile(candidate)
			if err != nil {
				t.Fatalf("read contract: %v", err)
			}
			var doc controlContract
			if err := yaml.Unmarshal(raw, &doc); err != nil {
				t.Fatalf("parse contract: %v", err)
			}
			return doc
		}
		dir = filepath.Dir(dir)
	}
	t.Fatalf("control.v1.yaml not found from %s", dir)
	return controlContract{}
}

// TestEveryRouteIsInContract проверяет, что каждый маршрут control описан в
// контракте: дрейф (например /sessions/default-tenant) ловится тестом.
func TestEveryRouteIsInContract(t *testing.T) {
	doc := loadControlContract(t)
	api := &API{}
	for _, rt := range api.routes() {
		ops, ok := doc.Paths[rt.path]
		if !ok {
			t.Errorf("маршрут %s %s отсутствует в контракте", rt.method, rt.path)
			continue
		}
		if _, ok := ops[strings.ToLower(rt.method)]; !ok {
			t.Errorf("метод %s не описан для %s", rt.method, rt.path)
		}
	}
}

// TestEveryContractOperationIsImplemented ловит обратный дрейф.
func TestEveryContractOperationIsImplemented(t *testing.T) {
	doc := loadControlContract(t)
	api := &API{}
	known := map[string]struct{}{}
	for _, rt := range api.routes() {
		known[rt.method+" "+rt.path] = struct{}{}
	}
	for path, ops := range doc.Paths {
		for method := range ops {
			switch method {
			case "get", "post", "put", "patch", "delete":
			default:
				continue
			}
			if _, ok := known[strings.ToUpper(method)+" "+path]; !ok {
				t.Errorf("операция %s %s описана в контракте, но не реализована", strings.ToUpper(method), path)
			}
		}
	}
}
