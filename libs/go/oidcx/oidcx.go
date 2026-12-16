// Package oidcx — OIDC Authorization Code + PKCE через внешний провайдер (Dex).
// Собственный криптографический протокол не реализуется.
package oidcx

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// Claims — проверенные утверждения ID token (минимально необходимые).
type Claims struct {
	Subject string `json:"sub"`
	Email   string `json:"email"`
	Name    string `json:"name"`
	// Dex отдаёт группы в поле groups при соответствующей настройке.
	Groups []string `json:"groups"`
}

// Provider — обёртка над OIDC провайдером и oauth2 конфигурацией.
type Provider struct {
	verifier *oidc.IDTokenVerifier
	cfg      oauth2.Config
	endpoint oauth2.Endpoint
}

// discoveryDoc — минимально необходимые поля discovery-документа.
type discoveryDoc struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
}

// NewFromEnv выбирает схему инициализации:
//   - если задан OIDC_INTERNAL_BASE — split-horizon (issuer для браузера,
//     discovery/token/jwks по внутреннему адресу);
//   - иначе обычный New (issuer доступен одинаково отовсюду).
func NewFromEnv(ctx context.Context, issuer, clientID, clientSecret, redirectURL string) (*Provider, error) {
	if internal := strings.TrimSpace(os.Getenv("OIDC_INTERNAL_BASE")); internal != "" {
		return NewSplit(ctx, issuer, internal, clientID, clientSecret, redirectURL)
	}
	return New(ctx, issuer, clientID, clientSecret, redirectURL)
}

// NewSplit инициализирует провайдера в схеме split-horizon:
// браузер видит issuer (публичный адрес), а сервис ходит за discovery, токеном
// и ключами по internalBase. Это стандартный подход, когда публичное имя
// недоступно из контейнерной сети (localhost, firewall).
//
// Проверка ID token выполняется относительно публичного issuer: именно он
// попадает в claim `iss`, поэтому подмена только транспорта не ослабляет проверку.
func NewSplit(ctx context.Context, issuer, internalBase, clientID, clientSecret, redirectURL string) (*Provider, error) {
	issuerURL, err := url.Parse(issuer)
	if err != nil {
		return nil, fmt.Errorf("parse issuer: %w", err)
	}
	base := strings.TrimRight(internalBase, "/")
	issuerPath := strings.TrimRight(issuerURL.Path, "/")
	discoveryURL := base + issuerPath + "/.well-known/openid-configuration"

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discoveryURL, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("oidc discovery (%s): %w", discoveryURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("oidc discovery (%s): status %d", discoveryURL, resp.StatusCode)
	}
	var doc discoveryDoc
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return nil, fmt.Errorf("decode oidc discovery: %w", err)
	}
	if doc.Issuer != issuer {
		return nil, fmt.Errorf("oidc discovery issuer mismatch: provider says %q, expected %q", doc.Issuer, issuer)
	}
	if doc.AuthorizationEndpoint == "" || doc.TokenEndpoint == "" || doc.JWKSURI == "" {
		return nil, fmt.Errorf("oidc discovery is incomplete (authorization/token/jwks endpoints)")
	}

	tokenURL := rewriteHost(doc.TokenEndpoint, issuerURL, base)
	jwksURL := rewriteHost(doc.JWKSURI, issuerURL, base)

	keySet := oidc.NewRemoteKeySet(ctx, jwksURL)
	return &Provider{
		verifier: oidc.NewVerifier(issuer, keySet, &oidc.Config{ClientID: clientID}),
		cfg: oauth2.Config{
			ClientID:     clientID,
			ClientSecret: clientSecret,
			// Браузер идёт на публичный authorization endpoint.
			Endpoint: oauth2.Endpoint{
				AuthURL:  doc.AuthorizationEndpoint,
				TokenURL: tokenURL,
			},
			RedirectURL: redirectURL,
			Scopes:      []string{oidc.ScopeOpenID, "profile", "email", "groups"},
		},
		endpoint: oauth2.Endpoint{AuthURL: doc.AuthorizationEndpoint, TokenURL: tokenURL},
	}, nil
}

// rewriteHost заменяет схему и хост публичного URL на внутренний базовый адрес,
// сохраняя путь и query.
func rewriteHost(publicURL string, issuerURL *url.URL, internalBase string) string {
	u, err := url.Parse(publicURL)
	if err != nil {
		return publicURL
	}
	base, err := url.Parse(internalBase)
	if err != nil {
		return publicURL
	}
	u.Scheme = base.Scheme
	u.Host = base.Host
	return u.String()
}

