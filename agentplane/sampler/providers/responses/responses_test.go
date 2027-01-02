package responses

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerio"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/providertest"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/wiretest"
	"github.com/agentydragon/ducktape/agentplane/testing/httptransport"
	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// The sampler caches instruments on first use. Install the reader before any
// test can initialize them and compare per-sample deltas below.
var terminalMetricsReader = sdkmetric.NewManualReader()

func TestMain(m *testing.M) {
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(terminalMetricsReader))
	otel.SetMeterProvider(provider)
	code := m.Run()
	if err := provider.Shutdown(context.Background()); err != nil {
		code = 1
	}
	os.Exit(code)
}

func testToolSurface(encoding protocol.ExecEncoding) protocol.ToolSurface {
	description := "Execute JavaScript source."
	if encoding == protocol.ExecEncodingFreeform {
		description += " First-line pragma: // @exec: {\"yield_time_ms\": 10000}."
	}
	return protocol.ToolSurface{
		Description:     description,
		Parameters:      json.RawMessage(`{"type":"object","properties":{"code":{"type":"string"}},"required":["code"]}`),
		FreeformGrammar: "start: SOURCE\nSOURCE: /[\\s\\S]+/",
		WaitDescription: "Waits for a yielded cell.",
		WaitParameters:  json.RawMessage(`{"type":"object","properties":{"cell_id":{"type":"string"}},"required":["cell_id"]}`),
	}
}

func TestCompletedItemTextJoinsReasoningSummaryParts(t *testing.T) {
	for _, test := range []struct {
		item string
		want string
	}{
		{`{"type":"reasoning","summary":[{"type":"summary_text","text":"**Plan**"},{"type":"summary_text","text":"Read the file."}]}`, "**Plan**\nRead the file."},
		{`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"one "},{"type":"output_text","text":"answer"}]}`, "one answer"},
	} {
		var item Item
		if err := json.Unmarshal([]byte(test.item), &item); err != nil {
			t.Fatal(err)
		}
		got, err := Text(item)
		if err != nil {
			t.Fatal(err)
		}
		if got != test.want {
			t.Fatalf("Text(%s) = %q, want %q", test.item, got, test.want)
		}
	}
}

func TestProviderKeepsOpaqueLargeJSONNumbersExact(t *testing.T) {
	stream := strings.Join([]string{
		`data: {"type":"response.output_item.done","item":{"type":"reasoning","opaque_sequence":9007199254740993}}`,
		"",
		`data: {"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":11,"total_tokens":17,"provider_usage":{"cache":9007199254740993}},"provider_metadata":{"opaque_sequence":9007199254740993},"output":[{"type":"reasoning","opaque_sequence":9007199254740993}]}}`,
		"",
		"",
	}, "\n")
	response, err := readStream(context.Background(), strings.NewReader(stream), nil, protocol.ProviderHooks{})
	if err != nil {
		t.Fatal(err)
	}
	if got := string(wiretest.MustMarshalJSON(t, response.Output)); !strings.Contains(got, `"opaque_sequence":9007199254740993`) {
		t.Fatalf("opaque provider number changed during decoding: %s", got)
	}
	audit, err := response.Audit()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(audit.Response), `{"status":"completed","usage":{"input_tokens":11,"provider_usage":{"cache":9007199254740993},"total_tokens":17}}`; got != want {
		t.Fatalf("audit = %s, want the terminal response summary %s", got, want)
	}
	if got := string(wiretest.MustMarshalJSON(t, response.Events)); !strings.Contains(got, `"opaque_sequence":9007199254740993`) {
		t.Fatalf("transient per-event evidence was lost: %s", got)
	}
}

