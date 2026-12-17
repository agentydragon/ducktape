// Package webhook is the route GitHub delivers webhooks to.
package webhook

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/publication/fanout"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/durations"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github"
	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	"github.com/agentydragon/ducktape/agentplane/notification_service/notificationconfig"

	githubapi "github.com/google/go-github/v93/github"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	// Pattern is the route's ServeMux pattern.
	Pattern = "POST /v1/webhooks/github"

	// busyRetryAfter is the seconds a saturated replica asks GitHub to wait, which GitHub does not heed.
	busyRetryAfter = "5"
	// maxLoggedEvent bounds the event name a rejection logs; the header is untrusted even under a valid signature.
	maxLoggedEvent = 64

	ingressBusy        = "ingress_busy"
	admissionTimeout   = "admission_timeout"
	admissionCancelled = "admission_cancelled"

	invalidDelivery = "invalid GitHub delivery"
	backendDown     = "backend temporarily unavailable"
	internalFault   = "internal server error"
)

// Handler bounds both readers holding a body through commit and requests waiting to start a read.
type Handler struct {
	metrics       requestMetrics
	asyncReceipts bool
	appID         int64
	secret        []byte
	maxBodyBytes  int64
	// discardPayloads is a zero raw-body retention: only the fact is stored.
	discardPayloads bool
	slots           chan struct{}
	waiting         chan struct{}
	queueWait       time.Duration
	database        *fanout.Coordinator
	bound           time.Duration
}

// New is the handler for the App that settings name, verifying deliveries signed with secret and keeping raw bodies
// as retention says. The settings are validated by their owner.
func New(settings *notificationconfig.GitHubApp, retention *notificationconfig.GitHub, secret string, database *fanout.Coordinator) *Handler {
	return &Handler{
		metrics:         newRequestMetrics(),
		asyncReceipts:   settings.GetAsyncReceipts(),
		appID:           int64(settings.GetAppId()),
		secret:          []byte(secret),
		maxBodyBytes:    int64(settings.GetMaxBodyBytes()),
		discardPayloads: !durations.RawBodiesKeptIndefinitely(retention) && durations.RawBodyRetention(retention) == 0,
		slots:           make(chan struct{}, settings.GetWebhookConcurrency()),
		waiting:         make(chan struct{}, settings.GetWebhookQueueSize()),
		queueWait:       durations.AppWebhookQueueWait(settings),
		database:        database,
		bound:           durations.AppWebhookTimeout(settings),
	}
}

// receipt is the body of an accepted delivery. A redelivery of a stored one is accepted as a duplicate.
type receipt struct {
	Accepted  bool `json:"accepted"`
	Duplicate bool `json:"duplicate"`
}

// refusal is the body of every refusal. Details are fixed strings: nothing from the request or from an error
// reaches GitHub.
type refusal struct {
	Detail string `json:"detail"`
}

// admit returns an empty reason only when the caller owns a slot. No body has been read yet.
func (h *Handler) admit(ctx context.Context) string {
	if ctx.Err() != nil {
		return admissionFailure(ctx)
	}
	select {
	case h.slots <- struct{}{}:
		return ""
	default:
	}
	select {
	case h.waiting <- struct{}{}:
		defer func() { <-h.waiting }()
	default:
		return ingressBusy
	}
	wait, cancel := context.WithTimeout(ctx, h.queueWait)
	defer cancel()
	count := h.metrics.waiting
	count.Add(ctx, 1)
	defer count.Add(context.WithoutCancel(ctx), -1)
	select {
	case h.slots <- struct{}{}:
		if wait.Err() == nil {
			return ""
		}
		<-h.slots
	case <-wait.Done():
	}
	return admissionFailure(wait)
}