// New инициализирует провайдер (discovery документа).
func New(ctx context.Context, issuer, clientID, clientSecret, redirectURL string) (*Provider, error) {
	pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	provider, err := oidc.NewProvider(pctx, issuer)
	if err != nil {
		return nil, fmt.Errorf("oidc discovery (%s): %w", issuer, err)
	}
	return &Provider{
		verifier: provider.Verifier(&oidc.Config{ClientID: clientID}),
		cfg: oauth2.Config{
			ClientID:     clientID,
			ClientSecret: clientSecret,
			Endpoint:     provider.Endpoint(),
			RedirectURL:  redirectURL,
			Scopes:       []string{oidc.ScopeOpenID, "profile", "email", "groups"},
		},
		endpoint: provider.Endpoint(),
	}, nil
}

// NewVerifierOnly создаёт провайдера без client secret (только проверка токенов).
func NewVerifierOnly(ctx context.Context, issuer, clientID string) (*Provider, error) {
	provider, err := oidc.NewProvider(ctx, issuer)
	if err != nil {
		return nil, fmt.Errorf("oidc discovery (%s): %w", issuer, err)
	}
	return &Provider{verifier: provider.Verifier(&oidc.Config{ClientID: clientID})}, nil
}

// NewState и NewPKCEVerifier генерируют случайные значения для state/verifier.
func NewState() (string, error) { return randomURLSafe(32) }

// NewPKCEVerifier генерирует code_verifier по RFC 7636.
func NewPKCEVerifier() (string, error) { return randomURLSafe(64) }

// Challenge считает S256 code_challenge.
func Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// AuthCodeURL формирует URL авторизации с PKCE.
func (p *Provider) AuthCodeURL(state, verifier string) string {
	return p.cfg.AuthCodeURL(state,
		oauth2.SetAuthURLParam("code_challenge", Challenge(verifier)),
		oauth2.SetAuthURLParam("code_challenge_method", "S256"),
	)
}

// withRedirect возвращает копию провайдера с другим redirect_uri. Это нужно,
// когда приложение доступно и по HTTP, и по HTTPS: redirect_uri выбирается по
// схеме входящего запроса, а Dex разрешает оба URL. Исходный Provider не
// мутируется (безопасно для конкурентных запросов).
func (p *Provider) withRedirect(redirectURL string) *Provider {
	redirectURL = strings.TrimSpace(redirectURL)
	if redirectURL == "" || redirectURL == p.cfg.RedirectURL {
		return p
	}
	cp := *p
	cp.cfg.RedirectURL = redirectURL
	return &cp
}

// AuthCodeURLFor — AuthCodeURL с явным redirect_uri (например, HTTPS).
func (p *Provider) AuthCodeURLFor(state, verifier, redirectURL string) string {
	return p.withRedirect(redirectURL).AuthCodeURL(state, verifier)
}

// ExchangeFor — Exchange с явным redirect_uri; должен совпадать с тем, что
// был передан в AuthCodeURLFor.
func (p *Provider) ExchangeFor(ctx context.Context, code, verifier, redirectURL string) (*Claims, error) {
	return p.withRedirect(redirectURL).Exchange(ctx, code, verifier)
}

// Exchange обменивает код на проверенный ID token и утверждения.
func (p *Provider) Exchange(ctx context.Context, code, verifier string) (*Claims, error) {
	tok, err := p.cfg.Exchange(ctx, code, oauth2.SetAuthURLParam("code_verifier", verifier))
	if err != nil {
		return nil, fmt.Errorf("code exchange: %w", err)
	}
	rawID, ok := tok.Extra("id_token").(string)
	if !ok || rawID == "" {
		return nil, fmt.Errorf("no id_token in token response")
	}
	idToken, err := p.verifier.Verify(ctx, rawID)
	if err != nil {
		return nil, fmt.Errorf("verify id_token: %w", err)
	}
	var claims Claims
	if err := idToken.Claims(&claims); err != nil {
		return nil, fmt.Errorf("decode id_token claims: %w", err)
	}
	if claims.Subject == "" {
		return nil, fmt.Errorf("id_token has empty subject")
	}
	return &claims, nil
}

func randomURLSafe(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
