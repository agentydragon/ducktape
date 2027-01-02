package providerio

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"
	"unicode/utf8"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/httptransport"
)

type evidenceSink struct {
	records []protocol.EvidenceRecord
}

func (s *evidenceSink) RecordBatch(_ context.Context, records []protocol.EvidenceRecord) error {
	s.records = append(s.records, records...)
	return nil
}

func TestBufferedCompletionFencesSteeringBeforeEvidenceWrite(t *testing.T) {
	for _, tc := range []struct {
		api      protocol.APIStyle
		terminal string
	}{
		{protocol.APIStyleResponses, `{"type":"response.completed"}`},
		{protocol.APIStyleAnthropicMessages, `{"type":"message_stop"}`},
		{protocol.APIStyleChatCompletions, `[DONE]`},
	} {
		t.Run(string(tc.api), func(t *testing.T) {
			complete := false
			sink := &evidenceSink{}
			body := strings.NewReader("data: fixture partial\n\ndata: " + tc.terminal + "\n\n")
			err := ReadSSE(t.Context(), body, sink, protocol.ProviderHooks{BatchEvents: 1, ResponseComplete: func() { complete = true }}, tc.api,
				func(data string, batch *Batch) error {
					if !complete {
						t.Fatal("a terminal frame already buffered by the transport did not fence steering")
					}
					if data == tc.terminal {
						return ErrComplete
					}
					batch.Add(protocol.EvidenceRecord{Payload: protocol.HTTPResponseHead{HTTPStatus: 200}}, nil)
					return nil
				})
			if err != nil || len(sink.records) != 1 {
				t.Fatalf("read returned %v with %d evidence records", err, len(sink.records))
			}
		})
	}
}

func TestHTTPFailureKinds(t *testing.T) {
	for _, test := range []struct {
		status int
		body   string
		kind   protocol.ProviderFailureKind
	}{
		{400, `{"error":{"code":"context_length_exceeded","message":"fixture","type":"invalid_request_error"}}`, protocol.ProviderFailureContextOverflow},
		{400, `{"error":{"code":"content_filter","message":"fixture"}}`, protocol.ProviderFailureContentFilter},
		{400, `{"error":{"type":"invalid_request_error","message":"fixture"}}`, protocol.ProviderFailureRejected},
		{401, `{"error":{"type":"authentication_error","message":"fixture"}}`, protocol.ProviderFailureRejected},
		{400, `not json`, protocol.ProviderFailureRejected},
		{408, `not json`, protocol.ProviderFailureRequestTimeout},
		{429, `{"error":{"type":"rate_limit_error","message":"fixture"}}`, protocol.ProviderFailureRateLimited},
		{429, `{"error":{"code":"insufficient_quota","message":"fixture","type":"insufficient_quota"}}`, protocol.ProviderFailureQuotaExhausted},
		{402, `{"error":{"type":"billing_error","message":"fixture"}}`, protocol.ProviderFailureQuotaExhausted},
		{529, `{"error":{"type":"overloaded_error","message":"fixture"}}`, protocol.ProviderFailureOverloaded},
		{500, `{"error":{"type":"api_error","message":"fixture"}}`, protocol.ProviderFailureServerError},
	} {
		response := &http.Response{
			StatusCode: test.status,
			Header:     http.Header{"X-Request-Id": {"req_fixture"}, "Retry-After": {"4"}},
			Body:       io.NopCloser(strings.NewReader(test.body)),
		}
		err := ProviderStatusError(t.Context(), response, protocol.APIStyleResponses, "x-request-id", 1<<20)
		var failure *protocol.ProviderFailure
		if !errors.As(err, &failure) || failure.Kind != test.kind || failure.RetryAfter != 4*time.Second {
			t.Fatalf("HTTP %d %s: failure=%#v, want kind %s with Retry-After 4s", test.status, test.body, err, test.kind)
		}
	}
}

func TestHTTPFailureKeepsStatusWhenBodyIsShort(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		bytes  int
		kind   protocol.ProviderFailureKind
	}{
		{"short prefix", http.StatusUnauthorized, 8, protocol.ProviderFailureRejected},
		{"short drain", http.StatusTooManyRequests, 1 << 20, protocol.ProviderFailureRateLimited},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := &http.Response{
				StatusCode: test.status,
				Header:     http.Header{"Retry-After": {"4"}},
				Body:       io.NopCloser(io.MultiReader(strings.NewReader(strings.Repeat(" ", test.bytes)), iotest.ErrReader(io.ErrUnexpectedEOF))),
			}
			err := ProviderStatusError(t.Context(), response, protocol.APIStyleResponses, "x-request-id", 2<<20)
			var failure *protocol.ProviderFailure
			if !errors.As(err, &failure) || failure.Kind != test.kind ||
				failure.HTTPStatus != test.status || failure.RetryAfter != 4*time.Second ||
				!errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatalf("failure = %#v, want %s, HTTP %d, Retry-After 4s, and the truncated body cause", err, test.kind, test.status)
			}
		})
	}
}

func TestHTTPFailureKeepsCallerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	response := &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Body:       io.NopCloser(iotest.ErrReader(ctx.Err())),
	}
	err := ProviderStatusError(ctx, response, protocol.APIStyleResponses, "x-request-id", 1<<20)
	var failure *protocol.ProviderFailure
	if !errors.Is(err, context.Canceled) || errors.As(err, &failure) {
		t.Fatalf("failure = %#v, want caller cancellation", err)
	}
}

func TestErrorKind(t *testing.T) {
	for _, test := range []struct {
		object string
		kind   protocol.ProviderFailureKind
	}{
		{`{"type":"overloaded_error","message":"fixture"}`, protocol.ProviderFailureOverloaded},
		{`{"code":"server_is_overloaded"}`, protocol.ProviderFailureOverloaded},
		{`{"code":"rate_limit_exceeded","type":"requests"}`, protocol.ProviderFailureRateLimited},
		{`{"code":400,"type":"api_error"}`, protocol.ProviderFailureServerError},
		{`{"code":"fixture_unlisted","type":"invalid_request_error"}`, ""},
		{`"not an object"`, ""},
	} {
		if got := ErrorKind(json.RawMessage(test.object)); got != test.kind {
			t.Fatalf("ErrorKind(%s) = %q, want %q", test.object, got, test.kind)
		}
	}
}

