// Package federation exchanges a verified operator login token for a request-scoped
// Action Service token. It deliberately has no router or global token-cache dependency.
package federation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/app/appconfig"
	"github.com/agentydragon/ducktape/agentplane/app/internal/auth"
	"github.com/agentydragon/ducktape/agentplane/app/internal/auth/session"
	"github.com/agentydragon/ducktape/agentplane/identity/operator"
	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const (
	modeExchange        = "exchange"
	profileAuthentik    = "authentik"
	profileDex          = "dex"
	clientAssertionType = "urn:ietf:params:oauth:client-assertion-type:jwt-bearer"
	requestTimeout      = 10 * time.Second
)

// ProviderConfig pins one token issuer and audience.
type ProviderConfig struct {
	Issuer       string
	Audience     string
	JWKSURI      string
	TokenProfile string
}

// SessionLoginRow is implemented by *auth.SessionRow. WithLockedLogin must serialize callback
// execution with refresh-token rotation and logout for that browser session.
type SessionLoginRow interface {
	Login(context.Context) (*session.Login, error)
	WithLockedLogin(context.Context, func(*session.Login) (*session.Login, error)) error
}

var _ SessionLoginRow = (*auth.SessionRow)(nil)

// FederationError is a fixed public error code and HTTP status. It never contains provider text
// or token material.
type FederationError struct {
	Code   string
	Status int
}

func (e *FederationError) Error() string { return e.Code }

// UpstreamError describes an identity-provider or Action Service request failure using a
// credential-free URL and the error shape only.
type UpstreamError struct {
	Method         string
	URL            string
	UpstreamStatus int
	ErrorType      string
}

func (e *UpstreamError) Error() string {
	if e.UpstreamStatus != 0 {
		return fmt.Sprintf("upstream %s %s returned status %d", e.Method, e.URL, e.UpstreamStatus)
	}
	return fmt.Sprintf("upstream %s %s failed: %s", e.Method, e.URL, e.ErrorType)
}

// Client verifies the current operator login and mints one target token per exchange call.
type Client struct {
	settings     *appconfig.ActionFederation
	loginIssuer  string
	clientID     string
	clientSecret string
	renewBefore  time.Duration
	// exchangeEndpoint is the token exchange URL; empty means direct mode.
	exchangeEndpoint string
	tokenURL         string
	tokenURLMu       sync.Mutex
	httpClient       *http.Client
	login            *tokenVerifier
	target           *tokenVerifier
	now              func() time.Time
}

// New validates federation settings and prepares lazy verifiers. Issuer, audience and JWKS values are independently
// pinned for the login and target token; direct mode still checks both profiles. Login-provider discovery is deferred
// until a refresh token is needed.
func New(settings *appconfig.ActionFederation, baseClient *http.Client, loginOIDC auth.OIDCConfig) (*Client, error) {
	if err := validateConfig(settings, loginOIDC); err != nil {
		return nil, err
	}
	var httpClient *http.Client
	if baseClient == nil {
		httpClient = &http.Client{}
	} else {
		clientCopy := *baseClient
		httpClient = &clientCopy
	}
	httpClient.Timeout = requestTimeout
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	login, err := newTokenVerifier(ProviderConfig{
		Issuer: loginOIDC.Issuer, Audience: loginOIDC.ClientID, JWKSURI: settings.GetLoginJwksUri(),
		TokenProfile: string(operator.ProfileFromConfig(settings.GetLoginProfile(), settings.GetLoginTokenProfile())),
	}, httpClient)
	if err != nil {
		return nil, fmt.Errorf("invalid login token verifier settings: %w", err)
	}
	target := settings.GetTarget()
	targetVerifier, err := newTokenVerifier(ProviderConfig{
		Issuer: target.GetIssuer(), Audience: target.GetAudience(), JWKSURI: target.GetJwksUri(),
		TokenProfile: string(operator.ProfileFromConfig(target.GetProfile(), target.GetTokenProfile())),
	}, httpClient)
	if err != nil {
		return nil, fmt.Errorf("invalid target token verifier settings: %w", err)
	}
	return &Client{
		settings: settings, loginIssuer: loginOIDC.Issuer, clientID: loginOIDC.ClientID,
		clientSecret:     loginOIDC.ClientSecret,
		renewBefore:      time.Duration(loginOIDC.TokenRenewBeforeSeconds) * time.Second,
		exchangeEndpoint: exchangeEndpoint(settings),
		httpClient:       httpClient, login: login, target: targetVerifier, now: time.Now,
	}, nil
}

