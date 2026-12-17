// Package notificationprovider implements the provider side of the Session
// Dispatcher subscription protocol. Providers own authorization and durable progress.
package notificationprovider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	pb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

// Client shares the Dispatcher connection across provider watches and deliveries.
type Client struct {
	Dispatcher pb.SessionDispatcherClient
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

// Run maintains the provider's current assignments from a fresh snapshot
// on every connection.
func (c Client) Run(ctx context.Context, provider string, timeout time.Duration, prepare Prepare) error {
	m, err := newWatchMetrics(provider)
	if err != nil {
		return err
	}
	m.ready.Record(ctx, 0, m.labels)
	for ctx.Err() == nil {
		err := c.watch(ctx, provider, timeout, prepare, m)
		m.ready.Record(context.WithoutCancel(ctx), 0, m.labels)
		if ctx.Err() == nil {
			m.disconnects.Add(ctx, 1, m.labels)
		}
		if err != nil && !errors.Is(err, io.EOF) && ctx.Err() == nil {
			slog.WarnContext(ctx, "provider watch disconnected", "provider", provider, "error_type", fmt.Sprintf("%T", err))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return ctx.Err()
}

func (c Client) watch(ctx context.Context, provider string, timeout time.Duration, prepare Prepare, m *watchMetrics) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := c.Dispatcher.WatchProviderSubscriptions(ctx, &pb.WatchProviderSubscriptionsRequest{Provider: provider})
	if err != nil {
		return err
	}
	frames := make(chan *pb.ProviderSubscriptionChange)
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
	caughtUp := false
	deferred := make(map[string]bool)
	active := make(map[string]*pb.ProviderSubscription)
	// Refresh the provider's short local leases and retry transient failures
	// without requesting a fresh snapshot from Dispatcher.
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	refresh := func(w *pb.ProviderSubscription) {
		if !w.GetExpiresAt().AsTime().After(time.Now()) {
			delete(active, w.SubscriptionId)
			delete(deferred, w.SubscriptionId)
			return
		}
		if deferred[w.SubscriptionId] {
			m.retries.Add(ctx, 1, m.labels)
			delete(deferred, w.SubscriptionId)
		}
		call, end := context.WithTimeout(ctx, timeout)
		defer end()
		if err := c.Reconcile(call, provider, w, prepare); err != nil && ctx.Err() == nil {
			deferred[w.SubscriptionId] = true
			slog.WarnContext(ctx, "provider watch deferred", "provider", provider, "subscription", w.SubscriptionId, "error_type", fmt.Sprintf("%T", err))
		}
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-failed:
			return err
		case f := <-frames:
			if w := f.GetUpsert(); w != nil {
				active[w.SubscriptionId] = w
				refresh(w)
			} else if id := f.GetRemovedId(); id != "" {
				delete(active, id)
				delete(deferred, id)
			} else if f.GetCaughtUp() != nil {
				caughtUp = true
				m.sample(ctx, active, time.Now())
			}
		case <-tick.C:
			for _, w := range active {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				refresh(w)
			}
			if caughtUp {
				m.sample(ctx, active, time.Now())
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
		if d.GetSubscriptionId() != request.SubscriptionIds[i] {
			return nil, errors.New("provider delivery receipt mismatch")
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
