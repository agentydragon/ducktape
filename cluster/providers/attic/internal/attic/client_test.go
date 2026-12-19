package attic

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

var testKey = []byte("fake-test-hmac-key-0123456789abcdef")

type recorded struct {
	method string
	path   string
	token  string
	body   map[string]any
}

// newTestServer answers every request with the given status and body, and
// records the request.
func newTestServer(t *testing.T, status int, response string) (*Client, *[]recorded) {
	t.Helper()
	var requests []recorded
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entry := recorded{method: r.Method, path: r.URL.Path, token: r.Header.Get("Authorization")}
		if data, _ := io.ReadAll(r.Body); len(data) > 0 {
			if err := json.Unmarshal(data, &entry.body); err != nil {
				t.Errorf("request body is not JSON: %v", err)
			}
		}
		requests = append(requests, entry)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(response))
	}))
	t.Cleanup(server.Close)
	client, err := NewClient(server.URL, []byte(base64.StdEncoding.EncodeToString(testKey)+"\n"))
	if err != nil {
		t.Fatal(err)
	}
	return client, &requests
}

// verifiedClaims checks the bearer token against the signing key and returns
// its claims.
func verifiedClaims(t *testing.T, header string, now time.Time) jwt.MapClaims {
	t.Helper()
	const prefix = "Bearer "
	if len(header) <= len(prefix) || header[:len(prefix)] != prefix {
		t.Fatal("missing bearer token")
	}
	claims := jwt.MapClaims{}
	token, err := jwt.ParseWithClaims(header[len(prefix):], claims, func(*jwt.Token) (any, error) { return testKey, nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired(), jwt.WithTimeFunc(func() time.Time { return now }))
	if err != nil || !token.Valid {
		t.Fatalf("token does not verify: %v", err)
	}
	return claims
}

func TestTokenClaimsAreScopedAndShortLived(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for _, tc := range []struct {
		name string
		call func(*Client) error
		want map[string]any
	}{
		{"get", func(c *Client) error { _, err := c.Get(context.Background(), "main"); return err }, map[string]any{"r": 1.0}},
		{"create", func(c *Client) error {
			return c.Create(context.Background(), "main", CreateRequest{StoreDir: "/nix/store"})
		}, map[string]any{"cc": 1.0}},
		{"configure", func(c *Client) error {
			public := true
			return c.Configure(context.Background(), "main", Patch{IsPublic: &public})
		}, map[string]any{"cr": 1.0}},
		{"delete", func(c *Client) error { return c.Delete(context.Background(), "main") }, map[string]any{"cd": 1.0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, requests := newTestServer(t, http.StatusOK, `{}`)
			client.now = func() time.Time { return now }
			if err := tc.call(client); err != nil {
				t.Fatal(err)
			}
			claims := verifiedClaims(t, (*requests)[0].token, now)
			want := jwt.MapClaims{
				"sub":                     "attic-provider",
				"nbf":                     float64(now.Add(-60 * time.Second).Unix()),
				"exp":                     float64(now.Add(5 * time.Minute).Unix()),
				"https://jwt.attic.rs/v1": map[string]any{"caches": map[string]any{"main": tc.want}},
			}
			if !reflect.DeepEqual(claims, want) {
				t.Fatalf("claims = %v, want %v", claims, want)
			}
		})
	}
}

func TestGetDecodesConfigAndToleratesUnknownFields(t *testing.T) {
	client, requests := newTestServer(t, http.StatusOK, `{"public_key":"main:abc","substituter_endpoint":"https://c/main","api_endpoint":"https://c/","is_public":true,"store_dir":"/nix/store","priority":41,"upstream_cache_key_names":["cache.nixos.org-1"],"retention_period":"Global","future_field":1}`)
	config, err := client.Get(context.Background(), "main")
	if err != nil {
		t.Fatal(err)
	}
	want := &CacheConfig{PublicKey: "main:abc", SubstituterEndpoint: "https://c/main", APIEndpoint: "https://c/", IsPublic: true, StoreDir: "/nix/store", Priority: 41, UpstreamCacheKeyNames: []string{"cache.nixos.org-1"}}
	if !reflect.DeepEqual(config, want) {
		t.Fatalf("config = %+v", config)
	}
	if got := (*requests)[0]; got.method != http.MethodGet || got.path != "/_api/v1/cache-config/main" {
		t.Fatalf("unexpected request %+v", got)
	}
}

func TestGetAbsentCache(t *testing.T) {
	client, _ := newTestServer(t, http.StatusNotFound, `{"error":"NoSuchCache"}`)
	config, err := client.Get(context.Background(), "main")
	if err != nil || config != nil {
		t.Fatalf("got %+v, %v; want nil, nil", config, err)
	}
}

func TestErrorsCarryStatusAndNeverTheToken(t *testing.T) {
	client, requests := newTestServer(t, http.StatusForbidden, `{"error":"Forbidden"}`)
	_, err := client.Get(context.Background(), "main")
	var status *StatusError
	if !errors.As(err, &status) || status.Code != http.StatusForbidden || status.Method != http.MethodGet {
		t.Fatalf("err = %v", err)
	}
	if token := (*requests)[0].token[len("Bearer "):]; strings.Contains(err.Error(), token) {
		t.Fatal("error leaked the token")
	}
}

func TestCreateBody(t *testing.T) {
	keypair := "main:c2VjcmV0"
	for _, tc := range []struct {
		name    string
		request CreateRequest
		keypair any
	}{
		{"generated", CreateRequest{IsPublic: false, StoreDir: "/nix/store", Priority: 41}, "Generate"},
		{"supplied", CreateRequest{Keypair: &keypair, IsPublic: true, StoreDir: "/nix/store", Priority: 41, UpstreamCacheKeyNames: []string{"cache.nixos.org-1"}}, map[string]any{"Keypair": keypair}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, requests := newTestServer(t, http.StatusOK, ``)
			if err := client.Create(context.Background(), "main", tc.request); err != nil {
				t.Fatal(err)
			}
			got := (*requests)[0]
			upstream := []any{}
			for _, name := range tc.request.UpstreamCacheKeyNames {
				upstream = append(upstream, name)
			}
			want := map[string]any{"keypair": tc.keypair, "is_public": tc.request.IsPublic, "store_dir": "/nix/store", "priority": 41.0, "upstream_cache_key_names": upstream}
			if got.method != http.MethodPost || !reflect.DeepEqual(got.body, want) {
				t.Fatalf("request = %+v", got)
			}
		})
	}
}

