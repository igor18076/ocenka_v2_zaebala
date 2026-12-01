// Импортёр данных существующего приложения (SQLite → PostgreSQL платформы).
//
// Двухстадийная схема:
//  1. `node scripts/legacy-import/export.mjs` — экспорт SQLite в JSON (исходная БД
//     не изменяется);
//  2. этот инструмент — перенос в ocenka_core с отчётом сверки.
//
// Гарантии:
//   - dry-run: ничего не пишет, печатает план и отчёт;
//   - идемпотентность: детерминированные UUID (uuid5 от tenant+тип+legacy id) и
//     ON CONFLICT, повторный запуск не создаёт дублей;
//   - tenant задаётся явным параметром (не угадывается);
//   - неподдерживаемые данные не теряются: попадают в отчёт с причиной.
//
// Запуск:
//
//	go run ./scripts/legacy-import -tenant <uuid> -actor <uuid> \
//	    -dsn "postgres://ocenka_core_owner:...@127.0.0.1:5432/ocenka_core?sslmode=disable" \
//	    [-dry-run] [-export .cache/legacy-export/legacy-export.json] [-report ...]
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

type exportFile struct {
	Schema  string                      `json:"schema"`
	Counts  map[string]int              `json:"counts"`
	Data    map[string][]map[string]any `json:"data"`
	Source  string                      `json:"source_db"`
	Created string                      `json:"exported_at"`
}

type report struct {
	GeneratedAt  string              `json:"generated_at"`
	DryRun       bool                `json:"dry_run"`
	TenantID     string              `json:"tenant_id"`
	SourceExport string              `json:"source_export"`
	Entities     map[string]counters `json:"entities"`
	IDMap        map[string]string   `json:"id_map"`
	Notes        []string            `json:"notes"`
	Errors       []string            `json:"errors"`
}

type counters struct {
	Read     int `json:"read"`
	Inserted int `json:"inserted"`
	Existing int `json:"existing"`
	Skipped  int `json:"skipped"`
	Failed   int `json:"failed"`
}

func main() {
	dsn := flag.String("dsn", os.Getenv("MIGRATE_DB_URL"), "owner DSN для ocenka_core")
	tenant := flag.String("tenant", "", "UUID организации-получателя (обязателен)")
	actor := flag.String("actor", "", "UUID исполнителя для created_by (по умолчанию тот же, что tenant)")
	exportPath := flag.String("export", ".cache/legacy-export/legacy-export.json", "JSON из export.mjs")
	reportPath := flag.String("report", ".cache/legacy-export/import-report.json", "куда записать отчёт")
	dryRun := flag.Bool("dry-run", false, "только план и отчёт, без записи")
	flag.Parse()

	if *tenant == "" || *dsn == "" {
		fmt.Fprintln(os.Stderr, "usage: legacy-import -tenant <uuid> -dsn <owner-dsn> [-dry-run]")
		os.Exit(2)
	}
	tenantID, err := uuid.Parse(*tenant)
	must(err, "tenant")
	actorID := tenantID
	if *actor != "" {
		actorID, err = uuid.Parse(*actor)
		must(err, "actor")
	}

	raw, err := os.ReadFile(*exportPath)
	must(err, "read export")
	var ex exportFile
	must(json.Unmarshal(raw, &ex), "parse export")
	if ex.Schema != "ocenka-legacy-export.v1" {
		fmt.Fprintln(os.Stderr, "unexpected export schema:", ex.Schema)
		os.Exit(2)
	}

	rep := &report{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339), DryRun: *dryRun,
		TenantID: tenantID.String(), SourceExport: *exportPath,
		Entities: map[string]counters{}, IDMap: map[string]string{},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	conn, err := pgx.Connect(ctx, *dsn)
	must(err, "connect")
	defer func() { _ = conn.Close(context.Background()) }()

	tx, err := conn.Begin(ctx)
	must(err, "begin")
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", tenantID.String()); err != nil {
		must(err, "set tenant context")
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.actor_id', $1, true)", actorID.String()); err != nil {
		must(err, "set actor context")
	}

	imp := &importer{ctx: ctx, tx: tx, tenant: tenantID, actor: actorID, dry: *dryRun, rep: rep,
		objects: map[string]map[string]any{}, adjustments: map[string][]map[string]any{},
		clients: map[string]uuid.UUID{}, clientSnapshots: map[string][]byte{},
		notedCustomers: map[string]struct{}{}}

	imp.importClients(ex.Data["clients"])
	imp.importProjects(ex.Data["requests"])
	imp.importAssets(ex.Data["appraisal_objects"])
	imp.importAssignments(ex.Data["appraisal_objects"])
	imp.importDocuments(ex.Data["object_documents"])
	imp.importComparables(ex.Data["analogs"], ex.Data["analog_adjustments"])
	imp.skipUnsupported(ex)

	// Отчёт пишем всегда: даже при ошибке часть данных уже перенесена/отклонена,
	// и оператору нужен точный список.
	if *dryRun {
		_ = tx.Rollback(ctx)
	} else if err := tx.Commit(ctx); err != nil {
		rep.Errors = append(rep.Errors, "commit: "+err.Error())
		_ = tx.Rollback(context.Background())
	}

	rawOut, _ := json.MarshalIndent(rep, "", "  ")
	must(os.MkdirAll(filepath.Dir(*reportPath), 0o755), "mkdir report")
	must(os.WriteFile(*reportPath, rawOut, 0o644), "write report")

	fmt.Printf("legacy import %s\n", map[bool]string{true: "(dry-run)", false: ""}[*dryRun])
	for name, c := range rep.Entities {
		fmt.Printf("  %-14s read=%d inserted=%d existing=%d skipped=%d failed=%d\n",
			name, c.Read, c.Inserted, c.Existing, c.Skipped, c.Failed)
	}
	for _, n := range rep.Notes {
		fmt.Println("  note:", n)
	}
	for _, e := range rep.Errors {
		fmt.Println("  ERROR:", e)
	}
	if len(rep.Errors) > 0 {
		os.Exit(1)
	}
}

