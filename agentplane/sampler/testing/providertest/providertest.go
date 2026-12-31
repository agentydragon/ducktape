// Package providertest holds the streaming-server, evidence and content-store fakes that the
// provider packages' tests share.
package providertest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/content"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerio"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

// SSEStream writes server-sent events to one response and flushes after each, so the client
// receives them as they are sent.
type SSEStream struct {
	w     io.Writer
	flush func()
}

// Data sends one event carrying payload.
func (s SSEStream) Data(payload string) { s.send("data: " + payload) }

// Comment sends a comment line, which SSE clients ignore.
func (s SSEStream) Comment(text string) { s.send(": " + text) }

func (s SSEStream) send(line string) {
	_, _ = io.WriteString(s.w, line+"\n\n")
	if s.flush != nil {
		s.flush()
	}
}

// SSEServer starts a server that answers every request with an event stream written by handle,
// and closes it when the test ends.
func SSEServer(t testing.TB, handle func(stream SSEStream, r *http.Request)) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		handle(SSEStream{w: w, flush: w.(http.Flusher).Flush}, r)
	}))
	t.Cleanup(server.Close)
	return server
}

// SSEClient streams a scripted response without sockets, so tests can use a virtual clock. Closing the
// response or canceling the request unblocks the script if it was writing an event.
func SSEClient(handle func(SSEStream, *http.Request)) *http.Client {
	return &http.Client{Transport: sseTransport(handle)}
}

type sseTransport func(SSEStream, *http.Request)

func (handle sseTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	reader, writer := io.Pipe()
	stop := context.AfterFunc(request.Context(), func() {
		_ = writer.CloseWithError(request.Context().Err())
	})
	go func() {
		defer stop()
		// Cancellation can also end the script before AfterFunc runs. Report that as a read error,
		// the way the HTTP transport does, rather than as EOF from a normally completed stream.
		defer func() { _ = writer.CloseWithError(request.Context().Err()) }()
		if request.Body != nil {
			defer request.Body.Close()
		}
		handle(SSEStream{w: writer}, request)
	}()
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       reader,
	}, nil
}

// IdleBudget starts a semantic-idle budget for one provider call and counts the semantic progress
// recorded under it. The budget stops when the test ends.
func IdleBudget(t testing.TB, idle time.Duration) (context.Context, protocol.ProviderHooks, *atomic.Int32) {
	t.Helper()
	progress := new(atomic.Int32)
	ctx, hooks, stop := providerio.WithProviderIdleTimeout(t.Context(), idle)
	resetIdleDeadline := hooks.Progress
	hooks.Progress = func() error {
		if err := resetIdleDeadline(); err != nil {
			return err
		}
		progress.Add(1)
		return nil
	}
	t.Cleanup(stop)
	return ctx, hooks, progress
}

// EvidenceRecorder keeps the evidence one provider call records.
type EvidenceRecorder struct {
	Batches          []int
	HeadRecorded     bool
	SemanticProgress int
	Payloads         []protocol.ProviderEvidence
	// Fail, when set, rejects evidence before it is kept, as a durable store that cannot write would.
	Fail func(protocol.ProviderEvidence) error
}

func (r *EvidenceRecorder) RecordBatch(_ context.Context, records []protocol.EvidenceRecord) error {
	r.Batches = append(r.Batches, len(records))
	for _, record := range records {
		evidence := record.Payload
		r.Payloads = append(r.Payloads, evidence)
		if r.Fail != nil {
			if err := r.Fail(evidence); err != nil {
				return err
			}
		}
		if record.SemanticProgress {
			r.SemanticProgress++
		}
		switch evidence.(type) {
		case protocol.HTTPResponseHead:
			r.HeadRecorded = true
		}
	}
	return nil
}

// MemoryContent verifies reads like the database store and returns copies.
type MemoryContent map[content.ContentID]content.StoredContent

func (m MemoryContent) PutContent(kind content.ContentKind, payload json.RawMessage) (content.ContentID, error) {
	stored, err := content.CanonicalContent(kind, payload)
	if err != nil {
		return "", err
	}
	if previous, ok := m[stored.ID]; ok && !bytes.Equal(previous.Payload, stored.Payload) {
		return "", fmt.Errorf("content ID collision: %s", stored.ID)
	}
	m[stored.ID] = stored
	return stored.ID, nil
}

func (m MemoryContent) GetContent(id content.ContentID) (content.StoredContent, error) {
	stored, ok := m[id]
	if !ok {
		return content.StoredContent{}, fmt.Errorf("missing content %s", id)
	}
	if stored.ID != id {
		return content.StoredContent{}, fmt.Errorf("requested content %s, got %s", id, stored.ID)
	}
	if err := content.VerifyContent(stored); err != nil {
		return content.StoredContent{}, err
	}
	stored.Payload = bytes.Clone(stored.Payload)
	return stored, nil
}
