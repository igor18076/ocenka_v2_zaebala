//go:build integration

// Интеграционные тесты Core Service против реального PostgreSQL.
//
// Запуск:
//
//	$env:CORE_TEST_DSN = "postgres://ocenka_core_owner:...@127.0.0.1:5432/ocenka_core_test?sslmode=disable"
//	go test -tags=integration ./tests/integration/...
//
// DSN должен указывать на отдельную (одноразовую) БД: тест применяет миграции
// и очищает таблицы. Без CORE_TEST_DSN тесты пропускаются (не считаются
// пройденными).
package integration_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"ocenka/libs/go/evt"
	"ocenka/libs/go/pgdb"
	"ocenka/services/core/testsupport"
)

func newHarness(t *testing.T) (*testsupport.Harness, context.Context) {
	t.Helper()
	dsn := os.Getenv("CORE_TEST_DSN")
	if dsn == "" {
		t.Skip("CORE_TEST_DSN не задан: интеграционный тест не выполнялся")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	h, err := testsupport.NewHarness(ctx, dsn)
	if err != nil {
		t.Fatalf("harness: %v", err)
	}
	t.Cleanup(h.Close)
	return h, ctx
}

func decodeMap(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("ответ не является JSON: %s", string(raw))
	}
	return out
}

func problemCode(t *testing.T, raw []byte) string {
	t.Helper()
	var problem struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(raw, &problem); err != nil {
		t.Fatalf("ответ не является Problem Details: %s", string(raw))
	}
	return problem.Code
}

func createProject(t *testing.T, ctx context.Context, h *testsupport.Harness, token, title string) (uuid.UUID, int) {
	t.Helper()
	resp, err := h.Do(ctx, token, "POST", "/api/v1/projects",
		[]byte(fmt.Sprintf(`{"title":%q}`, title)),
		map[string]string{"X-Idempotency-Key": "project-" + uuid.NewString()})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	if resp.Status != 201 {
		t.Fatalf("create project: ожидался 201, получен %d: %s", resp.Status, resp.String())
	}
	body := decodeMap(t, resp.Body)
	id, err := uuid.Parse(body["id"].(string))
	if err != nil {
		t.Fatalf("id проекта не UUID: %v", err)
	}
	return id, int(body["revision"].(float64))
}

func countRows(t *testing.T, ctx context.Context, h *testsupport.Harness, tenant uuid.UUID,
	query string, args ...any) int {
	t.Helper()
	var count int
	err := pgdb.Tenant(ctx, h.Pool, tenant.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, query, args...).Scan(&count)
	})
	if err != nil {
		t.Fatalf("count rows: %v", err)
	}
	return count
}

