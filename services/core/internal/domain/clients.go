package domain

import (
	"strings"
	"time"
)

// Client — карточка клиента (заказчика оценки) внутри организации.
type Client struct {
	ID           string     `json:"id"`
	TenantID     string     `json:"tenant_id,omitempty"`
	Name         string     `json:"name"`
	Kind         string     `json:"kind"`
	INN          string     `json:"inn"`
	LegalAddress string     `json:"legal_address"`
	ContactName  string     `json:"contact_name"`
	Email        string     `json:"email"`
	Phone        string     `json:"phone"`
	Notes        string     `json:"notes"`
	ArchivedAt   *time.Time `json:"archived_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// ClientInput — создание/изменение клиента.
type ClientInput struct {
	Name         string   `json:"name"`
	Kind         string   `json:"kind,omitempty"`
	INN          string   `json:"inn,omitempty"`
	LegalAddress string   `json:"legal_address,omitempty"`
	ContactName  string   `json:"contact_name,omitempty"`
	Email        string   `json:"email,omitempty"`
	Phone        string   `json:"phone,omitempty"`
	Notes        string   `json:"notes,omitempty"`
	Archived     *bool    `json:"archived,omitempty"`
	_            struct{} `json:"-"`
}

// Validate проверяет карточку клиента.
func (in *ClientInput) Validate() error {
	var fe FieldErrors
	name := strings.TrimSpace(in.Name)
	if name == "" {
		fe.Add("name", "required", "Укажите наименование клиента")
	} else if len([]rune(name)) > 300 {
		fe.Add("name", "too_long", "Наименование не должно превышать 300 символов")
	}
	switch in.Kind {
	case "", "company", "individual":
	default:
		fe.Add("kind", "invalid_value", "Тип клиента: company или individual")
	}
	inn := strings.TrimSpace(in.INN)
	if inn != "" && !isDigits(inn, 10, 12) {
		fe.Add("inn", "invalid_value", "ИНН должен содержать 10 или 12 цифр")
	}
	if len(in.Email) > 254 || (in.Email != "" && !strings.Contains(in.Email, "@")) {
		fe.Add("email", "invalid_value", "Некорректный e-mail")
	}
	if err := fe.Err(); err != nil {
		return err
	}
	return nil
}

func isDigits(s string, min, max int) bool {
	if len(s) < min || len(s) > max {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// ClientSnapshot — реквизиты клиента, зафиксированные в задании на оценку.
func (c *Client) Snapshot() map[string]any {
	if c == nil {
		return map[string]any{}
	}
	return map[string]any{
		"client_id":     c.ID,
		"name":          c.Name,
		"kind":          c.Kind,
		"inn":           c.INN,
		"legal_address": c.LegalAddress,
		"contact_name":  c.ContactName,
		"email":         c.Email,
		"phone":         c.Phone,
	}
}
