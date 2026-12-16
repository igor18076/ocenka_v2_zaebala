package ads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Методы API.
const (
	MethodListings = "/main/api"
	MethodGetOne   = "/main/apigetone"
	MethodParams   = "/main/apigetparams"
	MethodCheck    = "/main/apigetcheckfeed"
	MethodAddLink  = "/main/api-add-link-to-parse-queue"
)

// maxResponseBytes ограничивает ответ API (1000 объявлений).
const maxResponseBytes = 64 << 20

// RequestMeta — обезличенные данные одного HTTP-запроса (без user/token/URL).
type RequestMeta struct {
	Method     string
	Params     map[string]string
	StartedAt  time.Time
	HTTPStatus int
	APICode    int
	Duration   time.Duration
	Rows       int
	Outcome    string
	Error      string
	Attempt    int
}

// APIError — ошибка поставщика (код из JSON/HTTP, без секретов в тексте).
type APIError struct {
	HTTPStatus int
	Code       int
	Message    string
	Params     []string
	Auth       bool
}

func (e *APIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = http.StatusText(e.HTTPStatus)
	}
	return fmt.Sprintf("ads api: http=%d code=%d: %s", e.HTTPStatus, e.Code, msg)
}

// IsAuthError — ошибка авторизации/блокировки/оплаты, требующая паузы.
func IsAuthError(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Auth
}

// IsRateLimit — ответ 429 после исчерпания ретраев.
func IsRateLimit(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Code == 429
}

// ErrPaused — импорт приостановлен владельцем/автопаузой.
var ErrPaused = errors.New("ads import is paused")

// ListingsQuery — параметры /main/api. withphone=0 добавляется всегда.
type ListingsQuery struct {
	CategoryID int
	SourceID   int
	Region     string
	From       time.Time
	To         time.Time
	Limit      int
}

// CheckQuery — параметры /main/apigetcheckfeed.
type CheckQuery struct {
	SourceID int
	From     time.Time
	To       time.Time
	Limit    int
}

// Client — HTTP-клиент ADS API. Токен и user не попадают в логи и ошибки.
type Client struct {
	baseURL    string
	user       string
	token      string
	httpClient *http.Client
	limiter    *Limiter
	log        *slog.Logger
	maxRetries int
	onAttempt  func(RequestMeta)
}

// NewClient создаёт клиент.
func NewClient(cfg Config, limiter *Limiter, log *slog.Logger) *Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	// TLS-проверка сертификатов не отключается (см. требования).
	transport.MaxIdleConns = 4
	transport.MaxIdleConnsPerHost = 2
	return &Client{
		baseURL: strings.TrimRight(cfg.BaseURL, "/"),
		user:    cfg.User,
		token:   cfg.Token,
		httpClient: &http.Client{
			Timeout:   cfg.HTTPTimeout,
			Transport: transport,
		},
		limiter:    limiter,
		log:        log,
		maxRetries: cfg.MaxRetries,
	}
}

// SetAttemptHook задаёт обработчик метаданных каждого запроса (для журнала).
func (c *Client) SetAttemptHook(fn func(RequestMeta)) { c.onAttempt = fn }

func (c *Client) baseParams() url.Values {
	v := url.Values{}
	v.Set("user", c.user)
	v.Set("token", c.token)
	v.Set("format", "json")
	return v
}

// formatAPITime форматирует время в московском времени (UTC+3, без DST).
func formatAPITime(t time.Time) string {
	return t.In(mskLocation).Format("2006-01-02 15:04:05")
}

// urlPattern вырезает полные URL из текстов ошибок: сетевые ошибки Go
// содержат URL запроса с параметрами (user/token), а их нельзя писать в логи.
var urlPattern = regexp.MustCompile(`https?://[^\s"']+`)

