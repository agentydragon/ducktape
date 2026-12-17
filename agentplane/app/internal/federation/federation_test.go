package federation

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/app/appconfig"
	"github.com/agentydragon/ducktape/agentplane/app/internal/auth"
	"github.com/agentydragon/ducktape/agentplane/app/internal/auth/session"
	"github.com/agentydragon/ducktape/agentplane/identity/operator/operatorconfig"
	"github.com/agentydragon/ducktape/agentplane/protosettings/settingstest"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"google.golang.org/protobuf/proto"
)

const (
	// The mode config.proto pins besides modeExchange.
	modeDirect   = "direct"
	testClientID = "login-client"
	testSubject  = "operator-123"
)

type testProvider struct {
	t               *testing.T
	server          *httptest.Server
	issuer          string
	login           *rsa.PrivateKey
	target          *rsa.PrivateKey
	jwksMu          sync.RWMutex
	loginJWKS       []jose.JSONWebKey
	refreshedTokens int
	exchangeSubject string
	refreshRefused  bool
	lastForm        url.Values
}

func newTestProvider(t *testing.T) *testProvider {
	t.Helper()
	loginKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	targetKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	provider := &testProvider{t: t, login: loginKey, target: targetKey, exchangeSubject: testSubject}
	provider.loginJWKS = []jose.JSONWebKey{publicJWK(&loginKey.PublicKey, "login-kid")}
	provider.server = httptest.NewServer(http.HandlerFunc(provider.serveHTTP))
	provider.issuer = provider.server.URL
	t.Cleanup(provider.server.Close)
	return provider
}

func (p *testProvider) serveHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": p.issuer, "jwks_uri": p.issuer + "/jwks/login", "token_endpoint": p.issuer + "/token",
		})
	case "/jwks/login":
		p.jwksMu.RLock()
		keys := append([]jose.JSONWebKey(nil), p.loginJWKS...)
		p.jwksMu.RUnlock()
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: keys})
	case "/jwks/target":
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{publicJWK(&p.target.PublicKey, "target-kid")}})
	case "/token":
		w.Header().Set("Content-Type", "application/json")
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		p.lastForm = r.Form
		switch r.Form.Get("grant_type") {
		case "refresh_token":
			if p.refreshRefused {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
				return
			}
			p.refreshedTokens++
			nextAccess := p.sign(p.login, "login-kid", claims(p.issuer, testClientID, testSubject, true, time.Now().Add(10*time.Minute)))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": nextAccess, "token_type": "Bearer", "expires_in": 600,
				"refresh_token": "rotated-refresh-token",
			})
		case "client_credentials":
			access := p.sign(p.target, "target-kid", claims(p.issuer, "action-audience", p.exchangeSubject, true, time.Now().Add(5*time.Minute)))
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": access, "token_type": "Bearer"})
		default:
			http.Error(w, "unexpected grant", http.StatusBadRequest)
		}
	default:
		http.NotFound(w, r)
	}
}

func publicJWK(key *rsa.PublicKey, kid string) jose.JSONWebKey {
	return jose.JSONWebKey{Key: key, KeyID: kid, Algorithm: string(jose.RS256), Use: "sig"}
}

func claims(issuer, audience, subject string, azp bool, expiry time.Time) map[string]any {
	values := map[string]any{
		"iss": issuer, "aud": audience, "sub": subject,
		"iat": time.Now().Unix(), "exp": expiry.Unix(),
	}
	if azp {
		values["azp"] = audience
	}
	return values
}

func (p *testProvider) sign(key *rsa.PrivateKey, kid string, payload any) string {
	p.t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key},
		(&jose.SignerOptions{}).WithHeader(jose.HeaderKey("kid"), kid))
	if err != nil {
		p.t.Fatal(err)
	}
	signed, err := jwt.Signed(signer).Claims(payload).Serialize()
	if err != nil {
		p.t.Fatal(err)
	}
	return signed
}

