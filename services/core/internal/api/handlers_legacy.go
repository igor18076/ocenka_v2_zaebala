package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"ocenka/libs/go/authz"
	"ocenka/libs/go/httpx"
	"ocenka/services/core/internal/domain"
	"ocenka/services/core/internal/legacy"
	"ocenka/services/core/internal/store"
)

// Импорт данных старого приложения (AC16/LA21).
//
// Механизм: пользователь загружает JSON-экспорт, сервис проверяет структуру и
// показывает предпросмотр (что будет создано, какие коды конфликтуют, что не
// поддерживается), затем выполняет импорт идемпотентно. Исходный файл
// сохраняется в S3, отчёт — в legacy_imports.

// legacyImportReport — отчёт, который сохраняется и возвращается пользователю.
type legacyImportReport struct {
	Applied        bool           `json:"applied"`
	Schema         string         `json:"schema"`
	SHA256         string         `json:"sha256"`
	Created        int            `json:"created"`
	Skipped        int            `json:"skipped"`
	Errors         []string       `json:"errors"`
	Warnings       []string       `json:"warnings"`
	Conflicts      []string       `json:"conflicts"`
	Unsupported    map[string]int `json:"unsupported"`
	MissingFields  map[string]int `json:"missing_fields"`
	DocumentsCount int            `json:"documents_count"`
	Projects       []legacyItem   `json:"projects"`
	Note           string         `json:"note"`
	SourceKey      string         `json:"source_key,omitempty"`
	ImportedAt     string         `json:"imported_at,omitempty"`
}

