// Package domain — чистая доменная логика core: статусы проекта и переходы,
// разрешения, валидация входных данных и канонический хеш входа расчёта.
// Пакет не зависит от БД и HTTP, поэтому покрывается unit-тестами.
package domain

import "fmt"

// Status — статус проекта (диаграмма §7 ТЗ).
type Status string

const (
	StatusDraft             Status = "DRAFT"
	StatusEvidenceReview    Status = "EVIDENCE_REVIEW"
	StatusComparableReview  Status = "COMPARABLE_REVIEW"
	StatusCalculating       Status = "CALCULATING"
	StatusCalculationReview Status = "CALCULATION_REVIEW"
	StatusDrafting          Status = "DRAFTING"
	StatusValidating        Status = "VALIDATING"
	StatusReportReview      Status = "REPORT_REVIEW"
	StatusFinalizing        Status = "FINALIZING"
	StatusFinalized         Status = "FINALIZED"
	StatusArchived          Status = "ARCHIVED"
)

// AllStatuses — порядок основного сценария (для UI/таймлайна).
var AllStatuses = []Status{
	StatusDraft, StatusEvidenceReview, StatusComparableReview, StatusCalculating,
	StatusCalculationReview, StatusDrafting, StatusValidating, StatusReportReview,
	StatusFinalizing, StatusFinalized,
}

// transitions — разрешённые переходы. Включает возвраты к предыдущему этапу:
// ошибки/отклонения не «застревают», но и не перескакивают этапы.
var transitions = map[Status][]Status{
	StatusDraft:             {StatusEvidenceReview, StatusArchived},
	StatusEvidenceReview:    {StatusComparableReview, StatusDraft, StatusArchived},
	StatusComparableReview:  {StatusCalculating, StatusEvidenceReview, StatusArchived},
	StatusCalculating:       {StatusCalculationReview, StatusComparableReview, StatusArchived},
	StatusCalculationReview: {StatusDrafting, StatusCalculating, StatusArchived},
	StatusDrafting:          {StatusValidating, StatusCalculationReview, StatusArchived},
	StatusValidating:        {StatusReportReview, StatusDrafting, StatusArchived},
	StatusReportReview:      {StatusFinalizing, StatusDrafting, StatusArchived},
	StatusFinalizing:        {StatusFinalized, StatusReportReview, StatusArchived},
	StatusFinalized:         {StatusArchived},
	StatusArchived:          {},
}

// CanTransition сообщает, разрешён ли переход from → to.
func CanTransition(from, to Status) bool {
	if from == to {
		return false
	}
	for _, allowed := range transitions[from] {
		if allowed == to {
			return true
		}
	}
	return false
}

// AllowedNext возвращает копию списка разрешённых переходов.
func AllowedNext(from Status) []Status {
	allowed := transitions[from]
	out := make([]Status, len(allowed))
	copy(out, allowed)
	return out
}

// ValidStatus проверяет, что строка — известный статус.
func ValidStatus(s Status) bool {
	_, ok := transitions[s]
	return ok
}

// Stage возвращает «этап» проекта для внешнего API и навигации.
func Stage(s Status) string {
	switch s {
	case StatusDraft:
		return "draft"
	case StatusEvidenceReview:
		return "evidence"
	case StatusComparableReview:
		return "comparables"
	case StatusCalculating, StatusCalculationReview:
		return "calculation"
	case StatusDrafting:
		return "drafting"
	case StatusValidating:
		return "validation"
	case StatusReportReview:
		return "report_review"
	case StatusFinalizing:
		return "finalizing"
	case StatusFinalized:
		return "finalized"
	case StatusArchived:
		return "archived"
	default:
		return "unknown"
	}
}

// ErrInvalidTransition — переход запрещён диаграммой.
type ErrInvalidTransition struct {
	From Status
	To   Status
}

func (e *ErrInvalidTransition) Error() string {
	return fmt.Sprintf("переход %s → %s запрещён", e.From, e.To)
}

// CheckTransition проверяет переход и возвращает типизированную ошибку.
func CheckTransition(from, to Status) error {
	if !ValidStatus(from) {
		return fmt.Errorf("неизвестный текущий статус %q", from)
	}
	if !ValidStatus(to) {
		return fmt.Errorf("неизвестный целевой статус %q", to)
	}
	if !CanTransition(from, to) {
		return &ErrInvalidTransition{From: from, To: to}
	}
	return nil
}

// IsTerminal сообщает, что из статуса нет рабочего продолжения.
func IsTerminal(s Status) bool { return s == StatusFinalized || s == StatusArchived }

// RequiresApprovedInputs — статусы, в которых нужны утверждённые факты/аналоги.
func RequiresApprovedInputs(s Status) bool {
	switch s {
	case StatusCalculating, StatusCalculationReview, StatusDrafting,
		StatusValidating, StatusReportReview, StatusFinalizing, StatusFinalized:
		return true
	}
	return false
}
