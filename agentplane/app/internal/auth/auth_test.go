package auth

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/app/internal/auth/session"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

func TestSecureCookieRoundTrip(t *testing.T) {
	const handle = "opaque-database-session-handle"
	signer := newCookieSigner("test-session-secret", 3600)
	cookie, err := signer.sign(handle)
	if err != nil {
		t.Fatalf("sign cookie: %v", err)
	}
	got, err := signer.unsign(cookie)
	if err != nil || got != handle {
		t.Fatalf("cookie verification = (%q, %v), want (%q, nil)", got, err, handle)
	}
}

func TestSecureCookieRejectsTampering(t *testing.T) {
	signer := newCookieSigner("secret", 3600)
	cookie, err := signer.sign("handle")
	if err != nil {
		t.Fatalf("sign cookie: %v", err)
	}
	if _, err := signer.unsign(cookie + "x"); err == nil {
		t.Fatal("accepted tampered cookie")
	}
}

func TestOIDCDiscoveryIsDeferredUntilLogin(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		http.Error(w, "provider unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()

	a, err := New(Config{
		OIDC: &OIDCConfig{
			Issuer: server.URL, ClientID: "client", ClientSecret: "secret",
			SessionSecret: "session-secret", PublicBaseURL: "https://agentplane.test",
			SessionMaxSeconds: 3600, SessionIdleSeconds: 600, SessionActivityStepSeconds: 60,
		},
		Database:   new(sql.DB),
		HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("OIDC discovery requests during construction = %d, want 0", got)
	}

	requestSession := &RequestSession{pendingLogins: make(map[string]session.Attempt)}
	r := httptest.NewRequest(http.MethodGet, "/auth/login", nil)
	r = r.WithContext(context.WithValue(r.Context(), sessionContextKey{}, requestSession))
	w := httptest.NewRecorder()
	a.login(w, r)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("login status = %d, want %d", w.Code, http.StatusServiceUnavailable)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("OIDC discovery requests after login = %d, want 1", got)
	}
}

func TestAuthTraceIdentifiesBlockedDiscoveryWithoutLoggingCredentials(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-release
		http.Error(w, "provider unavailable", http.StatusServiceUnavailable)
	}))
	defer provider.Close()
	a, err := New(Config{
		OIDC: &OIDCConfig{
			Issuer: provider.URL, ClientID: "client", ClientSecret: "private-client-secret",
			SessionSecret: "private-session-secret", PublicBaseURL: "https://agentplane.test",
			SessionMaxSeconds: 3600, SessionIdleSeconds: 600, SessionActivityStepSeconds: 60,
		},
		Database: new(sql.DB), HTTPClient: provider.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	original := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)))
	defer slog.SetDefault(original)
	r := httptest.NewRequest(http.MethodGet, "/auth/login?code=private-code", nil)
	r.Header.Set("X-Agentplane-Auth-Trace", "0123456789abcdef0123456789abcdef")
	r = r.WithContext(context.WithValue(r.Context(), sessionContextKey{}, &RequestSession{}))
	done := make(chan struct{})
	go func() {
		a.login(httptest.NewRecorder(), r)
		close(done)
	}()
	<-entered
	if !strings.Contains(log.String(), `"phase":"discovery_started"`) || strings.Contains(log.String(), `"phase":"discovery_finished"`) {
		t.Errorf("blocked discovery trace = %s", log.String())
	}
	close(release)
	<-done
	if !strings.Contains(log.String(), `"phase":"discovery_finished"`) {
		t.Fatalf("completed discovery trace = %s", log.String())
	}
	for _, secret := range []string{"private-code", "private-client-secret", "private-session-secret"} {
		if strings.Contains(log.String(), secret) {
			t.Fatalf("auth trace leaked %q: %s", secret, log.String())
		}
	}
}

func TestLogoutClearsHistoryStorage(t *testing.T) {
	a, _ := pinnedAuth(t)
	mux := http.NewServeMux()
	a.RegisterRoutes(mux)
	r := httptest.NewRequest(http.MethodPost, "/auth/logout", nil)
	r.Header.Set("Origin", "https://agentplane.test")
	w := httptest.NewRecorder()
	a.Middleware(mux).ServeHTTP(w, r)

	if w.Code != http.StatusSeeOther {
		t.Fatalf("logout status = %d, want %d", w.Code, http.StatusSeeOther)
	}
	if got := w.Result().Header.Get("Clear-Site-Data"); got != `"storage:agentplane-history"` {
		t.Errorf("logout Clear-Site-Data = %q, want history storage only", got)
	}
}

