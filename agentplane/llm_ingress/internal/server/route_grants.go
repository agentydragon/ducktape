package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/agentydragon/ducktape/agentplane/llm_ingress/llmingressconfig"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/policy/client/routeaccess"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// routeGrantView is the policy calls are checked against: the LLM route rules of the policy namespace and
// the health of the watches that keep them current. A zero view grants nothing.
type routeGrantView struct {
	index  *reader.Index[routeaccess.Rule]
	health *watchhealth.Health
}

// watchRouteGrants follows the LLM route grants of namespace until ctx ends.
func watchRouteGrants(ctx context.Context, policy policypb.PolicyServiceClient, namespace string, identities *identitycache.Cache) (routeGrantView, error) {
	health := watchhealth.New()
	watches := reader.NewWatches(health)
	feeds, err := reader.WatchPolicy(watches, policy, namespace, identities)
	if err != nil {
		return routeGrantView{}, err
	}
	index := routeaccess.NewIndex()
	reader.WatchRules(feeds, index)
	go watches.Run(ctx)
	return routeGrantView{index: index, health: health}, nil
}

// synced waits for the first complete snapshot of the LLM route grants.
func (v routeGrantView) synced(ctx context.Context) error {
	for {
		changed := v.health.Changed()
		if v.health.Status().Synced {
			return nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// routeGrants decides whether a call reaches LiteLLM. A call names its LLM route in its JSON body's top-level
// `model`; a Responses WebSocket names one in each `response.create` message. Only a route granted to the
// caller's Identity passes. In observe mode every call passes, and each one the grants would refuse is
// logged and counted.
type routeGrants struct {
	view     routeGrantView
	enforce  bool
	maxBytes int64
	buffered atomic.Int64
	logger   *slog.Logger
	// refusals counts the calls the grants refused, or in observe mode would have refused.
	refusals metric.Int64Counter
}

func newRouteGrants(settings *llmingressconfig.RouteGrants, view routeGrantView, logger *slog.Logger) (*routeGrants, error) {
	refusals, err := otel.Meter("agentplane/llm_ingress").Int64Counter(
		"agentplane_llm_ingress_route_refusals_total",
		metric.WithDescription("Calls whose LLM route is not granted to the caller's Identity, by reason and whether they were refused or only observed."),
	)
	if err != nil {
		return nil, fmt.Errorf("create route refusal counter: %w", err)
	}
	return &routeGrants{
		view:     view,
		enforce:  settings.GetMode() == llmingressconfig.RouteGrantMode_ROUTE_GRANT_MODE_ENFORCE,
		maxBytes: int64(settings.GetMaxBodyBytes()),
		logger:   logger,
		refusals: refusals,
	}, nil
}

// routeRefusal is why a call does not get its LLM route.
type routeRefusal struct {
	status int
	// reason is the metric label.
	reason string
	detail string
}

func (r *routeRefusal) Error() string { return r.detail }

func unreadable(detail string) *routeRefusal {
	return &routeRefusal{status: http.StatusBadRequest, reason: "unreadable", detail: detail}
}

// decide checks a named route against the caller's grants. identityUID is empty for a caller with no Identity,
// which is granted nothing.
func (g *routeGrants) decide(identityUID, route string) *routeRefusal {
	switch {
	case route == "":
		return &routeRefusal{status: http.StatusForbidden, reason: "no_route", detail: "the call names no LLM route in `model`"}
	case g.view.health == nil || !g.view.health.Available():
		return &routeRefusal{status: http.StatusServiceUnavailable, reason: "grants_unavailable", detail: "LLM route grants are unavailable"}
	case identityUID == "" || !routeaccess.Granted(g.view.index, reader.Identity{UID: identityUID}, route):
		return &routeRefusal{status: http.StatusForbidden, reason: "not_granted", detail: fmt.Sprintf("LLM route %q is not granted to this Identity", route)}
	}
	return nil
}

// refuses records a refusal and reports whether it stops the call.
func (g *routeGrants) refuses(ctx context.Context, refusal *routeRefusal, route string, attrs []any) bool {
	if refusal == nil {
		return false
	}
	message := "route grant would refuse call"
	if g.enforce {
		message = "route grant refused call"
	}
	g.logger.Warn(message, append(attrs, "route", route, "reason", refusal.reason, "detail", refusal.detail)...)
	g.refusals.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", refusal.reason), attribute.Bool("enforced", g.enforce)))
	return g.enforce
}

// admitBody finishes enforcement before ReverseProxy can open a backend request.
// Observe mode continues to stream even when a call would be refused.
func (g *routeGrants) admitBody(request *http.Request, identityUID string, attrs []any) *routeRefusal {
	var refusal *routeRefusal
	var route string
	switch encoding := request.Header.Get("Content-Encoding"); {
	case request.Body == nil || request.Body == http.NoBody:
		refusal = g.decide(identityUID, "")
	case encoding != "" && !strings.EqualFold(encoding, "identity"):
		refusal = unreadable("the ingress reads a call's LLM route only from an unencoded body")
	case !g.enforce:
		request.Body = g.observeBody(request, identityUID, attrs)
		return nil
	case request.ContentLength > g.maxBytes:
		refusal = g.tooLarge()
	default:
		var body *grantedBody
		body, refusal = g.bufferBody(request.Body)
		if refusal == nil {
			route, refusal = g.checkRoute(body.reader(), identityUID)
			if refusal == nil {
				body.Reader = body.reader()
				request.Body = body
				return nil
			}
			_ = body.Close()
		}
	}
	if g.refuses(request.Context(), refusal, route, attrs) {
		return refusal
	}
	return nil
}

func (g *routeGrants) tooLarge() *routeRefusal {
	return &routeRefusal{status: http.StatusRequestEntityTooLarge, reason: "too_large", detail: fmt.Sprintf("the request body is over %d bytes", g.maxBytes)}
}

func (g *routeGrants) checkRoute(body io.Reader, uid string) (string, *routeRefusal) {
	fields, err := topLevelStrings(body, "model")
	if err != nil {
		return "", unreadable("the request body names no LLM route: " + err.Error())
	}
	route := fields["model"]
	return route, g.decide(uid, route)
}

// Use fixed blocks so an unknown Content-Length cannot cause a large reservation
// or a growing slice to retain multiple copies. Share the budget across uploads.
const (
	bodyBlock  = 32 << 10
	bodyBudget = 128 << 20
)

type grantedBody struct {
	io.Reader
	blocks  [][]byte
	release func()
}

func (b *grantedBody) reader() io.Reader {
	parts := make([]io.Reader, len(b.blocks))
	for i, block := range b.blocks {
		parts[i] = bytes.NewReader(block)
	}
	return io.MultiReader(parts...)
}

func (b *grantedBody) Close() error {
	b.release()
	return nil
}

func (g *routeGrants) bufferBody(input io.ReadCloser) (*grantedBody, *routeRefusal) {
	defer input.Close()
	body := new(grantedBody)
	var reserved int64
	body.release = sync.OnceFunc(func() {
		body.blocks = nil
		g.buffered.Add(-reserved)
	})
	remaining := g.maxBytes
	for {
		size := min(remaining+1, int64(bodyBlock))
		reserved += size
		if g.buffered.Add(size) > max(int64(bodyBudget), g.maxBytes+1) {
			_ = body.Close()
			return nil, &routeRefusal{status: http.StatusServiceUnavailable, reason: "buffer_full", detail: "request body capacity unavailable"}
		}
		block := make([]byte, size)
		var n int
		var err error
		for n < len(block) && err == nil {
			var read int
			read, err = input.Read(block[n:])
			n += read
		}
		remaining -= int64(n)
		if remaining < 0 {
			_ = body.Close()
			return nil, g.tooLarge()
		}
		body.blocks = append(body.blocks, block[:n])
		if err == io.EOF {
			return body, nil
		}
		if err != nil {
			_ = body.Close()
			return nil, unreadable("could not read the complete request body")
		}
	}
}

// Observe mode never delays forwarding for a decision. Feed the scanner while
// the transport reads; once the scanner finishes the rest passes unchecked.
type observedBody struct {
	io.ReadCloser
	scan *io.PipeWriter
	done chan struct{}
}

func (g *routeGrants) observeBody(r *http.Request, uid string, attrs []any) *observedBody {
	reader, writer := io.Pipe()
	body := &observedBody{ReadCloser: r.Body, scan: writer, done: make(chan struct{})}
	ctx := r.Context()
	stop := context.AfterFunc(ctx, func() { _ = writer.CloseWithError(ctx.Err()) })
	go func() {
		defer close(body.done)
		defer stop()
		defer reader.Close()
		limited := &io.LimitedReader{R: reader, N: g.maxBytes + 1}
		route, refusal := g.checkRoute(limited, uid)
		if limited.N == 0 {
			route, refusal = "", g.tooLarge()
		}
		if ctx.Err() == nil {
			g.refuses(ctx, refusal, route, attrs)
		}
	}()
	return body
}

func (b *observedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		_, _ = b.scan.Write(p[:n])
	}
	if err != nil {
		_ = b.scan.CloseWithError(err)
		<-b.done
	}
	return n, err
}

func (b *observedBody) Close() error {
	_ = b.scan.Close()
	return b.ReadCloser.Close()
}

// topLevelStrings reads the named members of one JSON object. It refuses a body that is not one JSON object,
// a named member that is not a string, and a named member given twice: LiteLLM keeps a repeated key's last
// value, so a second `model` could name another route than the one checked. Keys match exactly, as LiteLLM's do.
func topLevelStrings(body io.Reader, names ...string) (map[string]string, error) {
	decoder := json.NewDecoder(body)
	decoder.UseNumber()
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, errors.New("not a JSON object")
	}
	found := map[string]string{}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		key, _ := token.(string)
		if !slices.Contains(names, key) {
			if err := skipValue(decoder); err != nil {
				return nil, err
			}
			continue
		}
		if _, seen := found[key]; seen {
			return nil, fmt.Errorf("%q is given twice", key)
		}
		value, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		text, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("%q is not a string", key)
		}
		found[key] = text
	}
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("data after the JSON object")
	}
	return found, nil
}

