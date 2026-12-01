package domain

import (
	"strings"
	"time"
)

// Profile — персональные настройки оценщика внутри организации.
type Profile struct {
	FullName            string    `json:"full_name"`
	SROregistry         string    `json:"sro_registry"`
	SRONumber           string    `json:"sro_number"`
	Email               string    `json:"email"`
	Phone               string    `json:"phone"`
	DefaultReportFormat string    `json:"default_report_format"`
	SidebarCollapsed    bool      `json:"sidebar_collapsed"`
	UpdatedAt           time.Time `json:"updated_at,omitempty"`
}

// DefaultProfile — значения по умолчанию, если пользователь ничего не сохранял.
func DefaultProfile() Profile {
	return Profile{DefaultReportFormat: "docx"}
}

// ProfileInput — сохранение настроек.
type ProfileInput struct {
	FullName            string `json:"full_name"`
	SROregistry         string `json:"sro_registry"`
	SRONumber           string `json:"sro_number"`
	Email               string `json:"email"`
	Phone               string `json:"phone"`
	DefaultReportFormat string `json:"default_report_format"`
	SidebarCollapsed    *bool  `json:"sidebar_collapsed,omitempty"`
}

// Validate проверяет формат настроек.
func (in *ProfileInput) Validate() error {
	var fe FieldErrors
	if len([]rune(strings.TrimSpace(in.FullName))) > 300 {
		fe.Add("full_name", "too_long", "ФИО не должно превышать 300 символов")
	}
	if format := strings.TrimSpace(in.DefaultReportFormat); format != "" && format != "docx" && format != "pdf" {
		fe.Add("default_report_format", "invalid_value", "Формат отчёта: docx или pdf")
	}
	if email := strings.TrimSpace(in.Email); len(email) > 254 || (email != "" && !strings.Contains(email, "@")) {
		fe.Add("email", "invalid_value", "Некорректный e-mail")
	}
	if len([]rune(strings.TrimSpace(in.SROregistry))) > 200 {
		fe.Add("sro_registry", "too_long", "Реестр СРО не должен превышать 200 символов")
	}
	if len([]rune(strings.TrimSpace(in.SRONumber))) > 100 {
		fe.Add("sro_number", "too_long", "Номер СРО не должен превышать 100 символов")
	}
	return fe.Err()
}