func TestCallbackRejectsInvalidLoginAttempt(t *testing.T) {
	valid := session.Attempt{Nonce: "nonce", CodeVerifier: "verifier", ExpiresAt: time.Now().UTC().Add(time.Minute)}
	for _, tc := range []struct {
		name     string
		attempts map[string]session.Attempt
	}{
		{name: "unknown state", attempts: map[string]session.Attempt{"different-state": valid}},
		{name: "expired", attempts: map[string]session.Attempt{"state": {Nonce: "nonce", CodeVerifier: "verifier", ExpiresAt: time.Now().UTC().Add(-time.Second)}}},
		{name: "missing nonce", attempts: map[string]session.Attempt{"state": {CodeVerifier: "verifier", ExpiresAt: valid.ExpiresAt}}},
		{name: "missing verifier", attempts: map[string]session.Attempt{"state": {Nonce: "nonce", ExpiresAt: valid.ExpiresAt}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requestSession := &RequestSession{pendingLogins: tc.attempts}
			r := httptest.NewRequest(http.MethodGet, "/auth/callback?state=state&code=code", nil)
			r = r.WithContext(context.WithValue(r.Context(), sessionContextKey{}, requestSession))
			w := httptest.NewRecorder()
			new(Auth).callback(w, r)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("callback status = %d, want 401", w.Code)
			}
		})
	}
}

func TestRequireCallerContextAndSameOrigin(t *testing.T) {
	a, key := pinnedAuth(t)
	called := false
	next := a.RequireCaller(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		caller, ok := CallerFromContext(r.Context())
		if !ok || caller.Principal != "test-operator" {
			t.Errorf("caller from context = (%+v, %v)", caller, ok)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	r := httptest.NewRequest(http.MethodPost, "/protected", nil)
	r.Header.Set("Authorization", "Bearer "+signedIDToken(t, key, operatorClaims()))
	w := httptest.NewRecorder()
	next.ServeHTTP(w, r)
	if !called || w.Code != http.StatusNoContent {
		t.Fatalf("token request: called=%v status=%d", called, w.Code)
	}

	called = false
	r = httptest.NewRequest(http.MethodPost, "/protected", nil)
	w = httptest.NewRecorder()
	next.ServeHTTP(w, r)
	if called || w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous request: called=%v status=%d", called, w.Code)
	}
}

func TestOperatorCallerRequiresSameOriginForUnsafeMethods(t *testing.T) {
	a := &Auth{cfg: Config{OIDC: &OIDCConfig{PublicBaseURL: "https://agentplane.test"}}}
	call := func(method, origin string) *httptest.ResponseRecorder {
		next := a.RequireCaller(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			caller, ok := CallerFromContext(r.Context())
			if !ok || caller.Kind != CallerOperator || caller.Principal != "operator" {
				t.Errorf("caller from context = (%+v, %v)", caller, ok)
			}
			w.WriteHeader(http.StatusNoContent)
		}))
		r := httptest.NewRequest(method, "/protected", nil)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		r = r.WithContext(context.WithValue(r.Context(), sessionContextKey{}, &RequestSession{Login: &session.Login{Username: "operator"}}))
		w := httptest.NewRecorder()
		next.ServeHTTP(w, r)
		return w
	}
	if response := call(http.MethodPost, "https://agentplane.test"); response.Code != http.StatusNoContent {
		t.Fatalf("same-origin POST status = %d", response.Code)
	}
	if response := call(http.MethodPost, "https://attacker.test"); response.Code != http.StatusForbidden {
		t.Fatalf("cross-origin POST status = %d", response.Code)
	}
	if response := call(http.MethodGet, ""); response.Code != http.StatusNoContent {
		t.Fatalf("GET without Origin status = %d", response.Code)
	}
}

func TestAudienceMustBeTheSingleConfiguredClient(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{`"client"`, true},
		{`["client"]`, true},
		{`["client","other"]`, false},
		{`"other"`, false},
		{`null`, false},
	} {
		if got := audienceIsExact(json.RawMessage(tc.raw), "client"); got != tc.want {
			t.Errorf("audienceIsExact(%s) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

func TestKubernetesAndOpaqueBearersAreRejected(t *testing.T) {
	a, key := pinnedAuth(t)
	claims := operatorClaims()
	claims["iss"] = "https://kubernetes.default.svc"
	claims["sub"] = "system:serviceaccount:agentplane-staging:agentplane-agent"
	claims["aud"] = "agentplane"
	for _, token := range []string{"opaque-bearer-must-not-be-logged", signedIDToken(t, key, claims)} {
		var log bytes.Buffer
		original := slog.Default()
		slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)))
		for _, boundary := range []*Auth{a, {}} {
			request := httptest.NewRequest(http.MethodGet, "/protected", nil)
			request.Header.Set("Authorization", "Bearer "+token)
			caller, status, detail := boundary.caller(request)
			if caller != nil || status != http.StatusUnauthorized {
				t.Errorf("rejection = %v %d %s", caller, status, detail)
			}
			if strings.Contains(log.String()+detail, token) {
				t.Error("rejected credential escaped")
			}
		}
		slog.SetDefault(original)
	}
}

