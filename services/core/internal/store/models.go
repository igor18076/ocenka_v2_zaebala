package store

import (
	"time"

	"github.com/google/uuid"

	"ocenka/services/core/internal/domain"
)

// Project — проект оценки (владелец core).
type Project struct {
	ID               uuid.UUID     `json:"id"`
	TenantID         uuid.UUID     `json:"-"`
	Code             string        `json:"code"`
	Title            string        `json:"title"`
	Status           domain.Status `json:"status"`
	Stage            string        `json:"stage"`
	Revision         int           `json:"revision"`
	AssigneeID       *uuid.UUID    `json:"assignee_id"`
	CreatedBy        uuid.UUID     `json:"created_by"`
	CreatedAt        time.Time     `json:"created_at"`
	UpdatedAt        time.Time     `json:"updated_at"`
	ArchivedAt       *time.Time    `json:"archived_at,omitempty"`
	StatusBeforeArch string        `json:"-"`
	AllowedNext      []string      `json:"allowed_next,omitempty"`
	// Рабочее место оценщика: выбранная методика и момент завершения подбора.
	SelectedMethodCode    string         `json:"selected_method_code,omitempty"`
	SelectedMethodVersion int            `json:"selected_method_version,omitempty"`
	MethodParameters      map[string]any `json:"method_parameters,omitempty"`
	SelectionClosedAt     *time.Time     `json:"selection_closed_at,omitempty"`
}

// ProjectFilter — фильтры списка проектов.
type ProjectFilter struct {
	Status string
	Query  string
	Limit  int
	Cursor string
}

// Asset — объект оценки.
type Asset struct {
	ID          uuid.UUID      `json:"id"`
	TenantID    uuid.UUID      `json:"-"`
	ProjectID   uuid.UUID      `json:"project_id"`
	Kind        string         `json:"kind"`
	Address     string         `json:"address"`
	Region      string         `json:"region"`
	City        string         `json:"city"`
	CadastralNo string         `json:"cadastral_no"`
	AreaM2      *string        `json:"area_m2"`
	Floors      *int           `json:"floors"`
	YearBuilt   *int           `json:"year_built"`
	Walls       string         `json:"walls"`
	Condition   string         `json:"condition"`
	Lat         *float64       `json:"lat"`
	Lon         *float64       `json:"lon"`
	Attributes  map[string]any `json:"attributes,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
}

// Assignment — задание на оценку.
type Assignment struct {
	ProjectID      uuid.UUID      `json:"project_id"`
	Purpose        string         `json:"purpose"`
	ValueType      string         `json:"value_type"`
	ValuationDate  *string        `json:"valuation_date"`
	Customer       string         `json:"customer"`
	Restrictions   string         `json:"restrictions"`
	Basis          string         `json:"basis"`
	ClientID       *uuid.UUID     `json:"client_id,omitempty"`
	ClientSnapshot map[string]any `json:"client,omitempty"`
	UpdatedAt      time.Time      `json:"updated_at"`
}

// Document — документ проекта.
type Document struct {
	ID              uuid.UUID  `json:"id"`
	TenantID        uuid.UUID  `json:"-"`
	ProjectID       uuid.UUID  `json:"project_id"`
	Filename        string     `json:"filename"`
	Mime            string     `json:"mime"`
	SizeBytes       int64      `json:"size_bytes"`
	Sha256          string     `json:"sha256"`
	Kind            string     `json:"kind"`
	Status          string     `json:"status"`
	RejectionReason *string    `json:"rejection_reason"`
	Version         int        `json:"version"`
	UploadedAt      time.Time  `json:"uploaded_at"`
	VerifiedAt      *time.Time `json:"verified_at"`
	S3Bucket        string     `json:"-"`
	S3Key           string     `json:"-"`
}

// Evidence — факт доказательной базы.
type Evidence struct {
	ID                  uuid.UUID  `json:"id"`
	TenantID            uuid.UUID  `json:"-"`
	ProjectID           uuid.UUID  `json:"project_id"`
	FieldKey            string     `json:"field_key"`
	Label               string     `json:"label"`
	ValueType           string     `json:"value_type"`
	ValueText           *string    `json:"value_text"`
	ValueNum            *string    `json:"value_num"`
	ValueDate           *string    `json:"value_date"`
	ValueBool           *bool      `json:"value_bool"`
	Unit                string     `json:"unit"`
	Currency            string     `json:"currency"`
	SourceType          string     `json:"source_type"`
	SourceDocumentID    *uuid.UUID `json:"source_document_id"`
	SourcePage          *int       `json:"source_page"`
	SourceFragment      *string    `json:"source_fragment"`
	SourceObservationID *string    `json:"source_observation_id"`
	Confidence          *float64   `json:"confidence"`
	ReviewStatus        string     `json:"review_status"`
	ReviewNote          string     `json:"review_note,omitempty"`
	ReviewedBy          *uuid.UUID `json:"reviewed_by"`
	ReviewedAt          *time.Time `json:"reviewed_at"`
	SupersededBy        *uuid.UUID `json:"superseded_by,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
	CreatedBy           uuid.UUID  `json:"created_by"`
}