func TestHTTPFailureReasonIsBounded(t *testing.T) {
	long := "provider-diagnostic " + strings.Repeat("é", 1000)
	body := `{"error":{"type":"invalid_request_error","message":"` + long + `","param":"private-sentinel"}}`
	response := &http.Response{
		StatusCode: 400,
		Header:     http.Header{"X-Request-Id": []string{"req_fixture"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
	err := ProviderStatusError(t.Context(), response, protocol.APIStyleResponses, "x-request-id", 1<<20)
	reason := err.Error()
	for _, want := range []string{"HTTP 400", "invalid_request_error: provider-diagnostic", "req_fixture"} {
		if !strings.Contains(reason, want) {
			t.Fatalf("failure reason %q missing %q", reason, want)
		}
	}
	if len(reason) > 500 || !utf8.ValidString(reason) || strings.Contains(reason, "private-sentinel") {
		t.Fatalf("failure reason %q is not a bounded provider error summary", reason)
	}
}

func TestDoRecordsResponseHeadWithoutBody(t *testing.T) {
	const body = "private provider error details"
	client := &http.Client{Transport: httptransport.RoundTripperFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{"X-Request-Id": []string{"req_fixture"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://fixture.invalid", nil)
	if err != nil {
		t.Fatal(err)
	}
	sink := &evidenceSink{}
	response, err := Do(client, request, "x-request-id", sink, protocol.ProviderHooks{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil || string(got) != body {
		t.Fatalf("response body=%q err=%v, want readable body %q", got, err, body)
	}
	if len(sink.records) != 1 {
		t.Fatalf("records=%v, want only the HTTP response head", sink.records)
	}
	head, ok := sink.records[0].Payload.(protocol.HTTPResponseHead)
	if !ok || head.HTTPStatus != http.StatusBadRequest || head.ProviderRequestID != "req_fixture" {
		t.Fatalf("response head=%+v, want status and request ID", sink.records[0].Payload)
	}
}

func TestReadSSERecordsParsedEventsWithoutWireEvidence(t *testing.T) {
	const first = "data: first\n\n"
	const second = "data: second\n\n"
	const third = "data: third\n\n"
	reader := io.MultiReader(strings.NewReader(first), strings.NewReader(second), strings.NewReader(third))
	sink := &evidenceSink{}
	dispatches := 0
	err := ReadSSE(t.Context(), reader, sink, protocol.ProviderHooks{BatchEvents: 1}, protocol.APIStyleResponses,
		func(data string, batch *Batch) error {
			dispatches++
			batch.Add(protocol.EvidenceRecord{
				Payload:      protocol.HTTPResponseHead{HTTPStatus: http.StatusOK},
				Observations: []*eventpb.Event{{Observation: &eventpb.Event_TextDelta{TextDelta: &eventpb.TextDelta{Text: data}}}},
			}, nil)
			return nil
		})
	if !errors.Is(err, io.EOF) || dispatches != 3 {
		t.Fatalf("ReadSSE err=%v dispatches=%d, want all parsed frames followed by EOF", err, dispatches)
	}
	if len(sink.records) != 3 {
		t.Fatalf("stored parsed records=%d, want 3", len(sink.records))
	}
	for _, record := range sink.records {
		if _, ok := record.Payload.(protocol.HTTPResponseHead); !ok {
			t.Fatalf("payload=%T, want structured response metadata", record.Payload)
		}
		if len(record.Observations) != 1 {
			t.Fatalf("parsed observations=%v, want one observation for each event", record.Observations)
		}
	}
}

func TestProviderResponseHeaderTimeoutCoversHeaderWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan struct{})
		client := &http.Client{Transport: httptransport.RoundTripperFunc(func(request *http.Request) (*http.Response, error) {
			close(started)
			<-request.Context().Done()
			return nil, request.Context().Err()
		})}

		client = WithProviderResponseHeaderTimeout(client, time.Second)
		response, err := client.Get("https://fixture.invalid")
		if response != nil {
			_ = response.Body.Close()
			t.Fatal("received response headers from a stalled provider")
		}
		var timeout *protocol.ProviderPhaseTimeoutError
		if !errors.As(err, &timeout) || timeout.Phase != protocol.ProviderTimeoutResponseHeader {
			t.Fatalf("response-header error=%v, want typed response-header timeout", err)
		}
		channeltest.ClosedWithin(t, time.Second, started, "transport request start")
	})
}

func TestProviderResponseHeaderTimeoutBoundsBlockedRequestBody(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		body := &blockedBody{started: make(chan struct{}), closed: make(chan struct{})}
		client := &http.Client{Transport: httptransport.RoundTripperFunc(func(request *http.Request) (*http.Response, error) {
			// The transport cannot return until the wrapper closes the blocked body.
			_, err := io.Copy(io.Discard, request.Body)
			return nil, err
		})}
		request, err := http.NewRequest(http.MethodPost, "https://fixture.invalid", body)
		if err != nil {
			t.Fatal(err)
		}
		response, err := WithProviderResponseHeaderTimeout(client, time.Second).Do(request)
		if response != nil {
			_ = response.Body.Close()
			t.Fatal("received response headers while the request body was blocked")
		}
		var timeout *protocol.ProviderPhaseTimeoutError
		if !errors.As(err, &timeout) || timeout.Phase != protocol.ProviderTimeoutResponseHeader {
			t.Fatalf("blocked request-body error=%v, want typed response-header timeout", err)
		}
		channeltest.ClosedWithin(t, time.Second, body.started, "request body read")
		channeltest.ClosedWithin(t, time.Second, body.closed, "blocked body closure after timeout")
	})
}

type blockedBody struct {
	started     chan struct{}
	closed      chan struct{}
	startedOnce sync.Once
	closedOnce  sync.Once
}

func (body *blockedBody) Read([]byte) (int, error) {
	body.startedOnce.Do(func() { close(body.started) })
	<-body.closed
	return 0, io.ErrClosedPipe
}

func (body *blockedBody) Close() error {
	body.closedOnce.Do(func() { close(body.closed) })
	return nil
}

func TestProviderResponseHeaderTimeoutLeavesStreamingBodyLive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const body = "event: response.completed\ndata: {}\n\n"
		const budget = time.Second
		var stream context.Context
		client := &http.Client{Transport: httptransport.RoundTripperFunc(func(request *http.Request) (*http.Response, error) {
			stream = request.Context()
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		response, err := WithProviderResponseHeaderTimeout(client, budget).Get("https://fixture.invalid")
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * budget)
		synctest.Wait()
		if err := stream.Err(); err != nil {
			t.Fatalf("request canceled before reading the streaming body: %v", err)
		}
		got, err := io.ReadAll(response.Body)
		if err != nil || string(got) != body {
			t.Fatalf("stream body = %q, %v; want %q", got, err, body)
		}
		if err := response.Body.Close(); err != nil {
			t.Fatal(err)
		}
		if !errors.Is(stream.Err(), context.Canceled) {
			t.Fatalf("request context after body close = %v, want cancellation", stream.Err())
		}
	})
}

func TestProviderTransportErrorsBeforeRequestWriteAreNotHeaderTimeouts(t *testing.T) {
	want := errors.New("fixture connection failure")
	client := &http.Client{Transport: httptransport.RoundTripperFunc(func(*http.Request) (*http.Response, error) { return nil, want })}
	_, err := WithProviderResponseHeaderTimeout(client, time.Second).Get("https://fixture.invalid")
	var timeout *protocol.ProviderPhaseTimeoutError
	if !errors.Is(err, want) || errors.As(err, &timeout) {
		t.Fatalf("pre-write transport error=%v, want original connection failure", err)
	}
}

func TestProviderResponseHeaderTimeoutPreservesCallerCancellationCause(t *testing.T) {
	want := errors.New("caller interrupted provider request")
	started := make(chan struct{})
	client := &http.Client{Transport: httptransport.RoundTripperFunc(func(request *http.Request) (*http.Response, error) {
		close(started)
		<-request.Context().Done()
		return nil, context.Cause(request.Context())
	})}
	ctx, cancel := context.WithCancelCause(context.Background())
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://fixture.invalid", nil)
	if err != nil {
		t.Fatal(err)
	}
	responseErr := make(chan error, 1)
	go func() {
		_, err := WithProviderResponseHeaderTimeout(client, time.Second).Do(request)
		responseErr <- err
	}()
	channeltest.ClosedWithin(t, time.Second, started, "transport request start")
	cancel(want)
	select {
	case err := <-responseErr:
		var timeout *protocol.ProviderPhaseTimeoutError
		if !errors.Is(err, want) || errors.As(err, &timeout) {
			t.Fatalf("caller cancellation error=%v, want original cause without phase timeout", err)
		}
	case <-time.After(time.Second):
		t.Fatal("transport did not return after caller cancellation")
	}
}

func TestProviderIdleTimeoutMeasuresProviderSilence(t *testing.T) {
	run := func(name string, test func(*testing.T)) {
		t.Run(name, func(t *testing.T) { synctest.Test(t, test) })
	}
	run("timeout starts when head is recorded", func(t *testing.T) {
		ctx, hooks, stop := WithProviderIdleTimeout(context.Background(), 30*time.Millisecond)
		defer stop()
		select {
		case <-ctx.Done():
			t.Fatal("idle timeout started before the response head was recorded")
		case <-time.After(45 * time.Millisecond):
		}
		hooks.ResponseHeadRecorded()
		select {
		case <-ctx.Done():
			var timeout *protocol.ProviderPhaseTimeoutError
			if !errors.As(context.Cause(ctx), &timeout) || timeout.Phase != protocol.ProviderTimeoutSemanticIdle {
				t.Fatalf("idle cancellation cause=%v, want typed semantic-idle timeout", context.Cause(ctx))
			}
		case <-time.After(time.Second):
			t.Fatal("semantic-idle budget did not cancel the provider context")
		}
	})

	run("durable progress renews the semantic idle budget", func(t *testing.T) {
		ctx, hooks, stop := WithProviderIdleTimeout(context.Background(), 300*time.Millisecond)
		defer stop()
		hooks.ResponseHeadRecorded()
		for range 3 {
			select {
			case <-ctx.Done():
				t.Fatalf("provider idle context ended before semantic progress: %v", context.Cause(ctx))
			case <-time.After(120 * time.Millisecond):
			}
			if err := hooks.Progress(); err != nil {
				t.Fatal(err)
			}
		}
		if cause := context.Cause(ctx); cause != nil {
			t.Fatalf("provider idle context ended despite progress: %v", cause)
		}
	})

	run("a slow evidence write is not provider silence", func(t *testing.T) {
		ctx, hooks, stop := WithProviderIdleTimeout(context.Background(), 40*time.Millisecond)
		defer stop()
		store := &blockingEvidenceSink{entered: make(chan struct{}), release: make(chan struct{})}
		sink := IdleClockPausedSink(store, hooks)
		hooks.ResponseHeadRecorded()
		written := make(chan error, 1)
		go func() {
			written <- protocol.RecordProviderEvidence(ctx, sink, protocol.HTTPResponseHead{HTTPStatus: http.StatusOK}, true)
		}()
		<-store.entered
		// The write outlasts several idle budgets; neither the stream nor the write may be cancelled.
		select {
		case <-ctx.Done():
			t.Fatalf("a blocked evidence write cancelled the provider context: %v", context.Cause(ctx))
		case <-time.After(200 * time.Millisecond):
		}
		close(store.release)
		if err := <-written; err != nil {
			t.Fatalf("evidence write failed after the store released it: %v", err)
		}
		if err := hooks.Progress(); err != nil {
			t.Fatalf("progress after a slow write: %v", err)
		}
		if store.ctxErr != nil {
			t.Fatalf("the evidence write saw a cancelled context: %v", store.ctxErr)
		}
	})

	run("silence after a non-semantic write still expires", func(t *testing.T) {
		ctx, hooks, stop := WithProviderIdleTimeout(context.Background(), 40*time.Millisecond)
		defer stop()
		sink := IdleClockPausedSink(&blockingEvidenceSink{entered: make(chan struct{}, 1), release: closedChannel()}, hooks)
		hooks.ResponseHeadRecorded()
		if err := protocol.RecordProviderEvidence(ctx, sink, protocol.HTTPResponseHead{HTTPStatus: http.StatusOK}, false); err != nil {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			var timeout *protocol.ProviderPhaseTimeoutError
			if !errors.As(context.Cause(ctx), &timeout) || timeout.Phase != protocol.ProviderTimeoutSemanticIdle {
				t.Fatalf("idle cancellation cause=%v, want typed semantic-idle timeout", context.Cause(ctx))
			}
		case <-time.After(time.Second):
			t.Fatal("a non-semantic write reset the semantic-idle budget")
		}
	})
}

// blockingEvidenceSink is a store whose writes wait for release, as a slow database would.
type blockingEvidenceSink struct {
	entered chan struct{}
	release chan struct{}
	ctxErr  error
}

func (s *blockingEvidenceSink) RecordBatch(ctx context.Context, _ []protocol.EvidenceRecord) error {
	s.entered <- struct{}{}
	<-s.release
	s.ctxErr = ctx.Err()
	return nil
}

func closedChannel() chan struct{} {
	release := make(chan struct{})
	close(release)
	return release
}

func TestStreamLimitReaderFailsOnlyPastLimit(t *testing.T) {
	const limit = 8
	exact, err := io.ReadAll(newStreamLimitReader(strings.NewReader(strings.Repeat("x", limit)), limit))
	if err != nil || len(exact) != limit {
		t.Fatalf("stream at limit read %d bytes, err=%v; want %d bytes and clean EOF", len(exact), err, limit)
	}
	over, err := io.ReadAll(newStreamLimitReader(strings.NewReader(strings.Repeat("x", limit+1)), limit))
	var failure *protocol.ProviderFailure
	if !errors.As(err, &failure) || failure.Kind != protocol.ProviderFailureMalformedOutput || len(over) != limit {
		t.Fatalf("stream past limit read %d bytes, err=%v; want %d bytes and a malformed-output failure", len(over), err, limit)
	}
}

func TestReadSSEStreamLimitIsPermanent(t *testing.T) {
	reader := strings.NewReader(strings.Repeat("x", protocol.MaxProviderStreamBytes+1))
	err := ReadSSE(t.Context(), reader, &evidenceSink{}, protocol.ProviderHooks{}, protocol.APIStyleChatCompletions,
		func(string, *Batch) error { return nil })
	var failure *protocol.ProviderFailure
	if !errors.As(err, &failure) || failure.Kind != protocol.ProviderFailureMalformedOutput {
		t.Fatalf("ReadSSE err=%v, want a malformed-output failure", err)
	}
}

func TestProviderTransportClassificationAndRetryAfter(t *testing.T) {
	want := errors.New("fixture connection reset")
	classified := ProviderTransportError(context.Background(), want)
	var failure *protocol.ProviderFailure
	if !errors.As(classified, &failure) || failure.Kind != protocol.ProviderFailureTransport || !errors.Is(classified, want) {
		t.Fatalf("transport error=%v, want a transport failure wrapping the cause", classified)
	}
	if got := ParseProviderRetryAfter("17"); got != 17*time.Second {
		t.Fatalf("delta Retry-After=%s, want 17s", got)
	}
	for _, value := range []string{"", "invalid", "0", "-2"} {
		if got := ParseProviderRetryAfter(value); got != 0 {
			t.Fatalf("Retry-After %q parsed as %s, want no hint", value, got)
		}
	}
	if got := ParseProviderRetryAfter("999999999999999999999999"); got != time.Duration(1<<63-1) {
		t.Fatalf("overflow Retry-After=%s, want saturated duration", got)
	}
	date := time.Now().Add(3 * time.Second).UTC().Format(http.TimeFormat)
	if got := ParseProviderRetryAfter(date); got <= 0 || got > 3*time.Second {
		t.Fatalf("HTTP-date Retry-After=%s, want positive delay up to 3s", got)
	}
}

func TestProviderEvidenceAndCallerCancellationAreNotTransient(t *testing.T) {
	persistence := &protocol.ProviderEvidencePersistenceError{Cause: errors.New("database unavailable")}
	if got := ProviderTransportError(context.Background(), persistence); got != persistence {
		t.Fatalf("evidence persistence failure was classified as transport: %v", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cause := context.Canceled
	if got := ProviderTransportError(ctx, cause); !errors.Is(got, context.Canceled) {
		t.Fatalf("caller cancellation changed classification: %v", got)
	} else {
		var failure *protocol.ProviderFailure
		if errors.As(got, &failure) {
			t.Fatalf("caller cancellation became a provider failure: %v", got)
		}
	}
}

type rejectingSink struct{ err error }

func (s rejectingSink) RecordBatch(context.Context, []protocol.EvidenceRecord) error {
	return s.err
}

func TestFailedHeadWriteClosesBodyBeforeIdlePhase(t *testing.T) {
	body := &blockedBody{started: make(chan struct{}), closed: make(chan struct{})}
	client := &http.Client{Transport: httptransport.RoundTripperFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: body}, nil
	})}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://fixture.invalid", nil)
	if err != nil {
		t.Fatal(err)
	}
	failure := errors.New("store unavailable")
	hooks := protocol.ProviderHooks{ResponseHeadRecorded: func() { t.Error("started idle clock before head was durable") }}
	response, err := Do(client, request, "x-request-id", rejectingSink{failure}, hooks)
	if response != nil || !errors.Is(err, failure) || !errors.As(err, new(*protocol.ProviderEvidencePersistenceError)) {
		t.Fatalf("response=%v error=%v, want only a persistence failure", response, err)
	}
	select {
	case <-body.closed:
	default:
		t.Fatal("response body leaked after head write failure")
	}
}

