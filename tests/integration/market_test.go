//go:build integration

// Интеграционные тесты Market Data Service.
//
// Тест чёрного ящика: собирает и запускает реальный бинарь market (serve) против
// реальных PostgreSQL+PostGIS, ClickHouse, MinIO и RabbitMQ (RabbitMQ
// опционален). Внутренние пакеты не импортируются — проверяется фактический
// HTTP-контракт и фактическое состояние хранилищ.
//
// Обязательные переменные окружения:
//
//	MARKET_TEST_DSN              — runtime DSN PostgreSQL (ocenka_market)
//	MARKET_TEST_OWNER_DSN        — owner DSN для миграций (иначе MARKET_TEST_DSN)
//	CLICKHOUSE_TEST_ADDR         — host:9000
//	CLICKHOUSE_TEST_USER         — runtime-пользователь ClickHouse
//	CLICKHOUSE_TEST_PASSWORD     — пароль runtime-пользователя
//	CLICKHOUSE_TEST_MIGRATOR_USER/PASSWORD — для DDL (иначе runtime-пользователь)
//	S3_TEST_ENDPOINT             — http://127.0.0.1:9100
//	S3_TEST_ACCESS_KEY/S3_TEST_SECRET_KEY
//
// Опционально: CLICKHOUSE_TEST_DB (по умолчанию market_test),
// S3_TEST_BUCKET_RAW/PARQUET/QUARANTINE, MARKET_TEST_KEEP=1 (не удалять данные).
//
// Запуск: go test -tags integration -count=1 -timeout 20m ./tests/integration/...
package integration

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type testEnv struct {
	baseURL    string
	token      string
	tenantA    uuid.UUID
	tenantB    uuid.UUID
	ch         clickhouse.Conn
	pg         *pgx.Conn
	chDB       string
	bucketRaw  string
	bucketPar  string
	bucketQuar string
	fixtureDir string
	tempDir    string
	keep       bool
}

func requireEnv(t *testing.T, names ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	var missing []string
	for _, n := range names {
		v := strings.TrimSpace(os.Getenv(n))
		if v == "" {
			missing = append(missing, n)
		}
		out[n] = v
	}
	if len(missing) > 0 {
		t.Skipf("integration env is incomplete, missing: %s", strings.Join(missing, ", "))
	}
	return out
}

