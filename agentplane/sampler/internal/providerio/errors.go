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

// ProviderStatusError types a non-success provider HTTP response: transient, with its Retry-After
// hint, for HTTP 408, 429 and 5xx; otherwise a known failure carrying bounded status metadata.
// requestIDHeader identifies the provider's request ID header. Raw bodies remain in WireBytes
// evidence when capture is enabled; they are never copied into error evidence or messages.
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
	evidence := map[string]any{
		"category":    "provider_http_error",
		"provider":    string(api),
		"http_status": status,
	}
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
	requestID := boundedHeaderValue(response.Header.Get(requestIDHeader), 256)
	if requestID != "" {
		evidence["provider_request_id"] = requestID
		message += " (request ID " + requestID + ")"
	}
	if status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= http.StatusInternalServerError {
		return &protocol.ProviderTransientError{Cause: errors.New(message), RetryAfter: ParseProviderRetryAfter(response.Header.Get("Retry-After"))}
	}
	if code := ErrorCode(envelope.Error); code != "" {
		evidence["error_code"] = code
	}
	return &protocol.KnownFailureError{Message: message, Evidence: evidence}
}

// ErrorSummary renders a provider error object (`{"code", "type", "message"}`) for a failure
// reason. Deviation from ErrorCode's evidence allowlist: the operator accepts a bounded snippet of
// the provider's own message, which can echo model input, for debuggability.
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

// ErrorCode returns the recognized classification of a provider error object
// (`{"code": ..., "type": ...}`), or "". Free-form messages and unknown fields can echo model
// input. Keep only recognized classifications that an operator can act on, even with capture off.
func ErrorCode(object json.RawMessage) string {
	var fields struct {
		Code string `json:"code"`
		Type string `json:"type"`
	}
	if json.Unmarshal(object, &fields) != nil {
		return ""
	}
	for _, code := range []string{fields.Code, fields.Type} {
		switch code {
		case "context_length_exceeded", "invalid_request_error", "invalid_api_key", "model_not_found",
			"insufficient_quota", "authentication_error", "permission_error", "not_found_error",
			"request_too_large", "billing_error", "unsupported_parameter", "content_filter":
			return code
		}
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
	var knownErr *protocol.KnownFailureError
	if errors.As(err, &evidenceErr) || errors.As(err, &phaseErr) || errors.As(err, &knownErr) || ctx.Err() != nil {
		return err
	}
	return &protocol.ProviderTransientError{Cause: err}
}
