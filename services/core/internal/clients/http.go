// Package clients — типизированные клиенты внутренних API платформ
// (control, market, valuation, intelligence, report).
//
// Правила: таймаут на каждый вызов, ограниченный retry только для
// идемпотентных GET, «предохранитель» (circuit breaker) на недоступный
// upstream, передача проверенного Principal в заголовках.
package clients

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"ocenka/libs/go/authz"
	"ocenka/libs/go/httpx"
	"ocenka/libs/go/obs"
)

// Principal — проверенный контекст исполнителя (псевдоним для удобства).
type Principal = authz.Principal

// breaker — простой предохранитель: после threshold ошибок подряд upstream
// считается недоступным на cooldown, запросы отклоняются быстро (503).
type breaker struct {
	mu        sync.Mutex
	failures  int
	openUntil time.Time
	threshold int
	cooldown  time.Duration
}

func newBreaker(threshold int, cooldown time.Duration) *breaker {
	if threshold <= 0 {
		threshold = 5
	}
	if cooldown <= 0 {
		cooldown = 15 * time.Second
	}
	return &breaker{threshold: threshold, cooldown: cooldown}
}

func (b *breaker) allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return time.Now().After(b.openUntil)
}

func (b *breaker) success() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures = 0
	b.openUntil = time.Time{}
}

func (b *breaker) failure() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures++
	if b.failures >= b.threshold {
		b.openUntil = time.Now().Add(b.cooldown)
		b.failures = 0
	}
}

// Client — клиент одного внутреннего сервиса.
type Client struct {
	name    string
	baseURL string
	token   string
	hc      *http.Client
	br      *breaker
}

// New создаёт клиент.
func New(name, baseURL, token string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &Client{
		name:    name,
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		hc:      &http.Client{Timeout: timeout},
		br:      newBreaker(5, 15*time.Second),
	}
}

// Name возвращает имя сервиса.
func (c *Client) Name() string { return c.name }

// Forward выполняет внутренний вызов и возвращает ответ как есть (для
// проксирования BFF). 4xx отдаётся вызывающему, 5xx и транспортные ошибки
// превращаются в 502/503 без утечки деталей.
func (c *Client) Forward(ctx context.Context, p Principal, method, path string, query url.Values,
	body io.Reader, contentType string, extraHeaders map[string]string) (*http.Response, error) {

	if !c.br.allow() {
		return nil, httpx.New(http.StatusServiceUnavailable, "upstream_unavailable",
			fmt.Sprintf("Сервис %s временно недоступен", c.name))
	}
	target := c.baseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	firstAttempt := true
	if p.RequestID == "" {
		p.RequestID = obs.RequestIDFrom(ctx)
	}
	do := func(reader io.Reader) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, method, target, reader)
		if err != nil {
			return nil, err
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		authz.OutgoingHeaders(req, p, c.token)
		req.Header.Set("X-Request-Id", p.RequestID)
		if p.RequestID != "" {
			// Correlation-Id связывает цепочку вызовов между сервисами.
			req.Header.Set("X-Correlation-Id", p.RequestID)
		}
		for k, v := range extraHeaders {
			req.Header.Set(k, v)
		}
		return c.hc.Do(req)
	}

	resp, err := do(body)
	// Bounded retry только для идемпотентных GET без тела.
	if err != nil && method == http.MethodGet && firstAttempt {
		firstAttempt = false
		time.Sleep(150 * time.Millisecond)
		resp, err = do(nil)
	}
	if err != nil {
		c.br.failure()
		return nil, httpx.New(http.StatusServiceUnavailable, "upstream_unavailable",
			fmt.Sprintf("Сервис %s недоступен", c.name))
	}
	if resp.StatusCode >= 500 {
		c.br.failure()
		drainClose(resp.Body)
		return nil, httpx.New(http.StatusBadGateway, "upstream_error",
			fmt.Sprintf("Сервис %s вернул ошибку %d", c.name, resp.StatusCode))
	}
	c.br.success()
	return resp, nil
}

// GetJSON выполняет GET и декодирует JSON в dst.
func (c *Client) GetJSON(ctx context.Context, p Principal, path string, query url.Values, dst any) error {
	resp, err := c.Forward(ctx, p, http.MethodGet, path, query, nil, "", nil)
	if err != nil {
		return err
	}
	defer drainClose(resp.Body)
	if resp.StatusCode >= 400 {
		return decodeUpstreamError(resp)
	}
	if err := decodeJSONBody(resp.Body, dst); err != nil {
		return httpx.New(http.StatusBadGateway, "upstream_invalid_response",
			fmt.Sprintf("Сервис %s вернул некорректный JSON", c.name))
	}
	return nil
}

// PostJSON выполняет POST JSON и декодирует ответ.
func (c *Client) PostJSON(ctx context.Context, p Principal, path string, body any, dst any) error {
	payload, err := marshal(body)
	if err != nil {
		return httpx.Internal(err)
	}
	resp, err := c.Forward(ctx, p, http.MethodPost, path, nil, strings.NewReader(string(payload)),
		"application/json", nil)
	if err != nil {
		return err
	}
	defer drainClose(resp.Body)
	if resp.StatusCode >= 400 {
		return decodeUpstreamError(resp)
	}
	if dst == nil {
		return nil
	}
	if err := decodeJSONBody(resp.Body, dst); err != nil {
		return httpx.New(http.StatusBadGateway, "upstream_invalid_response",
			fmt.Sprintf("Сервис %s вернул некорректный JSON", c.name))
	}
	return nil
}

// decodeUpstreamError превращает Problem Details upstream в ошибку API.
func decodeUpstreamError(resp *http.Response) error {
	var problem httpx.Problem
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if len(raw) > 0 {
		_ = jsonUnmarshal(raw, &problem)
	}
	code := problem.Code
	if code == "" {
		code = fmt.Sprintf("upstream_%d", resp.StatusCode)
	}
	detail := problem.Detail
	if detail == "" {
		detail = problem.Title
	}
	if detail == "" {
		detail = http.StatusText(resp.StatusCode)
	}
	apiErr := httpx.NewWithFields(resp.StatusCode, code, detail, nil)
	for _, fe := range problem.FieldErrors {
		apiErr.Fields = append(apiErr.Fields, httpx.FieldError{
			Field: fe.Field, Code: fe.Code, Message: fe.Message,
		})
	}
	return apiErr
}

// IsUpstream сообщает, что ошибка связана с недоступностью/ошибкой сервиса.
func IsUpstream(err error) bool {
	var he *httpx.Error
	if !errors.As(err, &he) {
		return false
	}
	switch he.Code {
	case "upstream_unavailable", "upstream_error", "upstream_invalid_response":
		return true
	}
	return false
}

func drainClose(body io.ReadCloser) {
	if body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(body, 1<<20))
	_ = body.Close()
}

func marshal(v any) ([]byte, error) { return json.Marshal(v) }

func jsonUnmarshal(raw []byte, v any) error { return json.Unmarshal(raw, v) }

func decodeJSONBody(r io.Reader, dst any) error {
	dec := json.NewDecoder(io.LimitReader(r, 16<<20))
	return dec.Decode(dst)
}
