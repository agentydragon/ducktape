// Package streams owns the app's raw streaming and generated backend facades and the Electric
// thread-sync relay. It consumes narrow upstream, auth, inventory and console dependencies, and
// returns browser streams or forwarded HTTP responses. It preserves each facade's route allowlist, method and caller policy, operator
// logout revocation, request and drain cancellation, and existing SSE and HTTP wire output. The
// caller registrar supplies authentication; backends keep their own state and authority.
package streams

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"connectrpc.com/connect"
	"github.com/agentydragon/ducktape/agentplane/app/internal/auth"
	"github.com/agentydragon/ducktape/agentplane/app/internal/federation"
	"github.com/agentydragon/ducktape/agentplane/app/internal/httpapi"
	"github.com/agentydragon/ducktape/agentplane/app/internal/httpresponse"
	"github.com/agentydragon/ducktape/agentplane/app/internal/sandboxes"
	upstreamproxy "github.com/agentydragon/ducktape/agentplane/app/internal/upstream"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type Upstream interface {
	ForwardHTTP(http.ResponseWriter, *http.Request, context.Context, string, string) error
}

type SandboxInventory interface {
	GetEnvironment(context.Context, *environmentpb.GetEnvironmentRequest, ...grpc.CallOption) (*environmentpb.EnvironmentDescriptor, error)
}

type Federator interface {
	Exchange(context.Context, federation.SessionLoginRow) (string, error)
}

// Dependencies are the runtime interfaces for the raw facades and console stream.
type Dependencies struct {
	Auth             *auth.Auth
	SandboxNamespace string
	Sandboxes        SandboxInventory
	Federator        Federator
	DispatcherHTTP   Upstream
	EnvironmentHTTP  Upstream
	PolicyHTTP       Upstream
	EgressHTTP       Upstream
	ActionHTTP       Upstream
	ConnectionHTTP   Upstream
	ThreadsHTTP      Upstream
	HistoryHTTP      Upstream
	// Electric is the thread-sync shape relay; nil leaves thread sync unrouted.
	Electric http.Handler
	Console  *sandboxes.ConsoleConnector
	Logger   *slog.Logger
}

// RegisterRoutes installs raw upstream facades, the console stream and Electric thread sync through
// the caller boundary.
func RegisterRoutes(server httpapi.RouteRegistrar, drainDone <-chan struct{}, dependencies Dependencies) {
	routes := newStreamingRoutes(drainDone, dependencies)
	// The generated JSON and Connect handlers share the same credential and lifetime
	// policy. Restrict new Connect routes to browser sessions, including on upstreams
	// whose older HTTP routes also admit workload tokens.
	readWrite := []string{http.MethodGet, http.MethodPost}
	management := []string{http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodDelete}
	for _, route := range []struct {
		prefix, label string
		upstream      Upstream
		serve         func(http.ResponseWriter, *http.Request, Upstream)
		methods       []string
		operatorOnly  bool
	}{
		{"environments", "Environment Service", dependencies.EnvironmentHTTP, routes.environmentFacade, management, false},
		{"actions", "Action facade", dependencies.ActionHTTP, routes.operatorFacade, management, true},
		{"connections", "Connection facade", dependencies.ConnectionHTTP, routes.operatorFacade, management, true},
		{"policy", "Policy Service", dependencies.PolicyHTTP, routes.appSVIDFacade, []string{http.MethodGet, http.MethodPost, http.MethodDelete}, true},
		{"egress", "Egress Service", dependencies.EgressHTTP, routes.appSVIDFacade, []string{http.MethodGet}, true},
		{"threads", "Thread facade", dependencies.ThreadsHTTP, routes.appSVIDFacade, readWrite, true},
		{"history", "History facade", dependencies.HistoryHTTP, routes.historyFacade, readWrite, false},
	} {
		base := "/upstream/" + route.prefix
		gateway := generatedFacade(route.label, route.upstream, route.serve)
		for _, method := range route.methods {
			server.RegisterRawRoute(method+" "+base+"/{path...}", gateway, route.operatorOnly)
		}
		facade, ok := route.upstream.(interface{ ConnectProcedures() []string })
		if !ok {
			continue
		}
		for _, procedure := range facade.ConnectProcedures() {
			server.RegisterRawRoute("POST "+base+procedure, http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
				request.SetPathValue("path", strings.TrimPrefix(procedure, "/"))
				route.serve(w, request, route.upstream)
			}), true)
		}
	}
	// Dispatcher already has an operator-only POST wildcard.
	for _, method := range readWrite {
		server.RegisterRawRoute(method+" /upstream/dispatcher/{path...}", http.HandlerFunc(routes.dispatcher), true)
	}
	server.RegisterRawRoute("GET /environment-uids/{uid}/console/stream", http.HandlerFunc(routes.console), true)
	if dependencies.Electric != nil {
		server.RegisterRawRoute("/threads/{thread_id}/sync/{rest...}", http.HandlerFunc(routes.electric), false)
	}
}