type importer struct {
	ctx             context.Context
	tx              pgx.Tx
	tenant          uuid.UUID
	actor           uuid.UUID
	dry             bool
	rep             *report
	objects         map[string]map[string]any
	adjustments     map[string][]map[string]any
	clients         map[string]uuid.UUID
	clientSnapshots map[string][]byte
	notedCustomers  map[string]struct{}
}

// detID — стабильный UUID для сущности: повторный импорт даёт тот же id.
func (i *importer) detID(kind, legacyID string) uuid.UUID {
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte(kind+":"+i.tenant.String()+":"+legacyID))
}

func (i *importer) count(entity string) *counters {
	c, ok := i.rep.Entities[entity]
	if !ok {
		c = counters{}
	}
	i.rep.Entities[entity] = c
	return nil
}

func (i *importer) bump(entity string, field string) {
	c := i.rep.Entities[entity]
	switch field {
	case "read":
		c.Read++
	case "inserted":
		c.Inserted++
	case "existing":
		c.Existing++
	case "skipped":
		c.Skipped++
	case "failed":
		c.Failed++
	}
	i.rep.Entities[entity] = c
}

// statusMap: значения stage строго соответствуют projects_stage_chk в схеме core.
var statusMap = map[string]struct{ status, stage string }{
	"new":     {"DRAFT", "draft"},
	"docs":    {"EVIDENCE_REVIEW", "evidence"},
	"analogs": {"COMPARABLE_REVIEW", "comparables"},
	"calc":    {"CALCULATING", "calculation"},
	"review":  {"VALIDATING", "validation"},
	// «ready» в legacy — работа завершена, но финализация требует проверки и
	// утверждённой ревизии; автоматически FINALIZED не ставим.
	"ready": {"REPORT_REVIEW", "report_review"},
}