func TestProviderRecordsResponseSummariesAndCompletedItems(t *testing.T) {
	const item = `{"type":"message","id":"msg_fixture","role":"assistant","content":[{"type":"output_text","text":"answer"}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		for _, event := range []string{
			`{"type":"response.created","sequence_number":0,"response":{"id":"resp_fixture","status":"in_progress","instructions":"echoed instructions","tools":[{"type":"custom","name":"exec"}],"output":[]}}`,
			`{"type":"response.output_item.done","sequence_number":1,"output_index":0,"item":` + item + `}`,
			`{"type":"response.completed","sequence_number":2,"response":{"id":"resp_fixture","status":"completed","model":"fixture-model","instructions":"echoed instructions","output":[` + item + `],"usage":{"total_tokens":17,"attribution":{"items":{"msg_fixture":{"input_tokens":11}}}}}}`,
		} {
			_, _ = io.WriteString(w, "data: "+event+"\n\n")
		}
	}))
	defer server.Close()

	recorder := &observedProviderEvidence{}
	response, err := Sample(t.Context(), server.Client(), server.URL, "Bearer fixture", []byte(`{}`), DialectLite, recorder, nil, false, protocol.ProviderHooks{})
	if err != nil {
		t.Fatal(err)
	}
	var recorded []string
	for _, payload := range recorder.Payloads[1:] {
		recorded = append(recorded, string(wiretest.MustMarshalJSON(t, payload)))
	}
	want := []string{
		`{"response":{"id":"resp_fixture","status":"in_progress"},"sequence_number":0,"type":"response.created"}`,
		`{"item":{"content":[{"text":"answer","type":"output_text"}],"id":"msg_fixture","role":"assistant","type":"message"},"output_index":0,"sequence_number":1,"type":"response.output_item.done"}`,
		`{"response":{"id":"resp_fixture","model":"fixture-model","status":"completed","usage":{"total_tokens":17}},"sequence_number":2,"type":"response.completed"}`,
	}
	if !slices.Equal(recorded, want) {
		t.Fatalf("recorded provider events\n got %q\nwant %q", recorded, want)
	}
	audit, err := response.Audit()
	if err != nil {
		t.Fatal(err)
	}
	if got := string(audit.Response); got != `{"id":"resp_fixture","model":"fixture-model","status":"completed","usage":{"total_tokens":17}}` {
		t.Fatalf("audit = %s, want the terminal response summary", got)
	}
	if len(response.Output) != 1 || response.Terminal.ID() != "resp_fixture" || *response.Terminal.TotalTokens() != 17 {
		t.Fatalf("output=%d id=%q tokens=%v; want the completed item, response ID and token total", len(response.Output), response.Terminal.ID(), response.Terminal.TotalTokens())
	}
}

func TestResponsesStreamFailureMessages(t *testing.T) {
	for _, test := range []struct {
		name     string
		terminal string
		want     string
		kind     protocol.ProviderFailureKind
	}{
		{
			name:     "context window",
			terminal: `{"type":"response.failed","response":{"status":"failed","error":{"code":"context_too_large","message":"Your input exceeds the context window of this model. Please adjust your input and try again."}}}`,
			want:     "Your input exceeds the context window of this model. Please adjust your input and try again. (context_too_large)",
			kind:     protocol.ProviderFailureRejected,
		},
		{
			name:     "context length exceeded",
			terminal: `{"type":"response.failed","response":{"status":"failed","error":{"code":"context_length_exceeded","message":"Input too long."}}}`,
			want:     "Input too long. (context_length_exceeded)",
			kind:     protocol.ProviderFailureContextOverflow,
		},
		{
			name:     "provider error code only",
			terminal: `{"type":"response.failed","response":{"status":"failed","provider_error":{"code":"fixture"}}}`,
			want:     "The Responses API reported an error (fixture).",
			kind:     protocol.ProviderFailureRejected,
		},
		{
			name:     "top-level error",
			terminal: `{"type":"error","code":"invalid_request","message":"Invalid input."}`,
			want:     "Invalid input. (invalid_request)",
			kind:     protocol.ProviderFailureRejected,
		},
		{
			name:     "retry code comes from the shown diagnostic",
			terminal: `{"type":"response.failed","response":{"status":"failed","error":{"message":"Input too long."},"provider_error":{"code":"server_error"}}}`,
			want:     "Input too long.",
			kind:     protocol.ProviderFailureRejected,
		},
		{
			name:     "other invalid request stays permanent",
			terminal: `{"type":"response.failed","response":{"status":"failed","error":{"code":"invalid_request_error","message":"Invalid input."}}}`,
			want:     "Invalid input. (invalid_request_error)",
			kind:     protocol.ProviderFailureRejected,
		},
		{
			name:     "incomplete",
			terminal: `{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}}}`,
			want:     "The Responses API returned an incomplete response (max_output_tokens).",
			kind:     protocol.ProviderFailureOutputLimit,
		},
		{
			name:     "content filter",
			terminal: `{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"content_filter"}}}`,
			want:     "The Responses API returned an incomplete response (content_filter).",
			kind:     protocol.ProviderFailureContentFilter,
		},
		{
			name:     "numeric code keeps the diagnostic",
			terminal: `{"type":"response.failed","response":{"status":"failed","error":{"code":429,"message":"Too many requests."}}}`,
			want:     "Too many requests. (429)",
			kind:     protocol.ProviderFailureRejected,
		},
		{
			name:     "missing diagnostic",
			terminal: `{"type":"response.failed","response":{"status":"failed"}}`,
			want:     "The Responses API reported a failed response.",
			kind:     protocol.ProviderFailureRejected,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			stream := "data: " + `{"type":"response.created","response":{"instructions":"fixture prompt"}}` + "\n\ndata: " + test.terminal + "\n\n"
			_, err := readStream(t.Context(), strings.NewReader(stream), nil, protocol.ProviderHooks{})
			var failure *protocol.ProviderFailure
			if !errors.As(err, &failure) || failure.Kind != test.kind || err.Error() != test.want {
				t.Fatalf("error = %#v, want %s failure %q", err, test.kind, test.want)
			}
		})
	}
}

func TestResponsesRetriedFailureKinds(t *testing.T) {
	for _, test := range []struct {
		terminal string
		kind     protocol.ProviderFailureKind
	}{
		{`{"type":"error","code":"request_timeout","message":"stream disconnected before completion"}`, protocol.ProviderFailureRequestTimeout},
		{`{"type":"response.failed","response":{"status":"failed","error":{"code":"server_error","message":"An error occurred while processing your request. Please include the request ID req-fixture in your message."}}}`, protocol.ProviderFailureServerError},
		{`{"type":"error","code":"server_error","message":"Internal error."}`, protocol.ProviderFailureServerError},
		{`{"type":"error","code":"server_is_overloaded","message":"Our servers are currently overloaded. Please try again later."}`, protocol.ProviderFailureOverloaded},
		{`{"type":"response.failed","response":{"status":"failed","error":{"code":"server_is_overloaded","message":"Our servers are currently overloaded. Please try again later."}}}`, protocol.ProviderFailureOverloaded},
		{`{"type":"error","code":"model_at_capacity","message":"Selected model is at capacity. Please try a different model."}`, protocol.ProviderFailureOverloaded},
		{`{"type":"error","message":"Selected model is at capacity. Please try a different model."}`, protocol.ProviderFailureOverloaded},
		{`{"type":"error","code":"fixture_unlisted","message":"Our servers are currently overloaded. Please try again later."}`, protocol.ProviderFailureOverloaded},
		{`{"type":"response.failed","response":{"status":"failed","error":{"code":"rate_limit_exceeded","message":"fixture"}}}`, protocol.ProviderFailureRateLimited},
		{`{"type":"response.failed","response":{"status":"failed","error":{"code":"slow_down","message":"fixture"}}}`, protocol.ProviderFailureOverloaded},
		// Observed terminal of staging response resp_pbjPcNco… on 2026-12-16; see requestBlocked.
		{`{"type":"response.failed","response":{"status":"failed","error":{"code":"invalid_request_error","message":"Request blocked.","provider_specific_fields":{"code":"invalid_request_error"}},"output":[]}}`, protocol.ProviderFailureBlocked},
	} {
		stream := "data: " + test.terminal + "\n\n"
		_, err := readStream(t.Context(), strings.NewReader(stream), nil, protocol.ProviderHooks{})
		var failure *protocol.ProviderFailure
		if !errors.As(err, &failure) || failure.Kind != test.kind {
			t.Fatalf("terminal %s: error = %#v, want %s", test.terminal, err, test.kind)
		}
	}
}

func TestResponsesMalformedStreams(t *testing.T) {
	for _, data := range []string{
		`not json`,
		`{"type":"response.output_item.done"}`,
		`{"type":"response.completed"}`,
	} {
		_, err := readStream(t.Context(), strings.NewReader("data: "+data+"\n\n"), nil, protocol.ProviderHooks{})
		var failure *protocol.ProviderFailure
		if !errors.As(err, &failure) || failure.Kind != protocol.ProviderFailureMalformedOutput {
			t.Fatalf("event %s: error = %#v, want malformed output", data, err)
		}
	}
}

func TestResponsesRepeatedOutputItemDone(t *testing.T) {
	const call = `{"type":"function_call","id":"fc_fixture","call_id":"call_fixture","name":"exec","arguments":"{}"}`
	const completed = `{"type":"response.completed","response":{"status":"completed"}}`
	events := func(items ...string) string {
		var stream strings.Builder
		for _, item := range items {
			stream.WriteString(`data: {"type":"response.output_item.done","item":` + item + "}\n\n")
		}
		stream.WriteString("data: " + completed + "\n\n")
		return stream.String()
	}

	// The same item in another key order is the same item.
	reordered := `{"call_id":"call_fixture","type":"function_call","id":"fc_fixture","arguments":"{}","name":"exec"}`
	result, err := readStream(t.Context(), strings.NewReader(events(call, reordered)), nil, protocol.ProviderHooks{})
	if err != nil || len(result.Output) != 1 {
		t.Fatalf("identical repeat: output=%d err=%v, want one item", len(result.Output), err)
	}

	changed := `{"type":"function_call","id":"fc_fixture","call_id":"call_fixture","name":"exec","arguments":"{\"code\":\"1\"}"}`
	_, err = readStream(t.Context(), strings.NewReader(events(call, changed)), nil, protocol.ProviderHooks{})
	var failure *protocol.ProviderFailure
	if !errors.As(err, &failure) || failure.Kind != protocol.ProviderFailureMalformedOutput {
		t.Fatalf("conflicting repeat: error = %#v, want malformed output", err)
	}
}

func TestResponsesStreamPastLimitIsMalformedOutput(t *testing.T) {
	stream := strings.NewReader(strings.Repeat("x", protocol.MaxProviderStreamBytes+1))
	_, err := readStream(t.Context(), stream, nil, protocol.ProviderHooks{})
	var failure *protocol.ProviderFailure
	if !errors.As(err, &failure) || failure.Kind != protocol.ProviderFailureMalformedOutput {
		t.Fatalf("error = %v, want a malformed-output failure", err)
	}
}

func TestProviderRetryableHTTPStatusesCarryRetryAfter(t *testing.T) {
	for _, status := range []int{http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", "7")
				w.WriteHeader(status)
				_, _ = io.WriteString(w, `{"error":"fixture"}`)
			}))
			defer server.Close()
			_, err := Sample(t.Context(), server.Client(), server.URL, "Bearer fixture", []byte(`{}`), DialectLite, nil, nil, false, protocol.ProviderHooks{})
			var failure *protocol.ProviderFailure
			if !errors.As(err, &failure) || failure.RetryAfter != 7*time.Second {
				t.Fatalf("HTTP %d error=%v, want provider failure with Retry-After 7s", status, err)
			}
		})
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadRequest) }))
	defer server.Close()
	_, err := Sample(t.Context(), server.Client(), server.URL, "Bearer fixture", []byte(`{}`), DialectLite, nil, nil, false, protocol.ProviderHooks{})
	var failure *protocol.ProviderFailure
	if !errors.As(err, &failure) || failure.Kind != protocol.ProviderFailureRejected {
		t.Fatalf("HTTP 400 error=%v, want a provider rejection", err)
	}
}

func TestProviderHTTPErrorDoesNotPersistResponseBody(t *testing.T) {
	const body = "malformed private provider diagnostic"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("x-request-id", "req_responses_fixture")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()
	recorder := &providertest.EvidenceRecorder{}
	_, err := Sample(t.Context(), server.Client(), server.URL, "Bearer fixture", []byte(`{}`), DialectLite, recorder, nil, false, protocol.ProviderHooks{})
	var failure *protocol.ProviderFailure
	if !errors.As(err, &failure) || failure.Kind != protocol.ProviderFailureRejected {
		t.Fatalf("HTTP 400 error=%v, want a provider rejection", err)
	}
	if reason := err.Error(); !strings.Contains(reason, "HTTP 400") || !strings.Contains(reason, "req_responses_fixture") || strings.Contains(reason, body) {
		t.Fatalf("failure reason %q, want status and request ID without the non-JSON body", reason)
	}
	if !recorder.HeadRecorded || len(recorder.Payloads) != 1 {
		t.Fatalf("head=%t payloads=%v, want only the durable HTTP 400 response metadata", recorder.HeadRecorded, recorder.Payloads)
	}
	head, ok := recorder.Payloads[0].(protocol.HTTPResponseHead)
	if !ok || head.HTTPStatus != http.StatusBadRequest || head.ProviderRequestID != "req_responses_fixture" {
		t.Fatalf("response metadata=%+v (%T), want HTTP 400 and request ID", recorder.Payloads[0], recorder.Payloads[0])
	}
}

type observedProviderEvidence struct {
	providertest.EvidenceRecorder
	observations []*eventpb.Event
}

func (r *observedProviderEvidence) RecordBatch(ctx context.Context, records []protocol.EvidenceRecord) error {
	for _, record := range records {
		r.observations = append(r.observations, record.Observations...)
	}
	return r.EvidenceRecorder.RecordBatch(ctx, records)
}

func TestProviderDoesNotPersistRawHTTPBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"item_id\":\"item_fixture\",\"delta\":\"parsed\"}\n\n")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[]}}\n\n")
	}))
	defer server.Close()

	recorder := &observedProviderEvidence{}
	response, err := Sample(t.Context(), server.Client(), server.URL, "Bearer fixture", []byte(`{}`), DialectLite, recorder, nil, false, protocol.ProviderHooks{})
	if err != nil || response == nil {
		t.Fatalf("response=%+v error=%v", response, err)
	}
	if !recorder.HeadRecorded || recorder.SemanticProgress == 0 || len(recorder.Payloads) != 3 {
		t.Fatalf("expected only the response head and two parsed events, got %v", recorder.Payloads)
	}
	for _, payload := range recorder.Payloads[1:] {
		if _, ok := payload.(streamEvent); !ok {
			t.Fatalf("unexpected evidence %T", payload)
		}
	}
	if !slices.ContainsFunc(recorder.observations, func(event *eventpb.Event) bool { return event.GetTextDelta().GetText() == "parsed" }) {
		t.Fatalf("provider observations were lost: %v", recorder.observations)
	}
}

func TestProviderOmitsAuthorizationHeaderForSVIDAuthentication(t *testing.T) {
	authorizationPresent := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, authorizationPresent = r.Header[http.CanonicalHeaderKey("Authorization")]
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	_, _ = Sample(t.Context(), server.Client(), server.URL, "", []byte(`{}`), DialectLite, nil, nil, false, protocol.ProviderHooks{})
	if authorizationPresent {
		t.Fatal("SVID-authenticated request carried an Authorization header")
	}
}

func TestResponsesTruncatedStream(t *testing.T) {
	response, err := readStream(t.Context(), strings.NewReader("data: {\"type\":\"response.created\"}\n\n"), nil, protocol.ProviderHooks{})
	var failure *protocol.ProviderFailure
	if response != nil || !errors.As(err, &failure) || failure.Kind != protocol.ProviderFailureTruncated {
		t.Fatalf("truncated Responses stream=%+v err=%v, want a truncated failure", response, err)
	}
}

func TestTerminalCompletionMetrics(t *testing.T) {
	const created = "data: {\"type\":\"response.created\"}\n\n"
	const done = "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[]}}\n\n"
	commitErr := errors.New("commit failed")
	progressErr := errors.New("progress failed")
	for _, tc := range []struct {
		name      string
		chunks    []string
		wantReads int64
		wantErr   error
	}{
		{"shared read", []string{created + done}, 1, nil},
		{"partial next frame and split delimiter", []string{
			": ping\r\n\r\n", created + "data: {\"type\":\r\n",
			"data: \"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[]}}\r\n\r", "\n",
		}, 3, nil},
		{"separate reads", []string{created, done}, 1, nil},
		{"failed parsed commit", []string{done}, 0, commitErr},
		{"progress failed after commit", []string{done}, 1, progressErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var parts []io.Reader
			for _, chunk := range tc.chunks {
				parts = append(parts, strings.NewReader(chunk))
			}
			client := &http.Client{Transport: httptransport.RoundTripperFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(io.MultiReader(parts...))}, nil
			})}
			sink := &providertest.EvidenceRecorder{}
			var hooks protocol.ProviderHooks
			switch tc.wantErr {
			case commitErr:
				sink.Fail = func(e protocol.ProviderEvidence) error {
					if _, ok := e.(streamEvent); ok {
						return commitErr
					}
					return nil
				}
			case progressErr:
				hooks.Progress = func() error { return progressErr }
			}
			before := terminalMetrics(t)
			_, err := Sample(t.Context(), client, "https://fixture.invalid", "", []byte("{}"), DialectLite, sink, nil, false, hooks)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("sample error %v", err)
			}
			after := terminalMetrics(t)
			want := uint64(1)
			if tc.wantReads == 0 {
				want = 0
			}
			if after.readCount-before.readCount != want || after.readSum-before.readSum != tc.wantReads ||
				after.timeCount-before.timeCount != want || (want == 1 && after.seconds <= before.seconds) {
				t.Fatalf("before %+v, after %+v, want %d samples and %d reads", before, after, want, tc.wantReads)
			}
		})
	}
}

type terminalTotals struct {
	readCount, timeCount uint64
	readSum              int64
	seconds              float64
}

func terminalMetrics(t *testing.T) terminalTotals {
	t.Helper()
	var totals terminalTotals
	for _, m := range metrics.Collect(t, terminalMetricsReader) {
		switch m.Name {
		case "sampler_terminal_wire_reads":
			p := m.Data.(metricdata.Histogram[int64]).DataPoints[0]
			totals.readCount, totals.readSum = p.Count, p.Sum
		case "sampler_terminal_first_read_to_commit_seconds":
			p := m.Data.(metricdata.Histogram[float64]).DataPoints[0]
			totals.timeCount, totals.seconds = p.Count, p.Sum
		}
	}
	return totals
}

func containsProviderEvent(payloads []protocol.ProviderEvidence, marker string) bool {
	for _, payload := range payloads {
		if _, ok := payload.(streamEvent); !ok {
			continue
		}
		encoded, err := json.Marshal(payload)
		if err == nil && strings.Contains(string(encoded), marker) {
			return true
		}
	}
	return false
}

func TestProviderAcceptsAntigravityLiteLLMTerminalOutputDifferences(t *testing.T) {
	// Observed through Antigravity behind LiteLLM's Responses API: item.done carries
	// a reasoning summary, while completed rewrites it and adds an unstreamed message.
	stream := strings.Join([]string{
		`data: {"type":"response.output_item.done","output_index":0,"item":{"id":"rs_fixture","type":"reasoning","summary":[{"type":"summary_text","text":"Inspect the workspace."}]}}`,
		"",
		`data: {"type":"response.output_item.done","output_index":1,"item":{"type":"function_call","id":"fc_fixture","call_id":"call_fixture","name":"exec","status":"completed","arguments":"{\"code\":\"text(1)\"}"}}`,
		"",
		`data: {"type":"response.completed","response":{"id":"resp_fixture","status":"completed","output":[{"type":"reasoning","id":"rs_fixture","status":"completed","role":"assistant","content":[{"type":"output_text","text":"Inspect the workspace."}],"encrypted_content":"fixture-opaque-reasoning"},{"type":"message","id":"msg_fixture","status":"completed","role":"assistant","content":[{"type":"output_text","text":"Terminal-only message."}]},{"type":"function_call","id":"fc_fixture","call_id":"call_fixture","name":"exec","status":"completed","arguments":"{\"code\":\"text(1)\"}"}]}}`,
		"",
		"",
	}, "\n")
	response, err := readStream(context.Background(), strings.NewReader(stream), nil, protocol.ProviderHooks{})
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Output) != 2 {
		t.Fatalf("expected only streamed completed items, got %s", string(wiretest.MustMarshalJSON(t, response.Output)))
	}
	reasoning, call := response.Output[0], response.Output[1]
	text, err := Text(reasoning)
	if err != nil {
		t.Fatal(err)
	}
	if reasoning.Type != ItemReasoning || text != "Inspect the workspace." || reasoning.EncryptedContent != "" || len(reasoning.Content) != 0 {
		t.Fatalf("streamed reasoning was replaced: %s", string(wiretest.MustMarshalJSON(t, reasoning)))
	}
	if call.Type != ItemFunctionCall || call.CallID != "call_fixture" || call.Name != "exec" || call.Arguments != `{"code":"text(1)"}` {
		t.Fatalf("streamed tool call changed: %s", string(wiretest.MustMarshalJSON(t, call)))
	}
}

func TestProviderSemanticProgressResetsIdleBudgetForSamplingAndCompaction(t *testing.T) {
	for _, compaction := range []bool{false, true} {
		t.Run(map[bool]string{false: "sampling", true: "compaction"}[compaction], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				sseClient := providertest.SSEClient(func(stream providertest.SSEStream, r *http.Request) {
					if got := r.Header.Get("x-codex-beta-features"); (got == "remote_compaction_v2") != compaction {
						t.Errorf("compaction header=%q, compaction=%t", got, compaction)
					}
					stream.Data(`{"type":"response.created"}`)
					for range 5 {
						select {
						case <-r.Context().Done():
							return
						case <-time.After(20 * time.Millisecond):
						}
						stream.Data(`{"type":"response.output_text.delta","item_id":"item_fixture","delta":"piece"}`)
					}
					stream.Data(`{"type":"response.function_call_arguments.delta","item_id":"function_fixture","delta":"{\"code\":"}`)
					stream.Data(`{"type":"response.custom_tool_call_input.delta","item_id":"custom_fixture","delta":"text(1)"}`)
					stream.Data(`{"type":"response.completed","response":{"status":"completed","output":[]}}`)
				})

				ctx, hooks, progress := providertest.IdleBudget(t, 70*time.Millisecond)
				client := providerio.WithProviderResponseHeaderTimeout(sseClient, 250*time.Millisecond)
				recorder := &providertest.EvidenceRecorder{}
				response, err := Sample(ctx, client, "https://fixture.invalid", "Bearer fixture", []byte(`{}`), DialectLite, recorder, nil, compaction, hooks)
				if err != nil {
					t.Fatal(err)
				}
				if response == nil || recorder.SemanticProgress != 8 || progress.Load() != 8 {
					t.Fatalf("response=%v, semantic progress writes=%d, idle callbacks=%d", response, recorder.SemanticProgress, progress.Load())
				}
				if !recorder.HeadRecorded {
					t.Fatal("response head was not persisted before streaming")
				}
			})
		})
	}
}

func TestRepeatedOutputItemTransitionsAndMissingIdentityDoNotRenewIdleBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sseClient := providertest.SSEClient(func(stream providertest.SSEStream, r *http.Request) {
			stream.Data(`{"type":"response.output_item.added","item":{"type":"message","role":"assistant","content":[]}}`)
			const duplicate = `{"type":"response.output_item.added","item":{"id":"item_fixture","type":"message","role":"assistant","content":[]}}`
			stream.Data(duplicate)
			for range 20 {
				select {
				case <-r.Context().Done():
					return
				case <-time.After(8 * time.Millisecond):
					stream.Data(duplicate)
				}
			}
		})

		ctx, hooks, progress := providertest.IdleBudget(t, 55*time.Millisecond)
		recorder := &providertest.EvidenceRecorder{}
		_, err := Sample(ctx, providerio.WithProviderResponseHeaderTimeout(sseClient, time.Second), "https://fixture.invalid", "Bearer fixture", []byte(`{}`), DialectLite, recorder, nil, false, hooks)
		var timeout *protocol.ProviderPhaseTimeoutError
		if !errors.As(err, &timeout) || timeout.Phase != protocol.ProviderTimeoutSemanticIdle {
			t.Fatalf("duplicate item transitions error=%v, want semantic-idle timeout", err)
		}
		if recorder.SemanticProgress != 1 || progress.Load() != 1 {
			t.Fatalf("item transitions reported %d progress writes and %d idle callbacks, want one valid transition", recorder.SemanticProgress, progress.Load())
		}
		if !containsProviderEvent(recorder.Payloads, `"id":"item_fixture"`) {
			t.Fatalf("timeout lost retained provider event: %v", recorder.Payloads)
		}
	})
}

func TestKeepalivesAndEmptyProviderDeltasDoNotResetIdleBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sseClient := providertest.SSEClient(func(stream providertest.SSEStream, r *http.Request) {
			for index := range 20 {
				select {
				case <-r.Context().Done():
					return
				case <-time.After(8 * time.Millisecond):
				}
				switch index % 3 {
				case 0:
					stream.Comment("keepalive")
				case 1:
					stream.Data(`{"type":"response.created"}`)
				case 2:
					stream.Data(`{"type":"response.output_text.delta","item_id":"item_fixture","delta":""}`)
				}
			}
		})

		ctx, hooks, progress := providertest.IdleBudget(t, 45*time.Millisecond)
		recorder := &providertest.EvidenceRecorder{}
		_, err := Sample(ctx, providerio.WithProviderResponseHeaderTimeout(sseClient, time.Second), "https://fixture.invalid", "Bearer fixture", []byte(`{}`), DialectLite, recorder, nil, false, hooks)
		var timeout *protocol.ProviderPhaseTimeoutError
		if !errors.As(err, &timeout) || timeout.Phase != protocol.ProviderTimeoutSemanticIdle {
			t.Fatalf("keepalive-only stream error=%v, want semantic-idle timeout", err)
		}
		if recorder.SemanticProgress != 0 || progress.Load() != 0 {
			t.Fatalf("keepalive-only stream reported %d progress writes and %d idle callbacks", recorder.SemanticProgress, progress.Load())
		}
		if !recorder.HeadRecorded {
			t.Fatal("timeout lost response metadata")
		}
	})
}

func TestEvidenceFailureStopsStreamWithoutReportingProgress(t *testing.T) {
	want := errors.New("fixture evidence write failure")
	server := providertest.SSEServer(t, func(stream providertest.SSEStream, _ *http.Request) {
		stream.Data(`{"type":"response.output_text.delta","item_id":"item_fixture","delta":"piece"}`)
	})

	ctx, hooks, progress := providertest.IdleBudget(t, 250*time.Millisecond)
	recorder := &providertest.EvidenceRecorder{Fail: func(evidence protocol.ProviderEvidence) error {
		if _, ok := evidence.(streamEvent); ok {
			return want
		}
		return nil
	}}
	_, err := Sample(ctx, providerio.WithProviderResponseHeaderTimeout(server.Client(), time.Second), server.URL, "Bearer fixture", []byte(`{}`), DialectLite, recorder, nil, false, hooks)
	var persistenceErr *protocol.ProviderEvidencePersistenceError
	if !errors.As(err, &persistenceErr) || !errors.Is(err, want) || recorder.SemanticProgress != 0 || progress.Load() != 0 {
		t.Fatalf("evidence failure=%v, semantic progress writes=%d, idle callbacks=%d", err, recorder.SemanticProgress, progress.Load())
	}
}

func TestResponsesRequestUsesCodexToolsAndPreservesOpaqueContext(t *testing.T) {
	var item Item
	if err := json.Unmarshal([]byte(`{"type":"reasoning","encrypted_content":"opaque","provider_sequence":9007199254740993}`), &item); err != nil {
		t.Fatal(err)
	}
	body, err := BuildRequest(RequestParams{Model: "fixture-model", Attribution: protocol.SessionAttribution{SessionID: "fixture-session"}, Items: []Item{item}, Tools: testToolSurface(protocol.ExecEncodingFreeform)}, DialectLite, protocol.ExecEncodingFreeform)
	if err != nil {
		t.Fatal(err)
	}
	if body.Instructions == "" {
		t.Fatal("request has no Sampler base instructions")
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	tools := map[string]AdditionalTool{}
	for _, tool := range body.Input[0].(Item).Tools {
		tools[tool.Name] = tool
	}
	if exec := tools["exec"]; exec.Type != "custom" || exec.Format == nil || exec.Format.Type != "grammar" || exec.Format.Syntax != "lark" {
		t.Fatalf("exec is not a Lark-grammar freeform tool: %+v", exec)
	}
	wait := tools["wait"]
	var parameters struct {
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(wait.Parameters, &parameters); err != nil {
		t.Fatal(err)
	}
	if wait.Type != "function" || !slices.Equal(parameters.Required, []string{"cell_id"}) {
		t.Fatalf("wait is not a function tool requiring cell_id: %+v", wait)
	}
	for _, expected := range []string{
		`"type":"additional_tools"`,
		`"include":["reasoning.encrypted_content"]`,
		`"store":false`,
		`"stream":true`,
		// The provider rejects Responses Lite requests without these.
		`"context":"all_turns"`,
		`"parallel_tool_calls":false`,
		`"encrypted_content":"opaque"`,
		`"provider_sequence":9007199254740993`,
	} {
		if !strings.Contains(string(encoded), expected) {
			t.Fatalf("Responses request lost %s: %s", expected, encoded)
		}
	}
}

func TestResponsesRequestBuildsReasoningAndAttribution(t *testing.T) {
	for _, dialect := range []Dialect{DialectLite, DialectStandard} {
		for _, effort := range []string{"", "high"} {
			t.Run(string(dialect)+"/"+effort, func(t *testing.T) {
				attribution := protocol.SessionAttribution{SessionID: "session", ThreadID: "thread", TurnID: "turn"}
				params := RequestParams{Model: "fixture", Effort: effort, Attribution: attribution, Tools: testToolSurface(protocol.ExecEncodingJSON)}
				body, err := BuildRequest(params, dialect, protocol.ExecEncodingJSON)
				if err != nil {
					t.Fatal(err)
				}
				if body.PromptCacheKey != attribution.SessionID {
					t.Fatalf("prompt cache key = %q", body.PromptCacheKey)
				}
				if dialect == DialectLite {
					want := ClientMetadata{SessionID: "session", ThreadID: "thread", TurnID: "turn"}
					if body.ClientMetadata == nil || *body.ClientMetadata != want {
						t.Fatalf("client metadata = %+v", body.ClientMetadata)
					}
				} else if body.ClientMetadata != nil {
					t.Fatal("standard request includes private metadata")
				}
				if dialect == DialectLite || effort != "" {
					if body.Reasoning == nil || body.Reasoning.Effort != effort || !slices.Equal(body.Include, []string{"reasoning.encrypted_content"}) {
						t.Fatalf("reasoning = %+v, include = %v", body.Reasoning, body.Include)
					}
					wantContext, wantSummary := "", ""
					if dialect == DialectLite {
						wantContext, wantSummary = "all_turns", codexReasoningSummary
					}
					if body.Reasoning.Context != wantContext || body.Reasoning.Summary != wantSummary {
						t.Fatalf("reasoning dialect settings = %+v", body.Reasoning)
					}
				} else if body.Reasoning != nil || len(body.Include) != 0 {
					t.Fatal("standard request without effort includes reasoning configuration")
				}
				compaction, err := BuildCompactionRequest(params, dialect, protocol.ExecEncodingJSON)
				if dialect == DialectStandard {
					if err == nil {
						t.Fatal("standard compaction accepted")
					}
				} else {
					if err != nil {
						t.Fatal(err)
					}
					if compaction.Input[len(compaction.Input)-1].(Item).Type != ItemCompactionTrigger || *compaction.ClientMetadata != *body.ClientMetadata {
						t.Fatalf("compaction request = %+v", compaction)
					}
				}
			})
		}
	}
}

func TestValidateCompactionPreservesOpaqueProviderRecord(t *testing.T) {
	original := &Context{}
	if err := original.AppendRecords([]json.RawMessage{
		[]byte(`{"type":"message","role":"user","content":"a sufficiently long original context"}`),
		[]byte(`{"type":"message","role":"assistant","content":"old response"}`),
	}); err != nil {
		t.Fatal(err)
	}
	records := []json.RawMessage{[]byte(`{"type":"compaction","encrypted_content":"opaque","provider_number":9007199254740993}`)}
	replacement, err := ValidateCompaction(original, records, &intentrecord.ResponsesResult{}, nil, "fixture-compaction")
	if err != nil {
		t.Fatal(err)
	}
	if len(replacement.items) != 1 || replacement.items[0].Type != ItemCompaction {
		t.Fatalf("compacted context has unexpected boundary items: %+v", replacement.items)
	}
	if got := string(replacement.items[0].Raw); got != string(records[0]) {
		t.Fatalf("opaque compaction record changed: %s", got)
	}
}

func TestValidateCompactionRejectsUnusableSummary(t *testing.T) {
	original := &Context{items: []Item{{Type: ItemMessage, Role: "user", Content: json.RawMessage(`"long original context"`)}}}
	for _, records := range [][]json.RawMessage{
		{},
		{[]byte(`{"type":"message","role":"assistant","content":"not a compaction"}`)},
		{[]byte(`{"type":"compaction"}`)},
	} {
		if _, err := ValidateCompaction(original, records, nil, nil, "fixture-compaction"); err == nil {
			t.Fatalf("accepted unusable summary %s", records)
		}
	}
}

func TestValidateCompactionFailureKeepsTransientEvents(t *testing.T) {
	original := &Context{items: []Item{{Type: ItemMessage, Role: "user", Content: json.RawMessage(`"long original context"`)}}}
	var event Event
	if err := json.Unmarshal([]byte(`{"type":"response.output_item.done","item":{"type":"reasoning","provider_event_marker":"fixture"}}`), &event); err != nil {
		t.Fatal(err)
	}
	audit := &intentrecord.ResponsesResult{Response: []byte(`{"status":"completed","provider_terminal_marker":"fixture"}`)}
	_, err := ValidateCompaction(original, nil, audit, []Event{event}, "fixture-compaction")
	var known *protocol.KnownFailureError
	if !errors.As(err, &known) {
		t.Fatalf("invalid compaction error=%v; want a known rejection", err)
	}
	events, response := known.Evidence.GetEvents(), string(known.Evidence.GetResult().GetResponses().GetResponse())
	if len(events) != 1 || !strings.Contains(string(events[0]), `"provider_event_marker":"fixture"`) ||
		!strings.Contains(response, `"provider_terminal_marker":"fixture"`) {
		t.Fatalf("compaction failure diagnostics lost transient events or terminal response: events=%q response=%s", events, response)
	}
}

func TestDialectAndExecEncodingAreIndependent(t *testing.T) {
	for _, mode := range []Dialect{DialectStandard, DialectLite} {
		for _, encoding := range []protocol.ExecEncoding{protocol.ExecEncodingJSON, protocol.ExecEncodingFreeform} {
			t.Run(string(mode)+"/"+string(encoding), func(t *testing.T) {
				body, err := BuildRequest(RequestParams{Model: "fixture", Attribution: protocol.SessionAttribution{SessionID: "session"}, Tools: testToolSurface(encoding)}, mode, encoding)
				if err != nil {
					t.Fatal(err)
				}
				encoded, err := json.Marshal(body)
				if err != nil {
					t.Fatal(err)
				}
				var wire map[string]json.RawMessage
				if err := json.Unmarshal(encoded, &wire); err != nil {
					t.Fatal(err)
				}
				tools := body.Tools
				if mode == DialectLite {
					tools = body.Input[0].(Item).Tools
					if _, present := wire["tools"]; present {
						t.Fatal("Lite declares top-level tools")
					}
				} else {
					if string(wire["input"]) != "[]" {
						t.Fatalf("empty standard input: %s", wire["input"])
					}
					for _, private := range []string{"client_metadata", "reasoning", "include"} {
						if _, present := wire[private]; present {
							t.Fatalf("standard request includes %s", private)
						}
					}
					if strings.Contains(string(wire["input"]), "additional_tools") {
						t.Fatal("standard request includes additional_tools")
					}
				}
				execDescription := tools[0].Description
				if strings.Contains(execDescription, "{{") {
					t.Fatal("unresolved exec description template")
				}
				if strings.Contains(execDescription, "// @exec:") != (encoding == protocol.ExecEncodingFreeform) {
					t.Fatal("exec description has wrong input contract")
				}
				if encoding == protocol.ExecEncodingJSON {
					if len(tools) != 1 || tools[0].Name != "exec" || tools[0].Type != "function" {
						t.Fatalf("JSON tools: %+v", tools)
					}
					if strings.Contains(tools[0].Description, "Accepts raw JavaScript") {
						t.Fatal("JSON exec advertises raw input")
					}
				} else if len(tools) != 2 || tools[0].Type != "custom" || tools[1].Name != "wait" {
					t.Fatalf("freeform tools: %+v", tools)
				}
				for _, call := range []protocol.ToolInvocation{
					{Encoding: protocol.ExecEncodingJSON, Name: "exec"},
					{Encoding: protocol.ExecEncodingFreeform, Name: "exec"},
					{Encoding: protocol.ExecEncodingJSON, Name: "wait"},
				} {
					want := encoding == protocol.ExecEncodingJSON && call.Name == "exec" && call.Encoding == protocol.ExecEncodingJSON ||
						encoding == protocol.ExecEncodingFreeform && (call.Name == "exec" && call.Encoding == protocol.ExecEncodingFreeform || call.Name == "wait" && call.Encoding == protocol.ExecEncodingJSON)
					if call.IsModelTool(encoding) != want {
						t.Fatalf("wrong tool validation: %+v", call)
					}
					wantConfiguredName := call.Name == "exec" || encoding == protocol.ExecEncodingFreeform && call.Name == "wait"
					if call.IsConfiguredToolName(encoding) != wantConfiguredName {
						t.Fatalf("wrong configured-name validation: %+v", call)
					}
				}
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != "/v1/responses" {
						t.Errorf("Responses request path: %q", r.URL.Path)
					}
					if got := r.Header.Get("x-openai-internal-codex-responses-lite"); (got == "true") != (mode == DialectLite) {
						t.Errorf("Lite header: %q", got)
					}
					_, _ = w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[]}}\n\n"))
				}))
				defer server.Close()
				if _, err := Sample(context.Background(), server.Client(), server.URL, "Bearer fixture", encoded, mode, nil, nil, false, protocol.ProviderHooks{}); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestStandardResponsesSerializesTextAndAsyncNotifications(t *testing.T) {
	state := &Context{}
	if err := state.AppendRecords([]json.RawMessage{[]byte(`{"type":"function_call","name":"exec","call_id":"call","arguments":"{\"code\":\"text(1)\"}"}`)}); err != nil {
		t.Fatal(err)
	}
	call, err := state.FindCall("call")
	if err != nil {
		t.Fatal(err)
	}
	if err := state.AppendToolResult(call, []protocol.ContentPart{{Type: "input_text", Text: "result"}}, false, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	if err := state.AppendToolResult(call, []protocol.ContentPart{{Type: "input_text", Text: "later"}}, false, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	items := state.items
	body, err := BuildRequest(RequestParams{Model: "fixture", Attribution: protocol.SessionAttribution{SessionID: "session"}, Items: items, Tools: testToolSurface(protocol.ExecEncodingJSON)}, DialectStandard, protocol.ExecEncodingJSON)
	if err != nil {
		t.Fatal(err)
	}
	encodedBytes, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	encoded := string(encodedBytes)
	for _, expected := range []string{`"output":"result"`, `"role":"developer"`, `Asynchronous output from exec call call:\nlater`} {
		if !strings.Contains(encoded, expected) {
			t.Fatalf("missing %s in %s", expected, encoded)
		}
	}
	if strings.Contains(encoded, "custom_tool_call_output") {
		t.Fatal("standard notification became a duplicate tool output")
	}
	if items[1].Type != ItemFunctionOutput || items[2].Type != ItemFunctionOutput {
		t.Fatal("async outputs did not retain the function-call encoding")
	}
}

func TestToolInvocationShapeSeparatesUnknownNamesFromMalformedItems(t *testing.T) {
	for _, test := range []struct {
		name         string
		item         string
		wantValid    bool
		wantEncoding protocol.ExecEncoding
	}{
		{
			name:         "unknown custom tool has an answerable shape",
			item:         `{"type":"custom_tool_call","call_id":"custom-1","name":"missing_custom","input":"{}"}`,
			wantValid:    true,
			wantEncoding: protocol.ExecEncodingFreeform,
		},
		{
			name:         "unknown function has an answerable shape",
			item:         `{"type":"function_call","call_id":"function-1","name":"missing_function","arguments":"{}"}`,
			wantValid:    true,
			wantEncoding: protocol.ExecEncodingJSON,
		},
		{
			name: "custom call without input is malformed",
			item: `{"type":"custom_tool_call","call_id":"custom-1","name":"missing_custom"}`,
		},
		{
			name: "custom call with null input is malformed",
			item: `{"type":"custom_tool_call","call_id":"custom-1","name":"missing_custom","input":null}`,
		},
		{
			name: "function call without arguments is malformed",
			item: `{"type":"function_call","call_id":"function-1","name":"missing_function"}`,
		},
		{
			name: "tool call without call ID is malformed",
			item: `{"type":"function_call","name":"missing_function","arguments":"{}"}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var item Item
			if err := json.Unmarshal([]byte(test.item), &item); err != nil {
				t.Fatal(err)
			}
			if got := item.HasValidToolCallShape(); got != test.wantValid {
				t.Fatalf("HasValidToolCallShape()=%t, want %t", got, test.wantValid)
			}
			if test.wantValid {
				call, ok := item.ToolCall()
				if !ok || call.Encoding != test.wantEncoding {
					t.Fatalf("tool call=%+v, want encoding %s", call, test.wantEncoding)
				}
			}
		})
	}
}