// TestProjectLifecycleAndRevisions покрывает AC05: создание, чтение, правка,
// конфликт ревизий (409/412) и повтор по X-Idempotency-Key.
func TestProjectLifecycleAndRevisions(t *testing.T) {
	h, ctx := newHarness(t)

	projectID, revision := createProject(t, ctx, h, testsupport.TokenA, "Оценка жилого дома")
	if revision != 1 {
		t.Fatalf("новая ревизия должна быть 1, получено %d", revision)
	}

	// Чтение.
	resp, err := h.Do(ctx, testsupport.TokenA, "GET", "/api/v1/projects/"+projectID.String(), nil, nil)
	if err != nil || resp.Status != 200 {
		t.Fatalf("get project: err=%v status=%d body=%s", err, resp.Status, resp.String())
	}
	body := decodeMap(t, resp.Body)
	if body["status"] != "DRAFT" || body["stage"] != "draft" {
		t.Fatalf("неожиданный статус проекта: %v / %v", body["status"], body["stage"])
	}

	// Правка с корректной ревизией → 200 и revision+1.
	resp, err = h.Do(ctx, testsupport.TokenA, "PATCH", "/api/v1/projects/"+projectID.String(),
		[]byte(`{"title":"Оценка жилого дома (ред. 2)","expected_revision":1}`), nil)
	if err != nil || resp.Status != 200 {
		t.Fatalf("patch: err=%v status=%d body=%s", err, resp.Status, resp.String())
	}
	if got := int(decodeMap(t, resp.Body)["revision"].(float64)); got != 2 {
		t.Fatalf("после правки ожидалась ревизия 2, получено %d", got)
	}

	// Повтор с устаревшей ревизией → 409 revision_conflict.
	resp, err = h.Do(ctx, testsupport.TokenA, "PATCH", "/api/v1/projects/"+projectID.String(),
		[]byte(`{"title":"Устаревшая правка","expected_revision":1}`), nil)
	if err != nil {
		t.Fatalf("patch conflict: %v", err)
	}
	if resp.Status != 409 {
		t.Fatalf("ожидался 409 при конфликте ревизий, получен %d: %s", resp.Status, resp.String())
	}
	if code := problemCode(t, resp.Body); code != "revision_conflict" {
		t.Fatalf("ожидался revision_conflict, получен %q", code)
	}

	// If-Match с устаревшей ревизией → 412 Precondition Failed.
	resp, err = h.Do(ctx, testsupport.TokenA, "PATCH", "/api/v1/projects/"+projectID.String(),
		[]byte(`{"title":"If-Match правка"}`), map[string]string{"If-Match": `"1"`})
	if err != nil {
		t.Fatalf("patch if-match: %v", err)
	}
	if resp.Status != 412 {
		t.Fatalf("ожидался 412 при несовпадении If-Match, получен %d: %s", resp.Status, resp.String())
	}

	// Revизия не потерялась: 2.
	resp, _ = h.Do(ctx, testsupport.TokenA, "GET", "/api/v1/projects/"+projectID.String(), nil, nil)
	if got := int(decodeMap(t, resp.Body)["revision"].(float64)); got != 2 {
		t.Fatalf("ревизия изменилась после неудачных правок: %d", got)
	}

	// Снимки ревизий: 1 (создание) и 2 (правка).
	if n := countRows(t, ctx, h, testsupport.TenantA,
		`SELECT count(*) FROM project_revisions WHERE project_id = $1`, projectID); n != 2 {
		t.Fatalf("ожидалось 2 снимка ревизий, получено %d", n)
	}

	// Идемпотентность: повтор с тем же ключом возвращает тот же ответ.
	key := "idem-" + uuid.NewString()
	first, _ := h.Do(ctx, testsupport.TokenA, "POST", "/api/v1/projects",
		[]byte(`{"title":"Идемпотентный проект"}`), map[string]string{"X-Idempotency-Key": key})
	second, _ := h.Do(ctx, testsupport.TokenA, "POST", "/api/v1/projects",
		[]byte(`{"title":"Идемпотентный проект"}`), map[string]string{"X-Idempotency-Key": key})
	if first.Status != 201 || second.Status != 201 {
		t.Fatalf("идемпотентный повтор: %d и %d", first.Status, second.Status)
	}
	if decodeMap(t, first.Body)["id"] != decodeMap(t, second.Body)["id"] {
		t.Fatal("повтор с тем же X-Idempotency-Key создал новый проект")
	}
	if second.Header.Get("Idempotent-Replayed") != "true" {
		t.Fatal("повтор должен помечаться заголовком Idempotent-Replayed")
	}
	if n := countRows(t, ctx, h, testsupport.TenantA,
		`SELECT count(*) FROM projects WHERE title = 'Идемпотентный проект'`); n != 1 {
		t.Fatalf("ожидался 1 проект, создано %d", n)
	}
}