// scrubError удаляет URL и секреты из текста ошибки и ограничивает длину.
func (c *Client) scrubError(s string) string {
	s = urlPattern.ReplaceAllString(s, "[url]")
	if c.token != "" {
		s = strings.ReplaceAll(s, c.token, "***")
		s = strings.ReplaceAll(s, url.QueryEscape(c.token), "***")
	}
	if c.user != "" {
		s = strings.ReplaceAll(s, c.user, "***")
		s = strings.ReplaceAll(s, url.QueryEscape(c.user), "***")
	}
	s = strings.ReplaceAll(s, "token=", "token=***")
	s = strings.ReplaceAll(s, "user=", "user=***")
	if len(s) > 500 {
		s = s[:500]
	}
	return s
}

// call выполняет GET с ретраями и rate limiter. Возвращает тело успешного
// ответа (code=200). Ретраи не обходят лимитер: каждый запрос ждёт слот.
func (c *Client) call(ctx context.Context, label, endpoint string, params url.Values, sanitized map[string]string, rowsOf func([]byte) int) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt <= c.maxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := c.limiter.Acquire(ctx); err != nil {
			return nil, err
		}
		q := c.baseParams()
		for k, vs := range params {
			for _, v := range vs {
				q.Add(k, v)
			}
		}
		u := c.baseURL + endpoint + "?" + q.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, fmt.Errorf("ads request build: %w", err)
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "Ocenka-Market/1.0")
		start := time.Now()
		resp, err := c.httpClient.Do(req)
		meta := RequestMeta{Method: label, Params: sanitized, Attempt: attempt, StartedAt: start}
		if err != nil {
			meta.Duration = time.Since(start)
			meta.Outcome = "network"
			meta.Error = c.scrubError(err.Error())
			c.emit(meta)
			lastErr = fmt.Errorf("ads network: %s", c.scrubError(err.Error()))
			if attempt < c.maxRetries {
				if sleepErr := sleepCtx(ctx, networkBackoff(attempt)); sleepErr != nil {
					return nil, sleepErr
				}
				continue
			}
			return nil, lastErr
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
		_ = resp.Body.Close()
		meta.Duration = time.Since(start)
		meta.HTTPStatus = resp.StatusCode
		if readErr != nil {
			meta.Outcome = "network"
			meta.Error = c.scrubError(readErr.Error())
			c.emit(meta)
			lastErr = fmt.Errorf("ads read body: %s", c.scrubError(readErr.Error()))
			if attempt < c.maxRetries {
				if sleepErr := sleepCtx(ctx, networkBackoff(attempt)); sleepErr != nil {
					return nil, sleepErr
				}
				continue
			}
			return nil, lastErr
		}
		if len(body) > maxResponseBytes {
			meta.Outcome = "parse"
			meta.Error = "response too large"
			c.emit(meta)
			return nil, fmt.Errorf("ads response larger than %d bytes", maxResponseBytes)
		}
		var env struct {
			Code            int             `json:"code"`
			Error           string          `json:"error"`
			ParamsWithError []string        `json:"params_with_error"`
			Data            json.RawMessage `json:"data"`
		}
		parseErr := json.Unmarshal(body, &env)
		if parseErr != nil {
			meta.Outcome = "parse"
			meta.Error = c.scrubError(parseErr.Error())
			c.emit(meta)
			return nil, fmt.Errorf("ads invalid json: http=%d: %s", resp.StatusCode, c.scrubError(parseErr.Error()))
		}
		meta.APICode = env.Code
		apiErr := &APIError{
			HTTPStatus: resp.StatusCode,
			Code:       env.Code,
			Message:    c.scrubError(env.Error),
			Params:     env.ParamsWithError,
		}
		switch {
		case resp.StatusCode == http.StatusTooManyRequests || env.Code == 429:
			meta.Outcome = "rate_limit"
			meta.Error = "429"
			c.emit(meta)
			lastErr = &APIError{HTTPStatus: resp.StatusCode, Code: 429, Message: "rate limit"}
			if newInterval, perr := c.limiter.Penalize(ctx); perr == nil && c.log != nil {
				c.log.Warn("ads rate limited: interval increased", "attempt", attempt, "interval_seconds", int(newInterval/time.Second))
			}
			if attempt < c.maxRetries {
				// Следующий Acquire сам выждет увеличенный интервал.
				continue
			}
			return nil, lastErr
		case isAuthCode(resp.StatusCode) || isAuthCode(env.Code):
			apiErr.Auth = true
			meta.Outcome = "auth"
			meta.Error = c.scrubError(apiErr.Error())
			c.emit(meta)
			return nil, apiErr
		case resp.StatusCode >= 400 || (env.Code != 0 && env.Code != 200):
			meta.Outcome = "api_error"
			meta.Error = c.scrubError(apiErr.Error())
			c.emit(meta)
			return nil, apiErr
		default:
			meta.Outcome = "ok"
			if rowsOf != nil {
				meta.Rows = rowsOf(body)
			}
			c.emit(meta)
			_ = c.limiter.Success(ctx)
			return body, nil
		}
	}
	if lastErr == nil {
		lastErr = errors.New("ads request failed")
	}
	return nil, lastErr
}

