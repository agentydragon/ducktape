package responses

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/providertest"
	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestSocketFeedsProviderEventMetrics(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Errorf("accept WebSocket: %v", err)
			return
		}
		defer conn.CloseNow()
		if _, _, err := conn.Read(t.Context()); err != nil {
			t.Errorf("read frame: %v", err)
			return
		}
		for _, event := range []string{
			`{"type":"response.created"}`,
			`{"type":"response.completed","response":{"id":"resp_fixture","status":"completed","output":[]}}`,
		} {
			if err := conn.Write(t.Context(), websocket.MessageText, []byte(event)); err != nil {
				t.Errorf("write event: %v", err)
				return
			}
		}
		_, _, _ = conn.Read(t.Context())
	}))
	defer server.Close()
	socket, err := DialSocket(t.Context(), server.Client(), server.URL, "", nil, 16)
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	before, eventsBefore := terminalMetrics(t), providerEvents(t)
	if _, err := socket.Sample(t.Context(), []byte("{}"), DialectStandard, &providertest.EvidenceRecorder{}, protocol.ProviderHooks{}); err != nil {
		t.Fatal(err)
	}
	after, eventsAfter := terminalMetrics(t), providerEvents(t)
	// The terminal event is one socket message: one wire read.
	if after.readCount-before.readCount != 1 || after.readSum-before.readSum != 1 || after.timeCount-before.timeCount != 1 {
		t.Fatalf("terminal metrics before %+v, after %+v", before, after)
	}
	for _, stage := range []string{"received", "parsed", "persisted"} {
		if got := eventsAfter[stage] - eventsBefore[stage]; got != 2 {
			t.Errorf("%s events = %d, want 2", stage, got)
		}
	}
	pending := metrics.Collect(t, terminalMetricsReader)["sampler_pending_provider_events"].Data.(metricdata.Gauge[int64])
	if n := pending.DataPoints[0].Value; n != 0 {
		t.Fatalf("pending events after the call = %d", n)
	}
}

// providerEvents is sampler_provider_events_total by stage.
func providerEvents(t *testing.T) map[string]int64 {
	t.Helper()
	totals := map[string]int64{}
	sum, ok := metrics.Collect(t, terminalMetricsReader)["sampler_provider_events_total"]
	if !ok {
		return totals
	}
	for _, point := range sum.Data.(metricdata.Sum[int64]).DataPoints {
		stage, _ := point.Attributes.Value("stage")
		totals[stage.AsString()] = point.Value
	}
	return totals
}

func TestSocketInterruptsACancelledCall(t *testing.T) {
	const created = `{"type":"response.created","response":{"id":"resp_interrupted","status":"in_progress"}}`
	const accepted = `{"type":"response.interrupt.accepted","response_id":"resp_interrupted"}`
	const incomplete = `{"type":"response.incomplete","response":{"id":"resp_interrupted","status":"incomplete","incomplete_details":{"reason":"interrupted"}}}`
	for _, tc := range []struct {
		name string
		// answer is what the provider sends after the interrupt.
		answer []string
		kept   bool
	}{
		{"acknowledged before the response ends", []string{accepted, incomplete}, true},
		{"acknowledged after the response ends", []string{incomplete, accepted}, true},
		{"never acknowledged", []string{incomplete}, false},
		{"refused", []string{`{"type":"response.interrupt.failed","response_id":"resp_interrupted"}`, incomplete}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			started := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Errorf("accept WebSocket: %v", err)
					return
				}
				defer conn.CloseNow()
				write := func(events ...string) bool {
					for _, event := range events {
						if err := conn.Write(t.Context(), websocket.MessageText, []byte(event)); err != nil {
							return false
						}
					}
					return true
				}
				if _, _, err := conn.Read(t.Context()); err != nil || !write(created) {
					return
				}
				close(started)
				_, data, err := conn.Read(t.Context())
				if err != nil {
					return
				}
				var interrupt map[string]string
				if err := json.Unmarshal(data, &interrupt); err != nil || interrupt["type"] != "response.interrupt" ||
					interrupt["response_id"] != "resp_interrupted" || interrupt["mode"] != "discard_partial_items" {
					t.Errorf("interrupt frame %s", data)
					return
				}
				if !write(tc.answer...) {
					return
				}
				// The next call on a kept socket.
				if _, _, err := conn.Read(t.Context()); err != nil {
					return
				}
				write(`{"type":"response.completed","response":{"id":"resp_next","status":"completed","output":[]}}`)
				_, _, _ = conn.Read(t.Context())
			}))
			defer server.Close()
			socket, err := DialSocket(t.Context(), server.Client(), server.URL, "", nil, 16)
			if err != nil {
				t.Fatal(err)
			}
			defer socket.Close()
			ctx, cancel := context.WithCancel(t.Context())
			go func() {
				<-started
				cancel()
			}()
			if _, err := socket.Sample(ctx, []byte("{}"), DialectStandard, &providertest.EvidenceRecorder{}, protocol.ProviderHooks{}); !errors.Is(err, context.Canceled) {
				t.Fatalf("cancelled call error = %v", err)
			}
			if socket.Usable() != tc.kept {
				t.Fatalf("socket usable = %t, want %t", socket.Usable(), tc.kept)
			}
			if !tc.kept {
				return
			}
			response, err := socket.Sample(t.Context(), []byte("{}"), DialectStandard, &providertest.EvidenceRecorder{}, protocol.ProviderHooks{})
			if err != nil {
				t.Fatal(err)
			}
			if id := response.Terminal.ID(); id != "resp_next" {
				t.Fatalf("next call answered by %q", id)
			}
		})
	}
}

func TestSocketAnswersPingsBetweenCalls(t *testing.T) {
	const completed = `{"type":"response.completed","response":{"id":"resp_fixture","status":"completed","output":[]}}`
	pinged := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Errorf("accept WebSocket: %v", err)
			return
		}
		defer conn.CloseNow()
		// A pong reaches Ping only through a pending Read, so the server reads throughout too.
		frames := make(chan struct{}, 2)
		go func() {
			defer close(frames)
			for {
				if _, _, err := conn.Read(t.Context()); err != nil {
					return
				}
				frames <- struct{}{}
			}
		}()
		answer := func() bool {
			if _, open := <-frames; !open {
				return false
			}
			return conn.Write(t.Context(), websocket.MessageText, []byte(completed)) == nil
		}
		if !answer() {
			return
		}
		// Between calls, as LiteLLM's server pings an open socket every 20 seconds.
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		pinged <- conn.Ping(ctx)
		if !answer() {
			return
		}
		for range frames {
		}
	}))
	defer server.Close()
	socket, err := DialSocket(t.Context(), server.Client(), server.URL, "", nil, 16)
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	sample := func() error {
		_, err := socket.Sample(t.Context(), []byte("{}"), DialectStandard, &providertest.EvidenceRecorder{}, protocol.ProviderHooks{})
		return err
	}
	if err := sample(); err != nil {
		t.Fatal(err)
	}
	if err := <-pinged; err != nil {
		t.Fatalf("ping between calls: %v", err)
	}
	if err := sample(); err != nil {
		t.Fatalf("call after the ping: %v", err)
	}
}
