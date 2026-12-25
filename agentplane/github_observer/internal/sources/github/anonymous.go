package github

import (
	"context"
	"net/http"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/client"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// AnonymousBudget reserves (0,0) for the shared egress IP. App IDs are positive.
// GitHub allows 60 unauthenticated REST calls/hour; allow short bursts.
type AnonymousBudget struct {
	state  *state.State
	events metric.Int64Counter
}

func NewAnonymousBudget(shared *state.State, meter metric.Meter) (*AnonymousBudget, error) {
	events, err := meter.Int64Counter("agentplane_github_observer_anonymous_budget_events")
	if err != nil {
		return nil, err
	}
	return &AnonymousBudget{state: shared, events: events}, nil
}

func (b *AnonymousBudget) count(ctx context.Context, event string) {
	b.events.Add(ctx, 1, metric.WithAttributes(attribute.String("event", event)))
}

func (b *AnonymousBudget) Take(ctx context.Context) error {
	decision, err := b.state.TakeAPIRequest(ctx, 0, 0, time.Minute, 5, false)
	if decision == "" {
		b.count(ctx, "error")
	} else {
		b.count(ctx, string(decision))
	}
	return err
}

func (b *AnonymousBudget) Observe(ctx context.Context, response *http.Response) error {
	until := client.BackoffUntil(response, time.Now())
	if until.IsZero() {
		return nil
	}
	b.count(ctx, "exhausted")
	return b.state.BlockAPIRequests(ctx, 0, 0, until)
}