func (c *Client) emit(m RequestMeta) {
	if c.onAttempt != nil {
		c.onAttempt(m)
	}
}

func networkBackoff(attempt int) time.Duration {
	d := 5 * time.Second
	for i := 0; i < attempt && d < 60*time.Second; i++ {
		d *= 2
	}
	if d > 60*time.Second {
		d = 60 * time.Second
	}
	return d
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func isAuthCode(code int) bool {
	switch code {
	case http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusForbidden, 452, 455:
		return true
	}
	return false
}

// parseRows разбирает data как массив объектов.
func parseRows(body []byte) ([]json.RawMessage, error) {
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("decode ads envelope: %w", err)
	}
	if len(env.Data) == 0 || string(env.Data) == "null" {
		return nil, nil
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(env.Data, &rows); err != nil {
		return nil, fmt.Errorf("decode ads data: %w", err)
	}
	return rows, nil
}

// Listings загружает объявления за интервал [From, To) (withphone=0).
func (c *Client) Listings(ctx context.Context, q ListingsQuery) ([]json.RawMessage, error) {
	p := url.Values{}
	limit := q.Limit
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	p.Set("limit", strconv.Itoa(limit))
	p.Set("sort", "desc")
	// Без withphone=0 Авито и объявления без телефонов не попадают в выдачу.
	p.Set("withphone", "0")
	if q.CategoryID > 0 {
		p.Set("category_id", strconv.Itoa(q.CategoryID))
	}
	if q.SourceID > 0 {
		p.Set("source", strconv.Itoa(q.SourceID))
	}
	if strings.TrimSpace(q.Region) != "" {
		p.Set("city", strings.TrimSpace(q.Region))
	}
	if !q.From.IsZero() {
		p.Set("date1", formatAPITime(q.From))
	}
	if !q.To.IsZero() {
		p.Set("date2", formatAPITime(q.To))
	}
	san := sanitizeParams(q.CategoryID, q.SourceID, q.Region, q.From, q.To, limit)
	body, err := c.call(ctx, "listings", MethodListings, p, san, countRows)
	if err != nil {
		return nil, err
	}
	return parseRows(body)
}

// ScanListings загружает страницу полной выгрузки по возрастанию id
// (параметр startid). API возвращает все версии объявлений с id >= startid,
// включая несколько версий одного объявления; date1/date2 при startid
// игнорируются, поэтому страницы не зависят от 30-минутной задержки ленты.
func (c *Client) ScanListings(ctx context.Context, categoryID int, region string, startID int64, limit int) ([]json.RawMessage, error) {
	p := url.Values{}
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	if startID < 1 {
		startID = 1
	}
	p.Set("limit", strconv.Itoa(limit))
	p.Set("withphone", "0")
	p.Set("startid", strconv.FormatInt(startID, 10))
	san := map[string]string{
		"limit":     strconv.Itoa(limit),
		"withphone": "0",
		"startid":   strconv.FormatInt(startID, 10),
	}
	if categoryID > 0 {
		p.Set("category_id", strconv.Itoa(categoryID))
		san["category_id"] = strconv.Itoa(categoryID)
	}
	if region = strings.TrimSpace(region); region != "" {
		p.Set("city", region)
		san["city"] = region
	}
	body, err := c.call(ctx, "scan", MethodListings, p, san, countRows)
	if err != nil {
		return nil, err
	}
	return parseRows(body)
}

// CheckFeed загружает результаты проверки актуальности.
func (c *Client) CheckFeed(ctx context.Context, q CheckQuery) ([]json.RawMessage, error) {
	p := url.Values{}
	limit := q.Limit
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	p.Set("limit", strconv.Itoa(limit))
	p.Set("sort", "desc")
	if q.SourceID > 0 {
		p.Set("source_id", strconv.Itoa(q.SourceID))
	}
	if !q.From.IsZero() {
		p.Set("date1", formatAPITime(q.From))
	}
	if !q.To.IsZero() {
		p.Set("date2", formatAPITime(q.To))
	}
	san := sanitizeParams(0, q.SourceID, "", q.From, q.To, limit)
	body, err := c.call(ctx, "checkfeed", MethodCheck, p, san, countRows)
	if err != nil {
		return nil, err
	}
	return parseRows(body)
}

// GetOne получает одно объявление по id.
func (c *Client) GetOne(ctx context.Context, id string) (json.RawMessage, error) {
	p := url.Values{}
	p.Set("id", id)
	body, err := c.call(ctx, "getone", MethodGetOne, p, map[string]string{"id": id}, nil)
	if err != nil {
		return nil, err
	}
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("decode getone: %w", err)
	}
	return env.Data, nil
}

