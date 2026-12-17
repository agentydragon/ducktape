package providerio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

// ParseProviderRetryAfter parses the delta-seconds and HTTP-date forms. The caller applies the
// provider policy's finite upper bound before persisting it.
func ParseProviderRetryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	isDeltaSeconds := value != ""
	for _, char := range value {
		if char < '0' || char > '9' {
			isDeltaSeconds = false
			break
		}
	}
	if isDeltaSeconds {
		seconds, err := strconv.ParseUint(value, 10, 64)
		if err != nil || seconds > uint64((1<<63-1)/int64(time.Second)) {
			return time.Duration(1<<63 - 1)
		}
		if seconds == 0 {
			return 0
		}
		return time.Duration(seconds) * time.Second
	}
	when, err := http.ParseTime(value)
	if err != nil {
		return 0
	}
	if delay := time.Until(when); delay > 0 {
		return delay
	}
	return 0
}

// ProviderStatusError reports a non-success provider HTTP response as a ProviderFailure whose
// kind comes from the status and any recognized error code. requestIDHeader identifies the
// provider's request ID header. Raw bodies remain in WireBytes evidence when capture is enabled;
// the message carries only a bounded error summary.
func ProviderStatusError(ctx context.Context, response *http.Response, api protocol.APIStyle, requestIDHeader string, limit int64) error {
	// Drain through the normal capture path even when only a prefix is needed
	// for classification. Keep the original per-API response size limits.
	reader := io.LimitReader(response.Body, limit)
	body, err := io.ReadAll(io.LimitReader(reader, 1<<20))
	if err != nil {
		return ProviderTransportError(ctx, err)
	}
	if _, err := io.Copy(io.Discard, reader); err != nil {
		return ProviderTransportError(ctx, err)
	}
	status := response.StatusCode
	message := fmt.Sprintf("%s returned HTTP %d", api.DisplayName(), status)
	var envelope struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(body, &envelope) != nil {
		envelope.Error = nil
	}
	if summary := ErrorSummary(envelope.Error); summary != "" {
		message += ": " + summary
	}
	if requestID := boundedHeaderValue(response.Header.Get(requestIDHeader), 256); requestID != "" {
		message += " (request ID " + requestID + ")"
	}
	return &protocol.ProviderFailure{
		Kind: statusFailureKind(status, envelope.Error), Message: message,
		RetryAfter: ParseProviderRetryAfter(response.Header.Get("Retry-After")),
	}
}

func statusFailureKind(status int, object json.RawMessage) protocol.ProviderFailureKind {
	if kind := ErrorKind(object); kind != "" {
		return kind
	}
	switch {
	case status == http.StatusRequestTimeout:
		return protocol.ProviderFailureRequestTimeout
	case status == http.StatusTooManyRequests:
		return protocol.ProviderFailureRateLimited
	// Anthropic reports overload as HTTP 529.
	case status == 529:
		return protocol.ProviderFailureOverloaded
	case status >= http.StatusInternalServerError:
		return protocol.ProviderFailureServerError
	}
	return protocol.ProviderFailureRejected
}

// ErrorSummary renders a provider error object (`{"code", "type", "message"}`) for a failure
// reason. It includes a bounded snippet of the provider's own message, which can echo model
// input; the operator accepts that for debuggability.
func ErrorSummary(object json.RawMessage) string {
	var fields struct {
		Code    any    `json:"code"`
		Type    any    `json:"type"`
		Message string `json:"message"`
	}
	if json.Unmarshal(object, &fields) != nil {
		return ""
	}
	var labels []string
	for _, value := range []any{fields.Code, fields.Type} {
		var label string
		switch value := value.(type) {
		case string:
			label = boundedText(value, 64)
		case float64:
			label = strconv.FormatFloat(value, 'f', -1, 64)
		}
		if label != "" && !slices.Contains(labels, label) {
			labels = append(labels, label)
		}
	}
	summary := strings.Join(labels, ", ")
	if message := boundedText(fields.Message, errorMessageBytes); message != "" {
		if summary != "" {
			summary += ": "
		}
		summary += message
	}
	return summary
}

const errorMessageBytes = 300

// BoundedMessage bounds provider-written text, such as a refusal, for a failure reason.
func BoundedMessage(text string) string { return boundedText(text, errorMessageBytes) }

// boundedText collapses whitespace and cuts at a UTF-8 boundary within limit bytes.
func boundedText(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) <= limit {
		return text
	}
	cut := text[:limit]
	for !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut + "…"
}

// ErrorKind maps a provider error object (`{"code": ..., "type": ...}`, as in HTTP error bodies
// and in-stream error events) to the failure kind its code or type names, or "" when neither
// names one. Callers decide the kind for the rest.
func ErrorKind(object json.RawMessage) protocol.ProviderFailureKind {
	var fields struct {
		Code any `json:"code"`
		Type any `json:"type"`
	}
	if json.Unmarshal(object, &fields) != nil {
		return ""
	}
	for _, value := range []any{fields.Code, fields.Type} {
		if code, ok := value.(string); ok {
			if kind := CodeKind(code); kind != "" {
				return kind
			}
		}
	}
	return ""
}

// CodeKind maps one provider error code or type to the failure kind it names, or "".
func CodeKind(code string) protocol.ProviderFailureKind {
	switch code {
	case "insufficient_quota", "billing_error":
		return protocol.ProviderFailureQuotaExhausted
	case "context_length_exceeded":
		return protocol.ProviderFailureContextOverflow
	case "content_filter":
		return protocol.ProviderFailureContentFilter
	case "rate_limit_exceeded", "rate_limit_error":
		return protocol.ProviderFailureRateLimited
	case "overloaded_error", "server_is_overloaded", "model_at_capacity", "slow_down":
		return protocol.ProviderFailureOverloaded
	case "server_error", "api_error":
		return protocol.ProviderFailureServerError
	case "request_timeout":
		return protocol.ProviderFailureRequestTimeout
	}
	return ""
}

func boundedHeaderValue(value string, limit int) string {
	value = strings.TrimSpace(value)
	if len(value) > limit {
		return value[:limit]
	}
	return value
}

// ProviderContextError reports a typed phase cancellation when a stream operation observes its
// canceled context. It preserves other errors, including evidence persistence failures.
func ProviderContextError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	var evidenceErr *protocol.ProviderEvidencePersistenceError
	if errors.As(err, &evidenceErr) {
		return err
	}
	var timeout *protocol.ProviderPhaseTimeoutError
	if cause := context.Cause(ctx); errors.As(cause, &timeout) && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		return cause
	}
	return err
}

// ProviderTransportError wraps only upstream read/transport errors. Evidence persistence
// failures, typed phase timeouts, known failures such as the stream limit, and caller
// cancellation retain their distinct meanings.
func ProviderTransportError(ctx context.Context, err error) error {
	err = ProviderContextError(ctx, err)
	if err == nil {
		return nil
	}
	var evidenceErr *protocol.ProviderEvidencePersistenceError
	var phaseErr *protocol.ProviderPhaseTimeoutError
	var failure *protocol.ProviderFailure
	if errors.As(err, &evidenceErr) || errors.As(err, &phaseErr) || errors.As(err, &failure) || ctx.Err() != nil {
		return err
	}
	return &protocol.ProviderFailure{Kind: protocol.ProviderFailureTransport, Message: "provider connection failed", Cause: err}
}
