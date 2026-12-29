package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/llm_ingress/llmingressconfig"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/baggage"
	"go.opentelemetry.io/otel/metric"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var (
	credentialHeaders = map[string]struct{}{
		"authorization": {}, "x-api-key": {}, "x-litellm-api-key": {},
	}
	untrustedMetadataHeaders = map[string]struct{}{
		"x-litellm-agent-id": {}, "x-litellm-customer-id": {}, "x-litellm-spend-logs-metadata": {},
	}
	// providerCallHeaders are the headers a delegating central sampler sets to name the provider call it
	// makes. Like every x-agentplane- header they are removed before forwarding; delegatedClaims turns the
	// accepted ones into claims.
	providerCallHeaders = map[string]verifiedClaim{
		"x-agentplane-step-id":    verifiedStepID,
		"x-agentplane-attempt-id": verifiedAttemptID,
		"x-agentplane-attempt-no": verifiedAttemptNo,
	}
	identityHeaderPrefixes = []string{"x-agentplane-", "x-environment-", "x-sandbox-", "x-pod-", "x-agent-", "x-thread-"}
	proxyMethods           = []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions, http.MethodHead}
)

type ingressHandler struct {
	// admission admits every inference request: a workload subject directly, or a configured
	// central sampler acting for an Identity.
	admission    auth.Rule
	transport    *http.Transport
	roundTripper http.RoundTripper
	baseURL      *url.URL
	key          string
	attribution  *llmingressconfig.Attribution
	codex        *codexCatalog
	routes       *routeGrants
	logBody      bool
	logger       *slog.Logger
	// strippedHeaders counts caller copies of configured attribution and strip_headers headers the ingress removed.
	strippedHeaders metric.Int64Counter
	pool            chan struct{}
	poolWaitTimeout time.Duration
	// sockets bounds open Responses WebSockets, nil when the relay is off. Each socket's upgraded
	// connection comes from socketTransport, so it counts against neither pool nor transport's limit.
	sockets         chan struct{}
	socketTransport *http.Transport
}

// newIngressHandler serves inference for the subjects resolver authenticates. identities, required
// when central_sampler_services is non-empty, reads the live Identities the central samplers may act for.
// grants is the LLM route grants each call is checked against.
func newIngressHandler(c config, resolver auth.SubjectResolver, identities auth.IdentityUIDReader, grants routeGrantView, logger *slog.Logger) (*ingressHandler, error) {
	settings := c.settings
	baseURL, err := url.Parse(settings.GetLitellmUrl())
	if err != nil {
		return nil, errors.New("invalid LiteLLM URL")
	}
	admission := auth.AnySubject(resolver)
	if services := settings.GetCentralSamplerServices(); len(services) > 0 {
		actors := make([]auth.ServiceDelegator, 0, len(services))
		for _, id := range services {
			actors = append(actors, auth.ServiceDelegator{SPIFFEID: id})
		}
		if admission, err = admission.AllowServiceDelegationFrom(actors, identities); err != nil {
			return nil, err
		}
	}
	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, errors.New("default HTTP transport is not configurable")
	}
	transport = transport.Clone()
	transport.DisableCompression = true
	limits := settings.GetForwarding()
	transport.TLSHandshakeTimeout = limits.GetTlsHandshakeTimeout().AsDuration()
	transport.IdleConnTimeout = limits.GetIdleConnTimeout().AsDuration()
	transport.MaxIdleConns = int(limits.GetMaxIdleConns())
	transport.MaxIdleConnsPerHost = int(limits.GetMaxIdleConnsPerHost())
	transport.MaxConnsPerHost = int(limits.GetHttpSlots())
	dialer := &net.Dialer{
		Timeout:   limits.GetDialTimeout().AsDuration(),
		KeepAlive: limits.GetTcpKeepAlive().AsDuration(),
	}
	writeTimeout := limits.GetWriteTimeout().AsDuration()
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := dialer.DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		return writeTimeoutConn{Conn: conn, timeout: writeTimeout}, nil
	}
	var codex *codexCatalog
	if catalog := settings.GetCodexModelCatalogFile(); catalog != "" {
		if codex, err = loadCodexCatalog(catalog); err != nil {
			return nil, err
		}
	}
	var sockets chan struct{}
	var socketTransport *http.Transport
	if relay := settings.GetWebsockets(); relay != nil {
		sockets = make(chan struct{}, relay.GetMaxConnections())
		socketTransport = transport.Clone()
		// sockets bounds the connections; a refused handshake's connection is not kept for reuse.
		socketTransport.MaxConnsPerHost = 0
		socketTransport.DisableKeepAlives = true
	}
	routes, err := newRouteGrants(settings.GetRouteGrants(), grants, logger)
	if err != nil {
		return nil, err
	}
	strippedHeaders, err := otel.Meter("agentplane/llm_ingress").Int64Counter(
		"agentplane_llm_ingress_caller_attribution_headers_stripped_total",
		metric.WithDescription("Caller-sent copies of a configured attribution header, removed before forwarding."),
	)
	if err != nil {
		return nil, fmt.Errorf("create stripped-header counter: %w", err)
	}
	return &ingressHandler{
		admission:       admission,
		transport:       transport,
		roundTripper:    observability.HTTPTransport(transport),
		baseURL:         baseURL,
		key:             c.liteLLMKey,
		attribution:     settings.GetAttribution(),
		codex:           codex,
		routes:          routes,
		logBody:         settings.GetLogLlmRequests(),
		logger:          logger,
		strippedHeaders: strippedHeaders,
		pool:            make(chan struct{}, limits.GetHttpSlots()),
		poolWaitTimeout: limits.GetSlotWaitTimeout().AsDuration(),
		sockets:         sockets,
		socketTransport: socketTransport,
	}, nil
}

