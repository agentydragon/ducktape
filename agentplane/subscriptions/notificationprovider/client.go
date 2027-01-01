// Package notificationprovider implements the provider side of the Session
// Dispatcher subscription protocol. Providers own authorization and durable progress.
package notificationprovider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	pb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"google.golang.org/grpc"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// Client shares the Dispatcher connection across provider watches and deliveries.
type Client struct {
	Dispatcher pb.SessionDispatcherServiceClient
}

// ErrDenied rejects a pending subscription without exposing the underlying
// error to the subscriber. Other failures defer the decision.
var ErrDenied = errors.New("source unavailable or unauthorized")

// Prepare authorizes a watch and returns the idempotent work to run after
// confirmed acceptance. For an already accepted watch it may refresh local
// state immediately and return nil, nil. Never start pending work in Prepare.
type Prepare func(ctx context.Context, provider string, watch *pb.ProviderSubscription) (Follow, error)

// Follow starts or restores local processing for an accepted subscription.
type Follow func(context.Context) error

// Work on independent subscriptions may overlap. Calls for the same subscription
// are serialized, including across reconnects.
const maxReconciles = 4

// Run maintains the provider's current assignments from a fresh snapshot
// on every connection.
func (c Client) Run(ctx context.Context, provider string, timeout time.Duration, prepare Prepare) error {
	m, err := newWatchMetrics(provider)
	if err != nil {
		return err
	}
	m.ready.Record(ctx, 0, m.labels)
	return streaming.FollowSnapshots(ctx, func(stream context.Context) (bool, error) {
		return c.watch(stream, provider, timeout, prepare, m)
	}, func(err error) {
		if err == nil {
			return // The Dispatcher ended the lease with reconnect_required.
		}
		m.disconnects.Add(ctx, 1, m.labels)
		// CLEANUP(added 2026-12-31): Treat bare EOF as a failed watch once every
		// staging Dispatcher replica and supported rollback image sends reconnect_required
		// on a planned WatchProviderSubscriptions end.
		if !errors.Is(err, io.EOF) {
			slog.WarnContext(ctx, "provider watch disconnected", "provider", provider, "error", err)
		}
	})
}

// watch follows one stream. caughtUp reports whether it delivered a complete snapshot.
func (c Client) watch(ctx context.Context, provider string, timeout time.Duration, prepare Prepare, m *watchMetrics) (caughtUp bool, err error) {
	var workers sync.WaitGroup
	defer workers.Wait()
	// A cancelled worker can take time to drain. The snapshot is no longer
	// current as soon as the stream ends, even while that work is outstanding.
	defer func() {
		end := context.WithoutCancel(ctx)
		m.ready.Record(end, 0, m.labels)
		if caughtUp {
			slog.InfoContext(end, "provider watch ended", "provider", provider)
		}
	}()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := c.Dispatcher.WatchProviderSubscriptions(ctx, &pb.WatchProviderSubscriptionsRequest{Provider: provider})
	if err != nil {
		return false, err
	}
	frames := make(chan *pb.WatchProviderSubscriptionsResponse)
	failed := make(chan error, 1)
	go func() {
		for {
			frame, err := stream.Recv()
			if err != nil {
				failed <- err
				return
			}
			select {
			case frames <- frame:
			case <-ctx.Done():
				return
			}
		}
	}()
	deferred := make(map[string]bool)
	active := make(map[string]*pb.ProviderSubscription)
	// Refresh the provider's short local leases and retry transient failures
	// without requesting a fresh snapshot from Dispatcher.
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	// A slow database or status RPC must not stop receipt of the rest of the
	// snapshot, removals, or the end of a Dispatcher lease. Only this goroutine
	// owns scheduling state. Queue IDs once and read their latest value at launch.
	type result struct {
		watch *pb.ProviderSubscription
		err   error
	}
	completed := make(chan result, maxReconciles)
	running := make(map[string]context.CancelFunc)
	queued := make(map[string]bool)
	var queue []string
	enqueue := func(id string) {
		if !queued[id] && running[id] == nil {
			queued[id] = true
			queue = append(queue, id)
		}
	}
	remove := func(id string) {
		delete(active, id)
		delete(deferred, id)
		if stop := running[id]; stop != nil {
			stop()
		}
	}
	for {
		for len(queue) > 0 && len(running) < maxReconciles && ctx.Err() == nil {
			id := queue[0]
			queue = queue[1:]
			delete(queued, id)
			w := active[id]
			if w == nil || !w.GetExpiresAt().AsTime().After(time.Now()) {
				remove(id)
				continue
			}
			if deferred[id] {
				m.retries.Add(ctx, 1, m.labels)
				delete(deferred, id)
			}
			call, end := context.WithTimeout(ctx, timeout)
			running[id] = end
			workers.Go(func() {
				defer end()
				completed <- result{w, c.Reconcile(call, provider, w, prepare)}
			})
		}
		select {
		case <-ctx.Done():
			return caughtUp, ctx.Err()
		case err := <-failed:
			return caughtUp, err
		case r := <-completed:
			id := r.watch.SubscriptionId
			delete(running, id)
			if current := active[id]; current == nil {
				continue
			} else if current != r.watch {
				// An upsert arrived during the previous call.
				enqueue(id)
			} else if r.err != nil && ctx.Err() == nil {
				deferred[id] = true
				slog.WarnContext(ctx, "provider watch deferred", "provider", provider, "subscription", id, "error_type", fmt.Sprintf("%T", r.err), "grpc_code", status.Code(r.err))
			}
		case f := <-frames:
			if f.GetReconnectRequired() != nil {
				return caughtUp, nil
			}
			if w := f.GetUpsert(); w != nil {
				active[w.SubscriptionId] = w
				enqueue(w.SubscriptionId)
			} else if id := f.GetRemovedId(); id != "" {
				remove(id)
			} else if f.GetCaughtUp() != nil {
				if !caughtUp {
					caughtUp = true
					slog.InfoContext(ctx, "provider watch ready", "provider", provider)
				}
				m.sample(ctx, active, time.Now())
			}
		case now := <-tick.C:
			for id, w := range active {
				if !w.GetExpiresAt().AsTime().After(now) {
					remove(id)
				} else {
					enqueue(id)
				}
			}
			if caughtUp {
				m.sample(ctx, active, now)
			}
		}
	}
}

