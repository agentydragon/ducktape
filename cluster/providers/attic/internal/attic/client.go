// Package attic implements the Attic server's cache-config API.
//
// Every request carries a fresh HS256 token signed with the server's secret and
// scoped to one cache and only the permissions that request needs.
package attic

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	requestTimeout = 20 * time.Second
	tokenValidity  = 5 * time.Minute
	// Backdated so a server whose clock lags ours does not reject the token
	// as not yet valid.
	tokenSkew = 60 * time.Second

	tokenSubject    = "attic-provider"
	accessClaim     = "https://jwt.attic.rs/v1"
	maxErrorMessage = 512
)

// Permission is a per-cache permission bit of an Attic token.
type Permission string

const (
	Pull           Permission = "r"
	CreateCache    Permission = "cc"
	ConfigureCache Permission = "cr"
	DestroyCache   Permission = "cd"
)

// The server's cache-name rule; it also keeps a name from being read as a
// wildcard pattern in the token's claim.
var cacheNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_+-]{0,49}$`)

// CacheConfig is the subset of the server's cache configuration this provider
// reads. Fields the server adds later are ignored.
type CacheConfig struct {
	PublicKey             string   `json:"public_key"`
	SubstituterEndpoint   string   `json:"substituter_endpoint"`
	APIEndpoint           string   `json:"api_endpoint"`
	IsPublic              bool     `json:"is_public"`
	StoreDir              string   `json:"store_dir"`
	Priority              int32    `json:"priority"`
	UpstreamCacheKeyNames []string `json:"upstream_cache_key_names"`
}

// CreateRequest is the body of a cache creation. A nil Keypair asks the
// server to generate one; otherwise it is a `nix key generate-secret` string.
type CreateRequest struct {
	Keypair               *string
	IsPublic              bool
	StoreDir              string
	Priority              int32
	UpstreamCacheKeyNames []string
}

// Patch lists the settings to change; nil fields are left alone.
type Patch struct {
	IsPublic              *bool
	Priority              *int32
	UpstreamCacheKeyNames *[]string
}

// StatusError is an unsuccessful HTTP response from the server.
type StatusError struct {
	Method  string
	Code    int
	Message string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("Attic %s failed: HTTP %d: %s", e.Method, e.Code, e.Message)
}

type Client struct {
	baseURL string
	key     []byte
	http    *http.Client
	now     func() time.Time
}

// NewClient returns a client for the server at baseURL. signingKey is the
// base64 text of the server's HS256 secret, as in
// ATTIC_SERVER_TOKEN_HS256_SECRET_BASE64.
func NewClient(baseURL string, signingKey []byte) (*Client, error) {
	parsed, err := url.Parse(baseURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("Attic server URL must be an http or https URL with a host, got %q", baseURL)
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(signingKey)))
	if err != nil {
		return nil, errors.New("Attic signing key is not valid base64")
	}
	if len(key) == 0 {
		return nil, errors.New("Attic signing key is empty")
	}
	return &Client{baseURL: strings.TrimRight(baseURL, "/"), key: key, http: &http.Client{Timeout: requestTimeout}, now: time.Now}, nil
}

// mintToken signs a token granting only the given permissions on one cache.
func (c *Client) mintToken(cache string, permissions ...Permission) (string, error) {
	granted := make(map[Permission]int, len(permissions))
	for _, permission := range permissions {
		granted[permission] = 1
	}
	now := c.now()
	claims := jwt.MapClaims{
		"sub":       tokenSubject,
		"nbf":       jwt.NewNumericDate(now.Add(-tokenSkew)),
		"exp":       jwt.NewNumericDate(now.Add(tokenValidity)),
		accessClaim: map[string]any{"caches": map[string]any{cache: granted}},
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(c.key)
	if err != nil {
		return "", fmt.Errorf("sign Attic token: %w", err)
	}
	return token, nil
}

func (c *Client) do(ctx context.Context, method, cache string, body any, permission Permission) (*http.Response, error) {
	if !cacheNameRE.MatchString(cache) {
		return nil, fmt.Errorf("invalid Attic cache name %q", cache)
	}
	token, err := c.mintToken(cache, permission)
	if err != nil {
		return nil, err
	}
	var payload io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		payload = bytes.NewReader(encoded)
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, method, c.baseURL+"/_api/v1/cache-config/"+url.PathEscape(cache), payload)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := c.http.Do(request)
	if err != nil {
		// The transport error carries the URL, never the token.
		return nil, fmt.Errorf("Attic %s: %w", method, err)
	}
	return response, nil
}

// roundTrip performs a request and returns the response body of a successful
// one. A non-2xx response becomes a *StatusError.
func (c *Client) roundTrip(ctx context.Context, method, cache string, body any, permission Permission) ([]byte, error) {
	response, err := c.do(ctx, method, cache, body, permission)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("Attic %s: read response: %w", method, err)
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		message := string(data)
		if len(message) > maxErrorMessage {
			message = message[:maxErrorMessage]
		}
		return nil, &StatusError{Method: method, Code: response.StatusCode, Message: message}
	}
	return data, nil
}

// IsNotFound reports whether err is an HTTP 404 from the server.
func IsNotFound(err error) bool {
	var status *StatusError
	return errors.As(err, &status) && status.Code == http.StatusNotFound
}

// Get reads a cache's configuration with the pull permission. It returns
// (nil, nil) when the server reports the cache absent.
func (c *Client) Get(ctx context.Context, cache string) (*CacheConfig, error) {
	data, err := c.roundTrip(ctx, http.MethodGet, cache, nil, Pull)
	if IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	config := &CacheConfig{}
	if err := json.Unmarshal(data, config); err != nil {
		return nil, fmt.Errorf("Attic GET: decode response: %w", err)
	}
	return config, nil
}

// Create makes a cache with the cache-creation permission.
func (c *Client) Create(ctx context.Context, cache string, request CreateRequest) error {
	var keypair any = "Generate"
	if request.Keypair != nil {
		keypair = map[string]string{"Keypair": *request.Keypair}
	}
	upstream := request.UpstreamCacheKeyNames
	if upstream == nil {
		upstream = []string{}
	}
	_, err := c.roundTrip(ctx, http.MethodPost, cache, map[string]any{
		"keypair":                  keypair,
		"is_public":                request.IsPublic,
		"store_dir":                request.StoreDir,
		"priority":                 request.Priority,
		"upstream_cache_key_names": upstream,
	}, CreateCache)
	return err
}

// Configure changes the listed settings with the cache-configuration
// permission. The server rejects a request that sets nothing, so an empty
// Patch is an error.
func (c *Client) Configure(ctx context.Context, cache string, patch Patch) error {
	body := map[string]any{}
	if patch.IsPublic != nil {
		body["is_public"] = *patch.IsPublic
	}
	if patch.Priority != nil {
		body["priority"] = *patch.Priority
	}
	if patch.UpstreamCacheKeyNames != nil {
		upstream := *patch.UpstreamCacheKeyNames
		if upstream == nil {
			upstream = []string{}
		}
		body["upstream_cache_key_names"] = upstream
	}
	if len(body) == 0 {
		return errors.New("Attic PATCH needs at least one field")
	}
	_, err := c.roundTrip(ctx, http.MethodPatch, cache, body, ConfigureCache)
	return err
}

// Delete destroys a cache and, with it, its stored objects, with the
// cache-destruction permission. A cache already absent is not an error.
func (c *Client) Delete(ctx context.Context, cache string) error {
	_, err := c.roundTrip(ctx, http.MethodDelete, cache, nil, DestroyCache)
	if IsNotFound(err) {
		return nil
	}
	return err
}
