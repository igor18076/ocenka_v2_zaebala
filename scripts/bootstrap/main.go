// Bootstrap dev-окружения Ocenka.
//
// Идемпотентен: существующий .env не перезаписывается. Генерирует:
//   - .env со случайными секретами (вместо значений change-me*);
//   - infrastructure/identity/dex/config.generated.yaml с bcrypt-хешами
//     dev-пользователей.
//
// Запуск: go run ./scripts/bootstrap  (или make bootstrap)
package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

const (
	envExamplePath = ".env.example"
	envPath        = ".env"
	dexTemplate    = "infrastructure/identity/dex/config.yaml.tmpl"
	dexGenerated   = "infrastructure/identity/dex/config.generated.yaml"
)

func main() {
	root, err := findRoot()
	must(err)

	cfg, created, err := ensureEnv(root)
	must(err)
	if created {
		fmt.Println("== создан .env со случайными секретами ==")
	} else {
		fmt.Println("== .env уже существует, оставляю без изменений ==")
	}

	must(ensureDexConfig(root, cfg))

	fmt.Println()
	fmt.Println("Bootstrap завершён. Дальше:")
	fmt.Println("  docker compose up -d postgres clickhouse minio minio-init rabbitmq dex")
	fmt.Println("  make migrate")
	fmt.Println("  make seed-demo")
	fmt.Println("  docker compose up -d --build")
	fmt.Println()
	fmt.Printf("Dev-пароль для всех OIDC-пользователей: %s\n", cfg["OIDC_DEV_USER_PASSWORD"])
	fmt.Println("Пользователи: appraiser@ocenka.local, reviewer@ocenka.local, orgadmin@ocenka.local,")
	fmt.Println("              platform@ocenka.local, appraiser2@ocenka.local")
}

func findRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for i := 0; i < 6; i++ {
		if _, err := os.Stat(filepath.Join(dir, "compose.yaml")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", fmt.Errorf("cannot locate repository root (compose.yaml not found)")
}

func ensureEnv(root string) (map[string]string, bool, error) {
	path := filepath.Join(root, envPath)
	if _, err := os.Stat(path); err == nil {
		cfg, err := parseEnv(path)
		return cfg, false, err
	}

	raw, err := os.ReadFile(filepath.Join(root, envExamplePath))
	if err != nil {
		return nil, false, fmt.Errorf("read .env.example: %w", err)
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || !strings.Contains(line, "=") {
			out = append(out, line)
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		key, value := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		if strings.HasPrefix(value, "change-me") {
			if key == "OIDC_DEV_USER_PASSWORD" {
				// Пароль должен быть воспроизводимо указан в документации dev-среды.
				value = "Ocenka-Dev-" + randHex(6)
			} else {
				value = randHex(24)
			}
			line = key + "=" + value
		}
		out = append(out, line)
	}
	if err := os.WriteFile(path, []byte(strings.Join(out, "\n")), 0o600); err != nil {
		return nil, false, fmt.Errorf("write .env: %w", err)
	}
	cfg, err := parseEnv(path)
	return cfg, true, err
}

func ensureDexConfig(root string, cfg map[string]string) error {
	required := []string{"OIDC_ISSUER", "OIDC_CLIENT_SECRET", "OIDC_REDIRECT_URL", "OIDC_DEV_USER_PASSWORD"}
	for _, k := range required {
		if cfg[k] == "" {
			return fmt.Errorf("environment variable %s is missing in .env", k)
		}
	}
	raw, err := os.ReadFile(filepath.Join(root, dexTemplate))
	if err != nil {
		return fmt.Errorf("read dex template: %w", err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(cfg["OIDC_DEV_USER_PASSWORD"]), 10)
	if err != nil {
		return fmt.Errorf("bcrypt: %w", err)
	}
	body := string(raw)
	body = strings.ReplaceAll(body, "__ISSUER__", cfg["OIDC_ISSUER"])
	body = strings.ReplaceAll(body, "__CLIENT_SECRET__", cfg["OIDC_CLIENT_SECRET"])
	body = strings.ReplaceAll(body, "__REDIRECT_URL__", cfg["OIDC_REDIRECT_URL"])
	extraRedirect := ""
	if u := strings.TrimSpace(cfg["OIDC_REDIRECT_URL_HTTPS"]); u != "" {
		extraRedirect = "      - " + u
	}
	body = strings.ReplaceAll(body, "__EXTRA_REDIRECT_URI__", extraRedirect)
	body = strings.ReplaceAll(body, "__HASH__", string(hash))

	target := filepath.Join(root, dexGenerated)
	// Конфиг читает контейнер Dex под непривилегированным пользователем,
	// поэтому файл должен быть доступен на чтение (на Windows это не важно,
	// а на Linux 0600 приводит к «permission denied» и Dex не стартует).
	if err := os.WriteFile(target, []byte(body), 0o644); err != nil {
		return fmt.Errorf("write dex config: %w", err)
	}
	if err := os.Chmod(target, 0o644); err != nil {
		return fmt.Errorf("chmod dex config: %w", err)
	}
	fmt.Printf("== создана конфигурация Dex: %s ==\n", dexGenerated)
	return nil
}

func parseEnv(path string) (map[string]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	cfg := map[string]string{}
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || !strings.Contains(trimmed, "=") {
			continue
		}
		parts := strings.SplitN(trimmed, "=", 2)
		cfg[strings.TrimSpace(parts[0])] = strings.TrimSpace(parts[1])
	}
	return cfg, nil
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "bootstrap failed:", err)
		os.Exit(1)
	}
}