// TestTenantIsolationIDOR покрывает AC03: чужой проект → 404 (не 403) и запись
// попытки в аудит; список проектов не пересекается между tenant-ами.
func TestTenantIsolationIDOR(t *testing.T) {
	h, ctx := newHarness(t)
	projectID, _ := createProject(t, ctx, h, testsupport.TokenA, "Проект организации A")

	// Чужой tenant читает проект → 404.
	resp, err := h.Do(ctx, testsupport.TokenB, "GET", "/api/v1/projects/"+projectID.String(), nil, nil)
	if err != nil {
		t.Fatalf("foreign get: %v", err)
	}
	if resp.Status != 404 {
		t.Fatalf("чужой проект должен давать 404, получен %d: %s", resp.Status, resp.String())
	}
	if code := problemCode(t, resp.Body); code != "project_not_found" {
		t.Fatalf("ожидался project_not_found, получен %q", code)
	}

	// Чужой tenant не видит проект в списке.
	resp, _ = h.Do(ctx, testsupport.TokenB, "GET", "/api/v1/projects", nil, nil)
	items, _ := decodeMap(t, resp.Body)["items"].([]any)
	if len(items) != 0 {
		t.Fatalf("tenant B видит чужие проекты: %d", len(items))
	}
	// Свой проект tenant A видит.
	resp, _ = h.Do(ctx, testsupport.TokenA, "GET", "/api/v1/projects", nil, nil)
	if items, _ := decodeMap(t, resp.Body)["items"].([]any); len(items) != 1 {
		t.Fatalf("tenant A должен видеть 1 проект, видит %d", len(items))
	}

	// Попытка фиксируется в аудите организации-инициатора: запись в аудит
	// чужой организации по IDOR позволила бы заливать её событиями извне.
	if n := countRows(t, ctx, h, testsupport.TenantB,
		`SELECT count(*) FROM audit_events WHERE action LIKE 'project.read%not_found'`); n < 1 {
		t.Fatal("попытка доступа к чужому проекту не записана в аудит инициатора")
	}
	// В организации-владельце проекта такая запись не появляется.
	if n := countRows(t, ctx, h, testsupport.TenantA,
		`SELECT count(*) FROM audit_events WHERE action LIKE 'project.read%not_found'`); n != 0 {
		t.Fatal("аудит инициатора не должен попадать в организацию-владельца")
	}

	// Чужое задание → 404.
	resp, _ = h.Do(ctx, testsupport.TokenB, "GET", "/api/v1/jobs/"+uuid.NewString(), nil, nil)
	if resp.Status != 404 {
		t.Fatalf("чужое/несуществующее задание должно давать 404, получен %d", resp.Status)
	}
}