func admissionFailure(ctx context.Context) string {
	if errors.Is(ctx.Err(), context.Canceled) {
		return admissionCancelled
	}
	return admissionTimeout
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), h.bound)
	defer cancel()
	m := &h.metrics
	m.attempts.Add(ctx, 1)
	if reason := h.admit(ctx); reason != "" {
		w.Header().Set("Retry-After", busyRetryAfter)
		h.reject(ctx, w, r.Header, http.StatusServiceUnavailable, reason, "GitHub ingress busy", nil)
		return
	}
	defer func() { <-h.slots }()
	m.active.Add(ctx, 1)
	defer m.active.Add(context.WithoutCancel(ctx), -1)
	deadline, _ := ctx.Deadline()
	// The bound covers a body that never finishes, which no context can interrupt.
	if err := http.NewResponseController(w).SetReadDeadline(deadline); err != nil {
		h.reject(ctx, w, r.Header, http.StatusInternalServerError, "body_deadline_unavailable", internalFault, nil)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, h.maxBodyBytes+1))
	switch {
	case timedOut(ctx, err):
		h.reject(ctx, w, r.Header, http.StatusServiceUnavailable, "body_timeout", backendDown, nil)
		return
	case err != nil:
		h.reject(ctx, w, r.Header, http.StatusBadRequest, "body_unreadable", "request body unreadable", nil)
		return
	case int64(len(raw)) > h.maxBodyBytes:
		h.reject(ctx, w, r.Header, http.StatusRequestEntityTooLarge, "body_too_large", "GitHub payload exceeds configured limit", nil)
		return
	}
	h.receive(ctx, w, r.Header, raw)
}

// receive checks and stores one delivery, in this order: the delivery ID, then the signature
// (so that nothing about an unsigned body is learned from its refusal), a ping, and last the payload.
func (h *Handler) receive(ctx context.Context, w http.ResponseWriter, header http.Header, raw []byte) {
	event := header.Get("X-GitHub-Event")
	deliveryID, err := uuid.Parse(header.Get("X-GitHub-Delivery"))
	if err != nil {
		h.reject(ctx, w, header, http.StatusBadRequest, "invalid_delivery_id", invalidDelivery, nil)
		return
	}
	if !h.signed(raw, header.Get("X-Hub-Signature-256")) {
		h.reject(ctx, w, header, http.StatusUnauthorized, "invalid_signature", "invalid GitHub signature", nil)
		return
	}
	if event == "ping" {
		h.recordAccepted(ctx, "ping")
		respond(ctx, w, http.StatusAccepted, receipt{Accepted: true})
		return
	}
	ingest, err := github.ParseDelivery(h.appID, event, deliveryID, raw)
	switch {
	case errors.Is(err, github.ErrUnsupportedEvent):
		h.reject(ctx, w, header, http.StatusBadRequest, "unsupported_event", invalidDelivery, nil)
		return
	case errors.Is(err, github.ErrMissingRepository):
		h.reject(ctx, w, header, http.StatusBadRequest, "missing_repository", invalidDelivery, nil)
		return
	case errors.Is(err, github.ErrInvalidPayload):
		h.reject(ctx, w, header, http.StatusBadRequest, "payload_validation", invalidDelivery, err)
		return
	case err != nil:
		h.reject(ctx, w, header, http.StatusInternalServerError, "payload_unreadable", internalFault, nil)
		return
	}
	if h.discardPayloads {
		ingest.Payload = nil
	}
	created, err := h.database.Receive(ctx, ingest, h.asyncReceipts)
	switch {
	case errors.Is(err, githubstate.ErrDeliveryReused):
		h.reject(ctx, w, header, http.StatusConflict, "delivery_reused", githubstate.ErrDeliveryReused.Error(), nil)
	case errors.Is(err, context.DeadlineExceeded) || (err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded)):
		h.reject(ctx, w, header, http.StatusServiceUnavailable, "ingest_timeout", backendDown, nil)
	case unavailable(ctx, err):
		h.reject(ctx, w, header, http.StatusServiceUnavailable, "ingest_unavailable", backendDown, nil)
	case err != nil:
		h.reject(ctx, w, header, http.StatusInternalServerError, "ingest_failed", internalFault, nil)
	default:
		if created {
			h.recordAccepted(ctx, "new")
		} else {
			h.recordAccepted(ctx, "duplicate")
		}
		respond(ctx, w, http.StatusAccepted, receipt{Accepted: true, Duplicate: !created})
	}
}

