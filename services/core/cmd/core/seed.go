package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"

	"ocenka/libs/go/obs"
	"ocenka/libs/go/pgdb"
	"ocenka/libs/go/s3x"
	"ocenka/services/core/internal/config"
	"ocenka/services/core/internal/domain"
	"ocenka/services/core/internal/storage"
	"ocenka/services/core/internal/store"
	"ocenka/services/core/migrations"
)

// Демо-данные core: проект «Демо: оценка жилого дома» с объектом, заданием,
// документом (если доступен S3) и фактами. Команда идемпотентна: повторный
// запуск не создаёт дубликатов.
const (
	demoProjectCode = "DEMO-0001"
	demoTitle       = "Демо: оценка жилого дома"
)

func runSeedDemo() int {
	cfg, err := config.LoadServe()
	if err != nil {
		fmt.Fprintln(os.Stderr, "core seed-demo: configuration error:", err)
		return 2
	}
	logger := obs.NewLogger("core", cfg.LogLevel)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	pool, err := pgdb.Open(ctx, cfg.DBURL, 5)
	if err != nil {
		logger.Error("db connect failed", "error", err)
		return 1
	}
	defer pool.Close()

	// Миграции выполняет владелец схемы (owner), данные пишет runtime-роль.
	migrateURL := cfg.MigrateDBURL
	if migrateURL == "" {
		migrateURL = os.Getenv("MIGRATE_DB_URL")
	}
	if migrateURL == "" {
		migrateURL = cfg.DBURL
	}
	if _, err := pgdb.Migrate(ctx, migrateURL, migrations.FS, ".", pgdb.LockKey("core")); err != nil {
		logger.Error("migrations failed", "error", err)
		return 1
	}

	tenantID := envUUID("CORE_SEED_TENANT_ID", "11111111-1111-4111-8111-111111111111")
	actorID := envUUID("CORE_SEED_USER_ID", "7f1b0d2c-1a1e-4b7e-9a2f-000000000001")
	if tenantID == uuid.Nil || actorID == uuid.Nil {
		fmt.Fprintln(os.Stderr, "core seed-demo: invalid CORE_SEED_TENANT_ID/CORE_SEED_USER_ID")
		return 2
	}

	st := store.New(pool, cfg.S3Bucket)
	principal := store.Principal{
		TenantID: tenantID, ActorID: actorID,
		Roles: []string{"appraiser"}, Permissions: []string{"*"},
	}
	meta := store.RequestMeta{RequestID: "seed-demo"}

	if id, found := findDemoProject(ctx, st, principal); found {
		logger.Info("seed-demo: демо-проект уже существует", "project_id", id.String())
		return 0
	}

	project, err := st.CreateProject(ctx, principal, domain.ProjectCreateInput{
		Title: demoTitle,
		Code:  demoProjectCode,
	}, meta)
	if err != nil {
		logger.Error("seed-demo: create project failed", "error", err)
		return 1
	}

	asset, err := st.CreateAsset(ctx, principal, project.ID, domain.AssetInput{
		Kind:        "residential_house",
		Address:     strp("Московская область, г. Химки, ул. Победы, д. 12"),
		Region:      strp("Московская область"),
		City:        strp("Химки"),
		CadastralNo: strp("50:10:0010203:1245"),
		AreaM2:      strp("214.60"),
		Floors:      intp(2),
		YearBuilt:   intp(1998),
		Walls:       strp("кирпич"),
		Condition:   strp("хорошее"),
		Lat:         floatp(55.897),
		Lon:         floatp(37.445),
	}, meta)
	if err != nil {
		logger.Error("seed-demo: create asset failed", "error", err)
		return 1
	}

	assignment, err := st.UpsertAssignment(ctx, principal, project.ID, domain.AssignmentInput{
		Purpose:       "Определение рыночной стоимости",
		ValueType:     "рыночная стоимость",
		ValuationDate: strp(time.Now().AddDate(0, 0, 7).Format("2006-01-02")),
		Customer:      strp("ООО «Демо-Заказчик»"),
		Restrictions:  strp("Осмотр объекта не проводился"),
		Basis:         strp("Договор № ДЕМО-0001"),
	}, meta)
	if err != nil {
		logger.Error("seed-demo: create assignment failed", "error", err)
		return 1
	}

	// Документ создаётся только при доступном S3: строка в БД без реального
	// объекта была бы ложью (скачивание вернуло бы ошибку хранилища).
	documents := 0
	var documentID string
	if client, s3err := s3x.New(cfg.S3Endpoint, cfg.S3AccessKey, cfg.S3SecretKey); s3err == nil {
		blobs := storage.NewS3(client, cfg.S3Bucket)
		if berr := blobs.Ready(ctx); berr != nil {
			logger.Warn("seed-demo: S3 недоступен, документ не создан", "error", berr)
		} else {
			key := fmt.Sprintf("%s/%s/%s/demo-vypiska.pdf", tenantID, project.ID, uuid.NewString())
			sha, size, perr := blobs.Put(ctx, key, bytes.NewReader(demoPDF), "application/pdf")
			if perr != nil {
				logger.Warn("seed-demo: upload demo document failed", "error", perr)
			} else if sha != sha256Hex(demoPDF) {
				logger.Warn("seed-demo: sha256 загруженного файла не совпал", "sha256", sha)
			} else if doc, derr := st.CreateDocument(ctx, principal, project.ID, store.NewDocument{
				Filename: "demo-vypiska.pdf", Mime: "application/pdf", SizeBytes: size,
				Sha256: sha, Kind: "title", S3Bucket: cfg.S3Bucket, S3Key: key,
			}, meta); derr != nil {
				logger.Warn("seed-demo: register demo document failed", "error", derr)
			} else {
				documents++
				documentID = doc.ID.String()
			}
		}
	} else {
		logger.Warn("seed-demo: S3 client init failed", "error", s3err)
	}

	factPage := 1
	fragment := "Площадь объекта 214,6 кв.м (выписка ЕГРН)"
	areaText := "214.6"
	var docPtr *string
	if documentID != "" {
		docPtr = &documentID
	}
	if _, err := st.CreateEvidence(ctx, principal, project.ID, domain.EvidenceInput{
		FieldKey: "object.area", Label: "Площадь объекта", ValueType: "number",
		ValueNum: &areaText, Unit: "м²", SourceType: "document",
		SourceDocumentID: docPtr, SourcePage: &factPage, SourceFragment: &fragment,
	}, meta); err != nil {
		logger.Warn("seed-demo: evidence object.area not created", "error", err)
	}
	yearText := "1998"
	if _, err := st.CreateEvidence(ctx, principal, project.ID, domain.EvidenceInput{
		FieldKey: "object.year_built", Label: "Год постройки", ValueType: "number",
		ValueNum: &yearText, SourceType: "manual",
	}, meta); err != nil {
		logger.Warn("seed-demo: evidence object.year_built not created", "error", err)
	}

	logger.Info("seed-demo: готово",
		"tenant_id", tenantID.String(), "project_id", project.ID.String(),
		"code", demoProjectCode, "asset_id", asset.ID.String(),
		"valuation_date", deref(assignment.ValuationDate), "documents", documents)
	return 0
}

func envUUID(name, fallback string) uuid.UUID {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		raw = fallback
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil
	}
	return id
}

func findDemoProject(ctx context.Context, st *store.Store, p store.Principal) (uuid.UUID, bool) {
	page, err := st.ListProjects(ctx, p, store.ProjectFilter{Query: demoProjectCode, Limit: 100})
	if err != nil {
		return uuid.Nil, false
	}
	for _, item := range page.Items {
		if item.Code == demoProjectCode {
			return item.ID, true
		}
	}
	return uuid.Nil, false
}

var demoPDF = []byte("%PDF-1.4\n1 0 obj<<>>endobj\ntrailer<<>>\n%%EOF\n")

// sha256Hex — для проверки в тестах/логах (не секрет).
func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func strp(s string) *string     { return &s }
func intp(n int) *int           { return &n }
func floatp(f float64) *float64 { return &f }

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