// EvidenceConflict — зафиксированный конфликт фактов по одному field_key.
type EvidenceConflict struct {
	ID               uuid.UUID   `json:"id"`
	ProjectID        uuid.UUID   `json:"project_id"`
	FieldKey         string      `json:"field_key"`
	EvidenceIDs      []uuid.UUID `json:"evidence_ids"`
	Resolution       string      `json:"resolution"`
	ChosenEvidenceID *uuid.UUID  `json:"chosen_evidence_id"`
	ResolvedBy       *uuid.UUID  `json:"resolved_by"`
	ResolvedAt       *time.Time  `json:"resolved_at"`
	Note             string      `json:"note"`
	CreatedAt        time.Time   `json:"created_at"`
}

// Comparable — кандидат/утверждённый аналог с неизменяемым снимком.
type Comparable struct {
	ID               uuid.UUID      `json:"id"`
	TenantID         uuid.UUID      `json:"-"`
	ProjectID        uuid.UUID      `json:"project_id"`
	Status           string         `json:"status"`
	Rank             *int           `json:"rank"`
	Score            *string        `json:"score"`
	ScoreExplanation map[string]any `json:"score_explanation"`
	ObservationID    *string        `json:"observation_id"`
	Source           string         `json:"source"`
	SourceURL        *string        `json:"source_url"`
	ObservedAt       *time.Time     `json:"observed_at"`
	Snapshot         map[string]any `json:"snapshot"`
	SelectionReason  string         `json:"selection_reason"`
	ApprovedBy       *uuid.UUID     `json:"approved_by,omitempty"`
	ApprovedAt       *time.Time     `json:"approved_at"`
	CreatedAt        time.Time      `json:"created_at"`
}

// Calculation — версия расчёта, привязанная к ревизии проекта.
type Calculation struct {
	ID            uuid.UUID      `json:"id"`
	TenantID      uuid.UUID      `json:"-"`
	ProjectID     uuid.UUID      `json:"project_id"`
	Revision      int            `json:"revision"`
	CalculationID *uuid.UUID     `json:"calculation_id,omitempty"`
	MethodCode    string         `json:"method_code"`
	MethodVersion int            `json:"method_version"`
	InputHash     string         `json:"input_hash"`
	RequestInput  map[string]any `json:"-"`
	Result        map[string]any `json:"result"`
	Warnings      []string       `json:"-"`
	Status        string         `json:"status"`
	ErrorCode     *string        `json:"error_code,omitempty"`
	JobID         *uuid.UUID     `json:"job_id,omitempty"`
	CreatedAt     time.Time      `json:"created_at"`
	ApprovedBy    *uuid.UUID     `json:"approved_by,omitempty"`
	ApprovedAt    *time.Time     `json:"approved_at"`
	// Вычисляемые API-поля актуальности (не хранятся в БД): расчёт сделан для
	// ревизии old, текущая ревизия проекта — ProjectRevision.
	IsStale         bool `json:"is_stale"`
	ProjectRevision int  `json:"project_revision"`
}

// Draft — черновик текста отчёта с ссылками на evidence.
type Draft struct {
	ID           uuid.UUID                  `json:"id"`
	TenantID     uuid.UUID                  `json:"-"`
	ProjectID    uuid.UUID                  `json:"project_id"`
	Revision     int                        `json:"revision"`
	Status       string                     `json:"status"`
	Sections     []domain.DraftSectionInput `json:"sections"`
	EvidenceRefs []uuid.UUID                `json:"-"`
	Generator    string                     `json:"generator"`
	ModelVersion *string                    `json:"model_version"`
	TemplateCode string                     `json:"template_code,omitempty"`
	EditReason   string                     `json:"edit_reason,omitempty"`
	JobID        *uuid.UUID                 `json:"job_id,omitempty"`
	CreatedAt    time.Time                  `json:"created_at"`
	UpdatedAt    time.Time                  `json:"updated_at"`
}