// writeTimeoutConn bounds a blocked outbound request write without imposing a
// timeout on the response stream read from the same full-duplex connection.
type writeTimeoutConn struct {
	net.Conn
	timeout time.Duration
}

func (c writeTimeoutConn) Write(data []byte) (int, error) {
	if err := c.Conn.SetWriteDeadline(time.Now().Add(c.timeout)); err != nil {
		return 0, err
	}
	return c.Conn.Write(data)
}

func (h *ingressHandler) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	if request.URL.Path == "/healthz" && request.Method == http.MethodGet {
		writeHealth(writer)
		return
	}
	if !allowedMethod(request.Method) {
		writer.Header().Set("Allow", strings.Join(proxyMethods, ", "))
		http.Error(writer, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	caller, okay := h.authenticate(writer, request)
	if !okay {
		return
	}
	h.serveAuthenticated(writer, request, caller)
}

func writeHealth(writer http.ResponseWriter) {
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(writer, `{"status":"ok"}`)
}

func (h *ingressHandler) serveAuthenticated(writer http.ResponseWriter, request *http.Request, caller verifiedCaller) {
	if request.URL.Path == codexCatalogPath && request.Method == http.MethodGet {
		if h.codex == nil {
			writeJSONError(writer, http.StatusNotFound, "Codex model catalog is not configured")
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("ETag", h.codex.etag)
		_, _ = writer.Write(h.codex.body)
		return
	}
	h.forward(writer, request, caller)
}

func allowedMethod(method string) bool {
	return slices.Contains(proxyMethods, method)
}

// verifiedCaller is who an admitted request is attributed to.
type verifiedCaller struct {
	claims   map[verifiedClaim]string
	logAttrs []any
	// sessionID is the central Session a delegating sampler named in its envelope; its Identity is
	// the subject, so no header claim applies.
	sessionID string
}

func (h *ingressHandler) authenticate(writer http.ResponseWriter, request *http.Request) (verifiedCaller, bool) {
	admitted, err := h.admission.AdmitRequest(request, 0)
	var caller verifiedCaller
	if err == nil {
		caller, err = admittedCaller(admitted)
	}
	switch {
	case err == nil:
		return caller, true
	case errors.Is(err, auth.ErrInvalidBearer) || status.Code(err) == codes.Unauthenticated:
		writeJSONError(writer, http.StatusUnauthorized, "invalid workload credentials")
	case status.Code(err) == codes.PermissionDenied:
		writeJSONError(writer, http.StatusForbidden, "delegated caller refused")
	default:
		writeJSONError(writer, http.StatusInternalServerError, "workload authentication unavailable")
	}
	return verifiedCaller{}, false
}

// admittedCaller attributes the admitted call: a direct subject by its own claims; a trusted
// central sampler acting for an Identity by that Identity and the Session its envelope names.
func admittedCaller(ctx context.Context) (verifiedCaller, error) {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return verifiedCaller{}, err
	}
	switch admission := admission.(type) {
	case auth.DirectAdmission:
		principal, err := auth.Caller(ctx)
		if err != nil {
			return verifiedCaller{}, err
		}
		return verifiedCaller{claims: subjectClaims(principal), logAttrs: callerLogAttrs(principal)}, nil
	case auth.IdentityAdmission:
		return verifiedCaller{claims: subjectClaims(admission.Caller), logAttrs: callerLogAttrs(admission.Caller)}, nil
	case auth.DelegatedServiceIdentityAdmission:
		session := admission.Provenance.GetSession()
		if session == nil {
			return verifiedCaller{}, status.Error(codes.PermissionDenied, "delegated inference requires Session provenance")
		}
		return verifiedCaller{claims: map[verifiedClaim]string{verifiedIdentity: admission.EffectiveCaller.Name, verifiedIdentityUID: admission.EffectiveCaller.UID}, logAttrs: []any{"subject_kind", "identity", "subject_name", admission.EffectiveCaller.Name, "actor_spiffe_id", admission.Actor.SPIFFEID}, sessionID: session.GetSessionId()}, nil
	default:
		return verifiedCaller{}, status.Error(codes.PermissionDenied, "the admitted caller kind is not served")
	}
}

func (h *ingressHandler) forward(writer http.ResponseWriter, incoming *http.Request, caller verifiedCaller) {
	requestID := rand.Text()
	// A socket is attributed like its caller's HTTP calls: a central Session for a delegating sampler,
	// else the workload's Identity and Environment. A native Codex app-server serves every Session of its
	// Environment over one provider URL and token, so its sockets name no narrower caller.
	// TODO: attribute native Codex per instance by giving each its own local proxy port (or per-thread
	// provider URL) that the proxy maps to a Session. That is caller-asserted, as is anything the
	// Environment sends: a workload in the same Pod could use another instance's port.
	socket := h.sockets != nil && responsesWebSocket(incoming)
	slots, transport := h.pool, h.roundTripper
	if socket {
		slots, transport = h.sockets, h.socketTransport
	}
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-incoming.Context().Done():
		return
	case <-time.After(h.poolWaitTimeout):
		attrs := requestLogAttrs(requestID, incoming, caller)
		attrs = append(attrs, "timeout", h.poolWaitTimeout.String(), "websocket", socket)
		h.logger.Warn("llm forwarding slot acquisition timed out", attrs...)
		writeJSONError(writer, http.StatusBadGateway, "LiteLLM backend unavailable")
		return
	}

	delegated, refusal := delegatedClaims(incoming.Header, caller)
	if refusal != nil {
		writeJSONError(writer, refusal.status, refusal.detail)
		return
	}
	if socket && namesProviderCall(delegated) {
		// The handshake's attribution applies to every call on the socket, so it cannot name one.
		writeJSONError(writer, http.StatusBadRequest, "a WebSocket carries many provider calls; its handshake names none")
		return
	}
	verified, err := verifiedRequestHeaders(caller.claims, h.key, h.attribution, delegated)
	if err != nil {
		writeJSONError(writer, http.StatusInternalServerError, "Could not attach verified attribution")
		return
	}
	identityUID := caller.claims[verifiedIdentityUID]
	if !socket {
		if refusal := h.routes.admitBody(incoming, identityUID, requestLogAttrs(requestID, incoming, caller)); refusal != nil {
			writeJSONError(writer, refusal.status, refusal.detail)
			return
		}
	}

	// Only a relayed socket switches protocols: without an Upgrade value, ReverseProxy forwards no
	// protocol switch to LiteLLM. A switched socket's frames pass unchanged in both directions.
	if !socket {
		incoming.Header.Del("Upgrade")
	}

	// On HTTP/1 the server closes the unread request body once response headers are written, but
	// the outbound Transport is still finishing its read of that body, and fails the backend
	// connection when it errors. HTTP/2 is always full duplex and reports ErrNotSupported.
	if err := http.NewResponseController(writer).EnableFullDuplex(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		writeJSONError(writer, http.StatusInternalServerError, "Could not stream the response")
		return
	}

	var requestBody *boundedCapture
	proxy := &httputil.ReverseProxy{
		Rewrite: func(out *httputil.ProxyRequest) {
			out.SetURL(h.baseURL)
			for _, name := range dropUntrustedRequestHeaders(out.Out.Header, h.attribution) {
				h.logger.Warn("caller sent a header the ingress removes or sets itself; removed", append(requestLogAttrs(requestID, incoming, caller), "header", name)...)
				h.strippedHeaders.Add(incoming.Context(), 1, metric.WithAttributes(attribute.String("header", name)))
			}
			maps.Copy(out.Out.Header, verified)
			if socket {
				// The ingress reads each client message, so the socket carries frames no extension changes.
				out.Out.Header.Del("Sec-WebSocket-Extensions")
			}
			// A bodyless request has a nil or NoBody Body. Wrapping nil makes the transport's body
			// probe dereference it on its own goroutine, outside the handler's recovery, and the
			// whole process exits.
			if h.logBody && out.Out.Body != nil && out.Out.Body != http.NoBody {
				requestBody = &boundedCapture{ReadCloser: out.Out.Body, limit: maxLoggedRequestBody}
				out.Out.Body = requestBody
			}
		},
		Transport:     transport,
		FlushInterval: -1,
		ModifyResponse: func(response *http.Response) error {
			for name := range credentialHeaders {
				response.Header.Del(name)
			}
			if h.codex != nil && incoming.URL.Path == "/v1/responses" {
				response.Header.Set("X-Models-Etag", h.codex.etag)
			}
			if socket && response.StatusCode == http.StatusSwitchingProtocols {
				conn, ok := response.Body.(io.ReadWriteCloser)
				if !ok {
					return errors.New("switched protocol body is not writable")
				}
				response.Body = h.routes.socket(incoming.Context(), conn, identityUID, requestLogAttrs(requestID, incoming, caller))
			}
			if h.logBody {
				h.logger.Info("llm response start", "id", requestID, "status", response.StatusCode,
					"content_type", response.Header.Get("Content-Type"))
				// A switched protocol's body is the socket itself, which ReverseProxy needs writable;
				// its frames are not logged.
				if response.StatusCode != http.StatusSwitchingProtocols {
					response.Body = &loggedResponseBody{ReadCloser: response.Body, logger: h.logger, id: requestID, status: response.StatusCode}
				}
			}
			return nil
		},
		ErrorLog: slog.NewLogLogger(h.logger.Handler(), slog.LevelWarn),
		ErrorHandler: func(writer http.ResponseWriter, request *http.Request, err error) {
			// A body the route grants refuse fails as it is read, before LiteLLM has all of it.
			var refusal *routeRefusal
			if errors.As(err, &refusal) {
				writeJSONError(writer, refusal.status, refusal.detail)
				return
			}
			if request.Context().Err() == nil {
				attrs := requestLogAttrs(requestID, incoming, caller)
				var urlErr *url.Error
				if errors.As(err, &urlErr) {
					err = urlErr.Err
				}
				attrs = append(attrs, "error", err)
				h.logger.Warn("llm backend forwarding failed", attrs...)
				writeJSONError(writer, http.StatusBadGateway, "LiteLLM backend unavailable")
			}
		},
	}
	if h.logBody {
		defer func() {
			if requestBody == nil {
				return
			}
			attrs := append([]any{"id", requestID}, caller.logAttrs...)
			h.logger.Info("llm request", append(attrs, "method", incoming.Method,
				"path", incoming.URL.Path, "body", fmt.Sprintf("%q", requestBody.captured.Bytes()),
				"body_bytes", requestBody.total, "body_truncated", requestBody.total > requestBody.captured.Len())...)
		}()
	}
	proxy.ServeHTTP(writer, incoming)
}

