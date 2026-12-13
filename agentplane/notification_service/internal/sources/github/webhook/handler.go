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
	"sync"
	"time"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/publication/fanout"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/settings"
	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.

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

	invalidDelivery = "invalid GitHub delivery"
	backendDown     = "backend temporarily unavailable"
	internalFault   = "internal server error"
)

// Handler bounds both readers holding a body through commit and requests waiting to start a read.
type Handler struct {
	asyncReceipts bool
	appID         int64
	secret        []byte
	maxBodyBytes  int64
	payloadHours  *int
	slots         chan struct{}
	waiting       chan struct{}
	queueWait     time.Duration
	database      *fanout.Coordinator
	bound         time.Duration
}

// New is the handler for the App that settings name. The settings are validated by their owner.
func New(appSettings settings.Settings, retention settings.Retention, database *fanout.Coordinator) *Handler {
	return &Handler{
		asyncReceipts: appSettings.AsyncReceipts,
		appID:         appSettings.AppID,
		secret:        []byte(appSettings.WebhookSecret),
		maxBodyBytes:  int64(appSettings.MaxBodyBytes),
		payloadHours:  retention.PayloadHours,
		slots:         make(chan struct{}, appSettings.WebhookConcurrency),
		waiting:       make(chan struct{}, appSettings.WebhookQueueSize),
		queueWait:     time.Duration(appSettings.WebhookQueueWaitMS) * time.Millisecond,
		database:      database,
		bound:         time.Duration(appSettings.WebhookTimeoutMS) * time.Millisecond,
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
		return "ingress_busy"
	}
	wait, cancel := context.WithTimeout(ctx, h.queueWait)
	defer cancel()
	count := webhookMetrics().waiting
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
		return "admission_cancelled"
	}
	return "admission_timeout"
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), h.bound)
	defer cancel()
	m := webhookMetrics()
	m.attempts.Add(ctx, 1)
	if reason := h.admit(ctx); reason != "" {
		logRequestFailure(ctx, r.Header, http.StatusServiceUnavailable, reason, nil)
		w.Header().Set("Retry-After", busyRetryAfter)
		respond(ctx, w, http.StatusServiceUnavailable, refusal{Detail: "GitHub ingress busy"})
		return
	}
	defer func() { <-h.slots }()
	m.active.Add(ctx, 1)
	defer m.active.Add(context.WithoutCancel(ctx), -1)
	deadline, _ := ctx.Deadline()
	// The bound covers a body that never finishes, which no context can interrupt.
	if err := http.NewResponseController(w).SetReadDeadline(deadline); err != nil {
		logRequestFailure(ctx, r.Header, http.StatusInternalServerError, "body_deadline_unavailable", nil)
		respond(ctx, w, http.StatusInternalServerError, refusal{Detail: internalFault})
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, h.maxBodyBytes+1))
	switch {
	case timedOut(ctx, err):
		logRequestFailure(ctx, r.Header, http.StatusServiceUnavailable, "body_timeout", nil)
		respond(ctx, w, http.StatusServiceUnavailable, refusal{Detail: backendDown})
		return
	case err != nil:
		logRequestFailure(ctx, r.Header, http.StatusBadRequest, "body_unreadable", nil)
		respond(ctx, w, http.StatusBadRequest, refusal{Detail: "request body unreadable"})
		return
	case int64(len(raw)) > h.maxBodyBytes:
		logRequestFailure(ctx, r.Header, http.StatusRequestEntityTooLarge, "body_too_large", nil)
		respond(ctx, w, http.StatusRequestEntityTooLarge, refusal{Detail: "GitHub payload exceeds configured limit"})
		return
	}
	status, body := h.receive(ctx, r.Header, raw)
	respond(ctx, w, status, body)
}

