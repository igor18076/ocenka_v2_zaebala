package api

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"ocenka/libs/go/authz"
	"ocenka/libs/go/httpx"
	"ocenka/libs/go/oidcx"
	"ocenka/services/core/internal/store"
)

const (
	stateCookieName = "ocenka_oidc_state"
	stateCookieTTL  = 10 * time.Minute
)

type loginState struct {
	State    string `json:"s"`
	Verifier string `json:"v"`
	Next     string `json:"n"`
	Tenant   string `json:"t"`
	// Redirect — redirect_uri, выбранный на /auth/login (HTTP или HTTPS).
	// На callback обмен кода идёт с тем же значением; допускаются только
	// настроенные URL (OIDC_REDIRECT_URL / OIDC_REDIRECT_URL_HTTPS).
	Redirect string `json:"r,omitempty"`
	Exp      int64  `json:"e"`
}

// requestIsHTTPS сообщает, пришёл ли запрос по HTTPS (напрямую или через
// Caddy с X-Forwarded-Proto: https).
func requestIsHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	proto := r.Header.Get("X-Forwarded-Proto")
	if i := strings.IndexByte(proto, ','); i >= 0 {
		proto = proto[:i]
	}
	return strings.EqualFold(strings.TrimSpace(proto), "https")
}

// oidcRedirectForRequest выбирает redirect_uri по схеме запроса. Если
// HTTPS-вариант не настроен, всегда используется основной OIDC_REDIRECT_URL.
func (s *Server) oidcRedirectForRequest(r *http.Request) string {
	if requestIsHTTPS(r) && strings.TrimSpace(s.cfg.OIDCRedirectURLHTTPS) != "" {
		return strings.TrimSpace(s.cfg.OIDCRedirectURLHTTPS)
	}
	return s.cfg.OIDCRedirectURL
}

// allowedOIDCRedirect проверяет redirect из подписанной state-cookie: обмен
// кода разрешён только на настроенные redirect_uri (защита от подмены).
func (s *Server) allowedOIDCRedirect(redirect string) string {
	redirect = strings.TrimSpace(redirect)
	if redirect != "" && (redirect == s.cfg.OIDCRedirectURL ||
		(s.cfg.OIDCRedirectURLHTTPS != "" && redirect == s.cfg.OIDCRedirectURLHTTPS)) {
		return redirect
	}
	return s.cfg.OIDCRedirectURL
}

// handleLogin начинает OIDC Authorization Code + PKCE.
//
// Организация может быть выбрана заранее (?tenant=<uuid>); если параметр не
// задан, на шаге callback выбирается первое активное членство пользователя
// (запрос к control), а активную организацию можно сменить после входа.
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request, _ authz.Principal, _ store.RequestMeta) {
	tenant := strings.TrimSpace(r.URL.Query().Get("tenant"))
	if tenant == "" {
		tenant = s.cfg.DefaultTenantID
	}
	// Пустой tenant допустим: он будет разрешён на callback по членству.
	state, err := oidcx.NewState()
	if err != nil {
		s.fail(w, r, httpx.Internal(err))
		return
	}
	verifier, err := oidcx.NewPKCEVerifier()
	if err != nil {
		s.fail(w, r, httpx.Internal(err))
		return
	}
	redirect := s.oidcRedirectForRequest(r)
	payload, err := json.Marshal(loginState{
		State: state, Verifier: verifier, Next: safeNext(r.URL.Query().Get("next")),
		Tenant: tenant, Redirect: redirect, Exp: time.Now().Add(stateCookieTTL).Unix(),
	})
	if err != nil {
		s.fail(w, r, httpx.Internal(err))
		return
	}
	value := base64.RawURLEncoding.EncodeToString(payload)
	http.SetCookie(w, &http.Cookie{
		Name:     stateCookieName,
		Value:    s.signCookie(value),
		Path:     "/",
		HttpOnly: true,
		Secure:   s.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(stateCookieTTL.Seconds()),
	})
	httpx.NoStore(w)
	http.Redirect(w, r, s.oidc.AuthCodeURLFor(state, verifier, redirect), http.StatusFound)
}