func TestMarketServiceIntegration(t *testing.T) {
	env := requireEnv(t,
		"MARKET_TEST_DSN", "CLICKHOUSE_TEST_ADDR", "CLICKHOUSE_TEST_USER",
		"CLICKHOUSE_TEST_PASSWORD", "S3_TEST_ENDPOINT", "S3_TEST_ACCESS_KEY", "S3_TEST_SECRET_KEY")

	te := &testEnv{
		token:      firstNonEmpty(os.Getenv("INTERNAL_SERVICE_TOKEN"), "test-internal-token"),
		tenantA:    uuid.New(),
		tenantB:    uuid.New(),
		chDB:       firstNonEmpty(os.Getenv("CLICKHOUSE_TEST_DB"), "market_test"),
		bucketRaw:  firstNonEmpty(os.Getenv("S3_TEST_BUCKET_RAW"), "ocenka-test-market-raw"),
		bucketPar:  firstNonEmpty(os.Getenv("S3_TEST_BUCKET_PARQUET"), "ocenka-test-market-parquet"),
		bucketQuar: firstNonEmpty(os.Getenv("S3_TEST_BUCKET_QUARANTINE"), "ocenka-test-market-quarantine"),
		fixtureDir: filepath.Join("..", "fixtures", "market"),
		tempDir:    t.TempDir(),
		keep:       os.Getenv("MARKET_TEST_KEEP") == "1",
	}
	if _, err := os.Stat(filepath.Join(te.fixtureDir, "market_ru_cp1251.csv")); err != nil {
		t.Fatalf("fixture not found: %v", err)
	}

	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}

	port := freePort(t)
	te.baseURL = fmt.Sprintf("http://127.0.0.1:%d", port)

	serviceEnv := buildServiceEnv(env, te, port)
	binName := "market-test"
	if runtime.GOOS == "windows" {
		binName += ".exe" // Windows требует расширение для exec.Command
	}
	binPath := filepath.Join(t.TempDir(), binName)
	buildAndMigrate(t, repoRoot, binPath, serviceEnv, te)

	serveCmd := exec.Command(binPath, "serve")
	serveCmd.Dir = repoRoot
	serveCmd.Env = serviceEnv
	var logs bytes.Buffer
	serveCmd.Stdout = &logs
	serveCmd.Stderr = &logs
	if err := serveCmd.Start(); err != nil {
		t.Fatalf("start market service: %v", err)
	}
	defer func() {
		_ = serveCmd.Process.Kill()
		_, _ = serveCmd.Process.Wait()
		if t.Failed() {
			t.Logf("market service logs (tail):\n%s", tail(logs.String(), 8000))
		}
	}()
	waitReady(t, te.baseURL, 60*time.Second, &logs)

	// Прямые подключения к хранилищам для проверки фактической записи.
	te.ch = openClickHouse(t, serviceEnv)
	defer te.ch.Close()
	te.pg = openPostgres(t, serviceEnv)
	defer func() { _ = te.pg.Close(context.Background()) }()

	ctx := context.Background()
	sourceA := "it-" + uuid.NewString()[:8]

	// --- 1. Импорт CSV windows-1251 с русскими заголовками -------------------
	batch1 := te.importFile(t, sourceA, "market_ru_cp1251.csv", nil)
	waitBatchStatus(t, te, te.tenantA, batch1.ID, "published", 120*time.Second)
	b1 := te.getBatch(t, te.tenantA, batch1.ID)
	if b1.RowsAccepted == 0 {
		t.Fatalf("no accepted rows: %+v", b1)
	}
	if b1.RowsRead != b1.RowsAccepted+b1.RowsRejected+b1.RowsDuplicate {
		t.Fatalf("reconcile mismatch: read=%d accepted=%d rejected=%d dup=%d",
			b1.RowsRead, b1.RowsAccepted, b1.RowsRejected, b1.RowsDuplicate)
	}
	if b1.RowsRejected == 0 {
		t.Logf("fixture had no rejected rows (expected ~2%%); not a failure")
	}
	// Ошибки доступны построчно.
	errs := te.getJSON(t, te.tenantA, http.MethodGet, "/internal/v1/imports/"+batch1.ID+"/errors", nil)
	errItems, _ := errs["items"].([]any)
	if b1.RowsRejected > 0 && len(errItems) == 0 {
		t.Fatalf("rejected rows exist but error summary is empty")
	}
	// Манифесты (raw + parquet + manifest).
	manifests := te.getJSON(t, te.tenantA, http.MethodGet, "/internal/v1/imports/"+batch1.ID+"/manifest", nil)
	mitems, _ := manifests["items"].([]any)
	if len(mitems) < 3 {
		t.Fatalf("expected raw/parquet/manifest entries, got %d", len(mitems))
	}

	// Фактическая запись в ClickHouse.
	var historyRows, historyDistinct uint64
	if err := te.ch.QueryRow(ctx, fmt.Sprintf(
		"SELECT count(), uniqExact(observation_id) FROM %s.listings_history WHERE batch_id = ?", te.chDB),
		batch1.ID).Scan(&historyRows, &historyDistinct); err != nil {
		t.Fatalf("clickhouse history query: %v", err)
	}
	if int64(historyDistinct) != b1.RowsAccepted {
		t.Fatalf("history distinct=%d, accepted=%d", historyDistinct, b1.RowsAccepted)
	}
	if historyRows < historyDistinct {
		t.Fatalf("physical rows < distinct rows")
	}
	// Staging очищается асинхронной мутацией ClickHouse: ждём завершения,
	// но не дольше разумного предела (данные уже опубликованы и видны поиску).
	var staging uint64
	purgeDeadline := time.Now().Add(20 * time.Second)
	for {
		if err := te.ch.QueryRow(ctx, fmt.Sprintf(
			"SELECT count() FROM %s.ingest_staging WHERE batch_id = ?", te.chDB), batch1.ID).Scan(&staging); err != nil {
			t.Fatalf("clickhouse staging query: %v", err)
		}
		if staging == 0 || time.Now().After(purgeDeadline) {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	if staging != 0 {
		t.Fatalf("staging is not purged after publish: %d rows", staging)
	}

	// Персистентная очередь: после публикации партия снята (иначе при рестарте
	// сервис вернул бы её в обработку повторно).
	// Снятие с очереди идёт после финализации публикации, поэтому проверяем
	// с небольшим ожиданием (очистка событийная, не транзакционная).
	queueDeadline := time.Now().Add(10 * time.Second)
	for {
		var queueRows int
		if err := te.pg.QueryRow(ctx, `SELECT count(*) FROM import_queue WHERE batch_id = $1`, batch1.ID).
			Scan(&queueRows); err != nil {
			t.Fatalf("import_queue query: %v", err)
		}
		if queueRows == 0 {
			break
		}
		if time.Now().After(queueDeadline) {
			t.Fatalf("published batch must be removed from import_queue, rows=%d", queueRows)
		}
		time.Sleep(200 * time.Millisecond)
	}

	// --- 2. Повторный импорт того же файла не создаёт дублей -----------------
	beforeRows := historyRows
	batch2 := te.importFile(t, sourceA, "market_ru_cp1251.csv", nil) // новый idempotency key
	if batch2.ID != batch1.ID {
		t.Fatalf("same checksum must map to the same batch: %s != %s", batch2.ID, batch1.ID)
	}
	var afterRows uint64
	if err := te.ch.QueryRow(ctx, fmt.Sprintf(
		"SELECT count() FROM %s.listings_history WHERE batch_id = ?", te.chDB), batch1.ID).Scan(&afterRows); err != nil {
		t.Fatal(err)
	}
	if afterRows != beforeRows {
		t.Fatalf("re-import duplicated rows: %d → %d", beforeRows, afterRows)
	}

	// --- 2.1. Новая версия наблюдения: история не переписывается (AC24) ------
	// Берём одно опубликованное наблюдение и публикуем его новую версию с той
	// же идентичностью (источник + внешний id + адрес) и более поздней датой.
	var vListing, vExternal, vRegion, vCity, vType, vDeal, vAddress, vOldPrice string
	var vOldObserved time.Time
	if err := te.ch.QueryRow(ctx, fmt.Sprintf(`
		SELECT listing_id, external_id, region_code, city, property_type, deal_type, address,
		       toString(price), observed_at
		FROM %s.listings_history WHERE batch_id = ? LIMIT 1`, te.chDB), batch1.ID).Scan(
		&vListing, &vExternal, &vRegion, &vCity, &vType, &vDeal, &vAddress, &vOldPrice, &vOldObserved); err != nil {
		t.Fatalf("read observation for version test: %v", err)
	}
	oldFloat, err := strconv.ParseFloat(vOldPrice, 64)
	if err != nil {
		t.Fatalf("parse old price %q: %v", vOldPrice, err)
	}
	newPrice := fmt.Sprintf("%.2f", oldFloat*1.10)
	newObserved := vOldObserved.Add(24 * time.Hour)
	versionCSV := "external_id,source_url,observed_at,price,currency,price_kind,deal_type," +
		"property_type,region_code,city,address\r\n" +
		fmt.Sprintf("%s,https://synthetic.local/listing/version2,%s,%s,RUB,offer,%s,%s,%s,%s,%s\r\n",
			vExternal, newObserved.Format("2006-01-02 15:04:05"), newPrice,
			vDeal, vType, vRegion, vCity, vAddress)
	versionPath := filepath.Join(t.TempDir(), "version2.csv")
	if err := os.WriteFile(versionPath, []byte(versionCSV), 0o644); err != nil {
		t.Fatalf("write version csv: %v", err)
	}
	versionBatch := te.importFileAtPath(t, sourceA, versionPath)
	waitBatchStatus(t, te, te.tenantA, versionBatch.ID, "published", 120*time.Second)
	if vb := te.getBatch(t, te.tenantA, versionBatch.ID); vb.RowsAccepted != 1 {
		t.Fatalf("version import accepted=%d, want 1 (%+v)", vb.RowsAccepted, vb)
	}

	// current — последняя версия, history — обе версии.
	var currentPrice string
	if err := te.ch.QueryRow(ctx, fmt.Sprintf(`
		SELECT toString(price) FROM %s.listings_current
		WHERE listing_id = ? ORDER BY observed_at DESC, version DESC LIMIT 1`, te.chDB),
		vListing).Scan(&currentPrice); err != nil {
		t.Fatalf("current price: %v", err)
	}
	if cur, _ := strconv.ParseFloat(currentPrice, 64); fmt.Sprintf("%.2f", cur) != newPrice {
		t.Fatalf("current price=%s, want latest %s", currentPrice, newPrice)
	}
	var versions uint64
	if err := te.ch.QueryRow(ctx, fmt.Sprintf(`
		SELECT uniqExact(observation_id) FROM %s.listings_history WHERE listing_id = ?`, te.chDB),
		vListing).Scan(&versions); err != nil {
		t.Fatalf("history versions: %v", err)
	}
	if versions != 2 {
		t.Fatalf("history must keep both versions, got %d", versions)
	}

	// as_of до новой версии возвращает старую цену.
	asOf := vOldObserved.Add(time.Hour).UTC().Format(time.RFC3339)
	oldRes := te.postJSON(t, te.tenantA, "/internal/v1/search", map[string]any{
		"domain": "real_estate",
		"filters": map[string]any{
			"region_code": vRegion, "city": vCity, "as_of": asOf,
		},
		"limit": 100,
	})
	foundOld := false
	for _, item := range oldRes["items"].([]any) {
		m := item.(map[string]any)
		if m["listing_id"] != vListing {
			continue
		}
		foundOld = true
		if price, _ := m["price"].(string); price != "" {
			got, _ := strconv.ParseFloat(price, 64)
			if got != oldFloat {
				t.Fatalf("as_of вернул %s вместо исторической цены %s", price, vOldPrice)
			}
		}
	}
	if !foundOld {
		t.Fatalf("as_of не вернул историческую версию наблюдения %s", vListing)
	}

	// --- 3. Поиск с геофильтром и датой оценки -------------------------------
	searchBody := map[string]any{
		"domain": "real_estate",
		"filters": map[string]any{
			"city":     "Синтетический город 1",
			"lat":      55.75,
			"lon":      37.62,
			"radius_m": 5000,
			"as_of":    "2026-06-01T00:00:00Z",
		},
		"limit": 20,
	}
	res := te.postJSON(t, te.tenantA, "/internal/v1/search", searchBody)
	items, _ := res["items"].([]any)
	if len(items) == 0 {
		t.Fatalf("search returned no items: %v", res)
	}
	first := items[0].(map[string]any)
	if first["score"] == nil || first["explanation"] == nil {
		t.Fatalf("search result has no score/explanation: %v", first)
	}
	if first["distance_m"] == nil {
		t.Fatalf("search with coordinates must return distance: %v", first)
	}
	if res["algorithm_version"] == "" || res["watermark_at"] == nil {
		t.Fatalf("response lacks watermark/algorithm_version: %v", res)
	}
	// as_of не должен возвращать наблюдения позже даты оценки.
	if observed, ok := first["observed_at"].(string); ok {
		if ts, err := time.Parse(time.RFC3339Nano, observed); err == nil && ts.After(time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)) {
			t.Fatalf("observation after as_of returned: %s", observed)
		}
	}

	// --- 4. Изоляция scope: другой tenant не видит данные --------------------
	resB := te.postJSON(t, te.tenantB, "/internal/v1/search", searchBody)
	if itemsB, _ := resB["items"].([]any); len(itemsB) != 0 {
		t.Fatalf("tenant isolation broken: tenant B sees %d items", len(itemsB))
	}
	// Чужой импорт недоступен по id.
	status, _ := te.doJSON(t, te.tenantB, http.MethodGet, "/internal/v1/imports/"+batch1.ID, nil)
	if status != http.StatusNotFound {
		t.Fatalf("tenant B must not read tenant A batch, got %d", status)
	}

	// --- 5. Аналитика -------------------------------------------------------
	analytics := te.postJSON(t, te.tenantA, "/internal/v1/analytics", map[string]any{
		"domain":          "real_estate",
		"filters":         map[string]any{"city": "Синтетический город 1"},
		"quantile_method": "exact",
	})
	if count, _ := analytics["count"].(float64); count <= 0 {
		t.Fatalf("analytics count is zero: %v", analytics)
	}
	if analytics["empty"] == true {
		t.Fatalf("analytics marked empty with non-zero count")
	}
	if analytics["median_price"] == nil {
		t.Fatalf("analytics has no median: %v", analytics)
	}
	if u, _ := analytics["unique_listings"].(float64); u <= 0 {
		t.Fatalf("unique_listings not reported: %v", analytics)
	}
	empty := te.postJSON(t, te.tenantA, "/internal/v1/analytics", map[string]any{
		"domain":  "real_estate",
		"filters": map[string]any{"city": "Несуществующий город"},
	})
	if empty["empty"] != true || empty["median_price"] != nil {
		t.Fatalf("empty analytics must not invent values: %v", empty)
	}

	// --- 6. dry-run не публикует данные ------------------------------------
	drySource := "it-dry-" + uuid.NewString()[:8]
	dryBatch := te.importFile(t, drySource, "market_ru_cp1251.csv", map[string]string{"dry_run": "true"})
	waitBatchStatus(t, te, te.tenantA, dryBatch.ID, "published", 120*time.Second)
	dryRes := te.postJSON(t, te.tenantA, "/internal/v1/search", map[string]any{
		"domain":  "real_estate",
		"filters": map[string]any{"source_code": drySource},
	})
	if items, _ := dryRes["items"].([]any); len(items) != 0 {
		t.Fatalf("dry-run data is visible in search: %d items", len(items))
	}

	// --- 7. Cancel + resume на большой партии -------------------------------
	bigSource := "it-big-" + uuid.NewString()[:8]
	bigPath := filepath.Join(t.TempDir(), "big.csv")
	writeBigCSV(t, bigPath, 40000)
	bigBatch := te.importFileAtPath(t, bigSource, bigPath)
	// Ждём, пока партия реально начнёт писать: отмена должна прийтись на
	// середину, иначе resume проверял бы старт с нуля, а не продолжение.
	progressDeadline := time.Now().Add(120 * time.Second)
	for time.Now().Before(progressDeadline) {
		b := te.getBatch(t, te.tenantA, bigBatch.ID)
		if b.RowsRead > 5000 || b.Status != "queued" && b.Status != "running" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	cancelStatus, _ := te.doJSON(t, te.tenantA, http.MethodPost, "/internal/v1/imports/"+bigBatch.ID+"/cancel", nil)
	if cancelStatus == http.StatusConflict {
		t.Fatalf("партия опубликовалась до отмены: тест resume недетерминирован (нужен файл больше)")
	}
	if cancelStatus != http.StatusAccepted && cancelStatus != http.StatusConflict {
		t.Logf("cancel returned %d", cancelStatus)
	}
	deadline := time.Now().Add(120 * time.Second)
	final := ""
	for time.Now().Before(deadline) {
		b := te.getBatch(t, te.tenantA, bigBatch.ID)
		if b.Status == "cancelled" || b.Status == "published" || b.Status == "failed" {
			final = b.Status
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	if final == "" {
		t.Fatalf("batch did not reach a terminal state")
	}
	if final == "cancelled" {
		// Отменённая партия не должна быть видна поиску.
		r := te.postJSON(t, te.tenantA, "/internal/v1/search", map[string]any{
			"domain":  "real_estate",
			"filters": map[string]any{"source_code": bigSource},
		})
		if items, _ := r["items"].([]any); len(items) != 0 {
			t.Fatalf("cancelled batch is visible in search: %d items", len(items))
		}
		// resume продолжает с checkpoint и публикует.
		status, _ := te.doJSON(t, te.tenantA, http.MethodPost, "/internal/v1/imports/"+bigBatch.ID+"/resume", nil)
		if status != http.StatusAccepted {
			t.Fatalf("resume returned %d", status)
		}
		waitBatchStatus(t, te, te.tenantA, bigBatch.ID, "published", 300*time.Second)
		b := te.getBatch(t, te.tenantA, bigBatch.ID)
		if b.RowsRead != b.RowsAccepted+b.RowsRejected+b.RowsDuplicate {
			t.Fatalf("resume reconcile mismatch: %+v", b)
		}
		var rows, distinct uint64
		if err := te.ch.QueryRow(ctx, fmt.Sprintf(
			"SELECT count(), uniqExact(observation_id) FROM %s.listings_history WHERE batch_id = ?", te.chDB),
			bigBatch.ID).Scan(&rows, &distinct); err != nil {
			t.Fatal(err)
		}
		if int64(distinct) != b.RowsAccepted {
			t.Fatalf("resume history distinct=%d accepted=%d", distinct, b.RowsAccepted)
		}
		if rows < distinct {
			t.Fatalf("physical rows < distinct after resume")
		}
	}

	// --- 7.1. Два воркера обрабатывают две партии одновременно (AC23) -------
	// Партии разных источников с разными checksum; воркеров в тесте два.
	concRows := 12000
	pathA := filepath.Join(t.TempDir(), "conc-a.csv")
	pathB := filepath.Join(t.TempDir(), "conc-b.csv")
	writeBigCSVTagged(t, pathA, concRows, "A-")
	writeBigCSVTagged(t, pathB, concRows, "B-")
	srcA := "it-conc-a-" + uuid.NewString()[:6]
	srcB := "it-conc-b-" + uuid.NewString()[:6]
	batchA := te.importFileAtPath(t, srcA, pathA)
	batchB := te.importFileAtPath(t, srcB, pathB)
	if batchA.ID == batchB.ID {
		t.Fatalf("разные файлы должны давать разные партии")
	}
	waitBatchStatus(t, te, te.tenantA, batchA.ID, "published", 300*time.Second)
	waitBatchStatus(t, te, te.tenantA, batchB.ID, "published", 300*time.Second)
	for _, item := range []struct {
		id     string
		source string
	}{{batchA.ID, srcA}, {batchB.ID, srcB}} {
		b := te.getBatch(t, te.tenantA, item.id)
		if b.RowsRead != b.RowsAccepted+b.RowsRejected+b.RowsDuplicate {
			t.Fatalf("конкурентная партия %s: счётчики не сходятся %+v", item.source, b)
		}
		var rows, distinct, foreign uint64
		if err := te.ch.QueryRow(ctx, fmt.Sprintf(
			"SELECT count(), uniqExact(observation_id) FROM %s.listings_history WHERE batch_id = ?", te.chDB),
			item.id).Scan(&rows, &distinct); err != nil {
			t.Fatalf("конкурентная партия %s: %v", item.source, err)
		}
		if int64(distinct) != b.RowsAccepted {
			t.Fatalf("конкурентная партия %s: distinct=%d accepted=%d", item.source, distinct, b.RowsAccepted)
		}
		if err := te.ch.QueryRow(ctx, fmt.Sprintf(
			"SELECT count() FROM %s.listings_history WHERE batch_id = ? AND source_code != ?", te.chDB),
			item.id, item.source).Scan(&foreign); err != nil {
			t.Fatalf("конкурентная партия %s: %v", item.source, err)
		}
		if foreign != 0 {
			t.Fatalf("в партию %s попали строки другого источника: %d", item.source, foreign)
		}
	}

	// --- 7.2. Быстрая аналитика по витрине (AC25/AC28 путь для 160M) --------
	aggregated := te.postJSON(t, te.tenantA, "/internal/v1/analytics/aggregated", map[string]any{
		"domain": "real_estate",
	})
	if aggregated["method"] != "aggregates-v1" {
		t.Fatalf("aggregated method=%v, want aggregates-v1", aggregated["method"])
	}
	aggCount := toInt64(aggregated["count"])
	if aggCount == 0 {
		t.Fatalf("aggregated count is zero: %v", aggregated)
	}
	// Тонкий фильтр (цена) витриной не поддерживается — должен быть 422.
	aggStatus, aggBody := te.doJSON(t, te.tenantA, http.MethodPost, "/internal/v1/analytics/aggregated", map[string]any{
		"domain":  "real_estate",
		"filters": map[string]any{"price_min": "1000000"},
	})
	if aggStatus != http.StatusUnprocessableEntity {
		t.Fatalf("aggregated with price filter: status=%d body=%v", aggStatus, aggBody)
	}

	// --- 8. ML-датасет: экспорт с cutoff ------------------------------------
	cutoff := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	ds := te.postJSON(t, te.tenantA, "/internal/v1/datasets", map[string]any{
		"domain":  "real_estate",
		"filters": map[string]any{"city": "Синтетический город 1"},
		"cutoff":  cutoff.Format(time.RFC3339),
	})
	dsID, _ := ds["id"].(string)
	if dsID == "" {
		t.Fatalf("dataset id is missing: %v", ds)
	}
	var dsFinal map[string]any
	dsDeadline := time.Now().Add(180 * time.Second)
	for time.Now().Before(dsDeadline) {
		dsFinal = te.getJSON(t, te.tenantA, http.MethodGet, "/internal/v1/datasets/"+dsID, nil)
		status, _ := dsFinal["status"].(string)
		if status == "ready" || status == "failed" {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if dsFinal == nil {
		t.Fatal("dataset status was not read")
	}
	if dsFinal["status"] != "ready" {
		t.Fatalf("dataset did not become ready: %v", dsFinal)
	}
	if dsFinal["manifest_key"] == "" || dsFinal["sha256"] == "" {
		t.Fatalf("dataset manifest metadata missing: %v", dsFinal)
	}

	// --- 9. PostGIS справочник ----------------------------------------------
	geo := te.getJSON(t, te.tenantA, http.MethodGet,
		"/internal/v1/geo/reference?lat=55.75&lon=37.62&radius_m=50000", nil)
	geoItems, _ := geo["items"].([]any)
	if len(geoItems) == 0 {
		t.Fatalf("PostGIS reference lookup returned nothing: %v", geo)
	}
	if geo["synthetic"] != true {
		t.Fatalf("reference data must be marked synthetic")
	}

	// --- 10. Подставленный scope отклоняется --------------------------------
	status, body := te.doJSON(t, te.tenantA, http.MethodPost, "/internal/v1/search", map[string]any{
		"domain":    "real_estate",
		"tenant_id": te.tenantB.String(),
	})
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("scope injection must be rejected with 422, got %d: %v", status, body)
	}
	t.Logf("integration passed: batch=%s accepted=%d rejected=%d duplicate=%d",
		batch1.ID, b1.RowsAccepted, b1.RowsRejected, b1.RowsDuplicate)
}

// ---------- helpers ----------

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func buildServiceEnv(env map[string]string, te *testEnv, port int) []string {
	out := append([]string{}, os.Environ()...)
	set := func(k, v string) { out = append(out, k+"="+v) }
	ownerDSN := firstNonEmpty(os.Getenv("MARKET_TEST_OWNER_DSN"), env["MARKET_TEST_DSN"])
	set("HTTP_PORT", fmt.Sprint(port))
	set("ENV", "test")
	set("LOG_LEVEL", "info")
	set("DB_URL", env["MARKET_TEST_DSN"])
	set("MIGRATE_DB_URL", ownerDSN)
	set("CLICKHOUSE_ADDR", env["CLICKHOUSE_TEST_ADDR"])
	set("CLICKHOUSE_DB", te.chDB)
	set("CLICKHOUSE_USER", env["CLICKHOUSE_TEST_USER"])
	set("CLICKHOUSE_PASSWORD", env["CLICKHOUSE_TEST_PASSWORD"])
	set("CLICKHOUSE_MIGRATOR_USER", firstNonEmpty(os.Getenv("CLICKHOUSE_TEST_MIGRATOR_USER"), env["CLICKHOUSE_TEST_USER"]))
	set("CLICKHOUSE_MIGRATOR_PASSWORD", firstNonEmpty(os.Getenv("CLICKHOUSE_TEST_MIGRATOR_PASSWORD"), env["CLICKHOUSE_TEST_PASSWORD"]))
	set("S3_ENDPOINT", env["S3_TEST_ENDPOINT"])
	set("S3_ACCESS_KEY", env["S3_TEST_ACCESS_KEY"])
	set("S3_SECRET_KEY", env["S3_TEST_SECRET_KEY"])
	set("S3_BUCKET_RAW", te.bucketRaw)
	set("S3_BUCKET_PARQUET", te.bucketPar)
	set("S3_BUCKET_QUARANTINE", te.bucketQuar)
	set("INTERNAL_SERVICE_TOKEN", te.token)
	set("MARKET_TEMP_DIR", te.tempDir) // не используем общий %TEMP% (ACL песочницы)
	set("MARKET_IMPORT_WORKERS", "2")  // проверяем конкурентную обработку и аренду
	// Небольшой chunk, чтобы большая партия делилась на несколько chunk'ов
	// (проверка checkpoint/resume), но без тысяч объектов в S3.
	set("MARKET_CHUNK_TARGET_BYTES", "262144")
	set("MARKET_CH_INSERT_BATCH_ROWS", "500")
	set("MARKET_SEARCH_CANDIDATES", "500")
	set("MARKET_LEASE_TTL", "60s")
	set("MARKET_CONSUMER_ENABLED", "false")
	set("MARKET_GEO_SEED", "true")
	return out
}

func buildAndMigrate(t *testing.T, repoRoot, binPath string, serviceEnv []string, te *testEnv) {
	t.Helper()
	build := exec.Command("go", "build", "-o", binPath, "./services/market/cmd/market")
	build.Dir = repoRoot
	build.Env = append([]string{}, os.Environ()...)
	var out bytes.Buffer
	build.Stdout = &out
	build.Stderr = &out
	if err := build.Run(); err != nil {
		t.Fatalf("build market: %v\n%s", err, out.String())
	}
	migrate := exec.Command(binPath, "migrate")
	migrate.Dir = repoRoot
	migrate.Env = serviceEnv
	var mout bytes.Buffer
	migrate.Stdout = &mout
	migrate.Stderr = &mout
	if err := migrate.Run(); err != nil {
		t.Fatalf("market migrate: %v\n%s", err, tail(mout.String(), 4000))
	}
}

func waitReady(t *testing.T, baseURL string, timeout time.Duration, logs *bytes.Buffer) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		resp, err := http.Get(baseURL + "/readyz")
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
			if resp.StatusCode == http.StatusServiceUnavailable {
				time.Sleep(300 * time.Millisecond)
				continue
			}
			_ = body
		}
		time.Sleep(300 * time.Millisecond)
	}
	t.Fatalf("service is not ready in %s; logs:\n%s", timeout, tail(logs.String(), 8000))
}

func openClickHouse(t *testing.T, serviceEnv []string) clickhouse.Conn {
	t.Helper()
	get := func(key string) string {
		prefix := key + "="
		for i := len(serviceEnv) - 1; i >= 0; i-- {
			if strings.HasPrefix(serviceEnv[i], prefix) {
				return strings.TrimPrefix(serviceEnv[i], prefix)
			}
		}
		return ""
	}
	conn, err := clickhouse.Open(&clickhouse.Options{
		Addr: []string{get("CLICKHOUSE_ADDR")},
		Auth: clickhouse.Auth{
			Database: get("CLICKHOUSE_DB"),
			Username: get("CLICKHOUSE_USER"),
			Password: get("CLICKHOUSE_PASSWORD"),
		},
		DialTimeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("clickhouse open: %v", err)
	}
	if err := conn.Ping(context.Background()); err != nil {
		t.Fatalf("clickhouse ping: %v", err)
	}
	return conn
}

func openPostgres(t *testing.T, serviceEnv []string) *pgx.Conn {
	t.Helper()
	dsn := ""
	for i := len(serviceEnv) - 1; i >= 0; i-- {
		if strings.HasPrefix(serviceEnv[i], "DB_URL=") {
			dsn = strings.TrimPrefix(serviceEnv[i], "DB_URL=")
			break
		}
	}
	if dsn == "" {
		t.Fatal("DB_URL not found in service env")
	}
	conn, err := pgx.Connect(context.Background(), dsn)
	if err != nil {
		t.Fatalf("postgres connect: %v", err)
	}
	return conn
}

// batchView — минимальное представление партии для проверок.
type batchView struct {
	ID            string  `json:"id"`
	Status        string  `json:"status"`
	RowsRead      int64   `json:"rows_read"`
	RowsAccepted  int64   `json:"rows_accepted"`
	RowsRejected  int64   `json:"rows_rejected"`
	RowsDuplicate int64   `json:"rows_duplicate"`
	DryRun        bool    `json:"dry_run"`
	WatermarkAt   *string `json:"watermark_at"`
	ErrorCode     string  `json:"error_code"`
}

func (te *testEnv) headers(tenant uuid.UUID) map[string]string {
	return map[string]string{
		"Authorization":    "Bearer " + te.token,
		"X-Tenant-Id":      tenant.String(),
		"X-Actor-Id":       uuid.NewString(),
		"X-Roles":          "org_admin,appraiser",
		"X-Permissions":    "market.read,market.import,platform.admin",
		"X-Caller-Service": "core",
		"X-Request-Id":     uuid.NewString(),
	}
}

func (te *testEnv) doJSON(t *testing.T, tenant uuid.UUID, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, te.baseURL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range te.headers(tenant) {
		req.Header.Set(k, v)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	var out map[string]any
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("%s %s: invalid JSON response (%d): %s", method, path, resp.StatusCode, raw)
		}
	}
	return resp.StatusCode, out
}

func (te *testEnv) postJSON(t *testing.T, tenant uuid.UUID, path string, body any) map[string]any {
	t.Helper()
	status, out := te.doJSON(t, tenant, http.MethodPost, path, body)
	if status/100 != 2 {
		t.Fatalf("POST %s returned %d: %v", path, status, out)
	}
	return out
}

func (te *testEnv) getJSON(t *testing.T, tenant uuid.UUID, method, path string, body any) map[string]any {
	t.Helper()
	status, out := te.doJSON(t, tenant, method, path, body)
	if status/100 != 2 {
		t.Fatalf("%s %s returned %d: %v", method, path, status, out)
	}
	return out
}

func (te *testEnv) importFile(t *testing.T, source, fixtureName string, extra map[string]string) batchView {
	t.Helper()
	return te.importFileAtPathWithExtra(t, source, filepath.Join(te.fixtureDir, fixtureName), extra)
}

func (te *testEnv) importFileAtPath(t *testing.T, source, path string) batchView {
	t.Helper()
	return te.importFileAtPathWithExtra(t, source, path, nil)
}

func (te *testEnv) importFileAtPathWithExtra(t *testing.T, source, path string, extra map[string]string) batchView {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer f.Close()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fields := map[string]string{
		"source_code": source,
		"domain":      "real_estate",
		"scope":       "tenant",
	}
	for k, v := range extra {
		fields[k] = v
	}
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	part, err := mw.CreateFormFile("file", filepath.Base(path))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(part, f); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, te.baseURL+"/internal/v1/imports", &buf)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range te.headers(te.tenantA) {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Idempotency-Key", uuid.NewString())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("import request: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		t.Fatalf("import returned %d: %s", resp.StatusCode, raw)
	}
	var bv batchView
	if err := json.Unmarshal(raw, &bv); err != nil {
		t.Fatalf("import response is not a batch: %v: %s", err, raw)
	}
	if bv.ID == "" {
		t.Fatalf("import response has no id: %s", raw)
	}
	return bv
}