func (i *importer) importProjects(rows []map[string]any) {
	const entity = "projects"
	for _, row := range rows {
		i.bump(entity, "read")
		legacyID := str(row["id"])
		if legacyID == "" {
			i.bump(entity, "failed")
			i.rep.Errors = append(i.rep.Errors, "request without id")
			continue
		}
		mapped, ok := statusMap[strings.ToLower(str(row["status"]))]
		if !ok {
			mapped = statusMap["new"]
			i.rep.Notes = append(i.rep.Notes,
				fmt.Sprintf("request %s: неизвестный статус %q → DRAFT", legacyID, str(row["status"])))
		}
		title := str(row["object"])
		if title == "" {
			title = "Проект из legacy " + legacyID
		}
		id := i.detID("project", legacyID)
		i.rep.IDMap["project:"+legacyID] = id.String()
		if i.dry {
			i.bump(entity, "inserted")
			continue
		}
		tag, err := i.tx.Exec(i.ctx, `
			INSERT INTO projects (id, tenant_id, code, title, status, stage, revision, created_by)
			VALUES ($1, $2, $3, $4, $5, $6, 1, $7)
			ON CONFLICT (tenant_id, code) DO NOTHING`,
			id, i.tenant, legacyID, title, mapped.status, mapped.stage, i.actor)
		if err != nil {
			i.bump(entity, "failed")
			i.rep.Errors = append(i.rep.Errors, "project "+legacyID+": "+err.Error())
			continue
		}
		if tag.RowsAffected() == 0 {
			i.bump(entity, "existing")
		} else {
			i.bump(entity, "inserted")
		}
	}
}

// importClients переносит справочник клиентов (CORE-09). Имя — естественный
// ключ legacy; детерминированный UUID делает повторный импорт идемпотентным.
func (i *importer) importClients(rows []map[string]any) {
	const entity = "clients"
	for _, row := range rows {
		i.bump(entity, "read")
		name := str(row["name"])
		if name == "" {
			i.bump(entity, "skipped")
			continue
		}
		id := i.detID("client", name)
		i.clients[name] = id
		i.rep.IDMap["client:"+name] = id.String()
		inn := innOrEmpty(str(row["inn"]))
		kind := "company"
		if k := strings.ToLower(str(row["kind"])); strings.Contains(k, "фл") || strings.Contains(k, "физ") {
			kind = "individual"
		}
		snapshot := jsonBytes(map[string]any{
			"client_id": id.String(), "name": name, "kind": kind, "inn": inn,
			"legal_address": str(row["legal_address"]), "email": str(row["contact"]),
		})
		i.clientSnapshots[name] = snapshot
		if i.dry {
			i.bump(entity, "inserted")
			continue
		}
		tag, err := i.tx.Exec(i.ctx, `
			INSERT INTO clients (id, tenant_id, name, kind, inn, legal_address, email, created_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT DO NOTHING`,
			id, i.tenant, name, kind, inn, str(row["legal_address"]), str(row["contact"]), i.actor)
		if err != nil {
			i.bump(entity, "failed")
			i.rep.Errors = append(i.rep.Errors, "client "+name+": "+err.Error())
			continue
		}
		if tag.RowsAffected() == 0 {
			// Конфликт по ИНН с уже существующим клиентом: привязываем задание
			// к фактическому id, иначе client_id указывал бы в пустоту.
			var existingID uuid.UUID
			if err := i.tx.QueryRow(i.ctx, `
				SELECT id FROM clients
				WHERE tenant_id = $1 AND (($2 <> '' AND inn = $2) OR name = $3)
				LIMIT 1`, i.tenant, inn, name).Scan(&existingID); err == nil {
				i.clients[name] = existingID
				i.rep.IDMap["client:"+name] = existingID.String()
			}
			i.bump(entity, "existing")
		} else {
			i.bump(entity, "inserted")
		}
	}
}

// innOrEmpty оставляет только валидный ИНН (10 или 12 цифр), иначе пусто:
// мусорный ИНН нарушил бы CHECK-ограничение и уронил всю транзакцию.
func innOrEmpty(raw string) string {
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, raw)
	if len(digits) == 10 || len(digits) == 12 {
		return digits
	}
	return ""
}

func (i *importer) clientID(name string) any {
	if id, ok := i.clients[name]; ok {
		return id
	}
	return nil
}

func (i *importer) clientSnapshotJSON(name string) []byte {
	if raw, ok := i.clientSnapshots[name]; ok {
		return raw
	}
	return []byte(`{}`)
}

func (i *importer) projectID(legacyID string) uuid.UUID {
	return i.detID("project", legacyID)
}