func (p *testProvider) config(mode, loginProfile, targetProfile string) *appconfig.ActionFederation {
	settings := &appconfig.ActionFederation{
		Mode: proto.String(mode), ServiceUrl: proto.String("http://actions.test"),
		LoginJwksUri: proto.String(p.issuer + "/jwks/login"), LoginTokenProfile: proto.String(loginProfile),
		Target: &operatorconfig.OperatorOidc{
			Issuer: proto.String(p.issuer), Audience: proto.String("action-audience"),
			JwksUri: proto.String(p.issuer + "/jwks/target"), TokenProfile: proto.String(targetProfile),
		},
		Scope: proto.String("openid action"),
	}
	if mode == modeDirect {
		settings.Target.Audience = proto.String(testClientID)
		settings.Target.JwksUri = proto.String(p.issuer + "/jwks/login")
	}
	if mode == modeExchange {
		settings.TokenEndpoint = proto.String(p.issuer + "/token")
	}
	return settings
}

func (p *testProvider) loginOIDC(renewBefore int) auth.OIDCConfig {
	return auth.OIDCConfig{
		Issuer: p.issuer, ClientID: testClientID, ClientSecret: "test-client-secret",
		SessionSecret: "test-session-secret", PublicBaseURL: "http://app.test",
		TokenRenewBeforeSeconds: renewBefore,
	}
}

type memoryRow struct {
	mu            sync.Mutex
	login         *session.Login
	loginBarrier  chan struct{}
	loginCalls    int
	lockedUpdates int
}