// responsesWebSocket is a Responses WebSocket handshake (OpenAI's WebSocket mode).
func responsesWebSocket(request *http.Request) bool {
	return request.Method == http.MethodGet && request.URL.Path == "/v1/responses" &&
		strings.EqualFold(request.Header.Get("Upgrade"), "websocket")
}

func requestLogAttrs(requestID string, incoming *http.Request, caller verifiedCaller) []any {
	return append([]any{"id", requestID, "method", incoming.Method, "path", incoming.URL.Path}, caller.logAttrs...)
}

// callerLogAttrs names the verified caller by subject kind and name (a ServiceAccount also by
// namespace), and its Pod when known, so an Identity caller never logs as an empty account.
func callerLogAttrs(subject auth.Subject) []any {
	switch subject := subject.(type) {
	case auth.Principal:
		attrs := []any{"subject_kind", "service_account", "subject_name", subject.Account.Name}
		if subject.Account.Namespace != "" {
			attrs = append(attrs, "namespace", subject.Account.Namespace)
		}
		return append(attrs, podLogAttrs(subject.PodName, subject.PodUID)...)
	case auth.IdentityPrincipal:
		return append([]any{"subject_kind", "identity", "subject_name", subject.Identity.Name}, podLogAttrs(subject.PodName, subject.PodUID)...)
	default:
		panic(fmt.Sprintf("unknown subject %T", subject))
	}
}