// TestDocumentUploadChecksumAndDedup покрывает AC06.
func TestDocumentUploadChecksumAndDedup(t *testing.T) {
	h, ctx := newHarness(t)
	projectID, _ := createProject(t, ctx, h, testsupport.TokenA, "Проект с документами")

	pdf := []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\ntrailer\n<<>>\n%%EOF\n")
	sum := sha256.Sum256(pdf)
	wantSHA := hex.EncodeToString(sum[:])

	path := "/api/v1/projects/" + projectID.String() + "/documents"
	resp, err := h.DoMultipart(ctx, testsupport.TokenA, path, "file", "отчёт.pdf", pdf,
		map[string]string{"kind": "report"})
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if resp.Status != 201 {
		t.Fatalf("upload: ожидался 201, получен %d: %s", resp.Status, resp.String())
	}
	doc := decodeMap(t, resp.Body)
	if doc["sha256"] != wantSHA {
		t.Fatalf("sha256 не совпадает: %v != %s", doc["sha256"], wantSHA)
	}
	if doc["status"] != "available" {
		t.Fatalf("после проверки статус должен быть available, получен %v", doc["status"])
	}
	if doc["mime"] != "application/pdf" {
		t.Fatalf("MIME должен определяться по магическим байтам, получен %v", doc["mime"])
	}
	documentID := doc["id"].(string)

	// Скачивание оригинала по правам.
	resp, err = h.GetContent(ctx, testsupport.TokenA, path+"/"+documentID+"/content")
	if err != nil || resp.Status != 200 {
		t.Fatalf("download: err=%v status=%d", err, resp.Status)
	}
	if string(resp.Body) != string(pdf) {
		t.Fatal("скачанный файл не совпадает с загруженным")
	}

	// Повторная загрузка того же файла (тот же kind) → 409.
	resp, _ = h.DoMultipart(ctx, testsupport.TokenA, path, "file", "копия.pdf", pdf,
		map[string]string{"kind": "report"})
	if resp.Status != 409 {
		t.Fatalf("дубликат документа должен давать 409, получен %d: %s", resp.Status, resp.String())
	}
	if code := problemCode(t, resp.Body); code != "document_duplicate" {
		t.Fatalf("ожидался document_duplicate, получен %q", code)
	}

	// Исполняемый файл отклоняется по магическим байтам, а не по расширению.
	resp, _ = h.DoMultipart(ctx, testsupport.TokenA, path, "file", "вирус.pdf",
		[]byte("MZ\x90\x00\x03\x00\x00\x00"), nil)
	if resp.Status != 415 {
		t.Fatalf("недопустимый тип должен давать 415, получен %d: %s", resp.Status, resp.String())
	}

	// Превышение размера → 413 (лимит в harness 1 МиБ).
	big := make([]byte, (1<<20)+1024)
	copy(big, "%PDF-1.7\n")
	resp, _ = h.DoMultipart(ctx, testsupport.TokenA, path, "file", "big.pdf", big, nil)
	if resp.Status != 413 {
		t.Fatalf("превышение размера должно давать 413, получен %d: %s", resp.Status, resp.String())
	}
	// Отклонённые загрузки не оставляют объектов в хранилище.
	if n := h.Blobs.Count(); n != 1 {
		t.Fatalf("в хранилище осталось %d объектов вместо 1", n)
	}

	// Чужой tenant не скачивает документ → 404.
	resp, _ = h.GetContent(ctx, testsupport.TokenB, path+"/"+documentID+"/content")
	if resp.Status != 404 {
		t.Fatalf("чужой документ должен давать 404, получен %d", resp.Status)
	}

	// Загрузка документа переводит проект в EVIDENCE_REVIEW и повышает ревизию.
	resp, _ = h.Do(ctx, testsupport.TokenA, "GET", "/api/v1/projects/"+projectID.String(), nil, nil)
	project := decodeMap(t, resp.Body)
	if project["status"] != "EVIDENCE_REVIEW" {
		t.Fatalf("после загрузки документа ожидался EVIDENCE_REVIEW, получен %v", project["status"])
	}
	if int(project["revision"].(float64)) < 2 {
		t.Fatalf("загрузка документа должна повышать ревизию, получено %v", project["revision"])
	}
}

