package proxy

import (
	"context"
	"net/http"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
)

func (p *Proxy) registerPolicyMetrics() (metric.Registration, error) {
	meter := otel.Meter("agentplane/egress")
	age, err := meter.Float64ObservableGauge("agentplane_egress_policy_age_seconds",
		metric.WithDescription("Seconds since policy watches became unhealthy, zero while healthy"))
	if err != nil {
		return nil, err
	}
	disconnects, err := meter.Int64ObservableCounter("agentplane_egress_stale_policy_disconnects_total",
		metric.WithDescription("Active requests and tunnels aborted at the stale policy cutoff"))
	if err != nil {
		return nil, err
	}
	return meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		var seconds float64
		if since := p.options.Policy.Health.StaleSince(); !since.IsZero() {
			seconds = time.Since(since).Seconds()
		}
		o.ObserveFloat64(age, seconds)
		o.ObserveInt64(disconnects, p.staleDisconnects.Load())
		return nil
	}, age, disconnects)
}

type policyChanges struct {
	rules, credentials, secrets <-chan struct{}
}

func (p *Proxy) policyChanges() policyChanges {
	index := p.options.Policy
	return policyChanges{index.Rules.Changed(), index.CredentialsChanged(), index.SecretsChanged()}
}

func (c policyChanges) pending() bool {
	select {
	case <-c.rules:
	case <-c.credentials:
	case <-c.secrets:
	default:
		return false
	}
	return true
}

// track checks authorization after the admission commit and before any forwarding. Each check
// subscribes before reading policy. If a policy update races the read, retry against the new view.
// A change after the last read still wakes the active check, even before its goroutine starts.
func (p *Proxy) track(ctx context.Context, authorized func(known bool) bool, abort func()) (context.Context, func(), bool) {
	active, stop, reason := p.trackWithReason(ctx, authorized, abort)
	return active, stop, reason == ""
}

// trackWithReason classifies only the initial failure; the external refusal stays unchanged.
func (p *Proxy) trackWithReason(ctx context.Context, authorized func(known bool) bool, abort func()) (context.Context, func(), string) {
	check := func(ctx context.Context, known bool) (policyChanges, bool) {
		for ctx.Err() == nil {
			changes := p.policyChanges()
			allowed := authorized(known)
			if !changes.pending() {
				return changes, allowed
			}
		}
		return policyChanges{}, false
	}
	changes, allowed := check(ctx, false)
	if ctx.Err() == context.DeadlineExceeded {
		return nil, nil, "request_deadline"
	}
	if ctx.Err() != nil {
		return nil, nil, "request_canceled"
	}
	if !p.options.Policy.Health.Available() {
		return nil, nil, "policy_unavailable"
	}
	if !allowed {
		return nil, nil, "identity_unknown"
	}
	active, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func(changes policyChanges) {
		defer close(done)
		health := p.options.Policy.Health
		revoke := func(stale bool) {
			if active.Err() == nil {
				if stale {
					p.staleDisconnects.Add(1)
				}
				cancel()
				abort()
			}
		}
		for {
			// Subscribe before reading. A recovery racing the timer must recheck
			// the current outage before aborting a flow.
			changed := health.Changed()
			since := health.StaleSince()
			var cutoff <-chan time.Time
			if !since.IsZero() {
				remaining := p.options.StalePolicyCutoff - time.Since(since)
				if remaining <= 0 {
					revoke(true)
					return
				}
				cutoff = time.After(remaining)
			}
			select {
			case <-active.Done():
				return
			case <-changed:
				continue
			case <-cutoff:
				continue
			case <-changes.rules:
			case <-changes.credentials:
			case <-changes.secrets:
			}
			next, allowed := check(active, true)
			if !allowed {
				revoke(false)
				return
			}
			changes = next
		}
	}(changes)
	return active, func() {
		cancel()
		// The response writer and client connection can only be interrupted while this
		// handler owns them. Join before returning them to net/http.
		<-done
	}, ""
}

func abortRequest(w http.ResponseWriter, req *http.Request, client *connection) func() {
	if req.ProtoMajor < 2 {
		return client.abort
	}
	// On net/http's HTTP/2 server these interrupt only this stream, even if its
	// request body is blocked on input or its response is blocked on flow control.
	controller := http.NewResponseController(w)
	return func() {
		past := time.Unix(0, 0)
		_ = controller.SetWriteDeadline(past)
		_ = controller.SetReadDeadline(past)
	}
}