// handleCallback завершает вход: обмен кода, создание сессии в control,
// установка cookie ocenka_session. Токены не попадают в URL.
func (s *Server) handleCallback(w http.ResponseWriter, r *http.Request, _ authz.Principal, _ store.RequestMeta) {
	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")
	if code == "" || state == "" {
		s.fail(w, r, httpx.Unauthorized("invalid_callback", "Отсутствуют параметры code/state"))
		return
	}
	cookie, err := r.Cookie(stateCookieName)
	if err != nil || cookie.Value == "" {
		s.fail(w, r, httpx.Unauthorized("invalid_state", "Нет cookie состояния входа"))
		return
	}
	value, ok := s.verifyCookie(cookie.Value)
	if !ok {
		s.fail(w, r, httpx.Unauthorized("invalid_state", "Подпись состояния входа неверна"))
		return
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		s.fail(w, r, httpx.Unauthorized("invalid_state", "Состояние входа повреждено"))
		return
	}
	var stored loginState
	if err := json.Unmarshal(raw, &stored); err != nil {
		s.fail(w, r, httpx.Unauthorized("invalid_state", "Состояние входа повреждено"))
		return
	}
	if stored.Exp < time.Now().Unix() {
		s.fail(w, r, httpx.Unauthorized("state_expired", "Время входа истекло, попробуйте снова"))
		return
	}
	if stored.State == "" || stored.State != state {
		s.fail(w, r, httpx.Unauthorized("invalid_state", "state не совпадает"))
		return
	}

	claims, err := s.oidc.ExchangeFor(r.Context(), code, stored.Verifier, s.allowedOIDCRedirect(stored.Redirect))
	if err != nil {
		s.log.Warn("oidc exchange failed", "error", err)
		s.fail(w, r, httpx.Unauthorized("oidc_exchange_failed", "Не удалось подтвердить вход у провайдера"))
		return
	}
	tenant := stored.Tenant
	if tenant == "" {
		tenant = s.cfg.DefaultTenantID
	}
	if tenant == "" {
		// Организация не выбрана явно: берём организацию по умолчанию из
		// подтверждённого членства (первое активное). Пользователь может
		// переключить активную организацию после входа.
		resolved, derr := s.control.DefaultTenant(r.Context(), claims, s.cfg.OIDCIssuer)
		if derr != nil {
			s.log.Warn("default tenant resolve failed", "error", derr)
			s.fail(w, r, derr)
			return
		}
		tenant = resolved
	}
	if tenant == "" {
		s.fail(w, r, httpx.Unauthorized("tenant_required",
			"Организация не выбрана: повторите вход с параметром tenant"))
		return
	}
	session, err := s.control.CreateSession(r.Context(), claims, s.cfg.OIDCIssuer, tenant,
		clientIP(r), r.UserAgent())
	if err != nil {
		s.log.Warn("control session create failed", "error", err)
		s.fail(w, r, err)
		return
	}

	expires := time.Now().Add(8 * time.Hour)
	if parsed, err := time.Parse(time.RFC3339, session.ExpiresAt); err == nil {
		expires = parsed
	}
	s.setSessionCookie(w, session.Token, expires)
	http.SetCookie(w, &http.Cookie{
		Name: stateCookieName, Value: "", Path: "/", HttpOnly: true,
		Secure: s.cfg.CookieSecure, SameSite: http.SameSiteLaxMode, MaxAge: -1,
	})
	httpx.NoStore(w)
	http.Redirect(w, r, stored.Next, http.StatusFound)
}

// handleLogout отзывает сессию и удаляет cookie.
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	session := sessionFrom(r.Context())
	if token, ok := tokenFromRequest(r, s.cfg.SessionCookieName); ok {
		if err := s.control.RevokeSession(r.Context(), token, "user_logout"); err != nil {
			s.log.Warn("session revoke failed", "error", err)
		}
	}
	if session != nil && p.TenantID != uuid.Nil {
		actor := p.ActorID
		s.store.InsertAuditStandalone(r.Context(), p.TenantID, store.AuditInput{
			ActorID: &actor, Action: "auth.logout", TargetType: "session",
			TargetID: session.SessionID.String(), RequestID: meta.RequestID, IP: meta.IP,
		})
	}
	s.clearSessionCookie(w)
	httpx.NoStore(w)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) setSessionCookie(w http.ResponseWriter, token string, expires time.Time) {
	maxAge := int(time.Until(expires).Seconds())
	if maxAge <= 0 {
		maxAge = 3600
	}
	http.SetCookie(w, &http.Cookie{
		Name:     s.cfg.SessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
		Expires:  expires,
		MaxAge:   maxAge,
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     s.cfg.SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   s.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

// safeNext разрешает только относительный путь внутри приложения.
func safeNext(raw string) string {
	if raw == "" {
		return "/"
	}
	u, err := url.Parse(raw)
	if err != nil || u.IsAbs() || u.Host != "" || !strings.HasPrefix(u.Path, "/") ||
		strings.HasPrefix(u.Path, "//") {
		return "/"
	}
	return u.RequestURI()
}
