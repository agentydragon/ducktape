package providerio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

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
// evidence when capture is enabled; they are never copied into error evidence.
func ProviderStatusError(ctx context.Context, response *http.Response, provider, requestIDHeader string, limit int64) error {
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
		"provider":    provider,
		"http_status": status,
	}
	if requestID := boundedHeaderValue(response.Header.Get(requestIDHeader), 256); requestID != "" {
		evidence["provider_request_id"] = requestID
	}
	if status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= http.StatusInternalServerError {
		return &protocol.ProviderTransientError{Cause: fmt.Errorf("%s returned HTTP %d", provider, status), RetryAfter: ParseProviderRetryAfter(response.Header.Get("Retry-After"))}
	}
	if code := providerErrorCode(body); code != "" {
		evidence["error_code"] = code
	}
	return &protocol.KnownFailureError{Evidence: evidence}
}

// Free-form messages and unknown fields can echo model input. Keep only
// recognized classifications that an operator can act on, even with capture off.
func providerErrorCode(body []byte) string {
	var envelope struct {
		Error struct {
			Code string `json:"code"`
			Type string `json:"type"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &envelope) != nil {
		return ""
	}
	for _, code := range []string{envelope.Error.Code, envelope.Error.Type} {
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