// TestEvidenceConflictRequiresExpertDecision покрывает AC06/AC11: конфликт
// фактов не перезаписывается и требует решения эксперта.
func TestEvidenceConflictRequiresExpertDecision(t *testing.T) {
	h, ctx := newHarness(t)
	projectID, _ := createProject(t, ctx, h, testsupport.TokenA, "Проект с фактами")
	base := "/api/v1/projects/" + projectID.String()
	idem := map[string]string{"X-Idempotency-Key": "evidence-" + uuid.NewString()}

	first, err := h.Do(ctx, testsupport.TokenA, "POST", base+"/evidence",
		[]byte(`{"field_key":"object.area","label":"Площадь","value_type":"number","value_num":"214.6","unit":"м²"}`), idem)
	if err != nil || first.Status != 201 {
		t.Fatalf("first evidence: err=%v status=%d body=%s", err, first.Status, first.String())
	}
	firstID := decodeMap(t, first.Body)["id"].(string)

	// Другой ключ идемпотентности: это новый запрос с другим телом, повтор
	// старого ключа корректно отвергается сервисом.
	second, err := h.Do(ctx, testsupport.TokenA, "POST", base+"/evidence",
		[]byte(`{"field_key":"object.area","label":"Площадь","value_type":"number","value_num":"220.0","unit":"м²"}`),
		map[string]string{"X-Idempotency-Key": "evidence-" + uuid.NewString()})
	if err != nil || second.Status != 201 {
		t.Fatalf("second evidence: err=%v status=%d body=%s", err, second.Status, second.String())
	}
	secondBody := decodeMap(t, second.Body)
	if secondBody["review_status"] != "conflict" {
		t.Fatalf("второй факт должен попасть в конфликт, получен %v", secondBody["review_status"])
	}
	secondID := secondBody["id"].(string)

	// Конфликт зафиксирован.
	resp, _ := h.Do(ctx, testsupport.TokenA, "GET", base+"/evidence/conflicts", nil, nil)
	conflicts, _ := decodeMap(t, resp.Body)["items"].([]any)
	if len(conflicts) != 1 {
		t.Fatalf("ожидался 1 конфликт, получено %d", len(conflicts))
	}
	conflict := conflicts[0].(map[string]any)
	if conflict["resolution"] != "pending" {
		t.Fatalf("конфликт должен быть pending, получен %v", conflict["resolution"])
	}

	// Оба факта не approved: расчёт/переход блокируются.
	resp, _ = h.Do(ctx, testsupport.TokenA, "GET", base+"/evidence?review_status=conflict", nil, nil)
	if items, _ := decodeMap(t, resp.Body)["items"].([]any); len(items) != 2 {
		t.Fatalf("в конфликте должны быть 2 факта, найдено %d", len(items))
	}

	// Утверждение первого факта разрешает конфликт: второй отклоняется.
	resp, err = h.Do(ctx, testsupport.TokenA, "PATCH", base+"/evidence/"+firstID,
		[]byte(`{"review_status":"approved","note":"Подтверждено выпиской ЕГРН"}`), nil)
	if err != nil || resp.Status != 200 {
		t.Fatalf("approve evidence: err=%v status=%d body=%s", err, resp.Status, resp.String())
	}

	// Второй факт отклонён и заменён.
	resp, _ = h.Do(ctx, testsupport.TokenA, "GET", base+"/evidence?review_status=rejected", nil, nil)
	items, _ := decodeMap(t, resp.Body)["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("второй факт должен быть отклонён, найдено %d", len(items))
	}
	if items[0].(map[string]any)["id"] != secondID {
		t.Fatal("отклонён не тот факт")
	}

	// Все факты рассмотрены → проект перешёл в COMPARABLE_REVIEW.
	resp, _ = h.Do(ctx, testsupport.TokenA, "GET", base, nil, nil)
	if status := decodeMap(t, resp.Body)["status"]; status != "COMPARABLE_REVIEW" {
		t.Fatalf("ожидался COMPARABLE_REVIEW, получен %v", status)
	}

	// Утверждённые факты нельзя изменить «молча»: снимок ревизии содержит решение.
	if n := countRows(t, ctx, h, testsupport.TenantA,
		`SELECT count(*) FROM evidence WHERE project_id = $1 AND review_status = 'approved'`, projectID); n != 1 {
		t.Fatalf("ожидался 1 утверждённый факт, найдено %d", n)
	}
	if n := countRows(t, ctx, h, testsupport.TenantA,
		`SELECT count(*) FROM evidence_conflicts WHERE project_id = $1 AND resolution = 'chosen'`, projectID); n != 1 {
		t.Fatalf("конфликт должен быть разрешён, найдено %d", n)
	}
}

