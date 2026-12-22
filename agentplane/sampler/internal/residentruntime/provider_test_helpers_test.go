package residentruntime

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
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
