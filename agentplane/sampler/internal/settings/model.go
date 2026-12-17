package settings

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/chatcompletions"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

const (
	AuthTypeBearer = "bearer"
	// AuthTypeAgentplaneIngress is Agentplane's LLM ingress: it uses the sampler's projected
	// workload token or central sampler service SVID, and a Session executing as an Identity is
	// sampled as a delegating actor for that Identity (providerAuthorization).
	AuthTypeAgentplaneIngress = "agentplane_ingress"
	AuthTypeAnthropicAPIKey   = "anthropic_api_key"
)

// Extra headers are public request metadata. Reserve authentication, delegation,
// tracing, HTTP framing and the provider adapters' own protocol headers.
var (
	extraHeaderName  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	extraHeaderValue = regexp.MustCompile(`^[ -~]+$`)
)

// ValidateExtraHeaders checks configured headers and, on recovery, the headers a stored request recorded.
func ValidateExtraHeaders(headers map[string]string) error {
	for name, value := range headers {
		reserved := strings.HasPrefix(name, "x-agentplane-") || strings.HasPrefix(name, "agentplane-") ||
			strings.HasPrefix(name, "x-litellm-") || strings.HasPrefix(name, "x-forwarded-")
		switch name {
		case "authorization", "proxy-authorization", "cookie", "x-api-key", "api-key", "x-auth-token", "x-access-token",
			"host", "connection", "proxy-connection", "keep-alive", "upgrade", "te", "trailer", "transfer-encoding",
			"content-type", "content-length", "content-encoding", "accept-encoding", "expect", "forwarded",
			"traceparent", "tracestate", "baggage", "anthropic-version", "anthropic-beta",
			"x-openai-internal-codex-responses-lite", "x-codex-beta-features":
			reserved = true
		}
		if reserved || !extraHeaderName.MatchString(name) {
			return invalidSetting("extra_headers", "expected a lowercase, non-reserved provider header name")
		}
		if !extraHeaderValue.MatchString(value) || strings.TrimSpace(value) != value {
			return invalidSetting("extra_headers", "expected a nonempty printable ASCII value without surrounding whitespace")
		}
	}
	return nil
}

// API is the model route's API style.
func API(model *samplerconfig.Model) protocol.APIStyle {
	return protocol.APIStyle(model.GetApi())
}

// ExecEncoding is the model route's exec tool encoding: exec_tool_encoding, else the deprecated exec_encoding.
func ExecEncoding(model *samplerconfig.Model) protocol.ExecEncoding {
	switch model.GetExecToolEncoding() {
	case samplerconfig.ExecEncoding_EXEC_ENCODING_FREEFORM:
		return protocol.ExecEncodingFreeform
	case samplerconfig.ExecEncoding_EXEC_ENCODING_JSON:
		return protocol.ExecEncodingJSON
	default:
		return protocol.ExecEncoding(model.GetExecEncoding())
	}
}

// Dialect is the Responses dialect of a responses route, or "" for another API: api_dialect, else the deprecated
// dialect.
func Dialect(model *samplerconfig.Model) responses.Dialect {
	return responsesDialect(model.GetResponses())
}

func responsesDialect(settings *samplerconfig.Responses) responses.Dialect {
	switch settings.GetApiDialect() {
	case samplerconfig.ResponsesDialect_RESPONSES_DIALECT_LITE:
		return responses.DialectLite
	case samplerconfig.ResponsesDialect_RESPONSES_DIALECT_STANDARD:
		return responses.DialectStandard
	default:
		return responses.Dialect(settings.GetDialect())
	}
}

// ContextCompatibleRoutes is route's group in context_compatibility_route_groups, else in the deprecated
// context_compatibility_groups; nil when route is ungrouped.
func (s Settings) ContextCompatibleRoutes(route string) []string {
	for _, group := range s.GetContextCompatibilityRouteGroups() {
		if slices.Contains(group.GetRoutes(), route) {
			return group.GetRoutes()
		}
	}
	for _, routes := range s.GetContextCompatibilityGroups() {
		names := routeNames(routes.GetValues())
		if slices.Contains(names, route) {
			return names
		}
	}
	return nil
}

// SameEffect compares settings as the getters read them: a field written with its default value equals an omitted
// one, so a renderer that starts or stops writing defaults never makes two routes incompatible.
func SameEffect(left, right proto.Message) bool {
	return proto.Equal(withoutDefaults(left), withoutDefaults(right))
}

func withoutDefaults(message proto.Message) proto.Message {
	message = proto.Clone(message)
	if message != nil {
		toLegacyForm(message)
		clearDefaults(message.ProtoReflect())
	}
	return message
}