func (te *testEnv) getBatch(t *testing.T, tenant uuid.UUID, id string) batchView {
	t.Helper()
	out := te.getJSON(t, tenant, http.MethodGet, "/internal/v1/imports/"+id, nil)
	raw, _ := json.Marshal(out)
	var bv batchView
	if err := json.Unmarshal(raw, &bv); err != nil {
		t.Fatalf("batch decode: %v", err)
	}
	return bv
}

func waitBatchStatus(t *testing.T, te *testEnv, tenant uuid.UUID, id, want string, timeout time.Duration) batchView {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last batchView
	for time.Now().Before(deadline) {
		last = te.getBatch(t, tenant, id)
		if last.Status == want {
			return last
		}
		if last.Status == "failed" {
			t.Fatalf("batch %s failed: %s (%s)", id, last.ErrorCode, last.Status)
		}
		time.Sleep(300 * time.Millisecond)
	}
	raw, _ := json.Marshal(last)
	t.Fatalf("batch %s did not reach %s in %s: %s", id, want, timeout, raw)
	return last
}

// writeBigCSV создаёт большой CSV (валидный, utf-8, разделитель ;) для проверки
// cancel/resume на нескольких chunk'ах.
func writeBigCSV(t *testing.T, path string, rows int) {
	t.Helper()
	writeBigCSVTagged(t, path, rows, "")
}

