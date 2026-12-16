package protocol

import (
	"errors"
	"fmt"
	"time"
)

// Errors are distinguished by callers at the service boundary.
var (
	ErrMissing      = errors.New("resource not found")
	ErrPrecondition = errors.New("resource is not in a state that permits this operation")
	ErrInvalid      = errors.New("request is invalid")
)

type UnknownEffectError struct{ Reason string }

func (e *UnknownEffectError) Error() string {
	if e.Reason == "" {
		return "remote effect outcome is unknown; automatic replay is unsafe"
	}
	return e.Reason
}

// KnownFailureError records a provider or pre-dispatch rejection whose effect is known.
// Message is the user-visible failure reason: keep it short, from typed fields plus at most a
// bounded provider error snippet. Evidence is persisted with the intent and may hold whole
// provider payloads, so Error never prints it.
type KnownFailureError struct {
	Evidence map[string]any
	Message  string
}

// ProviderTransientError marks an upstream transport, status, or incomplete response failure that
// is safe to resample because provider sampling has no external mutation effect.
type ProviderTransientError struct {
	Cause      error
	RetryAfter time.Duration
}

func (e *ProviderTransientError) Error() string {
	if e.Cause == nil {
		return "transient provider failure"
	}
	return fmt.Sprintf("transient provider failure: %v", e.Cause)
}

func (e *ProviderTransientError) Unwrap() error { return e.Cause }

func (e *KnownFailureError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return "known failure without a message (sampler bug); see the recorded intent evidence"
}

// ProviderFailureKind says why a provider call failed, independent of the provider API.
// Providers and providerio report it; the runtime decides in one place whether it is retried.
type ProviderFailureKind string

const (
	// ProviderFailureTransport is a connection, write or read error before a terminal event.
	ProviderFailureTransport ProviderFailureKind = "transport"
	// ProviderFailureRequestTimeout is the provider reporting that the request timed out.
	ProviderFailureRequestTimeout ProviderFailureKind = "request_timeout"
	ProviderFailureRateLimited    ProviderFailureKind = "rate_limited"
	// ProviderFailureQuotaExhausted is an exhausted quota or billing problem, which OpenAI also
	// reports as HTTP 429.
	ProviderFailureQuotaExhausted ProviderFailureKind = "quota_exhausted"
	ProviderFailureOverloaded     ProviderFailureKind = "overloaded"
	ProviderFailureServerError    ProviderFailureKind = "server_error"
	// ProviderFailureTruncated is a stream that ended before its terminal event.
	ProviderFailureTruncated ProviderFailureKind = "truncated"
	// ProviderFailureBlocked is a provider refusing the request without naming a reason, such as
	// the ChatGPT subscription route's bare "Request blocked.".
	ProviderFailureBlocked ProviderFailureKind = "blocked"
	// ProviderFailureOutputLimit is a sample that reached its output token limit.
	ProviderFailureOutputLimit     ProviderFailureKind = "output_limit"
	ProviderFailureContentFilter   ProviderFailureKind = "content_filter"
	ProviderFailureRefusal         ProviderFailureKind = "refusal"
	ProviderFailureContextOverflow ProviderFailureKind = "context_overflow"
	// ProviderFailureMalformedOutput is provider output this sampler cannot accept, such as an
	// invalid tool call.
	ProviderFailureMalformedOutput ProviderFailureKind = "malformed_output"
	// ProviderFailureRejected is a request the provider refused for a reason no listed kind names.
	ProviderFailureRejected ProviderFailureKind = "rejected"
)

// ProviderFailure is a failed provider call. Message is shown to the operator: it may include
// a bounded provider diagnostic, never a request or response body.
type ProviderFailure struct {
	Kind    ProviderFailureKind
	Message string
	// RetryAfter is the provider's hint; zero means none.
	RetryAfter time.Duration
	Cause      error
}

func (e *ProviderFailure) Error() string {
	if e.Cause == nil {
		return e.Message
	}
	return fmt.Sprintf("%s: %v", e.Message, e.Cause)
}

func (e *ProviderFailure) Unwrap() error { return e.Cause }

type ProviderTimeoutPhase string

const (
	ProviderTimeoutResponseHeader ProviderTimeoutPhase = "response_header"
	ProviderTimeoutSemanticIdle   ProviderTimeoutPhase = "semantic_idle"
)

// ProviderPhaseTimeoutError identifies an expired provider phase budget.
type ProviderPhaseTimeoutError struct {
	Phase   ProviderTimeoutPhase
	Timeout time.Duration
	Cause   error
}

func (e *ProviderPhaseTimeoutError) Error() string {
	phase := string(e.Phase)
	switch e.Phase {
	case ProviderTimeoutResponseHeader:
		phase = "response header"
	case ProviderTimeoutSemanticIdle:
		phase = "semantic idle"
	}
	return fmt.Sprintf("provider %s timeout limit reached (maximum: %s): %v", phase, e.Timeout, e.Cause)
}

func (e *ProviderPhaseTimeoutError) Unwrap() error { return e.Cause }

// ProviderEvidencePersistenceError identifies failure to durably record provider evidence.
type ProviderEvidencePersistenceError struct{ Cause error }

func (e *ProviderEvidencePersistenceError) Error() string {
	return fmt.Sprintf("persist provider evidence: %v", e.Cause)
}

func (e *ProviderEvidencePersistenceError) Unwrap() error { return e.Cause }