// toLegacyForm rewrites the enum settings and the thinking mode in message into their deprecated form, so either
// form compares equal. CLEANUP(added 2026-12-17): remove once the deprecated strings are reserved.
func toLegacyForm(message proto.Message) {
	switch settings := message.(type) {
	case *samplerconfig.Responses:
		if settings.GetApiDialect() != samplerconfig.ResponsesDialect_RESPONSES_DIALECT_UNSPECIFIED {
			settings.Dialect, settings.ApiDialect = proto.String(string(responsesDialect(settings))), nil
		}
	case *samplerconfig.AnthropicMessages:
		switch mode := settings.GetThinking().GetMode().(type) {
		case *samplerconfig.AnthropicThinking_Adaptive:
			settings.Thinking = &samplerconfig.AnthropicThinking{Type: proto.String("adaptive"), BlockBinding: mode.Adaptive.GetBlockBinding()}
		case *samplerconfig.AnthropicThinking_Disabled:
			settings.Thinking = &samplerconfig.AnthropicThinking{Type: proto.String("disabled")}
		case *samplerconfig.AnthropicThinking_Enabled:
			settings.Thinking = &samplerconfig.AnthropicThinking{Type: proto.String("enabled"), BudgetTokens: proto.Int32(mode.Enabled.GetBudgetTokens())}
		}
	case *samplerconfig.ChatCompaction:
		if replacement := settings.GetReplacement(); replacement.GetMessageRole() != samplerconfig.ChatRole_CHAT_ROLE_UNSPECIFIED {
			replacement.Role, replacement.MessageRole = proto.String(string(chatcompletions.ReplacementRole(replacement))), nil
		}
	}
}

func clearDefaults(message protoreflect.Message) {
	message.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		switch {
		case field.IsList() || field.IsMap():
		case field.Message() != nil:
			clearDefaults(value.Message())
		case value.Equal(field.Default()):
			message.Clear(field)
		}
		return true
	})
}

// AuthType is the AuthType* constant naming auth's method: the method oneof, else the deprecated type.
func AuthType(auth *samplerconfig.Auth) string {
	switch auth.GetMethod().(type) {
	case *samplerconfig.Auth_Bearer:
		return AuthTypeBearer
	case *samplerconfig.Auth_AnthropicApiKey:
		return AuthTypeAnthropicAPIKey
	case *samplerconfig.Auth_AgentplaneIngress:
		return AuthTypeAgentplaneIngress
	}
	return auth.GetType()
}

// UsesServiceSVID reports a connection that authenticates with the central Sampler's service SVID.
func UsesServiceSVID(connection *samplerconfig.Connection) bool {
	return AuthType(connection.GetAuth()) == AuthTypeAgentplaneIngress && peertls.ClientTLSFromConfig(connection.GetTls()).UsesSVID()
}

// httpClient builds the connection's own client and connection pool. A service-SVID connection
// verifies the selected service; external providers use the standard HTTPS verifier. Requests are
// traced and carry W3C trace context to the provider or LLM ingress. The TLS
// config reloads rotated certificates, so the client may be kept for the process lifetime.
func httpClient(connection *samplerconfig.Connection) (*http.Client, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if tls := peertls.ClientTLSFromConfig(connection.GetTls()); tls != nil {
		config, err := tls.TLSConfig()
		if err != nil {
			return nil, err
		}
		transport.TLSClientConfig = config
	}
	return &http.Client{Transport: observability.HTTPTransport(transport)}, nil
}

// ProviderClients holds one HTTP client per configured connection, shared by every Session so
// provider requests reuse keep-alive (and TLS) connections. A client is built on first use; a
// failed build (for example, an SVID not yet mounted) is retried on the next request.
type ProviderClients struct {
	connections map[string]*samplerconfig.Connection
	mu          sync.Mutex
	clients     map[string]*http.Client
}

func NewProviderClients(connections map[string]*samplerconfig.Connection) *ProviderClients {
	return &ProviderClients{connections: connections, clients: map[string]*http.Client{}}
}

// Client returns the shared client for the named connection.
func (p *ProviderClients) Client(name string) (*http.Client, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if client, ok := p.clients[name]; ok {
		return client, nil
	}
	connection, ok := p.connections[name]
	if !ok {
		return nil, fmt.Errorf("unknown connection %s", name)
	}
	client, err := httpClient(connection)
	if err != nil {
		return nil, err
	}
	p.clients[name] = client
	return client, nil
}

// credentialSource is auth's inline credential and credential file, "" when absent: the method oneof's, else the
// deprecated fields'.
func credentialSource(auth *samplerconfig.Auth) (credential, file string) {
	switch method := auth.GetMethod().(type) {
	case *samplerconfig.Auth_Bearer:
		return method.Bearer.GetCredential(), method.Bearer.GetCredentialFile()
	case *samplerconfig.Auth_AnthropicApiKey:
		return method.AnthropicApiKey.GetCredential(), method.AnthropicApiKey.GetCredentialFile()
	case *samplerconfig.Auth_AgentplaneIngress:
		return method.AgentplaneIngress.GetCredential(), method.AgentplaneIngress.GetCredentialFile()
	}
	return auth.GetCredential(), auth.GetCredentialFile()
}

// ReadCredential returns the inline credential or the trimmed contents of credential_file, read on each call so a
// rotated file takes effect.
func ReadCredential(auth *samplerconfig.Auth) (string, error) {
	credential, file := credentialSource(auth)
	if (credential == "") == (file == "") {
		return "", errors.New("connection auth requires exactly one of credential and credential_file")
	}
	if credential != "" {
		return credential, nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("read provider credential file: %w", err)
	}
	credential = strings.TrimSpace(string(data))
	if credential == "" {
		return "", errors.New("provider credential file is empty")
	}
	return credential, nil
}