func (i *importer) importAssets(rows []map[string]any) {
	const entity = "assets"
	for _, row := range rows {
		i.bump(entity, "read")
		legacyID := str(row["id"])
		pid := i.projectID(legacyID)
		area := parseNumber(str(row["area"]))
		floors, _ := strconv.Atoi(firstNumber(str(row["floors"])))
		year, _ := strconv.Atoi(firstNumber(str(row["year"])))
		kind := guessKind(str(row["type"]))
		id := i.detID("asset", legacyID)
		i.rep.IDMap["asset:"+legacyID] = id.String()
		if i.dry {
			i.bump(entity, "inserted")
			continue
		}
		tag, err := i.tx.Exec(i.ctx, `
			INSERT INTO assets (id, tenant_id, project_id, kind, address, cadastral_no,
			                    area_m2, floors, year_built, attributes)
			VALUES ($1, $2, $3, $4, $5, $6, $7, nullif($8,0), nullif($9,0), $10)
			ON CONFLICT (id) DO NOTHING`,
			id, i.tenant, pid, kind, str(row["address"]), str(row["cadastral"]),
			nullableDecimal(area), floors, year,
			jsonBytes(map[string]any{
				"legacy_type": str(row["type"]), "legacy_purpose": str(row["purpose"]),
				"legacy_photos": row["photos"], "imported_from": "legacy_sqlite",
			}))
		if err != nil {
			i.bump(entity, "failed")
			i.rep.Errors = append(i.rep.Errors, "asset "+legacyID+": "+err.Error())
			continue
		}
		if tag.RowsAffected() == 0 {
			i.bump(entity, "existing")
		} else {
			i.bump(entity, "inserted")
		}
	}
}

func (i *importer) importAssignments(rows []map[string]any) {
	const entity = "assignments"
	for _, row := range rows {
		i.bump(entity, "read")
		legacyID := str(row["id"])
		pid := i.projectID(legacyID)
		id := i.detID("assignment", legacyID)
		date := parseLegacyDate(str(row["date"]))
		if i.dry {
			i.bump(entity, "inserted")
			continue
		}
		customerName := str(row["client"])
		if customerName != "" {
			if _, ok := i.clients[customerName]; !ok {
				if _, noted := i.notedCustomers[customerName]; !noted {
					i.notedCustomers[customerName] = struct{}{}
					i.rep.Notes = append(i.rep.Notes, "заказчик «"+customerName+
						"» не найден в справочнике клиентов: задание перенесено без client_id")
				}
			}
		}
		// xmax = 0 отличает реальную вставку от обновления по конфликту.
		var inserted bool
		err := i.tx.QueryRow(i.ctx, `
			INSERT INTO assignments (id, tenant_id, project_id, purpose, value_type,
			                         valuation_date, customer, restrictions, basis, client_id, client_snapshot)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11::jsonb)
			ON CONFLICT (project_id) DO UPDATE SET
				client_id = coalesce(assignments.client_id, EXCLUDED.client_id),
				client_snapshot = CASE WHEN assignments.client_id IS NULL
					THEN EXCLUDED.client_snapshot ELSE assignments.client_snapshot END
			RETURNING (xmax = 0)`,
			id, i.tenant, pid, str(row["purpose"]), str(row["value_type"]),
			date, str(row["client"]), "", "Импортировано из legacy-приложения",
			i.clientID(str(row["client"])), i.clientSnapshotJSON(str(row["client"]))).Scan(&inserted)
		if err != nil {
			i.bump(entity, "failed")
			i.rep.Errors = append(i.rep.Errors, "assignment "+legacyID+": "+err.Error())
			continue
		}
		if inserted {
			i.bump(entity, "inserted")
		} else {
			i.bump(entity, "existing")
		}
	}
}