// TestEventDeduplicationAndStaleRevision покрывает AC13/AC14: повтор сообщения
// не применяется дважды, результат устаревшей ревизии не применяется.
func TestEventDeduplicationAndStaleRevision(t *testing.T) {
	h, ctx := newHarness(t)
	projectID, revision := createProject(t, ctx, h, testsupport.TokenA, "Проект для событий")
	base := "/api/v1/projects/" + projectID.String()

	// Документ, чтобы было что извлекать.
	pdf := []byte("%PDF-1.7\nfact source\n%%EOF\n")
	resp, err := h.DoMultipart(ctx, testsupport.TokenA, base+"/documents", "file", "акт.pdf", pdf, nil)
	if err != nil || resp.Status != 201 {
		t.Fatalf("upload: err=%v status=%d body=%s", err, resp.Status, resp.String())
	}
	documentID := decodeMap(t, resp.Body)["id"].(string)

	// Задание на извлечение (input_revision = текущая ревизия проекта).
	resp, err = h.Do(ctx, testsupport.TokenA, "POST", base+"/documents/"+documentID+"/extract", nil,
		map[string]string{"X-Idempotency-Key": "extract-" + uuid.NewString()})
	if err != nil || resp.Status != 202 {
		t.Fatalf("extract: err=%v status=%d body=%s", err, resp.Status, resp.String())
	}
	jobID := decodeMap(t, resp.Body)["job_id"].(string)
	jobUUID := uuid.MustParse(jobID)

	var jobRevision int
	if err := pgdb.Tenant(ctx, h.Pool, testsupport.TenantA.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT input_revision FROM jobs WHERE id = $1`, jobUUID).Scan(&jobRevision)
	}); err != nil {
		t.Fatalf("read job: %v", err)
	}

	payload := map[string]any{
		"document_id": documentID,
		"status":      "extracted",
		"pages":       2,
		"engine":      "text_layer",
		"facts": []map[string]any{
			{"field_key": "object.area", "value_type": "number", "value_num": "214.6",
				"unit": "м²", "source_page": 1, "source_fragment": "Площадь 214,6 кв.м"},
			{"field_key": "object.year_built", "value_type": "number", "value_num": "1998",
				"source_page": 2},
		},
	}
	env, err := evt.New("document.extracted.v1", payload,
		evt.WithTenant(testsupport.TenantA), evt.WithActor(testsupport.UserA),
		evt.WithProject(projectID, int64(revision)), evt.WithJob(jobUUID))
	if err != nil {
		t.Fatalf("envelope: %v", err)
	}

	// Первое применение.
	if err := h.Store.ApplyDocumentExtracted(ctx, env); err != nil {
		t.Fatalf("apply #1: %v", err)
	}
	var afterFirst int
	afterFirst = countRows(t, ctx, h, testsupport.TenantA,
		`SELECT count(*) FROM evidence WHERE project_id = $1`, projectID)
	if afterFirst != 2 {
		t.Fatalf("после первого применения ожидалось 2 факта, получено %d", afterFirst)
	}

	// Повтор того же message_id — не применяется второй раз (inbox).
	if err := h.Store.ApplyDocumentExtracted(ctx, env); err != nil {
		t.Fatalf("apply #2 (duplicate): %v", err)
	}
	if got := countRows(t, ctx, h, testsupport.TenantA,
		`SELECT count(*) FROM evidence WHERE project_id = $1`, projectID); got != afterFirst {
		t.Fatalf("дубликат сообщения создал факты повторно: %d → %d", afterFirst, got)
	}
	if n := countRows(t, ctx, h, testsupport.TenantA,
		`SELECT count(*) FROM inbox WHERE message_id = $1`, env.MessageID); n != 1 {
		t.Fatalf("message_id должен быть в inbox один раз, найдено %d", n)
	}

	// Новое задание на извлечение, затем изменение проекта → результат устарел.
	resp, err = h.Do(ctx, testsupport.TokenA, "POST", base+"/documents/"+documentID+"/extract", nil,
		map[string]string{"X-Idempotency-Key": "extract2-" + uuid.NewString()})
	if err != nil || resp.Status != 202 {
		t.Fatalf("extract #2: err=%v status=%d body=%s", err, resp.Status, resp.String())
	}
	job2 := uuid.MustParse(decodeMap(t, resp.Body)["job_id"].(string))

	resp, err = h.Do(ctx, testsupport.TokenA, "GET", base, nil, nil)
	if err != nil {
		t.Fatalf("get project: %v", err)
	}
	currentRevision := int(decodeMap(t, resp.Body)["revision"].(float64))
	resp, err = h.Do(ctx, testsupport.TokenA, "PATCH", base,
		[]byte(fmt.Sprintf(`{"title":"Изменён после запуска задачи","expected_revision":%d}`, currentRevision)), nil)
	if err != nil || resp.Status != 200 {
		t.Fatalf("patch: err=%v status=%d body=%s", err, resp.Status, resp.String())
	}

	staleEnv, err := evt.New("document.extracted.v1", payload,
		evt.WithTenant(testsupport.TenantA), evt.WithActor(testsupport.UserA),
		evt.WithProject(projectID, int64(jobRevision)), evt.WithJob(job2))
	if err != nil {
		t.Fatalf("envelope stale: %v", err)
	}
	if err := h.Store.ApplyDocumentExtracted(ctx, staleEnv); err != nil {
		t.Fatalf("apply stale: %v", err)
	}
	if got := countRows(t, ctx, h, testsupport.TenantA,
		`SELECT count(*) FROM evidence WHERE project_id = $1`, projectID); got != afterFirst {
		t.Fatalf("устаревший результат применился: фактов %d вместо %d", got, afterFirst)
	}
	var jobStatus, errorCode string
	if err := pgdb.Tenant(ctx, h.Pool, testsupport.TenantA.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT status, coalesce(error_code, '') FROM jobs WHERE id = $1`, job2).
			Scan(&jobStatus, &errorCode)
	}); err != nil {
		t.Fatalf("read job2: %v", err)
	}
	if jobStatus != "failed" || errorCode != "stale_revision" {
		t.Fatalf("задание должно быть failed/stale_revision, получено %s/%s", jobStatus, errorCode)
	}
	// Факт применения устаревшего результата зафиксирован в аудите.
	if n := countRows(t, ctx, h, testsupport.TenantA,
		`SELECT count(*) FROM audit_events WHERE action LIKE '%stale_revision'`); n < 1 {
		t.Fatal("отказ от устаревшего результата не записан в аудит")
	}
}