func podLogAttrs(podName, podUID string) []any {
	if podName == "" {
		return nil
	}
	return []any{"pod", podName, "pod_uid", podUID}
}

// maxLoggedRequestBody bounds the request body prefix kept for `log_llm_requests`; the body itself
// is streamed to LiteLLM, never buffered.
const maxLoggedRequestBody = 1 << 20

// boundedCapture passes a body through unchanged while keeping its first `limit` bytes.
type boundedCapture struct {
	io.ReadCloser
	limit    int
	captured bytes.Buffer
	total    int
}

func (c *boundedCapture) Read(p []byte) (int, error) {
	n, err := c.ReadCloser.Read(p)
	c.captured.Write(p[:min(n, max(c.limit-c.captured.Len(), 0))])
	c.total += n
	return n, err
}

// loggedResponseBody logs each raw response chunk and whether the stream completed.
type loggedResponseBody struct {
	io.ReadCloser
	logger   *slog.Logger
	id       string
	status   int
	chunk    int
	complete bool
}

func (b *loggedResponseBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.logger.Info("llm response chunk", "id", b.id, "status", b.status, "chunk", b.chunk, "body", fmt.Sprintf("%q", p[:n]))
		b.chunk++
	}
	if err == io.EOF {
		b.complete = true
	}
	return n, err
}

