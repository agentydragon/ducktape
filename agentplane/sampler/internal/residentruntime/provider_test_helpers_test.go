package residentruntime

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codestore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/google/uuid"
)

type recordedProviderRequest struct {
	Number int32
	Body   []byte
	Header http.Header
}

type mockProviderServer struct {
	URL      string
	Requests chan recordedProviderRequest
	calls    atomic.Int32
}

func newMockProviderServer(t testing.TB, requestBuffer int, handle func(http.ResponseWriter, *http.Request, recordedProviderRequest)) *mockProviderServer {
	t.Helper()
	provider := &mockProviderServer{Requests: make(chan recordedProviderRequest, requestBuffer)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read provider request: %v", err)
			return
		}
		request := recordedProviderRequest{
			Number: provider.calls.Add(1),
			Body:   body,
			Header: r.Header.Clone(),
		}
		select {
		case provider.Requests <- request:
		default:
			t.Errorf("unexpected extra provider request %d (request buffer capacity %d)", request.Number, cap(provider.Requests))
		}
		handle(w, r, request)
	}))
	provider.URL = server.URL
	t.Cleanup(server.Close)
	return provider
}

func (p *mockProviderServer) RequestCount() int32 { return p.calls.Load() }

func receiveRecordedProviderRequestWithin(t testing.TB, provider *mockProviderServer, timeout time.Duration) recordedProviderRequest {
	t.Helper()
	return channeltest.ReceiveWithin(t, timeout, provider.Requests, "runtime did not dispatch the provider request")
}

func decodeProviderRequest[T any](t testing.TB, request recordedProviderRequest) T {
	t.Helper()
	var decoded T
	if err := json.Unmarshal(request.Body, &decoded); err != nil {
		t.Fatalf("decode provider request: %v", err)
	}
	return decoded
}

// turnFixture runs one Session against a scripted provider with the Code Mode pool.
type turnFixture struct {
	store    *sessionstore.Store
	session  *sessionstore.Session
	provider *mockProviderServer
	runtime  *Runtime
}

// startTurnFixture answers provider request number n with respond, which returns early once ctx ends.
func startTurnFixture(t *testing.T, store *sessionstore.Store, session *sessionstore.Session, configure func(*samplersettings.Settings),
	respond func(ctx context.Context, w http.ResponseWriter, number int32) error,
) *turnFixture {
	t.Helper()
	f := &turnFixture{store: store, session: session}
	f.provider = newMockProviderServer(t, 8, func(w http.ResponseWriter, r *http.Request, request recordedProviderRequest) {
		if err := respond(r.Context(), w, request.Number); err != nil {
			t.Errorf("write provider response %d: %v", request.Number, err)
		}
	})
	settings := providerSamplingSettings(f.provider.URL, 1)
	testsupport.WithCodeModePoolLimits(settings.Settings)
	configure(&settings)
	f.runtime = NewPool(store, settings, nil)
	cancel, done := startRuntimeForTest(t, f.runtime)
	t.Cleanup(func() { cancel(); waitRuntimeDone(t, done) })
	return f
}

// admit records a command for the Session as the Session Dispatcher would.
func (f *turnFixture) admit(t *testing.T, command *commandpb.Command) {
	t.Helper()
	if _, err := f.store.Admit(t.Context(), f.session.ID, command, peertls.SessionsURI, nil); err != nil {
		t.Fatal(err)
	}
}

// next returns the next provider request the runtime sends.
func (f *turnFixture) next(t *testing.T) recordedProviderRequest {
	t.Helper()
	return receiveRecordedProviderRequestWithin(t, f.provider, 10*time.Second)
}

// finishCell supplies a worker result without starting JavaScript. These tests
// exercise how provider requests consume tool results, not JavaScript execution.
func (f *turnFixture) finishCell(t *testing.T, text string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	defer func() {
		if t.Failed() {
			integrationDatabase.DumpWaitSnapshot(t, "pool-cell-fixture")
		}
	}()
	worker := codestore.New(f.store.DB())
	incarnation := uuid.New()
	var cell *codestore.Cell
	eventually.Within(t, 3*time.Second, func() (bool, string) {
		var err error
		cell, err = worker.Claim(ctx, incarnation, 1, 1, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return cell != nil, "runtime did not schedule a Code Mode cell"
	})
	output := &codemodepb.Output{Content: &codemodepb.Output_Text{Text: text}}
	limit := f.runtime.settings.GetCodeModeCellLimits().GetUnreadOutputBytes()
	if _, err := worker.Append(ctx, cell, []*codemodepb.CellEvent{
		{Payload: &codemodepb.CellEvent_Output{Output: output}},
	}, limit); err != nil {
		t.Fatal(err)
	}
	if err := worker.Finish(ctx, cell, &codemodepb.Finished{Status: codemodepb.Finished_STATUS_SUCCEEDED}, limit); err != nil {
		t.Fatal(err)
	}
}

// events returns the Session's retained events.
func (f *turnFixture) events(t *testing.T) []*eventpb.Event {
	t.Helper()
	entries, err := f.store.Events(t.Context(), f.session.ID, 0, 1024)
	if err != nil {
		t.Fatal(err)
	}
	events := make([]*eventpb.Event, 0, len(entries))
	for _, entry := range entries {
		events = append(events, entry.GetEvent())
	}
	return events
}