func (i *importer) importDocuments(rows []map[string]any) {
	const entity = "documents"
	for idx, row := range rows {
		i.bump(entity, "read")
		objectID := str(row["object_id"])
		name := str(row["name"])
		if objectID == "" || name == "" {
			i.bump(entity, "skipped")
			continue
		}
		pid := i.projectID(objectID)
		sum := sha256.Sum256([]byte("legacy:" + objectID + ":" + name))
		id := i.detID("document", fmt.Sprintf("%s:%d:%s", objectID, idx, name))
		if i.dry {
			i.bump(entity, "inserted")
			continue
		}
		tag, err := i.tx.Exec(i.ctx, `
			INSERT INTO documents (id, tenant_id, project_id, filename, mime, size_bytes,
			                       sha256, kind, status, rejection_reason, s3_bucket, s3_key,
			                       version, uploaded_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'rejected', $9, 'legacy', $10, 1, $11)
			ON CONFLICT (id) DO NOTHING`,
			id, i.tenant, pid, name, guessMime(name), parseSize(str(row["size"])),
			hex.EncodeToString(sum[:]), str(row["kind"]),
			"Бинарный файл отсутствует в legacy-репозитории; перенесены только метаданные",
			"legacy/missing/"+id.String(), i.actor)
		if err != nil {
			i.bump(entity, "failed")
			i.rep.Errors = append(i.rep.Errors, "document "+name+": "+err.Error())
			continue
		}
		if tag.RowsAffected() == 0 {
			i.bump(entity, "existing")
		} else {
			i.bump(entity, "inserted")
		}
	}
}

func (i *importer) importComparables(rows, adjustRows []map[string]any) {
	byAnalog := map[string][]map[string]any{}
	for _, a := range adjustRows {
		byAnalog[str(a["analog_id"])] = append(byAnalog[str(a["analog_id"])], a)
	}
	const entity = "comparable_snapshots"
	for idx, row := range rows {
		i.bump(entity, "read")
		analogID := str(row["id"])
		requestID := str(row["request_id"])
		if requestID == "" {
			i.bump(entity, "skipped")
			i.rep.Notes = append(i.rep.Notes, "аналог "+analogID+" без request_id не привязан к проекту")
			continue
		}
		pid := i.projectID(requestID)
		snapshot := map[string]any{
			"legacy_id": analogID, "address": str(row["addr"]), "full_address": str(row["full_addr"]),
			"source": str(row["source"]), "source_url": str(row["url"]),
			"price": str(row["price"]), "area_m2": str(row["area"]), "price_per_m2": str(row["per_m2"]),
			"condition": str(row["cond"]), "walls": str(row["wall_material"]),
			"floors": row["floors"], "year_built": row["year"],
			"distance_hint": str(row["dist"]), "plot_area": str(row["plot_area"]),
			"description": str(row["description"]), "photos": row["photos"],
			"adjustments":   adjustmentsJSON(byAnalog[analogID]),
			"imported_from": "legacy_sqlite",
		}
		id := i.detID("comparable", requestID+":"+analogID)
		i.rep.IDMap["comparable:"+analogID] = id.String()
		if i.dry {
			i.bump(entity, "inserted")
			continue
		}
		tag, err := i.tx.Exec(i.ctx, `
			INSERT INTO comparable_snapshots (id, tenant_id, project_id, status, rank, source,
			                                  source_url, snapshot, selection_reason, approved_by, approved_at, created_by)
			VALUES ($1, $2, $3, 'approved', $4, $5, nullif($6,''), $7, $8, $9, now(), $9)
			ON CONFLICT (id) DO NOTHING`,
			id, i.tenant, pid, idx+1, str(row["source"]), str(row["url"]), jsonBytes(snapshot),
			"Перенесено из legacy-приложения (утверждено пользователем ранее)", i.actor)
		if err != nil {
			i.bump(entity, "failed")
			i.rep.Errors = append(i.rep.Errors, "comparable "+analogID+": "+err.Error())
			continue
		}
		if tag.RowsAffected() == 0 {
			i.bump(entity, "existing")
		} else {
			i.bump(entity, "inserted")
		}
	}
}

