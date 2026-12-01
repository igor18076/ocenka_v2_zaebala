// Package httpx — единый JSON-протокол ошибок (RFC 9457 Problem Details)
// и вспомогательные функции запросов/ответов.
package httpx

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"ocenka/libs/go/obs"
)

// FieldError — ошибка валидации конкретного поля.
type FieldError struct {
	Field   string `json:"field"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Problem — тело ошибки по RFC 9457 с расширениями платформы.
type Problem struct {
	Type        string       `json:"type,omitempty"`
	Title       string       `json:"title"`
	Status      int          `json:"status"`
	Detail      string       `json:"detail,omitempty"`
	Code        string       `json:"code"`
	TraceID     string       `json:"trace_id,omitempty"`
	FieldErrors []FieldError `json:"field_errors,omitempty"`
}

// Error — доменная ошибка API, которую можно безопасно отдать клиенту.
type Error struct {
	Status   int
	Code     string
	Title    string
	Detail   string
	Fields   []FieldError
	internal error
}

func (e *Error) Error() string {
	if e.internal != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Detail, e.internal)
	}
	return e.Code + ": " + e.Detail
}

func (e *Error) Unwrap() error { return e.internal }

// New создаёт ошибку API.
func New(status int, code, detail string) *Error {
	return &Error{Status: status, Code: code, Title: http.StatusText(status), Detail: detail}
}

// NewWithFields создаёт ошибку с ошибками полей.
func NewWithFields(status int, code, detail string, fields []FieldError) *Error {
	return &Error{Status: status, Code: code, Title: http.StatusText(status), Detail: detail, Fields: fields}
}

// BadRequest 400
func BadRequest(code, detail string) *Error { return New(http.StatusBadRequest, code, detail) }

// Unauthorized 401
func Unauthorized(code, detail string) *Error { return New(http.StatusUnauthorized, code, detail) }

// Forbidden 403
func Forbidden(code, detail string) *Error { return New(http.StatusForbidden, code, detail) }

// NotFound 404
func NotFound(code, detail string) *Error { return New(http.StatusNotFound, code, detail) }

// Conflict 409
func Conflict(code, detail string) *Error { return New(http.StatusConflict, code, detail) }

// PreconditionFailed 412
func PreconditionFailed(code, detail string) *Error {
	return New(http.StatusPreconditionFailed, code, detail)
}

// Unprocessable 422
func Unprocessable(code, detail string, fields []FieldError) *Error {
	return NewWithFields(http.StatusUnprocessableEntity, code, detail, fields)
}

// Internal 500 — деталь наружу не отдаётся.
func Internal(err error) *Error {
	return &Error{
		Status:   http.StatusInternalServerError,
		Code:     "internal_error",
		Title:    "Internal server error",
		Detail:   "internal error",
		internal: err,
	}
}

// WriteError пишет ошибку в ответ, скрывая внутренние детали.
func WriteError(w http.ResponseWriter, r *http.Request, err error) {
	var apiErr *Error
	if !errors.As(err, &apiErr) {
		apiErr = Internal(err)
	}
	detail := apiErr.Detail
	if apiErr.Status >= 500 {
		detail = "internal error"
	}
	writeJSON(w, apiErr.Status, Problem{
		Type:        "about:blank",
		Title:       apiErr.Title,
		Status:      apiErr.Status,
		Detail:      detail,
		Code:        apiErr.Code,
		TraceID:     obs.RequestIDFrom(r.Context()),
		FieldErrors: apiErr.Fields,
	})
}

// JSON пишет успешный ответ.
func JSON(w http.ResponseWriter, status int, v any) {
	writeJSON(w, status, v)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	if v == nil {
		return
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// Decode читает JSON строго: лимит размера, запрет неизвестных полей.
func Decode(r *http.Request, maxBytes int64, dst any) error {
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}
	body := http.MaxBytesReader(nil, r.Body, maxBytes)
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return BadRequest("empty_body", "request body is required")
		}
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return New(http.StatusRequestEntityTooLarge, "body_too_large", "request body too large")
		}
		return BadRequest("invalid_json", "invalid JSON body: "+err.Error())
	}
	if dec.More() {
		return BadRequest("invalid_json", "unexpected trailing data in body")
	}
	return nil
}

// Page описывает параметры пагинации.
type Page struct {
	Limit  int    `json:"limit"`
	Cursor string `json:"cursor,omitempty"`
}

// ParseLimit нормализует limit.
func ParseLimit(raw string, fallback, max int) int {
	if raw == "" {
		return fallback
	}
	var n int
	if _, err := fmt.Sscanf(strings.TrimSpace(raw), "%d", &n); err != nil {
		return fallback
	}
	if n <= 0 {
		return fallback
	}
	if n > max {
		return max
	}
	return n
}

// NoStore отключает кеширование ответа.
func NoStore(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
}