// Reconcile authorizes and follows one assignment, waiting for a receipt before starting new work.
func (c Client) Reconcile(ctx context.Context, provider string, watch *pb.ProviderSubscription, prepare Prepare) error {
	follow, err := prepare(ctx, provider, watch)
	if !watch.GetAccepted() {
		request := &pb.DecideProviderSubscriptionRequest{SubscriptionId: watch.GetSubscriptionId()}
		switch {
		case errors.Is(err, ErrDenied):
			request.Accepted = proto.Bool(false)
			request.Detail = provider + " " + ErrDenied.Error()
		case err != nil:
			return err
		case follow == nil:
			return errors.New("pending subscription has no follow operation")
		default:
			request.Accepted = proto.Bool(true)
		}
		receipt, err := c.Dispatcher.DecideProviderSubscription(ctx, request)
		if err != nil || !receipt.GetAccepted() || !request.GetAccepted() {
			return err
		}
	}
	if err != nil || follow == nil {
		return err
	}
	return follow(ctx)
}

// Deliver publishes an observation to matching subscriptions. It verifies the
// complete receipt before returning any outcomes. Retry with the same provider,
// event key and payload if the RPC or receipt validation fails.
func (c Client) Deliver(ctx context.Context, request *pb.DeliverProviderObservationRequest, opts ...grpc.CallOption) ([]*pb.ProviderDelivery, error) {
	receipt, err := c.Dispatcher.DeliverProviderObservation(ctx, request, opts...)
	if err != nil {
		return nil, err
	}
	deliveries := receipt.GetDeliveries()
	if len(deliveries) != len(request.SubscriptionIds) {
		return nil, errors.New("missing provider delivery receipt")
	}
	for i, d := range deliveries {
		if d == nil || d.GetSubscriptionId() != request.SubscriptionIds[i] {
			return nil, errors.New("provider delivery receipt mismatch")
		}
		if d.Cursor < 0 || (d.Outcome == pb.ProviderDelivery_OUTCOME_DELIVERED) != (d.Cursor > 0) {
			return nil, errors.New("invalid provider delivery cursor")
		}
	}
	return deliveries, nil
}

// Settled reports whether the provider can checkpoint this match. A terminal
// exclusion needs no retry. Pending, missing and unknown outcomes must wait.
func Settled(d *pb.ProviderDelivery) bool {
	switch d.GetOutcome() {
	case pb.ProviderDelivery_OUTCOME_DELIVERED, pb.ProviderDelivery_OUTCOME_BEFORE_DECISION,
		pb.ProviderDelivery_OUTCOME_REJECTED, pb.ProviderDelivery_OUTCOME_CANCELLED,
		pb.ProviderDelivery_OUTCOME_EXPIRED:
		return true
	default:
		return false
	}
}