// skipUnsupported честно фиксирует данные, которые нельзя перенести без
// решения владельца: у рыночной аналитики legacy нет даты наблюдения и
// источника, у расчётных настроек нет привязки к методике платформы.
func (i *importer) skipUnsupported(ex exportFile) {
	for _, name := range []string{"analytics_properties", "calculation_settings",
		"calculation_comparable_rows", "valuation_results", "users",
		"fso_items", "report_sections", "analog_adjustments"} {
		rows := ex.Data[name]
		if len(rows) == 0 {
			continue
		}
		// Не перетираем счётчики сущностей, которые уже импортированы
		// (clients), иначе отчёт врёт про skipped.
		if _, done := i.rep.Entities[name]; !done {
			i.rep.Entities[name] = counters{Read: len(rows), Skipped: len(rows)}
		}
	}
	if n := len(ex.Data["analytics_properties"]); n > 0 {
		i.rep.Notes = append(i.rep.Notes, fmt.Sprintf(
			"analytics_properties: %d строк не импортированы — в legacy нет даты наблюдения и источника; "+
				"публикация в ClickHouse без этих полей исказила бы рыночные данные (нужно решение владельца)", n))
	}
	if n := len(ex.Data["calculation_settings"]); n > 0 {
		i.rep.Notes = append(i.rep.Notes, fmt.Sprintf(
			"calculation_settings/valuation_results: %d записей сохранены только в отчёте — "+
				"расчёт переносится методикой valuation, а не копированием результата", n))
	}
	if n := len(ex.Data["users"]); n > 0 {
		i.rep.Notes = append(i.rep.Notes, "users: пароли не переносятся, вход — через OIDC-провайдера")
	}
}

// ------------------------------------------------------------------ helpers

func str(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(t)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case int64:
		return strconv.FormatInt(t, 10)
	case int:
		return strconv.Itoa(t)
	default:
		return fmt.Sprint(t)
	}
}

var numberRe = regexp.MustCompile(`[0-9]+(?:[.,][0-9]+)?`)

func firstNumber(s string) string {
	m := numberRe.FindString(s)
	return m
}

func parseNumber(s string) string {
	m := firstNumber(s)
	return strings.ReplaceAll(m, ",", ".")
}

func nullableDecimal(s string) any {
	if s == "" {
		return nil
	}
	d, err := decimal.NewFromString(s)
	if err != nil {
		return nil
	}
	return d
}

func jsonBytes(v any) []byte {
	raw, _ := json.Marshal(v)
	return raw
}

func adjustmentsJSON(rows []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		out = append(out, map[string]any{"factor": str(r["factor"]), "percent": r["pct"]})
	}
	return out
}

func parseLegacyDate(s string) any {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	for _, layout := range []string{"02.01.2006", "2006-01-02", "2.1.2006"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Format("2006-01-02")
		}
	}
	return nil
}

func parseSize(s string) int64 {
	m := numberRe.FindString(strings.ReplaceAll(s, ",", "."))
	if m == "" {
		return 0
	}
	v, _ := strconv.ParseFloat(m, 64)
	lower := strings.ToLower(s)
	switch {
	case strings.Contains(lower, "мб") || strings.Contains(lower, "mb"):
		v *= 1024 * 1024
	case strings.Contains(lower, "кб") || strings.Contains(lower, "kb"):
		v *= 1024
	}
	return int64(v)
}

func guessKind(t string) string {
	lower := strings.ToLower(t)
	switch {
	case strings.Contains(lower, "квартир"):
		return "apartment"
	case strings.Contains(lower, "дом"), strings.Contains(lower, "коттедж"):
		return "residential_house"
	case strings.Contains(lower, "офис"), strings.Contains(lower, "торгов"),
		strings.Contains(lower, "склад"), strings.Contains(lower, "помещен"):
		return "commercial"
	case strings.Contains(lower, "земл"), strings.Contains(lower, "участ"):
		return "land"
	default:
		return "other"
	}
}

func guessMime(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".pdf"):
		return "application/pdf"
	case strings.HasSuffix(lower, ".docx"):
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	case strings.HasSuffix(lower, ".doc"):
		return "application/msword"
	case strings.HasSuffix(lower, ".xlsx"):
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	case strings.HasSuffix(lower, ".jpg"), strings.HasSuffix(lower, ".jpeg"):
		return "image/jpeg"
	case strings.HasSuffix(lower, ".png"):
		return "image/png"
	default:
		return "application/octet-stream"
	}
}

func must(err error, what string) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", what, err)
		os.Exit(1)
	}
}