// receive checks and stores one delivery, in this order: the delivery ID, then the signature
// (so that nothing about an unsigned body is learned from its refusal), a ping, and last the payload.
func (h *Handler) receive(ctx context.Context, header http.Header, raw []byte) (int, any) {
	event := header.Get("X-GitHub-Event")
	deliveryID, err := uuid.Parse(header.Get("X-GitHub-Delivery"))
	if err != nil {
		logRequestFailure(ctx, header, http.StatusBadRequest, "invalid_delivery_id", nil)
		return http.StatusBadRequest, refusal{Detail: invalidDelivery}
	}
	if !h.signed(raw, header.Get("X-Hub-Signature-256")) {
		logRequestFailure(ctx, header, http.StatusUnauthorized, "invalid_signature", nil)
		return http.StatusUnauthorized, refusal{Detail: "invalid GitHub signature"}
	}
	if event == "ping" {
		recordAccepted(ctx, "ping")
		return http.StatusAccepted, receipt{Accepted: true}
	}
	ingest, err := github.ParseDelivery(h.appID, event, deliveryID, raw)
	switch {
	case errors.Is(err, github.ErrUnsupportedEvent):
		logRequestFailure(ctx, header, http.StatusBadRequest, "unsupported_event", nil)
		return http.StatusBadRequest, refusal{Detail: invalidDelivery}
	case errors.Is(err, github.ErrMissingRepository):
		logRequestFailure(ctx, header, http.StatusBadRequest, "missing_repository", nil)
		return http.StatusBadRequest, refusal{Detail: invalidDelivery}
	case errors.Is(err, github.ErrInvalidPayload):
		logRequestFailure(ctx, header, http.StatusBadRequest, "payload_validation", err)
		return http.StatusBadRequest, refusal{Detail: invalidDelivery}
	case err != nil:
		logRequestFailure(ctx, header, http.StatusInternalServerError, "payload_unreadable", nil)
		return http.StatusInternalServerError, refusal{Detail: internalFault}
	}
	if h.payloadHours != nil && *h.payloadHours == 0 {
		ingest.Payload = nil
	}
	created, err := h.database.Receive(ctx, ingest, h.asyncReceipts)
	switch {
	case errors.Is(err, githubstate.ErrDeliveryReused):
		logRequestFailure(ctx, header, http.StatusConflict, "delivery_reused", nil)
		return http.StatusConflict, refusal{Detail: err.Error()}
	case errors.Is(err, context.DeadlineExceeded) || (err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded)):
		logRequestFailure(ctx, header, http.StatusServiceUnavailable, "ingest_timeout", nil)
		return http.StatusServiceUnavailable, refusal{Detail: backendDown}
	case unavailable(ctx, err):
		logRequestFailure(ctx, header, http.StatusServiceUnavailable, "ingest_unavailable", nil)
		return http.StatusServiceUnavailable, refusal{Detail: backendDown}
	case err != nil:
		logRequestFailure(ctx, header, http.StatusInternalServerError, "ingest_failed", nil)
		return http.StatusInternalServerError, refusal{Detail: internalFault}
	}
	if created {
		recordAccepted(ctx, "new")
	} else {
		recordAccepted(ctx, "duplicate")
	}
	return http.StatusAccepted, receipt{Accepted: true, Duplicate: !created}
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

var webhookMetrics = sync.OnceValue(func() requestMetrics {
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
	return requestMetrics{
		attempts: counter("attempts_total", "Requests before admission and signature validation"),
		accepted: counter("accepted_total", "Accepted webhook requests by outcome"),
		failures: counter("failures_total", "GitHub webhook failures by fixed reason"),
		active:   gauge("active", "Admitted requests holding capacity"),
		waiting:  gauge("waiting", "Requests waiting for admission before reading the body"),
	}
})

func recordAccepted(ctx context.Context, outcome string) {
	webhookMetrics().accepted.Add(context.WithoutCancel(ctx), 1, metric.WithAttributes(attribute.String("outcome", outcome)))
}

// logRequestFailure records only fixed reasons and bounded, untrusted headers. The
// payload, signature and raw transport errors never enter logs or metric labels.
func logRequestFailure(ctx context.Context, header http.Header, status int, reason string, problem error) {
	webhookMetrics().failures.Add(context.WithoutCancel(ctx), 1, metric.WithAttributes(attribute.String("reason", reason)))
	event, truncated := boundedEvent(header.Get("X-GitHub-Event"))
	attributes := []any{"event", event, "event_truncated", truncated, "status", status, "reason", reason}
	if id, err := uuid.Parse(header.Get("X-GitHub-Delivery")); err == nil {
		attributes = append(attributes, "delivery_id", id.String())
	}
	if problem != nil {
		attributes = append(attributes, "problem", problem.Error())
	}
	slog.WarnContext(ctx, "GitHub webhook rejected", attributes...)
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