// Exchange returns a fresh Action Service bearer bound to the operator session in row.
func (c *Client) Exchange(ctx context.Context, row SessionLoginRow) (string, error) {
	if row == nil {
		return "", federationError("operator_reauthentication_required", http.StatusUnauthorized)
	}
	login, err := c.currentLogin(ctx, row)
	if err != nil {
		return "", err
	}
	if login.Issuer != c.loginIssuer || login.Tokens == nil {
		return "", federationError("operator_reauthentication_required", http.StatusForbidden)
	}
	if !login.Tokens.ExpiresAt.After(c.now()) {
		return "", federationError("operator_reauthentication_required", http.StatusUnauthorized)
	}
	loginToken := login.Tokens.AccessToken
	loginPrincipal, err := c.login.verify(ctx, loginToken, c.now())
	if err != nil {
		return "", err
	}
	if loginPrincipal.Issuer != login.Issuer || loginPrincipal.Subject != login.Subject {
		return "", federationError("operator_federation_identity_mismatch", http.StatusForbidden)
	}

	accessToken := loginToken
	if c.exchangeEndpoint != "" {
		accessToken, err = c.exchangeToken(ctx, loginToken)
		if err != nil {
			return "", err
		}
	}
	targetPrincipal, err := c.target.verify(ctx, accessToken, c.now())
	if err != nil {
		return "", err
	}
	if targetPrincipal.Subject != loginPrincipal.Subject {
		return "", federationError("operator_federation_identity_mismatch", http.StatusForbidden)
	}
	return accessToken, nil
}

func (c *Client) currentLogin(ctx context.Context, row SessionLoginRow) (*session.Login, error) {
	login, err := row.Login(ctx)
	if err != nil {
		return nil, fmt.Errorf("read operator login: %w", err)
	}
	if login == nil {
		return nil, federationError("operator_reauthentication_required", http.StatusUnauthorized)
	}
	if login.Issuer != c.loginIssuer || login.Tokens == nil || login.Tokens.RefreshToken == "" {
		return login, nil
	}
	if login.Tokens.ExpiresAt.Sub(c.now()) > c.renewBefore {
		return login, nil
	}
	var held *session.Login
	var refreshErr error
	err = row.WithLockedLogin(ctx, func(current *session.Login) (*session.Login, error) {
		if current == nil {
			held = nil
			return nil, nil
		}
		held = current
		if current.Issuer != c.loginIssuer || current.Tokens == nil || current.Tokens.RefreshToken == "" ||
			current.Tokens.ExpiresAt.Sub(c.now()) > c.renewBefore {
			return current, nil
		}
		updated, refused, err := c.refresh(ctx, current.Tokens.RefreshToken)
		if err != nil {
			return current, err
		}
		if refused {
			refreshErr = federationError("operator_reauthentication_required", http.StatusUnauthorized)
			held = nil
			return nil, nil
		}
		held = &session.Login{
			Issuer: current.Issuer, Subject: current.Subject, Username: current.Username, Tokens: updated,
		}
		return held, nil
	})
	if err != nil {
		return nil, err
	}
	if refreshErr != nil {
		return nil, refreshErr
	}
	if held == nil {
		return nil, federationError("operator_reauthentication_required", http.StatusUnauthorized)
	}
	return held, nil
}

func (c *Client) refresh(ctx context.Context, refreshToken string) (*session.Tokens, bool, error) {
	tokenURL, err := c.loginTokenURL(ctx)
	if err != nil {
		return nil, false, err
	}
	config := oauth2.Config{
		ClientID: c.clientID, ClientSecret: c.clientSecret,
		Endpoint: oauth2.Endpoint{TokenURL: tokenURL, AuthStyle: oauth2.AuthStyleInHeader},
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, c.httpClient)
	refreshed, err := config.TokenSource(ctx, &oauth2.Token{RefreshToken: refreshToken}).Token()
	if err != nil {
		var retrieveErr *oauth2.RetrieveError
		if errors.As(err, &retrieveErr) {
			status := retrieveErr.Response.StatusCode
			if (status == http.StatusBadRequest || status == http.StatusUnauthorized) && retrieveErr.ErrorCode != "" {
				return nil, true, nil
			}
			if status < 200 || status >= 300 {
				req, _ := http.NewRequest(http.MethodPost, tokenURL, nil)
				return nil, false, upstreamError(req, status, "HTTPStatusError")
			}
			return nil, false, federationError("operator_federation_exchange_failed", http.StatusBadGateway)
		}
		var requestErr *url.Error
		if errors.As(err, &requestErr) {
			req, _ := http.NewRequest(http.MethodPost, tokenURL, nil)
			return nil, false, upstreamError(req, 0, errorType(err))
		}
		return nil, false, federationError("operator_federation_exchange_failed", http.StatusBadGateway)
	}
	// Preserve the application's absolute-expiry support and strict lifetime validation.
	body, err := json.Marshal(map[string]any{
		"access_token": refreshed.AccessToken, "refresh_token": refreshed.RefreshToken,
		"expires_at": refreshed.Extra("expires_at"), "expires_in": refreshed.Extra("expires_in"),
	})
	if err != nil {
		return nil, false, federationError("operator_federation_exchange_failed", http.StatusBadGateway)
	}
	token, err := parseTokenResponse(body, c.now())
	if err != nil || !token.ExpiresAt.After(c.now()) {
		return nil, false, federationError("operator_federation_exchange_failed", http.StatusBadGateway)
	}
	return token, false, nil
}