type partialBody struct{ err error }

func (b partialBody) Read(p []byte) (int, error) {
	return copy(p, "data: partial"), b.err
}

func TestOverlapPreservesReadResult(t *testing.T) {
	readErr := errors.New("connection lost")
	stream := streamBody{Reader: partialBody{readErr}, close: func() error { return nil }}
	buf := make([]byte, 32)
	stream.start(len(buf))
	n, err := stream.Read(buf)
	if !errors.Is(err, readErr) || string(buf[:n]) != "data: partial" {
		t.Fatalf("read=%q err=%v, want the buffered partial frame and original read error", buf[:n], err)
	}
}

type blockedStreamRead struct {
	started chan struct{}
	release chan struct{}
	exited  chan struct{}
}

func (r *blockedStreamRead) Read([]byte) (int, error) {
	close(r.started)
	<-r.release
	close(r.exited)
	return 0, io.ErrClosedPipe
}

func (r *blockedStreamRead) Close() error {
	close(r.release)
	return nil
}

func TestStopCancelsAndJoinsOverlappingRead(t *testing.T) {
	reader := &blockedStreamRead{started: make(chan struct{}), release: make(chan struct{}), exited: make(chan struct{})}
	stream := streamBody{Reader: reader, close: reader.Close}
	stream.start(32)
	channeltest.ClosedWithin(t, time.Second, reader.started, "overlapping read")
	stream.stop()
	select {
	case <-reader.exited:
	default:
		t.Fatal("stop returned while the overlapping read was still running")
	}
}

func TestFinishPreservesPrefixAndPrioritizesWriteFailure(t *testing.T) {
	parseErr := errors.New("bad frame")
	writeErr := errors.New("store unavailable")
	for _, eventErr := range []error{ErrComplete, parseErr} {
		complete := false
		hooks := protocol.ProviderHooks{ResponseComplete: func() { complete = true }}
		batch := Batch{}
		batch.Add(protocol.EvidenceRecord{Payload: protocol.HTTPResponseHead{HTTPStatus: 200}}, nil)
		err := batch.finish(t.Context(), rejectingSink{writeErr}, hooks, protocol.APIStyleResponses, eventErr)
		if !errors.Is(err, writeErr) || complete != (eventErr == ErrComplete) || batch.terminal != complete {
			t.Fatalf("finish(%v): error=%v complete=%t terminal=%t", eventErr, err, complete, batch.terminal)
		}
	}
}
