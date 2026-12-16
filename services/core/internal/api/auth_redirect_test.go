package api

import (
	"net/http/httptest"
	"testing"

	"ocenka/services/core/internal/config"
)

func TestOIDCRedirectSelection(t *testing.T) {
	s := &Server{cfg: &config.Config{
		OIDCRedirectURL:      "http://192.168.0.28:8080/api/v1/auth/callback",
		OIDCRedirectURLHTTPS: "https://192.168.0.28:8443/api/v1/auth/callback",
	}}

	plain := httptest.NewRequest("GET", "http://192.168.0.28:8080/api/v1/auth/login", nil)
	if got := s.oidcRedirectForRequest(plain); got != s.cfg.OIDCRedirectURL {
		t.Fatalf("http redirect = %q", got)
	}
	if requestIsHTTPS(plain) {
		t.Fatal("plain request must not be HTTPS")
	}

	proxied := httptest.NewRequest("GET", "http://192.168.0.28:8443/api/v1/auth/login", nil)
	proxied.Header.Set("X-Forwarded-Proto", "https")
	if !requestIsHTTPS(proxied) {
		t.Fatal("X-Forwarded-Proto=https must be HTTPS")
	}
	if got := s.oidcRedirectForRequest(proxied); got != s.cfg.OIDCRedirectURLHTTPS {
		t.Fatalf("https redirect = %q", got)
	}

	// На callback принимаются только настроенные redirect_uri.
	if got := s.allowedOIDCRedirect(s.cfg.OIDCRedirectURLHTTPS); got != s.cfg.OIDCRedirectURLHTTPS {
		t.Fatalf("allowed https = %q", got)
	}
	if got := s.allowedOIDCRedirect("https://evil.example/cb"); got != s.cfg.OIDCRedirectURL {
		t.Fatalf("unexpected redirect accepted: %q", got)
	}
	if got := s.allowedOIDCRedirect(""); got != s.cfg.OIDCRedirectURL {
		t.Fatalf("empty redirect fallback = %q", got)
	}

	// Без HTTPS-настройки HTTPS-запрос использует основной redirect.
	s2 := &Server{cfg: &config.Config{OIDCRedirectURL: s.cfg.OIDCRedirectURL}}
	if got := s2.oidcRedirectForRequest(proxied); got != s.cfg.OIDCRedirectURL {
		t.Fatalf("fallback without https config = %q", got)
	}
	if got := s2.allowedOIDCRedirect(s.cfg.OIDCRedirectURLHTTPS); got != s.cfg.OIDCRedirectURL {
		t.Fatalf("https must not be accepted without config: %q", got)
	}
}