// TestStateMachineBlocksFinalize проверяет, что финализация невозможна без
// пройденных этапов (диаграмма §7 и AC11).
func TestStateMachineBlocksFinalize(t *testing.T) {
	h, ctx := newHarness(t)
	projectID, _ := createProject(t, ctx, h, testsupport.TokenA, "Проект без этапов")
	base := "/api/v1/projects/" + projectID.String()

	resp, err := h.Do(ctx, testsupport.TokenA, "POST", base+"/reviews/finalize",
		[]byte(`{"expected_revision":1,"comment":"финализация"}`),
		map[string]string{"X-Idempotency-Key": "finalize-" + uuid.NewString()})
	if err != nil {
		t.Fatalf("finalize: %v", err)
	}
	if resp.Status != 409 {
		t.Fatalf("финализация в DRAFT должна блокироваться, получен %d: %s", resp.Status, resp.String())
	}
	if code := problemCode(t, resp.Body); code != "invalid_project_status" {
		t.Fatalf("ожидался invalid_project_status, получен %q", code)
	}

	// Расчёт без утверждённых фактов/аналогов тоже блокируется.
	resp, _ = h.Do(ctx, testsupport.TokenA, "POST", base+"/calculations",
		[]byte(`{"method_code":"comparative_market"}`),
		map[string]string{"X-Idempotency-Key": "calc-" + uuid.NewString()})
	if resp.Status != 409 {
		t.Fatalf("расчёт без входных данных должен блокироваться, получен %d: %s", resp.Status, resp.String())
	}
}

