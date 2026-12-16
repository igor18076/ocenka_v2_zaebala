// Единый кросс-платформенный раннер задач платформы Ocenka.
//
// Один и тот же набор команд используется на Windows (`.\scripts\tasks.ps1`)
// и на Linux/CI (`make`, который вызывает этот же бинарь).
//
//	go run ./scripts/tasks <command> [flags]
//
// Команды: bootstrap, up, down, status, logs, migrate, seed-demo, lint, test,
// test-integration, test-e2e, smoke, backup, restore-test, market-generate,
// market-benchmark, market-replay-test, verify-openapi, clean-cache.
package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const (
	appServices = "core control market valuation intelligence report"
	infraSvcs   = "postgres clickhouse minio rabbitmq dex"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	cmd := os.Args[1]
	flags := os.Args[2:]

	root, err := findRoot()
	must(err)
	must(os.Chdir(root))

	env, err := loadEnv(filepath.Join(root, ".env"))
	must(err)
	for k, v := range env {
		if _, exists := os.LookupEnv(k); !exists {
			_ = os.Setenv(k, v)
		}
	}
	goEnv(root)

	var runErr error
	switch cmd {
	case "bootstrap":
		runErr = run("go", "run", "./scripts/bootstrap")
	case "up":
		runErr = up()
	case "up-infra":
		args := append([]string{"compose", "up", "-d"}, strings.Fields(infraSvcs)...)
		runErr = run("docker", args...)
	case "down":
		runErr = run("docker", "compose", "down")
	case "status":
		runErr = run("docker", "compose", "ps", "--format", "table {{.Service}}\t{{.Status}}")
	case "logs":
		args := append([]string{"compose", "logs", "--tail", "100"}, flags...)
		runErr = run("docker", args...)
	case "migrate":
		runErr = migrate()
	case "seed-demo":
		runErr = seedDemo()
	case "lint":
		runErr = lint()
	case "test":
		runErr = goTest("./libs/...", "./services/...")
	case "test-integration":
		runErr = integration()
	case "test-e2e":
		runErr = e2e()
	case "legacy-import":
		runErr = legacyImport(flags)
	case "legacy-export":
		runErr = run("node", "scripts/legacy-import/export.mjs")
	case "buckets":
		runErr = ensureBuckets()
	case "ui-check":
		runErr = uiCheck(flags)
	case "smoke":
		runErr = smoke()
	case "backup":
		runErr = runScript("scripts/backup.sh")
	case "restore-test":
		runErr = runScript("scripts/restore-test.sh")
	case "market-generate":
		runErr = marketGenerate(flags)
	case "market-benchmark":
		runErr = marketBenchmark(flags)
	case "market-replay-test":
		runErr = runScript("scripts/market-replay-test.sh")
	case "verify-openapi":
		runErr = goTest("./tests/contract/...")
	case "clean-cache":
		runErr = os.RemoveAll(filepath.Join(root, ".cache"))
	case "help", "-h", "--help":
		usage()
	default:
		usage()
		os.Exit(2)
	}
	if runErr != nil {
		fmt.Fprintln(os.Stderr, "\nFAILED:", runErr)
		os.Exit(1)
	}
}

func usage() {
	fmt.Println(`Ocenka task runner

  bootstrap            создать .env и конфигурацию Dex (идемпотентно)
  up                   собрать и запустить все контейнеры
  up-infra             поднять только инфраструктуру
  down                 остановить (volumes сохраняются)
  status               состояние контейнеров
  logs [service...]    логи
  migrate              применить миграции всех сервисов (owner-роли)
  seed-demo            идемпотентный демо-seed (синтетика)
  lint                 go vet + форматирование + py_compile
  test                 unit-тесты (Go)
  test-integration     интеграционные тесты (Go, tags=integration)
  test-e2e             сквозной сценарий API (раздел 12.1 ТЗ)
  legacy-export        экспорт SQLite → JSON (исходная БД только читается)
  legacy-import        импорт legacy-данных: -tenant <uuid> [-dry-run]
  buckets              создать бакеты S3 (идемпотентно)
  ui-check             frontend в реальном браузере (Chrome headless, puppeteer-core)
  smoke                быстрая проверка живости и API
  backup               резервное копирование PostgreSQL/ClickHouse/S3
  restore-test         восстановление в отдельном окружении и сверка
  market-generate      генератор рыночных данных (флаги: -scale -seed -concurrency -format)
  market-benchmark     нагрузочный профиль и метрики (флаги: -scale -queries)
  market-replay-test   повторный проигрыш из Parquet без дублей
  verify-openapi       контрактные тесты OpenAPI
  clean-cache          удалить локальные кеши Go`)
}

func findRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for i := 0; i < 8; i++ {
		if _, err := os.Stat(filepath.Join(dir, "compose.yaml")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", fmt.Errorf("repository root not found")
}

func loadEnv(path string) (map[string]string, error) {
	out := map[string]string{}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || !strings.Contains(line, "=") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		out[strings.TrimSpace(parts[0])] = strings.TrimSpace(parts[1])
	}
	return out, sc.Err()
}

// goEnv держит кеши Go внутри рабочей папки: системные каталоги недоступны
// в песочнице, а так сборка работает одинаково везде.
func goEnv(root string) {
	cache := filepath.Join(root, ".cache")
	for _, sub := range []string{"go-build", "gomod", "gopath", "tmp"} {
		_ = os.MkdirAll(filepath.Join(cache, sub), 0o755)
	}
	setIfEmpty("GOCACHE", filepath.Join(cache, "go-build"))
	setIfEmpty("GOMODCACHE", filepath.Join(cache, "gomod"))
	setIfEmpty("GOPATH", filepath.Join(cache, "gopath"))
	setIfEmpty("GOTMPDIR", filepath.Join(cache, "tmp"))
}

func setIfEmpty(key, value string) {
	if os.Getenv(key) == "" {
		_ = os.Setenv(key, value)
	}
}

func run(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	fmt.Printf("+ %s %s\n", name, strings.Join(args, " "))
	return cmd.Run()
}