func TestEventOwnsProviderEvidenceAfterStreamBufferReuse(t *testing.T) {
	const response = `{"status":"completed","usage":{"total_tokens":47},"opaque":9007199254740993}`
	const original = `{"type":"response.completed","response":` + response + `,"provider_field":true}`
	data := []byte(original)
	var event Event
	if err := json.Unmarshal(data, &event); err != nil {
		t.Fatal(err)
	}
	clear(data)
	if event.Type != EventCompleted || event.Response == nil || string(event.ResponseRaw) != response || string(event.Response.Raw) != response {
		t.Fatalf("lost terminal evidence: %+v", event)
	}
	if tokens := event.Response.TotalTokens(); tokens == nil || *tokens != 47 {
		t.Fatalf("lost usage: %s", event.Response.Usage)
	}
	if got := wiretest.MustMarshalJSON(t, event); string(got) != original {
		t.Fatalf("event replay = %s, want %s", got, original)
	}
	// A malformed completion still needs its original value for failure evidence.
	if err := json.Unmarshal([]byte(`{"type":"response.completed","response":"invalid"}`), &event); err != nil {
		t.Fatal(err)
	}
	if event.Response != nil || string(event.ResponseRaw) != `"invalid"` {
		t.Fatalf("stale or missing completion evidence: %+v", event)
	}
}