// TestFinalizeRequiresWarningAcknowledgement покрывает AC11: предупреждения
// проверки не блокируют финализацию сами по себе, но требуют явного решения.
// Сетап сделан прямыми вставками: цель теста — гейт финализации, а не повторный
// прогон всего конвейера (он покрыт E2E).
func TestFinalizeRequiresWarningAcknowledgement(t *testing.T) {
	h, ctx := newHarness(t)
	projectID, _ := createProject(t, ctx, h, testsupport.TokenA, "Проект с предупреждениями")
	base := "/api/v1/projects/" + projectID.String()

	calcID, draftID, validationID := uuid.New(), uuid.New(), uuid.New()
	findings := `{"findings":[{"code":"rule_missing_market_section","severity":"warning",` +
		`"message":"в отчёте нет раздела анализа рынка"}],"rules_version":"test-v1"}`
	err := pgdb.Tenant(ctx, h.Pool, testsupport.TenantA.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			UPDATE projects SET status = 'REPORT_REVIEW', stage = 'report_review' WHERE id = $1`,
			projectID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO calculations (id, tenant_id, project_id, revision, method_code, method_version,
			                          input_hash, request_input, result, status, created_by, approved_by, approved_at)
			VALUES ($1, $2, $3, 1, 'comparative_market', 1, repeat('a', 64), '{}'::jsonb,
			        '{"value":"25640792"}'::jsonb, 'approved', $4, $4, now())`,
			calcID, testsupport.TenantA, projectID, testsupport.UserA); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO drafts (id, tenant_id, project_id, revision, status, sections, template_code, created_by)
			VALUES ($1, $2, $3, 1, 'approved',
			        '[{"code":"summary","title":"Резюме","body":"текст"}]'::jsonb,
			        'valuation_report_v1', $4)`,
			draftID, testsupport.TenantA, projectID, testsupport.UserA); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO validations (id, tenant_id, project_id, revision, draft_id, calculation_id,
			                         status, protocol, rules_version, created_by)
			VALUES ($1, $2, $3, 1, $4, $5, 'warnings', $6::jsonb, 'test-v1', $7)`,
			validationID, testsupport.TenantA, projectID, draftID, calcID, findings, testsupport.UserA)
		return err
	})
	if err != nil {
		t.Fatalf("prepare warning state: %v", err)
	}

	// Без подтверждения предупреждения финализация отклоняется 422.
	resp, err := h.Do(ctx, testsupport.TokenA, "POST", base+"/reviews/finalize",
		[]byte(`{"expected_revision":1,"comment":"финализация"}`),
		map[string]string{"X-Idempotency-Key": "finalize-warn-" + uuid.NewString()})
	if err != nil {
		t.Fatalf("finalize без ack: %v", err)
	}
	if resp.Status != 422 {
		t.Fatalf("ожидался 422, получен %d: %s", resp.Status, resp.String())
	}
	if code := problemCode(t, resp.Body); code != "warnings_require_decision" {
		t.Fatalf("ожидался warnings_require_decision, получен %q", code)
	}
	if n := countRows(t, ctx, h, testsupport.TenantA,
		`SELECT count(*) FROM reviews WHERE project_id = $1`, projectID); n != 0 {
		t.Fatalf("при отказе не должно создаваться решение, найдено %d", n)
	}

	// С подтверждением — финализация принимается (202).
	resp, _ = h.Do(ctx, testsupport.TokenA, "POST", base+"/reviews/finalize",
		[]byte(`{"expected_revision":1,"comment":"предупреждение принято",`+
			`"acknowledged_findings":["rule_missing_market_section"]}`),
		map[string]string{"X-Idempotency-Key": "finalize-warn-" + uuid.NewString()})
	if err != nil {
		t.Fatalf("finalize с ack: %v", err)
	}
	if resp.Status != 202 {
		t.Fatalf("ожидался 202, получен %d: %s", resp.Status, resp.String())
	}
	if n := countRows(t, ctx, h, testsupport.TenantA,
		`SELECT count(*) FROM reviews WHERE project_id = $1 AND decision = 'approved'`, projectID); n != 1 {
		t.Fatalf("ожидалось одно утверждающее решение, найдено %d", n)
	}
}

// TestAuditAppendOnly проверяет запрет UPDATE/DELETE на уровне БД (AC15).
func TestAuditAppendOnly(t *testing.T) {
	h, ctx := newHarness(t)
	createProject(t, ctx, h, testsupport.TokenA, "Проект для аудита")

	err := pgdb.Tenant(ctx, h.Pool, testsupport.TenantA.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE audit_events SET action = 'tampered' WHERE action = 'project.created'`)
		return err
	})
	if err == nil {
		t.Fatal("UPDATE audit_events должен быть запрещён")
	}
	err = pgdb.Tenant(ctx, h.Pool, testsupport.TenantA.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM audit_events`)
		return err
	})
	if err == nil {
		t.Fatal("DELETE audit_events должен быть запрещён")
	}
	// Записи остались и содержат actor/tenant/время.
	var count int
	if err := pgdb.Tenant(ctx, h.Pool, testsupport.TenantA.String(), "", func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE action = 'project.created' AND actor_id IS NOT NULL`).Scan(&count)
	}); err != nil {
		t.Fatalf("read audit: %v", err)
	}
	if count != 1 {
		t.Fatalf("ожидалась 1 запись аудита, найдено %d", count)
	}
}
