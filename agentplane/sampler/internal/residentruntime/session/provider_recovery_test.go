package session

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

func TestProviderFailureRetry(t *testing.T) {
	for _, test := range []struct {
		name  string
		cause error
		retry bool
		hint  time.Duration
	}{
		{"transport", &protocol.ProviderFailure{Kind: protocol.ProviderFailureTransport, Message: "fixture"}, true, 0},
		{"rate limited keeps hint", &protocol.ProviderFailure{Kind: protocol.ProviderFailureRateLimited, Message: "fixture", RetryAfter: 7 * time.Second}, true, 7 * time.Second},
		{"quota exhausted", &protocol.ProviderFailure{Kind: protocol.ProviderFailureQuotaExhausted, Message: "fixture"}, true, 0},
		{"overloaded", &protocol.ProviderFailure{Kind: protocol.ProviderFailureOverloaded, Message: "fixture"}, true, 0},
		{"server error", &protocol.ProviderFailure{Kind: protocol.ProviderFailureServerError, Message: "fixture"}, true, 0},
		{"request timeout", &protocol.ProviderFailure{Kind: protocol.ProviderFailureRequestTimeout, Message: "fixture"}, true, 0},
		{"truncated", &protocol.ProviderFailure{Kind: protocol.ProviderFailureTruncated, Message: "fixture"}, true, 0},
		{"blocked", &protocol.ProviderFailure{Kind: protocol.ProviderFailureBlocked, Message: "fixture"}, true, 0},
		{"output limit", &protocol.ProviderFailure{Kind: protocol.ProviderFailureOutputLimit, Message: "fixture"}, false, 0},
		{"content filter", &protocol.ProviderFailure{Kind: protocol.ProviderFailureContentFilter, Message: "fixture"}, false, 0},
		{"refusal", &protocol.ProviderFailure{Kind: protocol.ProviderFailureRefusal, Message: "fixture"}, false, 0},
		{"context overflow", &protocol.ProviderFailure{Kind: protocol.ProviderFailureContextOverflow, Message: "fixture"}, false, 0},
		{"malformed output", &protocol.ProviderFailure{Kind: protocol.ProviderFailureMalformedOutput, Message: "fixture"}, false, 0},
		{"rejected ignores hint", &protocol.ProviderFailure{Kind: protocol.ProviderFailureRejected, Message: "fixture", RetryAfter: time.Second}, false, 0},
		{"unknown kind", &protocol.ProviderFailure{Kind: "fixture_unlisted", Message: "fixture"}, false, 0},
		{"legacy transient", &protocol.ProviderTransientError{Cause: errors.New("fixture"), RetryAfter: 3 * time.Second}, true, 3 * time.Second},
		{"phase timeout", &protocol.ProviderPhaseTimeoutError{Phase: protocol.ProviderTimeoutSemanticIdle, Timeout: time.Second, Cause: context.DeadlineExceeded}, true, 0},
		{"known failure", &protocol.KnownFailureError{Message: "fixture"}, false, 0},
		{"untyped", errors.New("fixture"), false, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			retry, hint := providerFailureRetry(test.cause)
			if retry != test.retry || hint != test.hint {
				t.Fatalf("providerFailureRetry(%v) = (%t, %s), want (%t, %s)", test.cause, retry, hint, test.retry, test.hint)
			}
		})
	}
}
