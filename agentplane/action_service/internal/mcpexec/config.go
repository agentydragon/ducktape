package mcpexec

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionconfig"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/oauth2"
)

// server is the stdio or streamable-HTTP transport configured by a catalog MCP binding.
type server interface {
	// transport reaches the server for one session. A credential it needs is read here, so that one mounted after
	// the service started is used by the next attempt; linked binds an OAuth session to its discovery credential.
	transport(linked *linkedToken) (mcp.Transport, error)
}

// stdioServer is a command this service runs, speaking MCP on its standard input and output.
type stdioServer struct {
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
	Cwd     *string           `json:"cwd"`
}

// httpServer is a server reached over MCP's streamable HTTP transport.
type httpServer struct {
	URL string `json:"url"`
	// Headers are sent on every request beside the credential, such as the toolset selection a server keys on.
	Headers map[string]string `json:"headers"`
	// credential is Authorization's: none, the linked account's token, or a mounted bearer token.
	credential credential
}

// credential is how an httpServer is authorized: noCredential, linkedAccount or mountedBearer.
type credential interface{ isCredential() }

type noCredential struct{}

// linkedAccount is the token of the account an operator linked to the server serverID through OAuth.
type linkedAccount struct{ serverID string }

// mountedBearer is a bearer token read from a file.
type mountedBearer struct{ path string }

func (noCredential) isCredential()  {}
func (linkedAccount) isCredential() {}
func (mountedBearer) isCredential() {}

// linkedAccountOf is the linked account that authorizes s, if one does.
func linkedAccountOf(s server) (linkedAccount, bool) {
	http, isHTTP := s.(httpServer)
	if !isHTTP {
		return linkedAccount{}, false
	}
	account, linked := http.credential.(linkedAccount)
	return account, linked
}

func parseServer(config catalog.MCPConfig) (server, error) {
	if config.Typed == nil {
		return parseLegacyServer(config.Legacy)
	}
	switch transport := config.Typed.GetTransport().(type) {
	case *actionconfig.McpExecutorConfig_Stdio:
		s := transport.Stdio
		return stdioServer{Command: s.GetCommand(), Args: s.GetArgs(), Env: s.GetEnv(), Cwd: s.Cwd}, nil
	case *actionconfig.McpExecutorConfig_StreamableHttp:
		s := transport.StreamableHttp
		var auth credential
		switch settings := s.GetAuth().(type) {
		case *actionconfig.McpStreamableHttpConfig_NoAuth_:
			auth = noCredential{}
		case *actionconfig.McpStreamableHttpConfig_OauthServerId:
			auth = linkedAccount{serverID: settings.OauthServerId}
		case *actionconfig.McpStreamableHttpConfig_StaticBearerFile:
			auth = mountedBearer{path: settings.StaticBearerFile}
		default:
			return nil, errors.New("streamable_http needs auth")
		}
		return checkedHTTPServer(httpServer{URL: s.GetUrl(), Headers: s.GetHeaders(), credential: auth})
	default:
		return nil, errors.New("mcp_config needs a transport")
	}
}

// CLEANUP(added 2026-12-31): Remove the legacy parser with Executor.config once the staging settings and rollback
// image use mcp_config.
// parseLegacyServer reads an untyped config and refuses unknown fields, null required values, and Authorization
// headers, which the credential setting owns. Its errors name fields, never values: config can hold a credential.
func parseLegacyServer(config json.RawMessage) (server, error) {
	var tag struct {
		Transport *string `json:"transport"`
		Auth      *string `json:"auth"`
	}
	if err := json.Unmarshal(config, &tag); err != nil || tag.Transport == nil {
		return nil, errors.New("transport must be stdio or streamable-http")
	}
	switch *tag.Transport {
	case "stdio":
		var fields struct {
			stdioServer
			Transport string `json:"transport"`
		}
		if err := decodeStrict(config, &fields, "cwd"); err != nil {
			return nil, err
		}
		if fields.Command == "" {
			return nil, errors.New("command is required")
		}
		return fields.stdioServer, nil
	case "streamable-http":
	default:
		return nil, errors.New("transport must be stdio or streamable-http")
	}
	if tag.Auth == nil {
		return nil, errors.New("auth must be none, oauth or static_bearer")
	}
	var fields struct {
		httpServer
		Transport  string  `json:"transport"`
		Auth       string  `json:"auth"`
		ServerID   *string `json:"server_id"`
		BearerFile *string `json:"bearer_file"`
	}
	if err := decodeStrict(config, &fields, "server_id", "bearer_file"); err != nil {
		return nil, err
	}
	s := fields.httpServer
	switch *tag.Auth {
	case "none":
		if fields.ServerID != nil || fields.BearerFile != nil {
			return nil, errors.New("auth none takes no server_id or bearer_file")
		}
		s.credential = noCredential{}
	case "oauth":
		if fields.ServerID == nil || !catalog.IsKey(*fields.ServerID) || fields.BearerFile != nil {
			return nil, errors.New("auth oauth takes a server_id that is a key, and no bearer_file")
		}
		s.credential = linkedAccount{serverID: *fields.ServerID}
	case "static_bearer":
		if fields.BearerFile == nil || fields.ServerID != nil {
			return nil, errors.New("auth static_bearer takes a bearer_file, and no server_id")
		}
		s.credential = mountedBearer{path: *fields.BearerFile}
	default:
		return nil, errors.New("auth must be none, oauth or static_bearer")
	}
	return checkedHTTPServer(s)
}