func TestContextRetainsNativeRawRecordsAndNumericPrecision(t *testing.T) {
	state := &Context{}
	input := json.RawMessage(` {"type":"reasoning","provider_data":{"large":9007199254740993}} `)
	if err := state.AppendRecords([]json.RawMessage{input}); err != nil {
		t.Fatal(err)
	}
	records, err := state.Records()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || !strings.Contains(string(records[0]), `9007199254740993`) || !strings.Contains(string(records[0]), `"provider_data"`) {
		t.Fatalf("raw provider fields or number precision lost: %s", records)
	}
	if !bytes.Contains(records[0], []byte(`"type":"reasoning"`)) {
		t.Fatalf("native Responses item not retained: %s", records[0])
	}
}

func TestContextRejectsMarkersAndUnknownRecordsAtomically(t *testing.T) {
	for _, typeName := range []string{
		"anthropic_message", "reasoning_effort", "reasoning_effort_restore", "execution_state",
		"additional_tools", "compaction_trigger", "unknown_record",
	} {
		t.Run(typeName, func(t *testing.T) {
			state := &Context{}
			if err := state.AppendRecords([]json.RawMessage{[]byte(`{"type":"message","role":"user","content":[]}`)}); err != nil {
				t.Fatal(err)
			}
			err := state.AppendRecords([]json.RawMessage{
				[]byte(`{"type":"message","role":"assistant","content":[]}`),
				[]byte(`{"type":"` + typeName + `"}`),
			})
			if err == nil {
				t.Fatalf("accepted non-native type %q", typeName)
			}
			if len(state.items) != 1 {
				t.Fatalf("failed append partially mutated context: %+v", state.items)
			}
		})
	}
}