func (h *Handler) signed(raw []byte, signature string) bool {
	// GitHub documents lower-case SHA-256 here; the library also accepts other
	// algorithms and uppercase hex, which this endpoint does not.
	return strings.HasPrefix(signature, "sha256=") && signature == strings.ToLower(signature) &&
		githubapi.ValidateSignature(signature, raw, h.secret) == nil
}

// timedOut is a failure that came with the request's time running out, whether on its context or on the connection.
func timedOut(ctx context.Context, err error) bool {
	return err != nil && (ctx.Err() != nil || errors.Is(err, os.ErrDeadlineExceeded))
}

// unavailable is a failure of the request's time or of the connection to the database, which a later delivery may
// not meet. Anything else the store reports is a fault.
func unavailable(ctx context.Context, err error) bool {
	var network net.Error
	return timedOut(ctx, err) || errors.Is(err, driver.ErrBadConn) || errors.As(err, &network)
}

type requestMetrics struct {
	attempts, accepted, failures metric.Int64Counter
	active, waiting              metric.Int64UpDownCounter
}

func newRequestMetrics() requestMetrics {
	meter := otel.Meter("agentplane/notification_service/github")
	const prefix = "agentplane_notifications_github_webhook_"
	counter := func(name, description string) metric.Int64Counter {
		c, err := meter.Int64Counter(prefix+name, metric.WithDescription(description))
		if err != nil {
			slog.Warn("cannot create webhook counter", "name", name, "error", err)
		}
		return c
	}
	gauge := func(name, description string) metric.Int64UpDownCounter {
		c, err := meter.Int64UpDownCounter(prefix+name, metric.WithDescription(description))
		if err != nil {
			slog.Warn("cannot create webhook occupancy metric", "name", name, "error", err)
		}
		return c
	}
	m := requestMetrics{
		attempts: counter("attempts_total", "Requests before admission and signature validation"),
		accepted: counter("accepted_total", "Accepted webhook requests by outcome"),
		failures: counter("failures_total", "GitHub webhook failures by fixed reason"),
		active:   gauge("active", "Admitted requests holding capacity"),
		waiting:  gauge("waiting", "Requests waiting for admission before reading the body"),
	}
	// A rate or increase needs a sample before the first refusal. The handler
	// starts exporting these fixed admission series even on a quiet replica.
	ctx := context.Background()
	m.attempts.Add(ctx, 0)
	m.active.Add(ctx, 0)
	m.waiting.Add(ctx, 0)
	for _, reason := range []string{ingressBusy, admissionTimeout, admissionCancelled} {
		m.recordFailure(ctx, reason, 0)
	}
	return m
}

func (m *requestMetrics) recordFailure(ctx context.Context, reason string, count int64) {
	m.failures.Add(context.WithoutCancel(ctx), count, metric.WithAttributes(attribute.String("reason", reason)))
}

func (h *Handler) recordAccepted(ctx context.Context, outcome string) {
	h.metrics.accepted.Add(context.WithoutCancel(ctx), 1, metric.WithAttributes(attribute.String("outcome", outcome)))
}

// reject records only fixed reasons and bounded, untrusted headers. The
// payload, signature and raw transport errors never enter logs or metric labels.
func (h *Handler) reject(ctx context.Context, w http.ResponseWriter, header http.Header, status int, reason, detail string, problem error) {
	h.metrics.recordFailure(ctx, reason, 1)
	event, truncated := boundedEvent(header.Get("X-GitHub-Event"))
	attributes := []any{"event", event, "event_truncated", truncated, "status", status, "reason", reason}
	if id, err := uuid.Parse(header.Get("X-GitHub-Delivery")); err == nil {
		attributes = append(attributes, "delivery_id", id.String())
	}
	if problem != nil {
		attributes = append(attributes, "problem", problem.Error())
	}
	slog.WarnContext(ctx, "GitHub webhook rejected", attributes...)
	respond(ctx, w, status, refusal{Detail: detail})
}

func boundedEvent(event string) (string, bool) {
	if utf8.RuneCountInString(event) <= maxLoggedEvent {
		return event, false
	}
	return string([]rune(event)[:maxLoggedEvent]), true
}

func respond(ctx context.Context, w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		slog.WarnContext(ctx, "GitHub webhook response not written", "error", err)
	}
}