func (r *memoryRow) Login(ctx context.Context) (*session.Login, error) {
	r.mu.Lock()
	r.loginCalls++
	snapshot := cloneSession(r.login)
	if r.loginBarrier != nil && r.loginCalls == 2 {
		close(r.loginBarrier)
	}
	barrier := r.loginBarrier
	r.mu.Unlock()
	if barrier != nil {
		select {
		case <-barrier:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return snapshot, nil
}

func (r *memoryRow) WithLockedLogin(ctx context.Context, update func(*session.Login) (*session.Login, error)) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	r.lockedUpdates++
	updated, err := update(cloneSession(r.login))
	if err == nil {
		r.login = cloneSession(updated)
	}
	return err
}

func cloneSession(login *session.Login) *session.Login {
	if login == nil {
		return nil
	}
	copy := *login
	if login.Tokens != nil {
		tokens := *login.Tokens
		copy.Tokens = &tokens
	}
	return &copy
}

func loginRow(issuer, token string, expiry time.Time, refresh string) *memoryRow {
	return &memoryRow{login: &session.Login{
		Issuer: issuer, Subject: testSubject, Username: "operator",
		Tokens: &session.Tokens{AccessToken: token, ExpiresAt: expiry, RefreshToken: refresh},
	}}
}

func newClient(t *testing.T, provider *testProvider, settings *appconfig.ActionFederation, login auth.OIDCConfig) *Client {
	t.Helper()
	// The discovered issuer is the server URL; callers fill that after the server starts.
	login.Issuer = provider.issuer
	settings.Target.Issuer = proto.String(provider.issuer)
	client, err := New(settings, provider.server.Client(), login)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return client
}

func TestDirectDexNeedsBothExplicitProfiles(t *testing.T) {
	provider := newTestProvider(t)
	loginToken := provider.sign(provider.login, "login-kid", claims(provider.issuer, testClientID, testSubject, false, time.Now().Add(time.Minute)))
	row := loginRow(provider.issuer, loginToken, time.Now().Add(time.Minute), "")
	login := provider.loginOIDC(30)
	login.Issuer = provider.issuer

	accepted := newClient(t, provider, provider.config(modeDirect, profileDex, profileDex), login)
	got, err := accepted.Exchange(context.Background(), row)
	if err != nil || got != loginToken {
		t.Fatalf("Dex direct exchange = (%q, %v), want login token", got, err)
	}

	rejected := newClient(t, provider, provider.config(modeDirect, profileAuthentik, profileDex), login)
	_, err = rejected.Exchange(context.Background(), row)
	assertFederationError(t, err, "operator_federation_token_invalid", http.StatusForbidden)
}

// CLEANUP(added 2026-12-17): fold into TestDirectDexNeedsBothExplicitProfiles once the token_profile strings are reserved.
func TestDirectDexReadsTheProfileEnums(t *testing.T) {
	provider := newTestProvider(t)
	loginToken := provider.sign(provider.login, "login-kid", claims(provider.issuer, testClientID, testSubject, false, time.Now().Add(time.Minute)))
	row := loginRow(provider.issuer, loginToken, time.Now().Add(time.Minute), "")
	login := provider.loginOIDC(30)
	login.Issuer = provider.issuer
	enumConfig := func(loginProfile operatorconfig.TokenProfile) *appconfig.ActionFederation {
		settings := provider.config(modeDirect, profileDex, profileDex)
		settings.LoginTokenProfile, settings.Target.TokenProfile = nil, nil
		settings.LoginProfile = loginProfile.Enum()
		settings.Target.Profile = operatorconfig.TokenProfile_TOKEN_PROFILE_DEX.Enum()
		if err := protovalidate.Validate(settings); err != nil {
			t.Fatal(err)
		}
		return settings
	}

	accepted := newClient(t, provider, enumConfig(operatorconfig.TokenProfile_TOKEN_PROFILE_DEX), login)
	got, err := accepted.Exchange(context.Background(), row)
	if err != nil || got != loginToken {
		t.Fatalf("Dex direct exchange = (%q, %v), want login token", got, err)
	}

	rejected := newClient(t, provider, enumConfig(operatorconfig.TokenProfile_TOKEN_PROFILE_AUTHENTIK), login)
	_, err = rejected.Exchange(context.Background(), row)
	assertFederationError(t, err, "operator_federation_token_invalid", http.StatusForbidden)
}

func TestLoginProfileRefusesBothFormsAndUndefinedValues(t *testing.T) {
	provider := newTestProvider(t)
	for _, tc := range []struct {
		profile operatorconfig.TokenProfile
		legacy  *string
		rule    string
	}{
		{operatorconfig.TokenProfile_TOKEN_PROFILE_DEX, proto.String(profileDex), "message.oneof"},
		{99, nil, "enum.defined_only"},
		{operatorconfig.TokenProfile_TOKEN_PROFILE_UNSPECIFIED, nil, "enum.not_in"},
	} {
		settings := provider.config(modeDirect, profileDex, profileDex)
		settings.LoginProfile, settings.LoginTokenProfile = tc.profile.Enum(), tc.legacy
		if got := settingstest.RuleIDs(t, protovalidate.Validate(settings)); !slices.Equal(got, []string{tc.rule}) {
			t.Errorf("login_profile %v with login_token_profile %v: violated rules %v, want [%s]", tc.profile, tc.legacy, got, tc.rule)
		}
	}
}

// flowConfig moves provider.config's deprecated mode and token_endpoint into the exchange/direct oneof.
// CLEANUP(added 2026-12-17): fold into provider.config once mode and token_endpoint are reserved.
func flowConfig(t *testing.T, provider *testProvider, mode string) *appconfig.ActionFederation {
	t.Helper()
	settings := provider.config(mode, profileAuthentik, profileAuthentik)
	if mode == modeExchange {
		settings.Flow = &appconfig.ActionFederation_Exchange_{Exchange: &appconfig.ActionFederation_Exchange{TokenEndpoint: settings.TokenEndpoint}}
	} else {
		settings.Flow = &appconfig.ActionFederation_Direct_{Direct: &appconfig.ActionFederation_Direct{}}
	}
	settings.Mode, settings.TokenEndpoint = nil, nil
	if err := protovalidate.Validate(settings); err != nil {
		t.Fatal(err)
	}
	return settings
}

func TestFlowOneofReadsLikeTheModeString(t *testing.T) {
	provider := newTestProvider(t)
	loginToken := provider.sign(provider.login, "login-kid", claims(provider.issuer, testClientID, testSubject, true, time.Now().Add(time.Minute)))
	row := loginRow(provider.issuer, loginToken, time.Now().Add(time.Minute), "")

	exchanged, err := newClient(t, provider, flowConfig(t, provider, modeExchange), provider.loginOIDC(30)).Exchange(context.Background(), row)
	if err != nil || exchanged == loginToken || provider.lastForm.Get("client_assertion") != loginToken {
		t.Fatalf("exchange = (%q, %v), form %#v; want a target token minted for the login token", exchanged, err, provider.lastForm)
	}
	direct, err := newClient(t, provider, flowConfig(t, provider, modeDirect), provider.loginOIDC(30)).Exchange(context.Background(), row)
	if err != nil || direct != loginToken {
		t.Fatalf("direct = (%q, %v), want the login token", direct, err)
	}
}

func TestFlowRefusesBothFormsNeitherAndAnEmptyExchange(t *testing.T) {
	provider := newTestProvider(t)
	for name, tc := range map[string]struct {
		change func(*appconfig.ActionFederation)
		rule   string
	}{
		"mode and exchange": {func(s *appconfig.ActionFederation) { s.Mode = proto.String(modeDirect) }, "message.oneof"},
		"neither":           {func(s *appconfig.ActionFederation) { s.Flow = nil }, "message.oneof"},
		"exchange without endpoint": {func(s *appconfig.ActionFederation) {
			s.Flow = &appconfig.ActionFederation_Exchange_{Exchange: &appconfig.ActionFederation_Exchange{}}
		}, "required"},
		"exchange with the deprecated endpoint": {func(s *appconfig.ActionFederation) {
			s.TokenEndpoint = proto.String(provider.issuer + "/token")
		}, "action_federation.token_endpoint"},
	} {
		settings := flowConfig(t, provider, modeExchange)
		tc.change(settings)
		if got := settingstest.RuleIDs(t, protovalidate.Validate(settings)); !slices.Equal(got, []string{tc.rule}) {
			t.Errorf("%s: violated rules %v, want [%s]", name, got, tc.rule)
		}
	}
}

func TestNewDefersLoginProviderDiscoveryUntilRefresh(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		http.Error(w, "provider unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()

	login := auth.OIDCConfig{
		Issuer: server.URL, ClientID: testClientID, ClientSecret: "secret",
		SessionSecret: "session-secret", PublicBaseURL: "http://agentplane.test",
	}
	settings := &appconfig.ActionFederation{
		Mode: proto.String(modeDirect), ServiceUrl: proto.String("http://actions.test"),
		LoginJwksUri: proto.String(server.URL + "/jwks/login"), LoginTokenProfile: proto.String(profileAuthentik),
		Target: &operatorconfig.OperatorOidc{
			Issuer: proto.String(server.URL), Audience: proto.String(testClientID),
			JwksUri: proto.String(server.URL + "/jwks/target"), TokenProfile: proto.String(profileAuthentik),
		},
		Scope: proto.String("openid action"),
	}
	client, err := New(settings, server.Client(), login)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("OIDC discovery requests during construction = %d, want 0", got)
	}

	_, err = client.loginTokenURL(context.Background())
	assertFederationError(t, err, "operator_federation_exchange_failed", http.StatusBadGateway)
	if got := requests.Load(); got != 1 {
		t.Fatalf("OIDC discovery requests after refresh setup = %d, want 1", got)
	}
}

func TestExchangePostsAssertionAndVerifiesTargetIdentity(t *testing.T) {
	provider := newTestProvider(t)
	loginToken := provider.sign(provider.login, "login-kid", claims(provider.issuer, testClientID, testSubject, true, time.Now().Add(time.Minute)))
	row := loginRow(provider.issuer, loginToken, time.Now().Add(time.Minute), "")
	client := newClient(t, provider, provider.config(modeExchange, profileAuthentik, profileAuthentik), provider.loginOIDC(30))

	targetToken, err := client.Exchange(context.Background(), row)
	if err != nil {
		t.Fatalf("Exchange() error = %v", err)
	}
	if targetToken == loginToken {
		t.Fatal("exchange mode returned the login token")
	}
	if provider.lastForm.Get("grant_type") != "client_credentials" ||
		provider.lastForm.Get("client_id") != "action-audience" ||
		provider.lastForm.Get("client_assertion_type") != clientAssertionType ||
		provider.lastForm.Get("client_assertion") != loginToken || provider.lastForm.Get("scope") != "openid action" {
		t.Fatalf("wrong token exchange form: %#v", provider.lastForm)
	}

	provider.exchangeSubject = "another-operator"
	_, err = client.Exchange(context.Background(), row)
	assertFederationError(t, err, "operator_federation_identity_mismatch", http.StatusForbidden)
}

func TestRefreshIsSerializedAndRotatedTokenIsPersisted(t *testing.T) {
	provider := newTestProvider(t)
	oldToken := provider.sign(provider.login, "login-kid", claims(provider.issuer, testClientID, testSubject, true, time.Now().Add(-time.Minute)))
	row := loginRow(provider.issuer, oldToken, time.Now().Add(-time.Minute), "spent-refresh-token")
	row.loginBarrier = make(chan struct{})
	client := newClient(t, provider, provider.config(modeDirect, profileAuthentik, profileAuthentik), provider.loginOIDC(30))

	results := make([]string, 2)
	errs := make([]error, 2)
	var wait sync.WaitGroup
	for i := range results {
		wait.Add(1)
		go func(i int) {
			defer wait.Done()
			results[i], errs[i] = client.Exchange(context.Background(), row)
		}(i)
	}
	wait.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Exchange[%d] error = %v", i, err)
		}
	}
	if results[0] == "" || results[0] != results[1] {
		t.Fatalf("concurrent exchanges returned different login tokens: %q %q", results[0], results[1])
	}
	if provider.refreshedTokens != 1 {
		t.Fatalf("refresh token used %d times, want once", provider.refreshedTokens)
	}
	row.mu.Lock()
	defer row.mu.Unlock()
	if row.login.Tokens.RefreshToken != "rotated-refresh-token" || row.login.Tokens.AccessToken != results[0] {
		t.Fatalf("rotated login not saved: %#v", row.login.Tokens)
	}
	if row.lockedUpdates != 2 {
		t.Fatalf("WithLockedLogin called %d times, want both replicas to serialize", row.lockedUpdates)
	}
}