type legacyItem struct {
	Code    string `json:"code"`
	Title   string `json:"title"`
	Status  string `json:"status"`
	AssetID string `json:"asset_id,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// handleLegacyPreview — POST /api/v1/legacy/import/preview.
func (s *Server) handleLegacyPreview(w http.ResponseWriter, r *http.Request, p authz.Principal, _ store.RequestMeta) {
	payload, err := readLegacyPayload(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	exp, sha, errs := legacy.Parse(payload)
	codes, err := s.store.ProjectCodes(r.Context(), p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	preview := legacy.BuildPreview(exp, sha, codes)
	if len(errs) > 0 {
		preview.Valid = false
		preview.Errors = errs
	}
	respond(w, http.StatusOK, map[string]any{
		"valid":           preview.Valid,
		"schema":          preview.Schema,
		"sha256":          preview.SHA256,
		"errors":          preview.Errors,
		"warnings":        preview.Warnings,
		"project_count":   preview.ProjectCount,
		"conflicts":       preview.Conflicts,
		"unsupported":     preview.Unsupported,
		"missing_fields":  preview.MissingFields,
		"documents_count": preview.DocumentsCount,
		"note":            preview.Note,
	})
}

// handleLegacyImport — POST /api/v1/legacy/import.
func (s *Server) handleLegacyImport(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	payload, err := readLegacyPayload(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	exp, sha, errs := legacy.Parse(payload)
	if len(errs) > 0 {
		detail := strings.Join(errs, "; ")
		s.fail(w, r, httpx.Unprocessable("invalid_legacy_file", detail,
			[]httpx.FieldError{{Field: "file", Code: "invalid", Message: detail}}))
		return
	}
	// Идемпотентность: тот же файл уже импортирован — возвращаем прежний отчёт.
	if existing, err := s.store.FindLegacyImport(r.Context(), p, sha); err != nil {
		s.fail(w, r, err)
		return
	} else if existing != nil {
		var report legacyImportReport
		_ = json.Unmarshal(existing.Report, &report)
		report.Note = "файл уже импортирован ранее: повторный импорт не создаёт дубликатов"
		report.ImportedAt = existing.CreatedAt.UTC().Format("2006-01-02T15:04:05Z")
		respond(w, http.StatusOK, report)
		return
	}

	codes, err := s.store.ProjectCodes(r.Context(), p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	preview := legacy.BuildPreview(exp, sha, codes)
	report := legacyImportReport{
		Applied:        true,
		Schema:         exp.Schema,
		SHA256:         sha,
		Errors:         []string{},
		Warnings:       append([]string{}, preview.Warnings...),
		Conflicts:      append([]string{}, preview.Conflicts...),
		Projects:       []legacyItem{},
		Unsupported:    preview.Unsupported,
		MissingFields:  preview.MissingFields,
		DocumentsCount: preview.DocumentsCount,
		Note:           preview.Note,
	}
	for _, plan := range preview.Projects {
		project, createErr := s.store.CreateProject(r.Context(), p, domain.ProjectCreateInput{
			Title: plan.Title,
			Code:  plan.Code,
		}, meta)
		if createErr != nil {
			report.Skipped++
			reason := legacyErrorText(createErr)
			report.Errors = append(report.Errors, fmt.Sprintf("%s: %s", plan.Code, reason))
			report.Projects = append(report.Projects, legacyItem{
				Code: plan.Code, Title: plan.Title, Status: "skipped", Reason: reason,
			})
			continue
		}
		item := legacyItem{Code: project.Code, Title: project.Title, Status: "created"}
		asset, assetErr := s.store.CreateAsset(r.Context(), p, project.ID, legacyAssetInput(plan), meta)
		if assetErr != nil {
			report.Warnings = append(report.Warnings,
				fmt.Sprintf("%s: проект создан без характеристик объекта (%s)", plan.Code, legacyErrorText(assetErr)))
			item.Reason = legacyErrorText(assetErr)
		} else {
			item.AssetID = asset.ID.String()
		}
		report.Created++
		report.Projects = append(report.Projects, item)
	}

	// Сохраняем исходный файл: неподдерживаемые сущности остаются доступными.
	sourceKey := fmt.Sprintf("legacy/%s/%s.json", p.TenantID, sha)
	if s.blobs != nil {
		if _, _, putErr := s.blobs.Put(r.Context(), sourceKey, strings.NewReader(string(payload)),
			"application/json"); putErr != nil {
			s.log.Warn("legacy source upload failed", "error", putErr)
			report.Warnings = append(report.Warnings, "исходный файл не сохранён в S3: "+legacyErrorText(putErr))
		} else {
			report.SourceKey = sourceKey
		}
	}
	raw, _ := json.Marshal(report)
	if _, err := s.store.SaveLegacyImport(r.Context(), p, store.LegacyImport{
		SourceSHA256: sha,
		Schema:       exp.Schema,
		SourceKey:    report.SourceKey,
		Report:       raw,
	}); err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusCreated, report)
}

// handleLegacyImports — GET /api/v1/legacy/imports (история импортов).
func (s *Server) handleLegacyImports(w http.ResponseWriter, r *http.Request, p authz.Principal, _ store.RequestMeta) {
	items, err := s.store.ListLegacyImports(r.Context(), p, 20)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"items": items})
}

// readLegacyPayload читает тело с ограничением размера.
func readLegacyPayload(r *http.Request) ([]byte, error) {
	payload, err := io.ReadAll(io.LimitReader(r.Body, legacy.MaxPayloadBytes+1))
	if err != nil {
		return nil, httpx.BadRequest("invalid_body", "Не удалось прочитать файл")
	}
	if len(payload) == 0 {
		return nil, httpx.BadRequest("empty_body", "Файл пуст")
	}
	if len(payload) > legacy.MaxPayloadBytes {
		return nil, httpx.Unprocessable("file_too_large",
			fmt.Sprintf("Файл больше %d МиБ", legacy.MaxPayloadBytes>>20), nil)
	}
	return payload, nil
}

// legacyAssetInput преобразует план объекта в доменный ввод.
func legacyAssetInput(plan legacy.ProjectPlan) domain.AssetInput {
	str := func(value string) *string {
		if strings.TrimSpace(value) == "" {
			return nil
		}
		trimmed := strings.TrimSpace(value)
		return &trimmed
	}
	attrs := map[string]any{}
	for key, value := range plan.Asset.Attributes {
		if strings.TrimSpace(value) != "" {
			attrs[key] = strings.TrimSpace(value)
		}
	}
	attrs["import_source"] = "legacy"
	return domain.AssetInput{
		Kind:        defaultString(plan.Asset.Kind, "other"),
		Address:     str(plan.Asset.Address),
		Region:      str(plan.Asset.Region),
		City:        str(plan.Asset.City),
		CadastralNo: str(plan.Asset.Cadastral),
		AreaM2:      str(plan.Asset.AreaM2),
		Floors:      optionalInt(plan.Asset.Floors),
		YearBuilt:   optionalInt(plan.Asset.YearBuilt),
		Walls:       str(plan.Asset.Walls),
		Condition:   str(plan.Asset.Condition),
		Attributes:  attrs,
	}
}

// optionalInt разбирает необязательное целое из legacy-строки.
func optionalInt(raw string) *int {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var value int
	if _, err := fmt.Sscanf(trimmed, "%d", &value); err != nil {
		return nil
	}
	return &value
}

func defaultString(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return strings.TrimSpace(value)
}

// legacyErrorText достаёт человекочитаемый текст ошибки для отчёта.
func legacyErrorText(err error) string {
	if err == nil {
		return ""
	}
	var apiErr *httpx.Error
	if ok := asAPIError(err, &apiErr); ok && apiErr.Detail != "" {
		return apiErr.Detail
	}
	return err.Error()
}

func asAPIError(err error, target **httpx.Error) bool {
	for err != nil {
		if apiErr, ok := err.(*httpx.Error); ok {
			*target = apiErr
			return true
		}
		type unwrapper interface{ Unwrap() error }
		wrapped, ok := err.(unwrapper)
		if !ok {
			return false
		}
		err = wrapped.Unwrap()
	}
	return false
}

var _ = uuid.Nil
