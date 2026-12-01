package methodology

import (
	"fmt"
	"strings"
)

// Kind классифицирует доменную ошибку; HTTP-слой отображает её в статус.
type Kind string

const (
	// KindValidation — некорректный вход (HTTP 422).
	KindValidation Kind = "validation"
	// KindNotFound — методика/расчёт не найдены (HTTP 404).
	KindNotFound Kind = "not_found"
	// KindUnsupported — методика/версия не поддерживается (HTTP 422).
	KindUnsupported Kind = "unsupported"
	// KindConflict — конфликт состояния (HTTP 409).
	KindConflict Kind = "conflict"
)

// FieldError — ошибка конкретного поля входа (см. httpx.FieldError).
type FieldError struct {
	Field   string `json:"field"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Fault — контролируемая доменная ошибка. Никогда не «молчаливый ноль»:
// каждый случай, который legacy проглатывал, здесь либо ошибка, либо
// предупреждение в результате (см. docs/architecture/VALUATION_METHODS.md).
type Fault struct {
	Kind   Kind         `json:"kind"`
	Code   string       `json:"code"`
	Detail string       `json:"detail"`
	Fields []FieldError `json:"field_errors,omitempty"`
}

func (f *Fault) Error() string {
	if len(f.Fields) == 0 {
		return fmt.Sprintf("%s: %s", f.Code, f.Detail)
	}
	parts := make([]string, 0, len(f.Fields))
	for _, fe := range f.Fields {
		parts = append(parts, fe.Field+": "+fe.Message)
	}
	return fmt.Sprintf("%s: %s (%s)", f.Code, f.Detail, strings.Join(parts, "; "))
}

// faultBuilder накапливает ошибки полей, чтобы вернуть их все сразу.
type faultBuilder struct {
	fields []FieldError
}

func (b *faultBuilder) add(field, code, message string) {
	b.fields = append(b.fields, FieldError{Field: field, Code: code, Message: message})
}

func (b *faultBuilder) empty() bool { return len(b.fields) == 0 }

// err возвращает *Fault или nil, если ошибок нет.
func (b *faultBuilder) err(code, detail string) *Fault {
	if b.empty() {
		return nil
	}
	return &Fault{Kind: KindValidation, Code: code, Detail: detail, Fields: b.fields}
}

// validationFault — одиночная ошибка поля.
func validationFault(code, detail, field, fieldCode, message string) *Fault {
	return &Fault{
		Kind:   KindValidation,
		Code:   code,
		Detail: detail,
		Fields: []FieldError{{Field: field, Code: fieldCode, Message: message}},
	}
}

// joinPath склеивает префикс и путь поля, не оставляя лишних точек.
func joinPath(prefix, field string) string {
	if prefix == "" {
		return field
	}
	return prefix + "." + field
}
