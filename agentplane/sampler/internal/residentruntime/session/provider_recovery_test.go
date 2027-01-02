package session

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/wiretest"
	"google.golang.org/protobuf/proto"
)

func TestHTTPProviderFailureParity(t *testing.T) {
	for _, provider := range []struct {
		api        string
		config     *samplerconfig.Model
		auth       *samplerconfig.Auth
		cut, limit []string
	}{
		{
			api: "responses",
			config: &samplerconfig.Model{Api: proto.String("responses"), Responses: &samplerconfig.Responses{
				ApiDialect: samplerconfig.ResponsesDialect_RESPONSES_DIALECT_STANDARD.Enum(),
			}},
			auth:  testsupport.BearerAuth("fixture-key"),
			cut:   []string{`{"type":"response.created"}`, `{"type":"response.output_text.delta","item_id":"fixture-item","delta":"partial"}`},
			limit: []string{`{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}}}`},
		},
		{
			api: "chat_completions", config: &samplerconfig.Model{Api: proto.String("chat_completions")},
			auth:  testsupport.BearerAuth("fixture-key"),
			cut:   []string{`{"id":"fixture-chat","choices":[{"delta":{"content":"partial"}}]}`},
			limit: []string{`{"id":"fixture-chat","choices":[{"delta":{},"finish_reason":"length"}]}`, "[DONE]"},
		},
		{
			api: "anthropic_messages", config: testsupport.AnthropicTestConfig(),
			auth: testsupport.AnthropicAPIKeyAuth("fixture-key"),
			cut: []string{
				`{"type":"message_start","message":{"id":"msg_fixture","role":"assistant","content":[],"usage":{"input_tokens":1}}}`,
				`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
				`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`,
			},
			limit: []string{
				`{"type":"content_block_stop","index":0}`,
				`{"type":"message_delta","delta":{"stop_reason":"max_tokens"},"usage":{"output_tokens":1}}`,
				`{"type":"message_stop"}`,
			},
		},
	} {
		t.Run(provider.api, func(t *testing.T) {
			adapter, err := adapterFor(provider.config)
			if err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct {
				name   string
				status int
				frames []string
				kind   protocol.ProviderFailureKind
				retry  bool
				hint   time.Duration
			}{
				{"cut after partial output", 0, provider.cut, protocol.ProviderFailureTruncated, true, 0},
				{"terminal output limit", 0, append(provider.cut[:len(provider.cut):len(provider.cut)], provider.limit...), protocol.ProviderFailureOutputLimit, false, 0},
				{"short 401", http.StatusUnauthorized, nil, protocol.ProviderFailureRejected, false, 0},
				{"short 429", http.StatusTooManyRequests, nil, protocol.ProviderFailureRateLimited, true, 7 * time.Second},
			} {
				t.Run(tc.name, func(t *testing.T) {
					upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
						if tc.status != 0 {
							w.Header().Set("Content-Type", "application/json")
							w.Header().Set("Content-Length", "256")
							w.Header().Set("Retry-After", "7")
							w.WriteHeader(tc.status)
							_, _ = io.WriteString(w, `{"error":`)
							return
						}
						w.Header().Set("Content-Type", "text/event-stream")
						_, _ = io.WriteString(w, wiretest.SSEEventStream(tc.frames...))
					}))
					defer upstream.Close()
					connection := &samplerconfig.Connection{BaseUrl: proto.String(upstream.URL), Auth: provider.auth}
					result, err := adapter.Sample(t.Context(), upstream.Client(), connection, []byte("{}"), nil, providerAttribution{}, false, protocol.ProviderHooks{})
					var failure *protocol.ProviderFailure
					if result != nil || !errors.As(err, &failure) || failure.Kind != tc.kind || failure.HTTPStatus != tc.status {
						t.Fatalf("result=%+v err=%v; want failure %s, HTTP status %d", result, err, tc.kind, tc.status)
					}
					if retry, hint := providerFailureRetry(err); retry != tc.retry || hint != tc.hint {
						t.Fatalf("retry=%t hint=%s; want %t, %s", retry, hint, tc.retry, tc.hint)
					}
				})
			}
		})
	}
}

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

func TestSteeringCannotCancelACompletedOrDifferentAttempt(t *testing.T) {
	watch := &steeringWatch{armed: make(chan struct{}, 1)}
	first, cancelFirst := context.WithCancelCause(t.Context())
	defer cancelFirst(nil)
	old := watch.arm(cancelFirst)
	old.complete()
	second, cancelSecond := context.WithCancelCause(t.Context())
	defer cancelSecond(nil)
	current := watch.arm(cancelSecond)
	old.cut()
	if first.Err() != nil || second.Err() != nil {
		t.Fatal("a stale steering observation cancelled a completed or different request")
	}
	current.cut()
	if !errors.Is(context.Cause(second), errProviderSteered) {
		t.Fatalf("active request did not get the steering cause: %v", context.Cause(second))
	}
}