// The generated APIs share a path boundary. Each handler selects the caller
// lifetime and the credentials its backend accepts.
func generatedFacade(label string, upstream Upstream, serve func(http.ResponseWriter, *http.Request, Upstream)) http.HandlerFunc {
	return func(w http.ResponseWriter, request *http.Request) {
		if !upstreamproxy.GeneratedFacadeRouteAllowed(request.Method, request.PathValue("path")) {
			httpresponse.WriteDetailError(w, http.StatusNotFound, "unknown "+strings.TrimSuffix(label, " facade")+" facade route")
			return
		}
		if upstream == nil {
			httpresponse.WriteDetailError(w, http.StatusServiceUnavailable, label+" is not configured")
			return
		}
		serve(w, request, upstream)
	}
}

type streamingRoutes struct {
	drainDone <-chan struct{}
	deps      Dependencies
}

func newStreamingRoutes(drainDone <-chan struct{}, deps Dependencies) *streamingRoutes {
	return &streamingRoutes{drainDone: drainDone, deps: deps}
}

func (r *streamingRoutes) logger() *slog.Logger {
	if r.deps.Logger != nil {
		return r.deps.Logger
	}
	return slog.Default()
}

func (r *streamingRoutes) requestLifetime(request *http.Request) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(request.Context())
	drain := r.drainDone
	go func() {
		select {
		case <-drain:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

func (r *streamingRoutes) operatorLifetime(request *http.Request) (context.Context, context.CancelFunc, error) {
	ctx, cancel := r.requestLifetime(request)
	session, ok := auth.SessionFromContext(request.Context())
	if !ok || session.Login == nil || session.Row == nil || r.deps.Auth == nil {
		cancel()
		return nil, nil, errors.New("operator session is unavailable")
	}
	go func() {
		if err := r.deps.Auth.UntilEnded(ctx, session.Row.ID()); err == nil {
			cancel()
		} else if ctx.Err() == nil {
			r.logger().WarnContext(ctx, "operator session watch failed", "error", err)
		}
	}()
	return ctx, cancel, nil
}

// environmentFacade forwards the generated EnvironmentService API with the app's Pod-bound
// identity. Browser sessions stay tied to logout; bearer callers stay tied to the request.
func (r *streamingRoutes) environmentFacade(w http.ResponseWriter, request *http.Request, upstream Upstream) {
	path := request.PathValue("path")
	lifetime := r.callerLifetime
	if path == "v1/volumes" || strings.HasPrefix(path, "v1/volumes/") || path == "v1/environments:batchGetResourceSummaries" || strings.HasSuffix(path, ":resources") {
		lifetime = r.operatorLifetime
	}
	ctx, cancel, err := lifetime(request)
	if err != nil {
		httpresponse.WriteDetailError(w, http.StatusForbidden, "operator login required")
		return
	}
	defer cancel()
	forwardUpstream(w, request, ctx, upstream, "")
}

// callerLifetime ends a browser session's stream at drain or logout, and a bearer caller's
// stream at drain or request end.
func (r *streamingRoutes) callerLifetime(request *http.Request) (context.Context, context.CancelFunc, error) {
	if session, ok := auth.SessionFromContext(request.Context()); ok && session.Login != nil {
		return r.operatorLifetime(request)
	}
	ctx, cancel := r.requestLifetime(request)
	return ctx, cancel, nil
}

// electric relays Electric shape requests, including live long-polls and SSE, under the
// caller's lifetime.
func (r *streamingRoutes) electric(w http.ResponseWriter, request *http.Request) {
	ctx, cancel, err := r.callerLifetime(request)
	if err != nil {
		httpresponse.WriteDetailError(w, http.StatusForbidden, "operator login required")
		return
	}
	defer cancel()
	r.deps.Electric.ServeHTTP(w, request.WithContext(ctx))
}

func (r *streamingRoutes) dispatcher(w http.ResponseWriter, request *http.Request) {
	ctx, cancel, err := r.operatorLifetime(request)
	if err != nil {
		httpresponse.WriteDetailError(w, http.StatusForbidden, "operator login required")
		return
	}
	defer cancel()
	if r.deps.DispatcherHTTP == nil {
		httpresponse.WriteDetailError(w, http.StatusServiceUnavailable, "Dispatcher is not configured")
		return
	}
	forwardUpstream(w, request, ctx, r.deps.DispatcherHTTP, "")
}

// These backends admit the app's service SVID; the browser session bounds each stream.
func (r *streamingRoutes) appSVIDFacade(w http.ResponseWriter, request *http.Request, upstream Upstream) {
	ctx, cancel, err := r.operatorLifetime(request)
	if err != nil {
		httpresponse.WriteDetailError(w, http.StatusForbidden, "operator login required")
		return
	}
	defer cancel()
	forwardUpstream(w, request, ctx, upstream, "")
}

func (r *streamingRoutes) historyFacade(w http.ResponseWriter, request *http.Request, upstream Upstream) {
	path := request.PathValue("path")
	if request.Method == http.MethodPost && (strings.HasSuffix(path, "/entities") || "/"+path == historypb.HistoryService_ReadThreadEntities_FullMethodName) {
		if session, ok := auth.SessionFromContext(request.Context()); ok && session.Login != nil {
			// A stable storage namespace, not a credential. Base64 keeps arbitrary OIDC
			// identifiers safe in an HTTP header.
			account, _ := json.Marshal([2]string{session.Login.Issuer, session.Login.Subject})
			w.Header().Set("Agentplane-Cache-Account", base64.RawURLEncoding.EncodeToString(account))
		}
	}
	ctx, cancel, err := r.callerLifetime(request)
	if err != nil {
		httpresponse.WriteDetailError(w, http.StatusForbidden, "operator login required")
		return
	}
	defer cancel()
	forwardUpstream(w, request, ctx, upstream, "")
}

func (r *streamingRoutes) operatorFacade(w http.ResponseWriter, request *http.Request, upstream Upstream) {
	ctx, cancel, err := r.operatorLifetime(request)
	if err != nil {
		httpresponse.WriteDetailError(w, http.StatusForbidden, "operator login required")
		return
	}
	defer cancel()
	caller, _ := auth.CallerFromContext(request.Context())
	session, _ := auth.SessionFromContext(request.Context())
	if caller.Kind != auth.CallerOperator || session == nil || session.Row == nil {
		httpresponse.WriteDetailError(w, http.StatusForbidden, "operator login required")
		return
	}
	if r.deps.Federator == nil {
		httpresponse.WriteDetailError(w, http.StatusServiceUnavailable, `{"code":"operator_federation_not_configured"}`)
		return
	}
	bearer, err := r.deps.Federator.Exchange(ctx, session.Row)
	if err != nil {
		writeFederationError(w, request, err)
		return
	}
	forwardUpstream(w, request, ctx, upstream, bearer)
}

func forwardUpstream(w http.ResponseWriter, request *http.Request, ctx context.Context, upstream Upstream, bearer string) {
	if err := upstream.ForwardHTTP(w, request, ctx, request.PathValue("path"), bearer); err != nil {
		writeUpstreamOpenError(w, request, err)
	}
}

func writeFederationError(w http.ResponseWriter, request *http.Request, err error) {
	var federationError *federation.FederationError
	if errors.As(err, &federationError) {
		body := map[string]any{"detail": map[string]string{"code": federationError.Code}}
		// A rejected exchange never reaches the RPC handler. Preserve the same public
		// detail in a Connect error, including the end-stream envelope for a watch.
		// Keep HTTP 401 visible to the browser's login redirect.
		if federationError.Status != http.StatusUnauthorized && !strings.HasPrefix(request.PathValue("path"), "v1/") {
			code := connect.CodeUnavailable
			if federationError.Status == http.StatusForbidden {
				code = connect.CodePermissionDenied
			}
			message, _ := json.Marshal(body)
			_ = connect.NewErrorWriter().Write(w, request, connect.NewError(code, errors.New(string(message))))
			return
		}
		httpresponse.WriteJSON(w, federationError.Status, body)
		return
	}
	httpresponse.WriteJSON(w, http.StatusBadGateway, map[string]any{"detail": map[string]any{"method": http.MethodPost, "url": "", "upstream_status": nil, "error_type": fmt.Sprintf("%T", err)}})
}

func writeUpstreamOpenError(w http.ResponseWriter, request *http.Request, err error) {
	code := http.StatusServiceUnavailable
	if errors.Is(err, context.DeadlineExceeded) {
		code = http.StatusGatewayTimeout
	}
	path := request.URL.Path
	detail := map[string]any{"method": request.Method, "url": path, "upstream_status": nil, "error_type": fmt.Sprintf("%T", err)}
	httpresponse.WriteJSON(w, code, map[string]any{"detail": detail})
}

func (r *streamingRoutes) console(w http.ResponseWriter, request *http.Request) {
	if r.deps.Sandboxes == nil || r.deps.Console == nil {
		httpresponse.WriteDetailError(w, http.StatusServiceUnavailable, "Sandbox console is unavailable")
		return
	}
	uid := request.PathValue("uid")
	if uid == "" {
		httpresponse.WriteDetailError(w, http.StatusBadRequest, "environment UID is required")
		return
	}
	ctx, cancel, err := r.operatorLifetime(request)
	if err != nil {
		httpresponse.WriteDetailError(w, http.StatusForbidden, "operator login required")
		return
	}
	defer cancel()
	sandbox, err := r.deps.Sandboxes.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: uid})
	if err != nil {
		sandboxHTTPErrorToRaw(w, err)
		return
	}
	if sandbox.GetUid() != uid || sandbox.GetName() == "" {
		httpresponse.WriteDetailError(w, http.StatusServiceUnavailable, "Environment identity is incomplete or mismatched")
		return
	}
	startSSE(w)
	console, err := r.deps.Console.Open(ctx, &identitypb.EnvironmentTarget{Namespace: r.deps.SandboxNamespace, Name: sandbox.GetName(), Uid: uid})
	if err != nil {
		r.consoleError(w, ctx, "Sandbox console stream failed", err)
		return
	}
	defer console.Close()
	r.relayConsole(w, ctx, console)
}