func (b *loggedResponseBody) Close() error {
	b.logger.Info("llm response end", "id", b.id, "complete", b.complete)
	return b.ReadCloser.Close()
}

// dropUntrustedRequestHeaders removes what the caller must not choose. ReverseProxy has already
// removed hop-by-hop headers and `Connection`-named ones. It returns the lowercase names of
// configured attribution headers the caller sent, which the ingress replaces with its own values.
func dropUntrustedRequestHeaders(headers http.Header, attribution *llmingressconfig.Attribution) []string {
	for name := range headers {
		lower := strings.ToLower(name)
		_, credential := credentialHeaders[lower]
		_, untrusted := untrustedMetadataHeaders[lower]
		if credential || untrusted || hasIdentityHeaderPrefix(lower) || lower == auth.DelegationMetadataKey ||
			lower == "host" || lower == "content-length" || lower == "baggage" {
			delete(headers, name)
		}
	}
	removed := map[string]struct{}{}
	for _, header := range attribution.GetJsonHeaders() {
		removed[strings.ToLower(header.GetName())] = struct{}{}
	}
	for _, field := range attribution.GetHeaders() {
		removed[strings.ToLower(field.GetKey())] = struct{}{}
	}
	for _, name := range attribution.GetStripHeaders() {
		removed[name] = struct{}{}
	}
	var stripped []string
	for name := range headers {
		lower := strings.ToLower(name)
		if _, ok := removed[lower]; ok {
			stripped = append(stripped, lower)
			delete(headers, name)
		}
	}
	slices.Sort(stripped)
	return slices.Compact(stripped)
}

// subjectClaims are the verified claims a caller has. A ServiceAccount caller has no identity
// claims and an Identity caller no namespace or service_account claim, so neither is ever
// attributed with the other's empty fields.
func subjectClaims(subject auth.Subject) map[verifiedClaim]string {
	switch subject := subject.(type) {
	case auth.Principal:
		return map[verifiedClaim]string{
			verifiedNamespace:      subject.Account.Namespace,
			verifiedServiceAccount: subject.Account.Name,
			verifiedPodName:        subject.PodName,
			verifiedPodUID:         subject.PodUID,
		}
	case auth.IdentityPrincipal:
		claims := map[verifiedClaim]string{
			verifiedIdentity:    subject.Identity.Name,
			verifiedIdentityUID: subject.Identity.UID,
		}
		if uid := subject.Workload.Environment.UID; uid != "" {
			claims[verifiedEnvironmentUID] = uid
		}
		if subject.PodUID != "" {
			claims[verifiedPodName] = subject.PodName
			claims[verifiedPodUID] = subject.PodUID
		}
		return claims
	default:
		panic(fmt.Sprintf("unknown subject %T", subject))
	}
}

// refusal is the error response for a request whose delegated attribution the ingress will not accept.
type refusal struct {
	status int
	detail string
}