func capture(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func ownerDSN(svc string) string {
	upper := strings.ToUpper(svc)
	return fmt.Sprintf("postgres://ocenka_%s_owner:%s@postgres:5432/ocenka_%s?sslmode=disable",
		svc, envOr(upper+"_DB_OWNER_PASSWORD", ""), svc)
}

// up — запуск всей платформы одной командой.
//
// Шаги идемпотентны: повторный запуск не ломает уже работающий стенд.
//  1. bootstrap: .env и конфигурация Dex (только если .env отсутствует);
//  2. инфраструктура (PostgreSQL, RabbitMQ, MinIO, ClickHouse, Dex) с ожиданием health;
//  3. бакеты S3;
//  4. миграции всех шести сервисов;
//  5. dev-учётки, организации и лицензии (идемпотентный seed control);
//  6. сборка и запуск прикладных сервисов с ожиданием health;
//  7. smoke-проверки через Caddy.
func up() error {
	// OCENKA_SKIP_BUILD=1 — не пересобирать образы (нужно на сервере, когда
	// образы уже собраны/загружены; миграции и запуск при этом выполняются).
	skipBuild := envOr("OCENKA_SKIP_BUILD", "") == "1"
	steps := []struct {
		name string
		fn   func() error
	}{
		{"bootstrap: .env и Dex", func() error {
			if _, err := os.Stat(".env"); err == nil {
				fmt.Println("   .env уже существует — пропускаю")
				return nil
			}
			return run("go", "run", "./scripts/bootstrap")
		}},
		{"инфраструктура", func() error {
			return run("docker", "compose", "up", "-d", "--wait", "--wait-timeout", "300",
				"postgres", "rabbitmq", "minio", "clickhouse", "dex")
		}},
		{"сборка образов", func() error {
			if skipBuild {
				fmt.Println("   OCENKA_SKIP_BUILD=1 — пропускаю сборку образов")
				return nil
			}
			return run("docker", "compose", "build")
		}},
		{"бакеты S3", ensureBuckets},
		{"миграции", migrate},
		{"dev-учётки и организации", func() error {
			return run("docker", "compose", "run", "--rm",
				"-e", "MIGRATE_DB_URL="+ownerDSN("control"), "control", "seed-demo")
		}},
		{"сборка и запуск сервисов", func() error {
			args := []string{"compose", "up", "-d", "--wait", "--wait-timeout", "600"}
			if !skipBuild {
				args = append(args, "--build")
			}
			return run("docker", args...)
		}},
		{"smoke-проверки", smoke},
	}

	for i, step := range steps {
		fmt.Printf("\n== %d/%d %s ==\n", i+1, len(steps), step.name)
		if err := step.fn(); err != nil {
			return fmt.Errorf("шаг %d (%s): %w", i+1, step.name, err)
		}
	}
	fmt.Println("\nПлатформа запущена: " + envOr("PUBLIC_BASE_URL", "http://localhost:8080"))
	return nil
}

func migrate() error {
	for _, svc := range strings.Fields(appServices) {
		fmt.Printf("\n== migrate: %s ==\n", svc)
		var args []string
		if svc == "intelligence" || svc == "report" {
			args = []string{"compose", "run", "--rm", "-e", "DATABASE_URL=" + ownerPostgresURL(svc), svc, "alembic", "upgrade", "head"}
		} else {
			args = []string{"compose", "run", "--rm", "-e", "MIGRATE_DB_URL=" + ownerDSN(svc), svc, "migrate"}
		}
		if err := run("docker", args...); err != nil {
			return fmt.Errorf("migrate %s: %w", svc, err)
		}
	}
	return nil
}

func ownerPostgresURL(svc string) string {
	upper := strings.ToUpper(svc)
	return fmt.Sprintf("postgresql://ocenka_%s_owner:%s@postgres:5432/ocenka_%s",
		svc, envOr(upper+"_DB_OWNER_PASSWORD", ""), svc)
}

func seedDemo() error {
	if err := run("docker", "compose", "run", "--rm",
		"-e", "MIGRATE_DB_URL="+ownerDSN("control"), "control", "seed-demo"); err != nil {
		return fmt.Errorf("control seed-demo: %w", err)
	}
	// core.seed-demo применяет миграции перед вставкой данных, поэтому нужен
	// owner-DSN (у runtime-роли нет прав на DDL).
	if err := run("docker", "compose", "run", "--rm",
		"-e", "MIGRATE_DB_URL="+ownerDSN("core"), "core", "seed-demo"); err != nil {
		return fmt.Errorf("core seed-demo: %w", err)
	}
	// Методики valuation создаются миграцией (method_versions), отдельный seed не нужен.
	return nil
}

func lint() error {
	if out, err := capture("gofmt", "-l", "libs", "services", "tests", "scripts"); err != nil {
		return fmt.Errorf("gofmt: %w", err)
	} else if strings.TrimSpace(out) != "" {
		return fmt.Errorf("gofmt reports unformatted files:\n%s", out)
	}
	if err := run("go", "vet", "./libs/...", "./services/..."); err != nil {
		return fmt.Errorf("go vet: %w", err)
	}
	for _, svc := range []string{"intelligence", "report"} {
		dir := filepath.Join("services", svc)
		if _, err := os.Stat(dir); err != nil {
			continue
		}
		if err := run("python", "-m", "compileall", "-q", dir); err != nil {
			return fmt.Errorf("py_compile %s: %w", svc, err)
		}
	}
	return nil
}

// ensureBuckets создаёт бакеты S3 (идемпотентно). Часть сервисов
// (report/intelligence) не создаёт бакеты при старте, поэтому шаг вынесен в
// общий сценарий запуска. Используется утилита scripts/s3init.
func ensureBuckets() error {
	cmd := exec.Command("go", "run", "./scripts/s3init")
	cmd.Env = append(os.Environ(),
		"S3_ENDPOINT="+envOr("S3_ENDPOINT_HOST", "http://127.0.0.1:9100"),
	)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	fmt.Println("+ go run ./scripts/s3init")
	return cmd.Run()
}
func goTest(pkgs ...string) error {
	args := append([]string{"test"}, pkgs...)
	return run("go", args...)
}

func integration() error {
	fmt.Println("== integration: поднимаю compose.test.yaml (отдельные БД/очереди/бакеты) ==")
	if err := run("docker", "compose", "-f", "compose.test.yaml", "up", "-d", "--wait"); err != nil {
		return err
	}
	defer func() { _ = run("docker", "compose", "-f", "compose.test.yaml", "down") }()

	// Тестовые подключения (порты сдвинуты относительно dev).
	exports := map[string]string{
		"TEST_PG_HOST":             "127.0.0.1",
		"TEST_PG_PORT":             "15432",
		"CLICKHOUSE_TEST_ADDR":     "127.0.0.1:19000",
		"CLICKHOUSE_TEST_DB":       envOr("CLICKHOUSE_DB", "market"),
		"CLICKHOUSE_TEST_USER":     envOr("CLICKHOUSE_MIGRATOR_USER", "market_migrator"),
		"CLICKHOUSE_TEST_PASSWORD": envOr("CLICKHOUSE_MIGRATOR_PASSWORD", ""),
		"S3_TEST_ENDPOINT":         "http://127.0.0.1:19100",
		"S3_TEST_ACCESS_KEY":       envOr("S3_ACCESS_KEY", ""),
		"S3_TEST_SECRET_KEY":       envOr("S3_SECRET_KEY", ""),
		"RABBITMQ_TEST_URL": fmt.Sprintf("amqp://%s:%s@127.0.0.1:15673/",
			envOr("RABBITMQ_USER", "ocenka"), envOr("RABBITMQ_PASSWORD", "")),
	}
	for _, svc := range strings.Fields(appServices) {
		upper := strings.ToUpper(svc)
		exports[upper+"_TEST_DSN"] = fmt.Sprintf(
			"postgres://ocenka_%s_owner:%s@127.0.0.1:15432/ocenka_%s?sslmode=disable",
			svc, envOr(upper+"_DB_OWNER_PASSWORD", ""), svc)
	}
	// Market использует отдельный owner-DSN для служебных операций теста.
	exports["MARKET_TEST_OWNER_DSN"] = exports["MARKET_TEST_DSN"]
	for k, v := range exports {
		_ = os.Setenv(k, v)
		fmt.Printf("  %s=%s\n", k, redactIfSecret(k, v))
	}
	if err := run("go", "test", "-tags=integration", "./tests/integration/...", "-count=1", "-timeout", "20m"); err != nil {
		fmt.Fprintln(os.Stderr, "подсказка: если ошибка «permission denied … docker API», запустите сессию с полным доступом — вложенный процесс go не наследует разрешения песочницы")
		return err
	}
	return nil
}

// redactIfSecret не печатает пароли целиком.
func redactIfSecret(key, value string) string {
	if strings.Contains(strings.ToLower(key), "password") || strings.Contains(value, "@") {
		if at := strings.LastIndex(value, "@"); at > 0 {
			if idx := strings.Index(value, "://"); idx >= 0 {
				return value[:idx+3] + "***" + value[at:]
			}
		}
	}
	return value
}

func e2e() error {
	return run("go", "run", "./tests/e2e/cmd/e2e", "-base", envOr("PUBLIC_BASE_URL", "http://localhost:8080"))
}

func smoke() error {
	base := envOr("PUBLIC_BASE_URL", "http://localhost:8080")
	checks := []struct {
		name string
		url  string
		want int
	}{
		{"caddy health", base + "/healthz", 200},
		{"web root", base + "/", 200},
		{"api unauthorized", base + "/api/v1/me", 401},
		{"oidc discovery", base + "/dex/.well-known/openid-configuration", 200},
	}
	failed := 0
	for _, c := range checks {
		code, err := httpStatus(c.url)
		if err != nil {
			fmt.Printf("FAIL %-20s %s (%v)\n", c.name, c.url, err)
			failed++
			continue
		}
		status := "OK  "
		if code != c.want {
			status = "FAIL"
			failed++
		}
		fmt.Printf("%s %-20s %s -> %d (want %d)\n", status, c.name, c.url, code, c.want)
	}
	if failed > 0 {
		return fmt.Errorf("%d smoke checks failed", failed)
	}
	return nil
}

func httpStatus(url string) (int, error) {
	out, err := capture("curl", "-s", "-o", os.DevNull, "-w", "%{http_code}", url)
	if err != nil {
		if runtime.GOOS == "windows" {
			out, err = capture("powershell", "-NoProfile", "-Command",
				fmt.Sprintf("(Invoke-WebRequest -Uri '%s' -UseBasicParsing -MaximumRedirection 0 -ErrorAction SilentlyContinue).StatusCode", url))
			if err != nil {
				return 0, err
			}
		} else {
			return 0, err
		}
	}
	n, convErr := strconv.Atoi(strings.TrimSpace(out))
	if convErr != nil {
		return 0, fmt.Errorf("unexpected curl output %q", out)
	}
	return n, nil
}

func runScript(script string) error {
	if runtime.GOOS == "windows" {
		if _, err := os.Stat(script); err != nil {
			return fmt.Errorf("script %s отсутствует (нужен bash; на Windows используйте git-bash)", script)
		}
		if _, err := exec.LookPath("bash"); err != nil {
			return fmt.Errorf("bash not found")
		}
		return run("bash", script)
	}
	return run("bash", script)
}

func marketGenerate(flags []string) error {
	scale := "100000"
	seed := "42"
	concurrency := "4"
	format := "csv"
	rest := []string{}
	for i := 0; i < len(flags); i++ {
		switch flags[i] {
		case "-scale":
			scale = flags[i+1]
			i++
		case "-seed":
			seed = flags[i+1]
			i++
		case "-concurrency":
			concurrency = flags[i+1]
			i++
		case "-format":
			format = flags[i+1]
			i++
		default:
			rest = append(rest, flags[i])
		}
	}
	args := []string{"compose", "run", "--rm", "--entrypoint", "/app/market-gen", "market",
		"-scale", scale, "-seed", seed, "-concurrency", concurrency, "-format", format}
	args = append(args, rest...)
	return run("docker", args...)
}

func marketBenchmark(flags []string) error {
	scale := "100000"
	queries := "200"
	for i := 0; i < len(flags); i++ {
		switch flags[i] {
		case "-scale":
			scale = flags[i+1]
			i++
		case "-queries":
			queries = flags[i+1]
			i++
		case "-out":
			// Путь результата задаётся внутри контейнера; флаг принимается
			// для совместимости с Makefile.
			i++
		}
	}
	return run("docker", "compose", "run", "--rm", "--entrypoint", "/app/market-bench", "market",
		"-scale", scale, "-queries", queries)
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// legacyImport переносит данные SQLite в PostgreSQL платформы.
// Флаги: -tenant <uuid> (обязателен), [-dry-run], [-export path], [-actor uuid].
func legacyImport(flags []string) error {
	tenant := ""
	dry := false
	rest := []string{}
	for i := 0; i < len(flags); i++ {
		switch flags[i] {
		case "-tenant", "--tenant":
			if i+1 < len(flags) {
				tenant = flags[i+1]
				i++
			}
		case "-dry-run", "--dry-run":
			dry = true
		default:
			rest = append(rest, flags[i])
		}
	}
	if tenant == "" {
		return fmt.Errorf("legacy-import: укажите -tenant <uuid> (или TENANT=... в make)")
	}
	if err := run("node", "scripts/legacy-import/export.mjs"); err != nil {
		return fmt.Errorf("legacy export: %w", err)
	}
	dsn := envOr("CORE_OWNER_DSN", fmt.Sprintf(
		"postgres://ocenka_core_owner:%s@127.0.0.1:5432/ocenka_core?sslmode=disable",
		envOr("CORE_DB_OWNER_PASSWORD", "")))
	args := []string{"run", "./scripts/legacy-import", "-tenant", tenant, "-dsn", dsn}
	if dry {
		args = append(args, "-dry-run")
	}
	args = append(args, rest...)
	return run("go", args...)
}

// uiCheck прогоняет frontend в настоящем браузере: вход через Dex, экраны,
// проект, ошибки консоли. Требует установленный Chrome и puppeteer-core.
func uiCheck(flags []string) error {
	password := ""
	for i := 0; i < len(flags); i++ {
		if flags[i] == "--password" && i+1 < len(flags) {
			password = flags[i+1]
			i++
		}
	}
	if password == "" {
		password = envOr("OIDC_DEV_USER_PASSWORD", "")
	}
	if password == "" {
		return fmt.Errorf("ui-check: нужен OIDC_DEV_USER_PASSWORD в .env или --password")
	}
	return run("node", "apps/web/tools/browser-check.mjs", "--password", password)
}