func (c *Client) loginTokenURL(ctx context.Context) (string, error) {
	c.tokenURLMu.Lock()
	defer c.tokenURLMu.Unlock()
	if c.tokenURL != "" {
		return c.tokenURL, nil
	}
	discoveryCtx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	provider, err := oidc.NewProvider(oidc.ClientContext(discoveryCtx, c.httpClient), c.loginIssuer)
	if err != nil {
		return "", federationError("operator_federation_exchange_failed", http.StatusBadGateway)
	}
	tokenURL := provider.Endpoint().TokenURL
	if !validTokenEndpoint(tokenURL) {
		return "", federationError("operator_federation_exchange_failed", http.StatusBadGateway)
	}
	c.tokenURL = tokenURL
	return tokenURL, nil
}

func (c *Client) exchangeToken(ctx context.Context, loginToken string) (string, error) {
	form := url.Values{
		"client_id":             {c.settings.GetTarget().GetAudience()},
		"grant_type":            {"client_credentials"},
		"client_assertion_type": {clientAssertionType},
		"client_assertion":      {loginToken},
		"scope":                 {c.settings.GetScope()},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.exchangeEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", federationError("operator_federation_exchange_failed", http.StatusBadGateway)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	response, err := c.httpClient.Do(req)
	if err != nil {
		return "", upstreamError(req, 0, errorType(err))
	}
	defer response.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if readErr != nil {
		return "", upstreamError(req, 0, errorType(readErr))
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", upstreamError(req, response.StatusCode, "HTTPStatusError")
	}
	var token tokenResponse
	if err := json.Unmarshal(body, &token); err != nil || strings.TrimSpace(token.AccessToken) == "" {
		return "", federationError("operator_federation_exchange_failed", http.StatusBadGateway)
	}
	if !strings.EqualFold(token.TokenType, "Bearer") {
		return "", tokenInvalid()
	}
	return token.AccessToken, nil
}

type tokenResponse struct {
	AccessToken  string          `json:"access_token"`
	TokenType    string          `json:"token_type"`
	ExpiresIn    json.Number     `json:"expires_in"`
	ExpiresAt    json.RawMessage `json:"expires_at"`
	RefreshToken string          `json:"refresh_token"`
}

func parseTokenResponse(body []byte, now time.Time) (*session.Tokens, error) {
	var token tokenResponse
	if err := json.Unmarshal(body, &token); err != nil || strings.TrimSpace(token.AccessToken) == "" {
		return nil, errors.New("invalid token response")
	}
	expiresAt, err := tokenExpiry(token, now)
	if err != nil {
		return nil, err
	}
	return &session.Tokens{
		AccessToken: token.AccessToken, ExpiresAt: expiresAt,
		RefreshToken: token.RefreshToken,
	}, nil
}

func tokenExpiry(token tokenResponse, now time.Time) (time.Time, error) {
	if len(token.ExpiresAt) > 0 && string(token.ExpiresAt) != "null" {
		if token.ExpiresAt[0] == '"' {
			var text string
			if json.Unmarshal(token.ExpiresAt, &text) != nil {
				return time.Time{}, errors.New("invalid token expiry")
			}
			parsed, err := time.Parse(time.RFC3339Nano, text)
			if err != nil {
				return time.Time{}, errors.New("invalid token expiry")
			}
			return parsed, nil
		}
		var number json.Number
		if json.Unmarshal(token.ExpiresAt, &number) != nil {
			return time.Time{}, errors.New("invalid token expiry")
		}
		seconds, err := number.Float64()
		maxSeconds := float64(math.MaxInt64 / int64(time.Second))
		minSeconds := float64(math.MinInt64 / int64(time.Second))
		if err != nil || math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds >= maxSeconds || seconds <= minSeconds {
			return time.Time{}, errors.New("invalid token expiry")
		}
		wholeSeconds := math.Floor(seconds)
		nanoseconds := int64((seconds - wholeSeconds) * float64(time.Second))
		return time.Unix(int64(wholeSeconds), nanoseconds), nil
	}
	expiresIn, err := token.ExpiresIn.Int64()
	maxSeconds := int64(math.MaxInt64 / int64(time.Second))
	if err != nil || expiresIn <= 0 || expiresIn > maxSeconds {
		return time.Time{}, errors.New("invalid token lifetime")
	}
	return now.Add(time.Duration(expiresIn) * time.Second), nil
}

// exchangeEndpoint returns the token exchange URL, or "" in direct mode. It prefers the exchange/direct oneof over
// the deprecated mode string.
// CLEANUP(added 2026-12-17): drop the mode fallback once mode and token_endpoint are reserved.
func exchangeEndpoint(settings *appconfig.ActionFederation) string {
	switch {
	case settings.GetExchange() != nil:
		return settings.GetExchange().GetTokenEndpoint()
	case settings.GetDirect() != nil:
		return ""
	case settings.GetMode() == modeExchange:
		return settings.GetTokenEndpoint()
	default:
		return ""
	}
}

// validateConfig holds what config.proto can't state: URL shapes and the login OIDC inputs.
func validateConfig(settings *appconfig.ActionFederation, login auth.OIDCConfig) error {
	if !validServiceURL(settings.GetServiceUrl()) {
		return errors.New("action_federation.service_url must be an HTTP(S) endpoint URL without credentials, query, or fragment")
	}
	if !validIssuerOrJWKSURL(login.Issuer) || strings.TrimSpace(login.ClientID) == "" || login.ClientSecret == "" {
		return errors.New("login OIDC issuer, client ID, and client secret are required")
	}
	if !validIssuerOrJWKSURL(settings.GetLoginJwksUri()) {
		return errors.New("action_federation.login_jwks_uri must be an HTTPS URL, or HTTP on loopback")
	}
	if endpoint := exchangeEndpoint(settings); endpoint != "" && !validTokenEndpoint(endpoint) {
		return errors.New("action_federation.token_endpoint must be an HTTPS URL, or HTTP on loopback, without credentials, query, or fragment")
	}
	maxDurationSeconds := int64(^uint64(0)>>1) / int64(time.Second)
	if login.TokenRenewBeforeSeconds < 0 || int64(login.TokenRenewBeforeSeconds) > maxDurationSeconds {
		return errors.New("OIDC token renewal threshold is outside the supported duration range")
	}
	return nil
}

func validateProvider(provider ProviderConfig) error {
	if !validIssuerOrJWKSURL(provider.Issuer) {
		return errors.New("issuer must be HTTPS, or HTTP on loopback")
	}
	if strings.TrimSpace(provider.Audience) == "" {
		return errors.New("audience must not be blank")
	}
	if !validIssuerOrJWKSURL(provider.JWKSURI) {
		return errors.New("jwks_uri must be HTTPS, or HTTP on loopback")
	}
	if provider.TokenProfile != profileAuthentik && provider.TokenProfile != profileDex {
		return errors.New("token_profile must be authentik or dex")
	}
	return nil
}

func validServiceURL(raw string) bool {
	parsed, err := url.Parse(raw)
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != "" &&
		parsed.User == nil && parsed.RawQuery == "" && parsed.Fragment == "" && !strings.Contains(raw, "#")
}

func validTokenEndpoint(raw string) bool {
	parsed, err := url.Parse(raw)
	return err == nil && (parsed.Scheme == "https" || parsed.Scheme == "http" && loopback(parsed.Hostname())) &&
		parsed.Host != "" && parsed.User == nil && parsed.RawQuery == "" && parsed.Fragment == "" && !strings.Contains(raw, "#")
}

func validIssuerOrJWKSURL(raw string) bool {
	parsed, err := url.Parse(raw)
	return err == nil && (parsed.Scheme == "https" || parsed.Scheme == "http" && loopback(parsed.Hostname())) &&
		parsed.Host != "" && parsed.User == nil && parsed.Fragment == "" && !strings.Contains(raw, "#")
}

func loopback(host string) bool {
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func federationError(code string, status int) *FederationError {
	return &FederationError{Code: code, Status: status}
}

func upstreamError(req *http.Request, status int, errorType string) *UpstreamError {
	parsed := *req.URL
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.ForceQuery = false
	parsed.Fragment = ""
	parsed.RawFragment = ""
	return &UpstreamError{Method: req.Method, URL: parsed.String(), UpstreamStatus: status, ErrorType: errorType}
}

func errorType(err error) string {
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "TimeoutError"
	}
	return fmt.Sprintf("%T", err)
}