// skipValue reads one JSON value token by token, so a large value is never held whole a second time.
func skipValue(decoder *json.Decoder) error {
	depth := 0
	for {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		switch token {
		case json.Delim('{'), json.Delim('['):
			depth++
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
		if depth == 0 {
			return nil
		}
	}
}

// checkSocketMessage checks one whole client message of a Responses WebSocket. Only a `response.create`
// names an LLM route. A `response.interrupt` or `response.steer` acts on the socket's last checked
// response.create without selecting a route and passes. Any other message is refused.
func (g *routeGrants) checkSocketMessage(ctx context.Context, identityUID string, attrs []any, text bool, message []byte) error {
	var refusal *routeRefusal
	var route string
	if !text {
		refusal = unreadable("a Responses WebSocket carries only text messages")
	} else if fields, err := topLevelStrings(bytes.NewReader(message), "type", "model"); err != nil {
		refusal = unreadable("a WebSocket message names no LLM route: " + err.Error())
	} else {
		route = fields["model"]
		switch fields["type"] {
		case "response.create":
			refusal = g.decide(identityUID, route)
		case "response.interrupt", "response.steer":
		default:
			refusal = &routeRefusal{status: http.StatusForbidden, reason: "unknown_message", detail: fmt.Sprintf("WebSocket message type %q is not relayed", fields["type"])}
			attrs = append(attrs, "message_type", fields["type"])
		}
	}
	if g.refuses(ctx, refusal, route, attrs) {
		return refusal
	}
	return nil
}

// socket checks the client's messages on a relayed Responses WebSocket before they reach LiteLLM.
func (g *routeGrants) socket(ctx context.Context, conn io.ReadWriteCloser, identityUID string, attrs []any) *checkedSocket {
	attrs = slices.Clip(attrs)
	return &checkedSocket{
		ReadWriteCloser: conn,
		observe:         !g.enforce,
		messages: &clientMessages{limit: g.maxBytes, check: func(text bool, message []byte) error {
			return g.checkSocketMessage(ctx, identityUID, attrs, text, message)
		}},
		onError: func(err error) {
			// checkSocketMessage has already recorded its own refusals.
			var refusal *routeRefusal
			if !errors.As(err, &refusal) {
				g.refuses(ctx, unreadable(err.Error()), "", attrs)
			}
		},
	}
}