func checkedHTTPServer(s httpServer) (server, error) {
	if err := checkEndpoint(s.URL); err != nil {
		return nil, err
	}
	for name := range s.Headers {
		if strings.EqualFold(name, "Authorization") {
			return nil, errors.New("headers must not set Authorization; that is owned by auth")
		}
	}
	return s, nil
}

// decodeStrict decodes config into fields, refusing a field fields does not have and a null in any field but those
// nullable names.
func decodeStrict(config json.RawMessage, fields any, nullable ...string) error {
	var values map[string]json.RawMessage
	if err := json.Unmarshal(config, &values); err != nil {
		return errors.New("config must be a JSON object")
	}
	for name, value := range values {
		if string(value) == "null" && !slices.Contains(nullable, name) {
			return fmt.Errorf("%s must not be null", name)
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(config))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(fields); err != nil {
		// The decoder's errors name the field; a type error can quote the value.
		var typeError *json.UnmarshalTypeError
		if errors.As(err, &typeError) {
			// The field is named within the decoded struct, which embeds the server's own.
			field := strings.TrimPrefix(strings.TrimPrefix(typeError.Field, "stdioServer."), "httpServer.")
			return fmt.Errorf("%s has the wrong type", field)
		}
		return errors.New("config holds a field this transport does not take")
	}
	return nil
}

// checkEndpoint refuses a URL that is not http or https, or has no host, or carries credentials, a query or a
// fragment.
func checkEndpoint(endpoint string) error {
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return errors.New("url must be an http or https URL with a host")
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(endpoint, "#") {
		return errors.New("url must not carry credentials, a query or a fragment")
	}
	return nil
}

// defaultEnvironment names the variables a command inherits from this process: a command must not see this service's
// secrets.
var defaultEnvironment = []string{"HOME", "LOGNAME", "PATH", "SHELL", "TERM", "USER"}

func (s stdioServer) transport(*linkedToken) (mcp.Transport, error) {
	command := exec.Command(s.Command, s.Args...)
	for _, name := range defaultEnvironment {
		// A value starting with "()" is an exported shell function, which is left out.
		if value, set := os.LookupEnv(name); set && !strings.HasPrefix(value, "()") {
			command.Env = append(command.Env, name+"="+value)
		}
	}
	for name, value := range s.Env {
		command.Env = append(command.Env, name+"="+value)
	}
	if command.Env == nil {
		// Nil would inherit the whole environment.
		command.Env = []string{}
	}
	if s.Cwd != nil {
		command.Dir = *s.Cwd
	}
	command.Stderr = os.Stderr
	return &mcp.CommandTransport{Command: command}, nil
}

func (s httpServer) transport(linked *linkedToken) (mcp.Transport, error) {
	transport := &mcp.StreamableClientTransport{
		Endpoint:   s.URL,
		HTTPClient: &http.Client{Transport: headers{values: s.Headers, next: observability.HTTPTransport(http.DefaultTransport)}},
	}
	switch credential := s.credential.(type) {
	case linkedAccount:
		transport.OAuthHandler = linked
	case mountedBearer:
		token, err := os.ReadFile(credential.path)
		if err != nil {
			return nil, errors.New("configured MCP static bearer file is unavailable")
		}
		if len(bytes.TrimSpace(token)) == 0 {
			return nil, errors.New("configured MCP static bearer file is empty")
		}
		transport.OAuthHandler = staticToken{token: strings.TrimSpace(string(token))}
	}
	return transport, nil
}

// headers sets the configured headers on each request.
type headers struct {
	values map[string]string
	next   http.RoundTripper
}

func (h headers) RoundTrip(request *http.Request) (*http.Response, error) {
	if len(h.values) == 0 {
		return h.next.RoundTrip(request)
	}
	request = request.Clone(request.Context())
	for name, value := range h.values {
		request.Header.Set(name, value)
	}
	return h.next.RoundTrip(request)
}

// staticToken authorizes every request with a mounted bearer token.
type staticToken struct{ token string }

func (s staticToken) TokenSource(context.Context) (oauth2.TokenSource, error) {
	return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: s.token}), nil
}

func (staticToken) Authorize(_ context.Context, _ *http.Request, response *http.Response) error {
	return refused(response)
}

// linkedToken checks the live linkage on every request, including each page of tools/list.
// A rotated bearer needs its own session and discovery before it can authorize a call.
type linkedToken struct {
	linkages    Linkages
	serverID    string
	fingerprint [sha256.Size]byte
	// bound bounds the read: go-sdk asks with the session's context, which has no deadline.
	bound time.Duration
}

func (l linkedToken) read(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, l.bound)
	defer cancel()
	token, err := requestToken(ctx, l.linkages, l.serverID)
	if err != nil || sha256.Sum256([]byte(token)) != l.fingerprint {
		// Linkage read errors can carry sensitive request material.
		return "", errors.New("MCP OAuth linkage unavailable or changed")
	}
	return token, nil
}

func (l linkedToken) TokenSource(ctx context.Context) (oauth2.TokenSource, error) {
	token, err := l.read(ctx)
	if err != nil {
		return nil, err
	}
	return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: token}), nil
}

func (linkedToken) Authorize(_ context.Context, _ *http.Request, response *http.Response) error {
	return refused(response)
}

// refused is the end of a request the server refused as unauthorized: this service runs no authorization flow of
// its own, so the credential stays refused until it is replaced.
func refused(response *http.Response) error {
	response.Body.Close()
	return fmt.Errorf("the MCP server refused the credential: %s", response.Status)
}
