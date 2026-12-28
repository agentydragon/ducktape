package github

import (
	"net/http"
	"testing"
	"time"

	fixture "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/testing"
	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
)

func TestAnonymousBackoffAcrossReplicas(t *testing.T) {
	h := newHarness(t)
	meters, _ := metrics.New(t)
	replica := func() *AnonymousBudget {
		b, err := NewAnonymousBudget(h.provider.state, meters.Meter("test"))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	first, second := replica(), replica()
	ctx := t.Context()
	if err := first.Take(ctx); err != nil {
		t.Fatal(err)
	}
	response := &http.Response{StatusCode: 200, Header: http.Header{}}
	response.Header.Set("X-RateLimit-Remaining", "0")
	if err := first.Observe(ctx, response); err != nil {
		t.Fatal(err)
	}
	if err := second.Take(ctx); err == nil {
		t.Fatal("ignored shared backoff")
	}
	if _, err := h.provider.state.TakeAPIRequest(ctx, fixture.AppID, 0, time.Minute, 1, false); err != nil {
		t.Fatalf("blocked app: %v", err)
	}
}