func TestContextTracksPendingCallsAndRepeatedOutputs(t *testing.T) {
	state := &Context{}
	if err := state.AppendRecords([]json.RawMessage{
		[]byte(`{"type":"message","role":"user","content":[]}`),
		[]byte(`{"type":"function_call","call_id":"call-1","name":"exec","arguments":"{}"}`),
	}); err != nil {
		t.Fatal(err)
	}
	pending, err := state.PendingCalls()
	if err != nil || len(pending) != 1 || pending[0].SourceRecord != 2 || pending[0].Encoding != protocol.ExecEncodingJSON {
		t.Fatalf("pending calls=%+v, error=%v", pending, err)
	}
	call, err := state.FindCall("call-1")
	if err != nil || call.SourceRecord != 2 {
		t.Fatalf("found call=%+v, error=%v", call, err)
	}
	if _, err := state.FindCall("missing"); !errors.Is(err, protocol.ErrMissing) {
		t.Fatalf("unknown call error=%v, want protocol.ErrMissing", err)
	}
	parts := []protocol.ContentPart{{Type: "input_text", Text: "first"}}
	if err := state.AppendToolResult(call, parts, false, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	if err := state.AppendToolResult(call, []protocol.ContentPart{{Type: "input_text", Text: "async"}}, false, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	if state.items[2].Type != ItemFunctionOutput || state.items[3].Type != ItemFunctionOutput {
		t.Fatalf("tool outputs=%+v", state.items[2:])
	}
	if err := state.CheckSettled(); err != nil {
		t.Fatalf("repeated async output left call unsettled: %v", err)
	}
}

func TestContextUsesCustomOutputForFreeformCalls(t *testing.T) {
	state := &Context{}
	if err := state.AppendRecords([]json.RawMessage{
		[]byte(`{"type":"custom_tool_call","call_id":"exec-1","name":"exec","input":"text(1)"}`),
	}); err != nil {
		t.Fatal(err)
	}
	call, err := state.FindCall("exec-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := state.AppendToolResult(call, []protocol.ContentPart{{Type: "input_text", Text: "1"}}, false, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	if got := state.items[1].Type; got != ItemCustomToolOutput {
		t.Fatalf("freeform result type=%s, want %s", got, ItemCustomToolOutput)
	}
}

func TestContextRejectsDuplicateOrOrphanToolRecords(t *testing.T) {
	call := []byte(`{"type":"function_call","call_id":"call-1","name":"exec","arguments":"{}"}`)
	functionOutput := []byte(`{"type":"function_call_output","call_id":"call-1","output":[]}`)
	for _, test := range []struct {
		name    string
		records []json.RawMessage
	}{
		{name: "duplicate call", records: []json.RawMessage{call, call}},
		{name: "orphan output", records: []json.RawMessage{functionOutput}},
		{name: "wrong output encoding", records: []json.RawMessage{call, []byte(`{"type":"custom_tool_call_output","call_id":"call-1","output":[]}`)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := &Context{}
			if err := state.AppendRecords(test.records); err == nil {
				t.Fatalf("accepted invalid call/output pairing: %s", test.name)
			}
			if len(state.items) != 0 {
				t.Fatalf("failed pairing check partially mutated context: %+v", state.items)
			}
		})
	}
	state := &Context{}
	if err := state.AppendRecords([]json.RawMessage{call}); err != nil {
		t.Fatal(err)
	}
	if err := state.AppendRecords([]json.RawMessage{functionOutput, call}); err == nil {
		t.Fatal("accepted a call ID already present in the previous batch")
	}
	if state.RecordCount() != 1 {
		t.Fatal("rejected batch retained a partial tool output")
	}
	if err := state.CheckSettled(); err == nil {
		t.Fatal("unanswered call was considered settled")
	}
}

func TestAuthoredMessagesKeepContentAndOrigins(t *testing.T) {
	state := &Context{}
	origin := protocol.RecordOrigin{Kind: protocol.RecordOriginUserInput, SourceID: "cmd-1"}
	raw := json.RawMessage(`{"type":"input_text","text":"hi","annotation":9007199254740993}`)
	if err := state.AppendUser([]protocol.ContentPart{{Type: "input_text", Text: "hi", Raw: raw}}, origin); err != nil {
		t.Fatal(err)
	}
	clear(raw)
	if err := state.AppendNotice(nil, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	if got := state.OriginAt(0); got != origin {
		t.Fatalf("origin=%+v, want %+v", got, origin)
	}
	var restored Context
	if err := json.Unmarshal(wiretest.MustMarshalJSON(t, state), &restored); err != nil {
		t.Fatal(err)
	}
	if restored.RecordCount() != 2 || string(restored.items[0].Content) != `[{"type":"input_text","text":"hi","annotation":9007199254740993}]` || string(restored.items[1].Content) != "[]" {
		t.Fatalf("reloaded messages = %s", wiretest.MustMarshalJSON(t, &restored))
	}
}

func TestContextTerminalAndAdapterOnlyState(t *testing.T) {
	state := &Context{}
	if err := state.AppendUser([]protocol.ContentPart{{Type: "input_text", Text: "question"}}, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	if state.TurnComplete() {
		t.Fatal("user message completed a turn")
	}
	if err := state.AppendNotice([]protocol.ContentPart{{Type: "input_text", Text: "recovery notice"}}, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	if state.items[1].Type != ItemMessage || state.items[1].Role != "developer" || state.TurnComplete() {
		t.Fatalf("notice did not become a non-terminal developer message: %+v", state.items[1])
	}
	if err := state.ChangeEffort("high"); err != nil {
		t.Fatal(err)
	}

	if err := state.AppendRecords([]json.RawMessage{[]byte(`{"type":"message","role":"assistant","content":[]}`)}); err != nil {
		t.Fatal(err)
	}
	if !state.TurnComplete() {
		t.Fatal("terminal assistant message did not complete the settled turn")
	}
	encoded, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"anthropic_message", "reasoning_effort", "execution_state", "additional_tools", "compaction_trigger"} {
		if strings.Contains(string(encoded), marker) {
			t.Fatalf("Responses context replayed adapter marker %q: %s", marker, encoded)
		}
	}
}

func TestItemRetainsImageAndAudioContent(t *testing.T) {
	input := []byte(`[{"type":"input_image","image_url":"data:image/png;base64,opaque","detail":"high"},{"type":"input_audio","data":"opaque-audio","format":"wav"}]`)
	var content []protocol.ContentPart
	if err := json.Unmarshal(input, &content); err != nil {
		t.Fatal(err)
	}
	item := Item{Type: ItemCustomToolOutput, CallID: "call-1", Output: content}
	encoded, err := json.Marshal(item)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{`"type":"input_image"`, `"image_url":"data:image/png;base64,opaque"`, `"type":"input_audio"`, `"format":"wav"`} {
		if !strings.Contains(string(encoded), expected) {
			t.Fatalf("Responses item lost %s: %s", expected, encoded)
		}
	}
}

func TestToolInputStreamingUsesCallIdentity(t *testing.T) {
	for _, kind := range []ItemType{ItemCustomToolCall, ItemFunctionCall} {
		t.Run(string(kind), func(t *testing.T) {
			var projector observationProjector
			added, err := projector.observations(Event{Type: EventOutputItemAdded, Item: &Item{Type: kind, ID: "provider-item", CallID: "call-id", Name: "exec"}})
			if err != nil || len(added) != 1 || added[0].GetItemStarted().GetItemId() != "call-id" {
				t.Fatalf("start: %v %v", added, err)
			}
			deltaType := EventCustomToolCallInputDelta
			if kind == ItemFunctionCall {
				deltaType = EventFunctionCallArgumentsDelta
			}
			text := "hello\nworld"
			delta, err := projector.observations(Event{Type: deltaType, ItemID: "provider-item", Delta: &text})
			if err != nil || len(delta) != 1 || delta[0].GetToolArgumentsDelta().GetItemId() != "call-id" || delta[0].GetToolArgumentsDelta().GetPartialJson() != text {
				t.Fatalf("delta: %v %v", delta, err)
			}
			item := &Item{Type: kind, ID: "provider-item", CallID: "call-id", Name: "exec", Input: text, Arguments: `{"x":1}`}
			done, err := projector.observations(Event{Type: EventOutputItemDone, Item: item})
			if err != nil || len(done) != 1 || done[0].GetToolArguments().GetItemId() != "call-id" {
				t.Fatalf("done: %v %v", done, err)
			}
		})
	}
}

type streamObservations struct {
	events  []*eventpb.Event
	batches []int
	fail    error
}

func (s *streamObservations) RecordBatch(_ context.Context, records []protocol.EvidenceRecord) error {
	s.batches = append(s.batches, len(records))
	if s.fail != nil {
		return s.fail
	}
	for _, r := range records {
		s.events = append(s.events, r.Observations...)
	}
	return nil
}

func TestReadStreamPublishesToolInputBeforeCompletion(t *testing.T) {
	stream := `data: {"type":"response.output_item.added","item":{"type":"custom_tool_call","id":"item-1","call_id":"call-1","name":"exec","input":""}}

data: {"type":"response.custom_tool_call_input.delta","item_id":"item-1","delta":"first "}

data: {"type":"response.custom_tool_call_input.delta","item_id":"item-1","delta":"second"}

data: {"type":"response.output_item.done","item":{"type":"custom_tool_call","id":"item-1","call_id":"call-1","name":"exec","input":"first second"}}

data: {"type":"response.completed","response":{"status":"completed","output":[]}}

`
	recorder := &streamObservations{}
	_, err := readStream(context.Background(), strings.NewReader(stream), recorder, protocol.ProviderHooks{})
	if err != nil {
		t.Fatal(err)
	}
	if len(recorder.events) != 4 {
		t.Fatalf("events: %v", recorder.events)
	}
	for i, want := range []string{"first ", "second"} {
		delta := recorder.events[i+1].GetToolArgumentsDelta()
		if delta.GetItemId() != "call-1" || delta.GetPartialJson() != want {
			t.Fatalf("delta: %v", delta)
		}
	}
	if got := recorder.events[3].GetToolArguments().GetArgumentsJson(); got != `{"source":"first second"}` {
		t.Fatalf("final arguments: %s", got)
	}
}

func TestReadStreamPublishesReasoningSummaryAsReasoningItem(t *testing.T) {
	stream := `data: {"type":"response.output_item.added","item":{"type":"reasoning","id":"reasoning-1","summary":[]}}

data: {"type":"response.reasoning_summary_text.delta","item_id":"reasoning-1","delta":"Weighing "}

data: {"type":"response.reasoning_summary_text.delta","item_id":"reasoning-1","delta":"the answer."}

data: {"type":"response.output_item.done","item":{"type":"reasoning","id":"reasoning-1","encrypted_content":"fixture-opaque","summary":[{"type":"summary_text","text":"Weighing the answer."}]}}

data: {"type":"response.completed","response":{"status":"completed","output":[]}}

`
	recorder := &streamObservations{}
	if _, err := readStream(context.Background(), strings.NewReader(stream), recorder, protocol.ProviderHooks{}); err != nil {
		t.Fatal(err)
	}
	if len(recorder.events) != 4 {
		t.Fatalf("events: %v", recorder.events)
	}
	if started := recorder.events[0].GetItemStarted(); started.GetItemId() != "reasoning-1" || started.GetKind() != eventpb.ItemKind_ITEM_KIND_REASONING {
		t.Fatalf("start: %v", started)
	}
	for i, want := range []string{"Weighing ", "the answer."} {
		if delta := recorder.events[i+1].GetTextDelta(); delta.GetItemId() != "reasoning-1" || delta.GetText() != want {
			t.Fatalf("delta: %v", delta)
		}
	}
	if completed := recorder.events[3].GetItemCompleted(); completed.GetItemId() != "reasoning-1" || completed.GetText() != "Weighing the answer." {
		t.Fatalf("completion: %v", completed)
	}
}

func TestBufferedResponseBatches(t *testing.T) {
	const delta = "data: {\"type\":\"response.output_text.delta\",\"item_id\":\"i\",\"delta\":\"a\"}\n\n"
	const done = "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[]}}\n\n"
	for _, tc := range []struct {
		name, input string
		want        []int
		success     bool
	}{
		{"hundred", strings.Repeat(delta, 99) + done, []int{100}, true},
		{"cap", strings.Repeat(delta, 129) + done, []int{128, 2}, true},
		{"malformed", delta + "data: {\n\n", []int{1}, false},
		{"truncated", delta + "data: {", []int{1}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := &streamObservations{}
			_, err := readStream(t.Context(), strings.NewReader(tc.input), sink, protocol.ProviderHooks{})
			if (err == nil) != tc.success || !slices.Equal(sink.batches, tc.want) {
				t.Fatalf("batches %v, err %v", sink.batches, err)
			}
		})
	}
	sink := &streamObservations{fail: errors.New("commit failed")}
	_, err := readStream(t.Context(), strings.NewReader(delta+done), sink, protocol.ProviderHooks{Progress: func() error { t.Fatal("progress before commit"); return nil }})
	if !errors.Is(err, sink.fail) || !errors.As(err, new(*protocol.ProviderEvidencePersistenceError)) || !slices.Equal(sink.batches, []int{2}) {
		t.Fatalf("batches %v, err %v", sink.batches, err)
	}
}

type checkedRefill func([]byte) (int, error)

func (f checkedRefill) Read(b []byte) (int, error) { return f(b) }

func TestResponseFlushesBeforeReadingPartialLineRemainder(t *testing.T) {
	sink := &streamObservations{}
	next := checkedRefill(func(b []byte) (int, error) {
		if !slices.Equal(sink.batches, []int{1}) {
			t.Fatalf("read before flush: %v", sink.batches)
		}
		return copy(b, "ta: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[]}}\n\n"), io.EOF
	})
	_, err := readStream(t.Context(), io.MultiReader(strings.NewReader("data: {\"type\":\"response.created\"}\n\nda"), next), sink, protocol.ProviderHooks{})
	if err != nil || !slices.Equal(sink.batches, []int{1, 1}) {
		t.Fatalf("batches %v, err %v", sink.batches, err)
	}
}

func TestConfiguredBatchLimits(t *testing.T) {
	const event = "data: {\"type\":\"response.created\"}\n\n"
	const done = "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[]}}\n\n"
	for _, tc := range []struct {
		hooks protocol.ProviderHooks
		want  []int
	}{
		{protocol.ProviderHooks{BatchEvents: 1}, []int{1, 1, 1, 1, 1}},
		{protocol.ProviderHooks{BatchEvents: 3}, []int{3, 2}},
		{protocol.ProviderHooks{ReadBufferBytes: 2 * len(event)}, []int{2, 2, 1}},
	} {
		sink := &streamObservations{}
		_, err := readStream(t.Context(), strings.NewReader(strings.Repeat(event, 4)+done), sink, tc.hooks)
		if err != nil || !slices.Equal(sink.batches, tc.want) {
			t.Fatalf("batches %v, want %v, err %v", sink.batches, tc.want, err)
		}
	}
}

func TestEnvironmentPrefixReindexesClone(t *testing.T) {
	source := &Context{}
	if err := source.AppendRecords([]json.RawMessage{json.RawMessage(`{"type":"function_call","name":"exec","call_id":"prepended","arguments":"{}"}`)}); err != nil {
		t.Fatal(err)
	}
	fork := source.Clone()
	if err := fork.AddEnvironment([]protocol.ContentPart{{Type: "input_text", Text: "environment"}}, true, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	for i, state := range []protocol.Context{source, fork} {
		call, err := state.FindCall("prepended")
		if err != nil || call.SourceRecord != i+1 {
			t.Fatalf("call=%+v err=%v", call, err)
		}
	}
}

type overlapSink struct {
	providertest.EvidenceRecorder
	started <-chan struct{}
	fail    error
}

func (s *overlapSink) RecordBatch(ctx context.Context, records []protocol.EvidenceRecord) error {
	// The first projection commits before read-ahead starts. The next
	// projection must overlap the third read, even when the write fails.
	if s.SemanticProgress == 1 {
		select {
		case <-s.started:
		case <-time.After(5 * time.Second):
			return errors.New("no overlapping read")
		case <-ctx.Done():
			return ctx.Err()
		}
		if s.fail != nil {
			return s.fail
		}
	}
	return s.EvidenceRecorder.RecordBatch(ctx, records)
}

func TestOverlappingReadWhilePersistingEvidence(t *testing.T) {
	const delta = "data: {\"type\":\"response.output_text.delta\",\"item_id\":\"i\",\"delta\":\"a\"}\n\n"
	const done = "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[]}}\n\n"
	failure := errors.New("store rejected batch")
	for _, tc := range []struct {
		name     string
		block    bool
		fail     error
		batches  []int
		progress int
	}{
		{"success", false, nil, []int{1, 1, 1, 1, 1}, 4},
		{"failed write", false, failure, []int{1, 1}, 1},
		{"failed write with blocked read", true, failure, []int{1, 1}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			started := make(chan struct{})
			sink := &overlapSink{started: started, fail: tc.fail}
			progress := 0
			stopped := make(chan struct{})
			client := &http.Client{Transport: httptransport.RoundTripperFunc(func(r *http.Request) (*http.Response, error) {
				second := checkedRefill(func(p []byte) (int, error) {
					if progress != 1 {
						t.Error("read ahead before first projection committed")
					}
					return copy(p, delta), io.EOF
				})
				third := checkedRefill(func(p []byte) (int, error) {
					defer close(stopped)
					close(started)
					if tc.block {
						<-r.Context().Done()
						return 0, r.Context().Err()
					}
					return copy(p, delta), io.EOF
				})
				body := io.MultiReader(strings.NewReader(delta), second, third, strings.NewReader(done), checkedRefill(func([]byte) (int, error) {
					t.Error("read past terminal")
					return 0, io.EOF
				}))
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(body)}, nil
			})}
			before := terminalMetrics(t)
			_, err := Sample(t.Context(), client, "https://fixture.invalid", "", []byte("{}"), DialectLite, sink, nil, false, protocol.ProviderHooks{Progress: func() error {
				progress++
				return nil
			}})
			select {
			case <-stopped:
			default:
				t.Fatal("returned with a pending read")
			}
			var wantTerminal uint64 = 1
			if tc.fail != nil {
				wantTerminal = 0
				if !errors.As(err, new(*protocol.ProviderEvidencePersistenceError)) {
					t.Fatalf("expected persistence failure, got %v", err)
				}
			}
			after := terminalMetrics(t)
			if !errors.Is(err, tc.fail) || !slices.Equal(sink.Batches, tc.batches) || len(sink.Payloads) != len(tc.batches) || progress != tc.progress || sink.SemanticProgress != tc.progress || after.readCount-before.readCount != wantTerminal || after.readSum-before.readSum != int64(wantTerminal) {
				t.Fatalf("error %v batches %v progress %d durable %d evidence %v terminal before %+v after %+v", err, sink.Batches, progress, sink.SemanticProgress, sink.Payloads, before, after)
			}
		})
	}
}