// GetParams получает справочник параметров категории.
func (c *Client) GetParams(ctx context.Context, categoryID int) (json.RawMessage, error) {
	p := url.Values{}
	p.Set("category_id", strconv.Itoa(categoryID))
	body, err := c.call(ctx, "params", MethodParams, p, map[string]string{"category_id": strconv.Itoa(categoryID)}, nil)
	if err != nil {
		return nil, err
	}
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("decode params: %w", err)
	}
	return env.Data, nil
}

// AddLink добавляет объявление в очередь парсинга по ссылке.
func (c *Client) AddLink(ctx context.Context, link string) ([]string, error) {
	p := url.Values{}
	p.Set("url", link)
	san := map[string]string{"url": link}
	body, err := c.call(ctx, "add_link", MethodAddLink, p, san, nil)
	if err != nil {
		return nil, err
	}
	var env struct {
		Added []string `json:"added"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("decode add_link: %w", err)
	}
	return env.Added, nil
}

// countRows считает элементы data[] для журнала запросов.
func countRows(body []byte) int {
	rows, err := parseRows(body)
	if err != nil {
		return 0
	}
	return len(rows)
}

func sanitizeParams(categoryID, sourceID int, region string, from, to time.Time, limit int) map[string]string {
	m := map[string]string{"limit": strconv.Itoa(limit), "sort": "desc", "withphone": "0"}
	if categoryID > 0 {
		m["category_id"] = strconv.Itoa(categoryID)
	}
	if sourceID > 0 {
		m["source"] = strconv.Itoa(sourceID)
	}
	if strings.TrimSpace(region) != "" {
		m["city"] = strings.TrimSpace(region)
	}
	if !from.IsZero() {
		m["date1"] = formatAPITime(from)
	}
	if !to.IsZero() {
		m["date2"] = formatAPITime(to)
	}
	return m
}
