package proxy

import (
	"context"
	"net/http"
	"time"
)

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
		for {
			select {
			case <-active.Done():
				return
			case <-changes.rules:
			case <-changes.credentials:
			case <-changes.secrets:
			}
			next, allowed := check(active, true)
			if !allowed {
				if active.Err() == nil {
					cancel()
					abort()
				}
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