func TestConfigureSendsOnlyChangedFields(t *testing.T) {
	client, requests := newTestServer(t, http.StatusOK, ``)
	priority := int32(7)
	empty := []string{}
	if err := client.Configure(context.Background(), "main", Patch{Priority: &priority, UpstreamCacheKeyNames: &empty}); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"priority": 7.0, "upstream_cache_key_names": []any{}}
	if got := (*requests)[0]; got.method != http.MethodPatch || !reflect.DeepEqual(got.body, want) {
		t.Fatalf("request = %+v", got)
	}
	if err := client.Configure(context.Background(), "main", Patch{}); err == nil {
		t.Fatal("empty patch must be rejected before any request")
	}
	if len(*requests) != 1 {
		t.Fatal("empty patch reached the server")
	}
}

func TestDeleteToleratesAbsentCache(t *testing.T) {
	client, requests := newTestServer(t, http.StatusNotFound, ``)
	if err := client.Delete(context.Background(), "main"); err != nil {
		t.Fatal(err)
	}
	if got := (*requests)[0]; got.method != http.MethodDelete {
		t.Fatalf("method = %s", got.method)
	}
}

func TestInvalidInputsSendNothing(t *testing.T) {
	client, requests := newTestServer(t, http.StatusOK, `{}`)
	for _, name := range []string{"", "*", "a*", "../x", "_x", "a b"} {
		if _, err := client.Get(context.Background(), name); err == nil {
			t.Fatalf("cache name %q accepted", name)
		}
	}
	if len(*requests) != 0 {
		t.Fatal("invalid names reached the server")
	}
	for _, bad := range []struct {
		url string
		key string
	}{{"ftp://x", "AAAA"}, {"http://x", "not base64!"}, {"http://x", ""}} {
		if _, err := NewClient(bad.url, []byte(bad.key)); err == nil {
			t.Fatalf("NewClient(%q, %q) accepted", bad.url, bad.key)
		}
	}
}