// delegatedClaims are the claims only a delegating central sampler has: the Session its envelope names,
// and the provider call it names in x-agentplane-step-id, -attempt-id and -attempt-no. The sampler
// authenticates as the actor, so these headers are audit correlation, not authority. Any other caller
// sending one is refused, and so is a malformed value.
func delegatedClaims(header http.Header, caller verifiedCaller) (map[verifiedClaim]string, *refusal) {
	claims := map[verifiedClaim]string{}
	sessionHeader := header.Get("x-agentplane-session-id")
	switch {
	case caller.sessionID != "" && sessionHeader != "":
		return nil, &refusal{http.StatusForbidden, "a delegated call names its Session in the envelope, not a header"}
	case caller.sessionID != "":
		claims[verifiedSessionID] = caller.sessionID
	case sessionHeader != "":
		return nil, &refusal{http.StatusForbidden, "Session attribution requires typed delegation"}
	}
	for name, claim := range providerCallHeaders {
		values := header.Values(name)
		if len(values) == 0 {
			continue
		}
		if caller.sessionID == "" {
			return nil, &refusal{http.StatusForbidden, "provider call attribution requires typed delegation"}
		}
		if len(values) != 1 || !validProviderCallValue(claim, values[0]) {
			return nil, &refusal{http.StatusBadRequest, "malformed " + name}
		}
		claims[claim] = values[0]
	}
	return claims, nil
}

func namesProviderCall(delegated map[verifiedClaim]string) bool {
	for _, claim := range providerCallHeaders {
		if _, ok := delegated[claim]; ok {
			return true
		}
	}
	return false
}

// validProviderCallValue accepts a canonical UUID for an ID and a positive integer that fits the
// sampler's smallint attempt number.
func validProviderCallValue(claim verifiedClaim, value string) bool {
	if claim == verifiedAttemptNo {
		number, err := strconv.Atoi(value)
		return err == nil && number > 0 && number <= math.MaxInt16 && strconv.Itoa(number) == value
	}
	parsed, err := uuid.Parse(value)
	return err == nil && parsed.String() == value
}

// verifiedRequestHeaders are the headers LiteLLM trusts: the server-held key and attribution
// derived from the admitted caller's verified claims plus the delegated claims a central sampler
// supplied. A field whose claim the caller lacks is omitted.
func verifiedRequestHeaders(
	claims map[verifiedClaim]string,
	key string,
	attribution *llmingressconfig.Attribution,
	delegated map[verifiedClaim]string,
) (http.Header, error) {
	forwarded := make(http.Header)
	forwarded.Set("Authorization", "Bearer "+key)
	claims = maps.Collect(maps.All(claims))
	maps.Copy(claims, delegated)
	for _, header := range attribution.GetJsonHeaders() {
		members := make(map[string]string, len(header.GetFields()))
		for _, field := range header.GetFields() {
			if value, ok := claims[fieldClaim(field)]; ok {
				members[field.GetKey()] = value
			}
		}
		metadata, err := json.Marshal(members)
		if err != nil {
			return nil, err
		}
		forwarded.Set(header.GetName(), string(metadata))
	}
	for _, field := range attribution.GetHeaders() {
		if value, ok := claims[fieldClaim(field)]; ok {
			forwarded.Set(field.GetKey(), value)
		}
	}
	if fields := attribution.GetBaggage(); len(fields) > 0 {
		value, err := agentplaneIdentityBaggage(fields, claims)
		if err != nil {
			return nil, err
		}
		forwarded.Set("baggage", value)
	}
	return forwarded, nil
}

func agentplaneIdentityBaggage(fields []*llmingressconfig.Field, claims map[verifiedClaim]string) (string, error) {
	// Baggage is derived only from the authenticated subject.
	outgoing := baggage.Baggage{}
	for _, field := range fields {
		value, ok := claims[fieldClaim(field)]
		if !ok {
			continue
		}
		member, err := baggage.NewMemberRaw(field.GetKey(), value)
		if err != nil {
			return "", err
		}
		outgoing, err = outgoing.SetMember(member)
		if err != nil {
			return "", err
		}
	}
	return outgoing.String(), nil
}

func hasIdentityHeaderPrefix(name string) bool {
	return slices.ContainsFunc(identityHeaderPrefixes, func(prefix string) bool {
		return strings.HasPrefix(name, prefix)
	})
}

func writeJSONError(writer http.ResponseWriter, status int, detail string) {
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	_, _ = fmt.Fprintf(writer, `{"detail":%q}`, detail)
}
