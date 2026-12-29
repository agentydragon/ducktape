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

// admitBody checks a call before its body is sent: a call with no body, or an encoded one, is decided here.
// Any other body is checked as it streams to LiteLLM (checkedBody). It returns a refusal that stops the call.
func (g *routeGrants) admitBody(request *http.Request, identityUID string, attrs []any) *routeRefusal {
	var refusal *routeRefusal
	switch encoding := request.Header.Get("Content-Encoding"); {
	case request.Body == nil || request.Body == http.NoBody:
		refusal = g.decide(identityUID, "")
	case encoding != "" && !strings.EqualFold(encoding, "identity"):
		refusal = unreadable("the ingress reads a call's LLM route only from an unencoded body")
	default:
		request.Body = g.checkedBody(request.Context(), request.Body, identityUID, attrs)
		return nil
	}
	if g.refuses(request.Context(), refusal, "", attrs) {
		return refusal
	}
	return nil
}

// errBodyClosed ends the scan of a body its reader closed before reading it all.
var errBodyClosed = errors.New("request body closed")

// checkedBody forwards a request body as it arrives while a scanner reads its top-level `model`, so the
// ingress holds no more than the scanner's current JSON token. It keeps back the body's last byte until the
// whole body is read and decided: LiteLLM never gets a whole call the grants refuse. Refusing, Read fails,
// and the transport abandons the call; ReverseProxy then answers with the refusal.
type checkedBody struct {
	original    io.ReadCloser
	grants      *routeGrants
	ctx         context.Context
	identityUID string
	attrs       []any
	// scan feeds the scanner; scanning is whether it still reads the body.
	scan     *io.PipeWriter
	scanned  chan scanResult
	scanning bool
	closed   atomic.Bool
	read     int64
	chunk    []byte
	// out holds the bytes Read hands out next, in buf; held is the byte kept back, if any.
	out  []byte
	buf  []byte
	held []byte
	// end is what Read returns once out is empty: io.EOF, a refusal or the original's read error.
	end error
}

type scanResult struct {
	fields map[string]string
	err    error
}

func (g *routeGrants) checkedBody(ctx context.Context, original io.ReadCloser, identityUID string, attrs []any) *checkedBody {
	reader, writer := io.Pipe()
	body := &checkedBody{
		original: original, grants: g, ctx: ctx, identityUID: identityUID, attrs: slices.Clip(attrs),
		scan: writer, scanned: make(chan scanResult, 1), scanning: true, chunk: make([]byte, 32<<10),
	}
	// The scanner ends with the call even if nothing reads or closes the body.
	context.AfterFunc(ctx, func() { _ = writer.CloseWithError(errBodyClosed) })
	go func() {
		fields, err := topLevelStrings(reader, "model")
		// A write after the scan ends fails instead of blocking.
		reader.CloseWithError(io.ErrClosedPipe)
		body.scanned <- scanResult{fields: fields, err: err}
	}()
	return body
}

func (b *checkedBody) Read(p []byte) (int, error) {
	for len(b.out) == 0 {
		if b.end != nil {
			return 0, b.end
		}
		b.fill()
	}
	n := copy(p, b.out)
	b.out = b.out[n:]
	return n, nil
}

// fill reads the next chunk of the original body, feeds it to the scanner and moves it to out, keeping back
// the last byte until the body ends.
func (b *checkedBody) fill() {
	n, err := b.original.Read(b.chunk)
	data := b.chunk[:n]
	if n > 0 && b.scanning {
		b.read += int64(n)
		if b.read > b.grants.maxBytes {
			b.stopScan(&routeRefusal{status: http.StatusRequestEntityTooLarge, reason: "too_large", detail: fmt.Sprintf("the request body is over %d bytes", b.grants.maxBytes)}, "")
		} else if _, werr := b.scan.Write(data); werr != nil {
			// The scanner ended before the body did: the body is malformed.
			b.decide(<-b.scanned)
		}
		if b.end != nil {
			return
		}
	}
	b.buf = append(append(b.buf[:0], b.held...), data...)
	b.out = b.buf
	b.held = b.held[:0]
	switch {
	case err == io.EOF:
		if b.scanning {
			_ = b.scan.Close()
			if b.decide(<-b.scanned); b.end != nil {
				b.out = nil
				return
			}
		}
		b.end = io.EOF
	case err != nil:
		b.out, b.end = nil, err
	case len(b.out) > 0:
		b.held = append(b.held, b.out[len(b.out)-1])
		b.out = b.out[:len(b.out)-1]
	}
}

// decide records the scanner's verdict on the body; refusing, it sets the refusal as Read's end.
func (b *checkedBody) decide(result scanResult) {
	b.scanning = false
	if b.closed.Load() || b.ctx.Err() != nil {
		return
	}
	if result.err != nil {
		b.stopScan(unreadable("the request body names no LLM route: "+result.err.Error()), "")
		return
	}
	route := result.fields["model"]
	if refusal := b.grants.decide(b.identityUID, route); b.grants.refuses(b.ctx, refusal, route, b.attrs) {
		b.end = refusal
	}
}

// stopScan ends the scan with a refusal. Enforcing, Read then fails; observing, the rest of the body passes
// unread.
func (b *checkedBody) stopScan(refusal *routeRefusal, route string) {
	if b.scanning {
		b.scanning = false
		_ = b.scan.CloseWithError(errBodyClosed)
		<-b.scanned
	}
	if b.grants.refuses(b.ctx, refusal, route, b.attrs) {
		b.end = refusal
	}
}

func (b *checkedBody) Close() error {
	b.closed.Store(true)
	_ = b.scan.CloseWithError(errBodyClosed)
	return b.original.Close()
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
// names an LLM route; a `response.interrupt` stops a response and passes. Any other message is refused.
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
		case "response.interrupt":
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