func (r *streamingRoutes) consoleError(w http.ResponseWriter, ctx context.Context, message string, err error) {
	var unavailable *sandboxes.ConsoleUnavailableError
	if errors.As(err, &unavailable) {
		_ = writeSSE(w, "unavailable", err.Error())
		return
	}
	r.logger().WarnContext(ctx, message, "error", err)
}

func (r *streamingRoutes) relayConsole(w http.ResponseWriter, ctx context.Context, console io.Reader) {
	// ConsoleConnector closes the connection on cancellation, interrupting Read.
	buffer := make([]byte, 32*1024)
	for {
		n, err := console.Read(buffer)
		if ctx.Err() != nil {
			return
		}
		// JSON encodes a byte slice as the base64 string the browser expects.
		if n > 0 && writeSSE(w, "output", buffer[:n]) != nil {
			return
		}
		if err != nil {
			if err != io.EOF {
				r.consoleError(w, ctx, "Sandbox console stream ended", err)
			}
			return
		}
	}
}

func sandboxHTTPErrorToRaw(w http.ResponseWriter, err error) {
	switch {
	case status.Code(err) == codes.NotFound:
		httpresponse.WriteDetailError(w, http.StatusNotFound, err.Error())
	default:
		httpresponse.WriteDetailError(w, http.StatusServiceUnavailable, "Sandbox inventory is unavailable")
	}
}

func startSSE(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}

func writeSSE(w http.ResponseWriter, event string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data); err != nil {
		return err
	}
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	return nil
}