func TestRefusedRefreshEndsSession(t *testing.T) {
	provider := newTestProvider(t)
	provider.refreshRefused = true
	oldToken := provider.sign(provider.login, "login-kid", claims(provider.issuer, testClientID, testSubject, true, time.Now().Add(-time.Minute)))
	row := loginRow(provider.issuer, oldToken, time.Now().Add(-time.Minute), "spent-refresh-token")
	client := newClient(t, provider, provider.config(modeDirect, profileAuthentik, profileAuthentik), provider.loginOIDC(30))

	_, err := client.Exchange(context.Background(), row)
	assertFederationError(t, err, "operator_reauthentication_required", http.StatusUnauthorized)
	row.mu.Lock()
	defer row.mu.Unlock()
	if row.login != nil {
		t.Fatalf("refused refresh retained login: %#v", row.login)
	}
}

func TestRefreshUsesBasicAuthAndAcceptsAbsoluteExpiry(t *testing.T) {
	now := time.Date(2026, time.October, 23, 12, 0, 0, 0, time.UTC)
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		id, secret, ok := r.BasicAuth()
		if !ok || id != "client" || secret != "secret" || r.FormValue("grant_type") != "refresh_token" || r.FormValue("refresh_token") != "old" {
			t.Errorf("incorrect refresh request")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"fresh","expires_at":"2026-10-23T12:05:00Z"}`))
	}))
	defer server.Close()
	client := &Client{clientID: "client", clientSecret: "secret", tokenURL: server.URL, httpClient: server.Client(), now: func() time.Time { return now }}
	token, refused, err := client.refresh(context.Background(), "old")
	if err != nil || refused || token.AccessToken != "fresh" || token.RefreshToken != "old" || !token.ExpiresAt.Equal(now.Add(5*time.Minute)) {
		t.Fatalf("refresh = (%+v, %v, %v)", token, refused, err)
	}
	if requests != 1 {
		t.Fatalf("refresh requests = %d, want 1", requests)
	}
}

func TestRefreshTokenResponseAcceptsAbsoluteExpiry(t *testing.T) {
	now := time.Date(2026, time.October, 23, 12, 0, 0, 0, time.UTC)
	got, err := parseTokenResponse([]byte(`{"access_token":"refreshed","expires_at":"2026-10-23T12:05:00Z"}`), now)
	if err != nil {
		t.Fatalf("parseTokenResponse() error = %v", err)
	}
	want := now.Add(5 * time.Minute)
	if !got.ExpiresAt.Equal(want) {
		t.Fatalf("expiry = %s, want %s", got.ExpiresAt, want)
	}
}

func TestJWKSUnknownKeyRefreshAndSafeUpstreamError(t *testing.T) {
	provider := newTestProvider(t)
	secondKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := newTokenVerifier(ProviderConfig{
		Issuer: provider.issuer, Audience: testClientID, JWKSURI: provider.issuer + "/jwks/login", TokenProfile: profileAuthentik,
	}, provider.server.Client())
	if err != nil {
		t.Fatal(err)
	}
	first := provider.sign(provider.login, "login-kid", claims(provider.issuer, testClientID, testSubject, true, time.Now().Add(time.Minute)))
	if _, err := verifier.verify(context.Background(), first, time.Now()); err != nil {
		t.Fatalf("verify first key: %v", err)
	}
	provider.jwksMu.Lock()
	provider.loginJWKS = []jose.JSONWebKey{publicJWK(&secondKey.PublicKey, "rotated-kid")}
	provider.jwksMu.Unlock()
	rotated := provider.sign(secondKey, "rotated-kid", claims(provider.issuer, testClientID, testSubject, true, time.Now().Add(time.Minute)))
	if _, err := verifier.verify(context.Background(), rotated, time.Now()); err != nil {
		t.Fatalf("verify key after unknown-kid refresh: %v", err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "body must not leak", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	failedVerifier, err := newTokenVerifier(ProviderConfig{
		Issuer: provider.issuer, Audience: testClientID, JWKSURI: server.URL + "/keys?secret=hidden", TokenProfile: profileAuthentik,
	}, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	_, err = failedVerifier.verify(context.Background(), first, time.Now())
	var upstream *UpstreamError
	if !errors.As(err, &upstream) {
		t.Fatalf("verify error = %T %v, want UpstreamError", err, err)
	}
	if strings.Contains(upstream.URL, "secret") || strings.Contains(err.Error(), "body must not leak") || upstream.UpstreamStatus != http.StatusServiceUnavailable {
		t.Fatalf("unsafe upstream detail: %#v, %v", upstream, err)
	}
}

func assertFederationError(t *testing.T, err error, code string, status int) {
	t.Helper()
	var federationErr *FederationError
	if !errors.As(err, &federationErr) {
		t.Fatalf("error = %T %v, want FederationError", err, err)
	}
	if federationErr.Code != code || federationErr.Status != status || err.Error() != code {
		t.Fatalf("FederationError = %#v, want code %q status %d", federationErr, code, status)
	}
}
