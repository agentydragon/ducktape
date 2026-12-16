package providerio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/testing/httptransport"
)

type evidenceSink struct {
	records  []protocol.EvidenceRecord
	sawReady bool
}

func (s *evidenceSink) RecordBatch(_ context.Context, records []protocol.EvidenceRecord, next protocol.ReadyWire) error {
	if next != nil {
		s.sawReady = true
	}
	s.records = append(s.records, records...)
	return nil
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

func TestDoCanOmitHTTPBodyCapture(t *testing.T) {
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
	response, err := Do(client, request, "x-request-id", sink, protocol.ProviderHooks{OmitHTTPBodyCapture: true})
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

func TestReadSSEOmitCaptureDoesNotSendReadyWire(t *testing.T) {
	const first = "data: first\n\n"
	const second = "data: second\n\n"
	const third = "data: third\n\n"
	reader := capturedBody{
		Reader: io.MultiReader(strings.NewReader(first), strings.NewReader(second), strings.NewReader(third)),
		ctx:    t.Context(), sink: &evidenceSink{}, omitWireCapture: true,
	}
	sink := reader.sink.(*evidenceSink)
	dispatches := 0
	err := ReadSSE(t.Context(), reader, sink, protocol.ProviderHooks{BatchEvents: 1, OmitHTTPBodyCapture: true}, protocol.APIStyleResponses,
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
	if sink.sawReady {
		t.Fatal("raw read-ahead was sent to the evidence sink with capture omitted")
	}
	if len(sink.records) != 3 {
		t.Fatalf("stored parsed records=%d, want 3", len(sink.records))
	}
	for _, record := range sink.records {
		if _, ok := record.Payload.(protocol.WireBytes); ok {
			t.Fatal("raw wire bytes were persisted with capture omitted")
		}
		if len(record.Observations) != 1 {
			t.Fatalf("parsed observations=%v, want one observation for each event", record.Observations)
		}
	}
}

func TestProviderResponseHeaderTimeoutCoversHeaderWait(t *testing.T) {
	started := make(chan struct{})
	client := &http.Client{Transport: httptransport.RoundTripperFunc(func(request *http.Request) (*http.Response, error) {
		close(started)
		<-request.Context().Done()
		return nil, request.Context().Err()
	})}

	client = WithProviderResponseHeaderTimeout(client, 25*time.Millisecond)
	response, err := client.Get("https://fixture.invalid")
	if response != nil {
		_ = response.Body.Close()
		t.Fatal("received response headers from a stalled provider")
	}
	var timeout *protocol.ProviderPhaseTimeoutError
	if !errors.As(err, &timeout) || timeout.Phase != protocol.ProviderTimeoutResponseHeader {
		t.Fatalf("response-header error=%v, want typed response-header timeout", err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("transport did not start the request")
	}
}

func TestProviderResponseHeaderTimeoutBoundsBlockedRequestBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
	}))
	defer server.Close()

	// The timeout starts with the round trip. Reuse a pooled connection so the transport reaches the
	// body before the deadline instead of spending it on the dial: a slow dial times out before the
	// body is read, which is not the blocked-body case this test covers.
	warm, err := server.Client().Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, warm.Body)
	_ = warm.Body.Close()
	body := &blockedBody{started: make(chan struct{}), closed: make(chan struct{})}
	request, err := http.NewRequest(http.MethodPost, server.URL, body)
	if err != nil {
		t.Fatal(err)
	}
	request.ContentLength = -1
	response, err := WithProviderResponseHeaderTimeout(server.Client(), 250*time.Millisecond).Do(request)
	if response != nil {
		_ = response.Body.Close()
		t.Fatal("received response headers while the request body was blocked")
	}
	var timeout *protocol.ProviderPhaseTimeoutError
	if !errors.As(err, &timeout) || timeout.Phase != protocol.ProviderTimeoutResponseHeader {
		t.Fatalf("blocked request-body error=%v, want typed response-header timeout", err)
	}
	select {
	case <-body.started:
	case <-time.After(time.Second):
		t.Fatal("transport never began reading the request body")
	}
	select {
	case <-body.closed:
	case <-time.After(time.Second):
		t.Fatal("timeout did not close the blocked request body")
	}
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
	const body = "event: response.completed\ndata: {}\n\n"
	headersFlushed := make(chan struct{})
	releaseBody := make(chan struct{})
	requestWasCanceled := make(chan bool, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		close(headersFlushed)
		<-releaseBody
		requestWasCanceled <- r.Context().Err() != nil
		_, _ = fmt.Fprint(w, body)
	}))
	defer server.Close()

	client := WithProviderResponseHeaderTimeout(server.Client(), 25*time.Millisecond)
	response, err := client.Get(server.URL)
	if err != nil {
		t.Fatalf("response headers returned an error: %v", err)
	}
	defer response.Body.Close()
	select {
	case <-headersFlushed:
	case <-time.After(time.Second):
		t.Fatal("server did not flush response headers")
	}
	// Keep the response body behind a gate longer than the header budget. The server
	// context must remain live until the caller closes the streaming body.
	select {
	case <-time.After(75 * time.Millisecond):
	case <-requestWasCanceled:
		t.Fatal("request context was canceled before the body gate opened")
	}
	close(releaseBody)
	select {
	case canceled := <-requestWasCanceled:
		if canceled {
			t.Fatal("request context was canceled when RoundTrip returned response headers")
		}
	case <-time.After(time.Second):
		t.Fatal("server did not continue response body after headers")
	}
	got, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("stream body read after headers: %v", err)
	}
	if string(got) != body {
		t.Fatalf("stream body=%q, want %q", got, body)
	}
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
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("transport did not start the request")
	}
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
	t.Run("timeout starts when head is recorded", func(t *testing.T) {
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

	t.Run("durable progress renews the semantic idle budget", func(t *testing.T) {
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

	t.Run("a slow evidence write is not provider silence", func(t *testing.T) {
		ctx, hooks, stop := WithProviderIdleTimeout(context.Background(), 40*time.Millisecond)
		defer stop()
		store := &blockingEvidenceSink{entered: make(chan struct{}), release: make(chan struct{})}
		sink := IdleClockPausedSink(store, hooks)
		hooks.ResponseHeadRecorded()
		written := make(chan error, 1)
		go func() {
			written <- protocol.RecordProviderEvidence(ctx, sink, protocol.WireBytes{Bytes: []byte("delta")}, true)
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

	t.Run("silence after a non-semantic write still expires", func(t *testing.T) {
		ctx, hooks, stop := WithProviderIdleTimeout(context.Background(), 40*time.Millisecond)
		defer stop()
		sink := IdleClockPausedSink(&blockingEvidenceSink{entered: make(chan struct{}, 1), release: closedChannel()}, hooks)
		hooks.ResponseHeadRecorded()
		if err := protocol.RecordProviderEvidence(ctx, sink, protocol.WireBytes{Bytes: []byte(": keep-alive")}, false); err != nil {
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

func (s *blockingEvidenceSink) RecordBatch(ctx context.Context, _ []protocol.EvidenceRecord, _ protocol.ReadyWire) error {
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
	var known *protocol.KnownFailureError
	if !errors.As(err, &known) || len(over) != limit {
		t.Fatalf("stream past limit read %d bytes, err=%v; want %d bytes and a known failure", len(over), err, limit)
	}
	if known.Evidence["limit_bytes"] != int64(limit) {
		t.Fatalf("stream limit evidence=%v, want limit_bytes=%d", known.Evidence, limit)
	}
}

func TestReadSSEStreamLimitIsPermanentThroughCapturedBody(t *testing.T) {
	reader := capturedBody{
		Reader: strings.NewReader(strings.Repeat("x", protocol.MaxProviderStreamBytes+1)),
		ctx:    t.Context(), sink: &evidenceSink{}, omitWireCapture: true,
	}
	err := ReadSSE(t.Context(), reader, reader.sink, protocol.ProviderHooks{OmitHTTPBodyCapture: true}, protocol.APIStyleChatCompletions,
		func(string, *Batch) error { return nil })
	var known *protocol.KnownFailureError
	if !errors.As(err, &known) {
		t.Fatalf("ReadSSE err=%v, want permanent known failure", err)
	}
	var transient *protocol.ProviderTransientError
	if errors.As(err, &transient) {
		t.Fatalf("stream limit became provider-transient: %v", err)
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

func (s rejectingSink) RecordBatch(context.Context, []protocol.EvidenceRecord, protocol.ReadyWire) error {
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

func TestOverlapKeepsBytesAndReadError(t *testing.T) {
	readErr := errors.New("connection lost")
	storeErr := errors.New("wire write failed")
	for _, tc := range []struct {
		name string
		take bool
		want error
	}{
		{"already committed", true, readErr},
		{"standalone write failed", false, storeErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream := streamBody{capturedBody: capturedBody{Reader: partialBody{readErr}, ctx: t.Context(), sink: rejectingSink{storeErr}}}
			buf := make([]byte, 32)
			ready := stream.start(len(buf))
			if tc.take {
				if got := string(<-ready); got != "data: partial" {
					t.Fatal(got)
				}
			}
			n, err := stream.Read(buf)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if tc.take && string(buf[:n]) != "data: partial" {
				t.Fatal("lost committed partial frame")
			}
			if !tc.take && (n != 0 || !errors.As(err, new(*protocol.ProviderEvidencePersistenceError))) {
				t.Fatalf("exposed uncommitted bytes or lost persistence failure: %d %v", n, err)
			}
		})
	}
}