const pinnedTestIssuer = "https://operator-tokens.test"

// pinnedAuth is an app whose OIDC issuer pins one generated key, as the system-test fixture's does.
func pinnedAuth(t testing.TB) (*Auth, ed25519.PrivateKey) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(Config{
		OIDC: &OIDCConfig{
			Issuer: pinnedTestIssuer, ClientID: "test-client", ClientSecret: "test-client-secret",
			SessionSecret: "test-session-secret", PublicBaseURL: "https://agentplane.test",
			StaticKeys:        []ed25519.PublicKey{public},
			SessionMaxSeconds: 3600, SessionIdleSeconds: 600, SessionActivityStepSeconds: 60,
		},
		Database: new(sql.DB),
	})
	if err != nil {
		t.Fatal(err)
	}
	return a, private
}

func operatorClaims() map[string]any {
	return map[string]any{
		"iss": pinnedTestIssuer, "aud": "test-client", "sub": "test-operator-subject",
		"preferred_username": "test-operator", "iat": time.Now().Unix(), "exp": time.Now().Add(time.Minute).Unix(),
	}
}

func signedIDToken(t testing.TB, key ed25519.PrivateKey, claims map[string]any) string {
	t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.EdDSA, Key: key}, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := jwt.Signed(signer).Claims(claims).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestPinnedIDTokenAuthenticatesTheOperatorWithoutACookie(t *testing.T) {
	a, key := pinnedAuth(t)
	_, otherKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		key    ed25519.PrivateKey
		edit   func(map[string]any)
		accept bool
	}{
		{name: "accepted", key: key, edit: func(map[string]any) {}, accept: true},
		{name: "other key", key: otherKey, edit: func(map[string]any) {}},
		{name: "other audience", key: key, edit: func(c map[string]any) { c["aud"] = "elsewhere" }},
		{name: "other issuer", key: key, edit: func(c map[string]any) { c["iss"] = "https://elsewhere.test" }},
		{name: "expired", key: key, edit: func(c map[string]any) { c["exp"] = time.Now().Add(-time.Minute).Unix() }},
		{name: "no username", key: key, edit: func(c map[string]any) { delete(c, "preferred_username") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims := operatorClaims()
			tc.edit(claims)
			var got *Caller
			next := a.RequireCaller(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				caller, _ := CallerFromContext(r.Context())
				got = &caller
				w.WriteHeader(http.StatusNoContent)
			}))
			// An unsafe method with no Origin: the same-origin check guards only the cookie.
			r := httptest.NewRequest(http.MethodPost, "/protected", nil)
			r.Header.Set("Authorization", "Bearer "+signedIDToken(t, tc.key, claims))
			w := httptest.NewRecorder()
			next.ServeHTTP(w, r)
			if tc.accept {
				if w.Code != http.StatusNoContent || got == nil || *got != (Caller{Kind: CallerOperator, Principal: "test-operator", Issuer: pinnedTestIssuer, Subject: "test-operator-subject"}) {
					t.Fatalf("status=%d caller=%+v", w.Code, got)
				}
			} else if w.Code != http.StatusUnauthorized || got != nil {
				t.Fatalf("status=%d caller=%+v, want 401", w.Code, got)
			}
		})
	}
}

// Production's issuer has no pinned keys: the first bearer discovers them.
func TestDiscoveredIDTokenAuthenticatesTheOperator(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var issuer string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer": issuer, "authorization_endpoint": issuer + "/auth", "token_endpoint": issuer + "/token",
				"jwks_uri": issuer + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"},
			})
		case "/keys":
			_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: key.Public(), KeyID: "test-key", Algorithm: "RS256", Use: "sig"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	issuer = server.URL
	a, err := New(Config{
		OIDC: &OIDCConfig{
			Issuer: issuer, ClientID: "test-client", ClientSecret: "test-client-secret",
			SessionSecret: "test-session-secret", PublicBaseURL: "https://agentplane.test",
			SessionMaxSeconds: 3600, SessionIdleSeconds: 600, SessionActivityStepSeconds: 60,
		},
		Database: new(sql.DB), HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: "test-key"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	claims := operatorClaims()
	claims["iss"] = issuer
	raw, err := jwt.Signed(signer).Claims(claims).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/protected", nil)
	r.Header.Set("Authorization", "Bearer "+raw)
	if caller, status, _ := a.caller(r); caller == nil || *caller != (Caller{Kind: CallerOperator, Principal: "test-operator", Issuer: issuer, Subject: "test-operator-subject"}) {
		t.Fatalf("caller=%+v status=%d", caller, status)
	}
}