// writeBigCSVTagged создаёт файл с уникальным префиксом external_id: два файла
// одного размера должны иметь разные checksum (иначе это одна и та же партия).
func writeBigCSVTagged(t *testing.T, path string, rows int, tag string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w := bufio.NewWriterSize(f, 1<<20)
	defer w.Flush()
	headers := []string{"external_id", "observed_at", "price", "area", "property_type",
		"deal_type", "price_kind", "city", "region_code", "lat", "lon"}
	if _, err := w.WriteString(strings.Join(headers, ";") + "\n"); err != nil {
		t.Fatal(err)
	}
	rnd := rand.New(rand.NewSource(20240101))
	for i := 0; i < rows; i++ {
		lat := 55.75 + (rnd.Float64()-0.5)*0.05
		lon := 37.62 + (rnd.Float64()-0.5)*0.05
		line := fmt.Sprintf("%sBIG-%08d;2024-%02d-%02d 12:00:00;%d;%d;apartment;sale;offer;Синтетический город 1;SYN-01;%.6f;%.6f\n",
			tag, i, 1+rnd.Intn(12), 1+rnd.Intn(28), 5_000_000+rnd.Intn(20_000_000), 30+rnd.Intn(100), lat, lon)
		if _, err := w.WriteString(line); err != nil {
			t.Fatal(err)
		}
	}
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

// toInt64 приводит число из JSON-ответа к int64.
func toInt64(v any) int64 {
	switch value := v.(type) {
	case float64:
		return int64(value)
	case int64:
		return value
	case int:
		return int64(value)
	case json.Number:
		n, _ := value.Int64()
		return n
	}
	return 0
}