// Finding — замечание проверки.
type Finding struct {
	Code        string      `json:"code"`
	Severity    string      `json:"severity"`
	Message     string      `json:"message"`
	Location    *string     `json:"location,omitempty"`
	EvidenceIDs []uuid.UUID `json:"evidence_ids,omitempty"`
}

// Validation — протокол проверки.
type Validation struct {
	ID            uuid.UUID  `json:"id"`
	TenantID      uuid.UUID  `json:"-"`
	ProjectID     uuid.UUID  `json:"project_id"`
	Revision      int        `json:"revision"`
	DraftID       *uuid.UUID `json:"draft_id"`
	CalculationID *uuid.UUID `json:"calculation_id"`
	Status        string     `json:"status"`
	Findings      []Finding  `json:"findings"`
	RulesVersion  string     `json:"rules_version,omitempty"`
	JobID         *uuid.UUID `json:"job_id,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

// Review — экспертное решение.
type Review struct {
	ID          uuid.UUID `json:"id"`
	ProjectID   uuid.UUID `json:"project_id"`
	Revision    int       `json:"revision"`
	SubjectType string    `json:"subject_type"`
	SubjectID   uuid.UUID `json:"subject_id"`
	Decision    string    `json:"decision"`
	Comment     string    `json:"comment"`
	ReviewerID  uuid.UUID `json:"reviewer_id"`
	CreatedAt   time.Time `json:"created_at"`
}

// ReportArtifact — метаданные файла отчёта (содержимое — в S3 report).
type ReportArtifact struct {
	Format    string    `json:"format"`
	Sha256    string    `json:"sha256"`
	SizeBytes int64     `json:"size_bytes"`
	Mime      string    `json:"mime,omitempty"`
	S3Bucket  string    `json:"-"`
	S3Key     string    `json:"-"`
	Stage     string    `json:"stage,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Report — версия отчёта.
type Report struct {
	ID              uuid.UUID        `json:"id"`
	TenantID        uuid.UUID        `json:"-"`
	ProjectID       uuid.UUID        `json:"project_id"`
	Revision        int              `json:"revision"`
	Status          string           `json:"status"`
	Stage           string           `json:"stage"`
	TemplateCode    string           `json:"template_code,omitempty"`
	TemplateVersion *int             `json:"template_version"`
	InputHash       string           `json:"input_hash,omitempty"`
	JobID           *uuid.UUID       `json:"job_id,omitempty"`
	Warnings        []string         `json:"warnings"`
	Artifacts       []ReportArtifact `json:"artifacts"`
	Snapshot        map[string]any   `json:"snapshot,omitempty"`
	CreatedAt       time.Time        `json:"created_at"`
	FinishedAt      *time.Time       `json:"finished_at,omitempty"`
}

// Job — задание (единая модель §8 SERVICE_CONVENTIONS).
type Job struct {
	ID            uuid.UUID  `json:"id"`
	TenantID      uuid.UUID  `json:"-"`
	ProjectID     *uuid.UUID `json:"project_id"`
	Type          string     `json:"type"`
	Status        string     `json:"status"`
	Progress      int        `json:"progress"`
	InputRevision int        `json:"input_revision"`
	ResultRef     *string    `json:"result_ref"`
	ErrorCode     *string    `json:"error_code"`
	ErrorDetail   *string    `json:"error_detail"`
	Attempts      int        `json:"attempts"`
	CorrelationID *uuid.UUID `json:"correlation_id,omitempty"`
	CreatedBy     uuid.UUID  `json:"-"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
	FinishedAt    *time.Time `json:"finished_at,omitempty"`
}

// AuditEvent — запись append-only журнала.
type AuditEvent struct {
	ID            int64          `json:"id,string"`
	ActorID       *uuid.UUID     `json:"actor_id"`
	ProjectID     *uuid.UUID     `json:"project_id"`
	Action        string         `json:"action"`
	TargetType    string         `json:"target_type"`
	TargetID      string         `json:"target_id"`
	Result        string         `json:"result"`
	CorrelationID *uuid.UUID     `json:"correlation_id"`
	Metadata      map[string]any `json:"-"`
	CreatedAt     time.Time      `json:"created_at"`
}

// Notification — уведомление пользователя (polling).
type Notification struct {
	ID        uuid.UUID  `json:"id"`
	Type      string     `json:"type"`
	Title     string     `json:"title"`
	Body      string     `json:"body"`
	ProjectID *uuid.UUID `json:"project_id"`
	JobID     *uuid.UUID `json:"job_id"`
	ReadAt    *time.Time `json:"read_at"`
	CreatedAt time.Time  `json:"created_at"`
}

// Page — результат постраничной выборки.
type Page[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
}
