// Package subscriptions delivers committed Action history to Dispatcher.
package subscriptions

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionevent"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	npb "github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/notificationprovider"
	pb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type provider struct {
	db          *sql.DB
	requests    *store.Store
	client      notificationprovider.Client
	checkpoints metric.Int64Counter
	lag         metric.Float64Histogram
}

func newProvider(db *sql.DB, dispatcher pb.SessionDispatcherClient) (provider, error) {
	meter := otel.Meter("agentplane/action_service/subscriptions")
	p := provider{db: db, requests: store.New(db), client: notificationprovider.Client{Dispatcher: dispatcher}}
	var err error
	p.checkpoints, err = meter.Int64Counter("agentplane_actions_subscription_checkpoint_writes_total")
	if err != nil {
		return provider{}, err
	}
	p.lag, err = meter.Float64Histogram("agentplane_actions_subscription_delivery_lag_seconds", metric.WithUnit("s"), metric.WithExplicitBucketBoundaries(.01, .1, .5, 1, 5, 10, 30, 60, 300, 600, 3600, 86400))
	return p, err
}

func Run(ctx context.Context, db *sql.DB, dispatcher pb.SessionDispatcherClient, timeout time.Duration) error {
	p, err := newProvider(db, dispatcher)
	if err != nil {
		return err
	}
	return p.client.Run(ctx, "actions", timeout, p.prepare)
}

func (p provider) prepare(ctx context.Context, _ string, w *pb.ProviderSubscription) (notificationprovider.Follow, error) {
	var source npb.Source
	if err := proto.Unmarshal(w.SourceSpec, &source); err != nil {
		return nil, err
	}
	a := source.GetActions()
	id, err := uuid.Parse(a.GetRequestId())
	if err != nil || a.GetAfterSequence() < 0 || w.Identity.GetName() == "" || w.Identity.GetUid() == "" {
		return nil, notificationprovider.ErrDenied
	}
	owner := store.IdentityPrincipal{Identity: store.Identity{Name: w.Identity.Name, UID: w.Identity.Uid}}
	after := a.AfterSequence
	var saved int64
	err = p.db.QueryRowContext(ctx, "SELECT through_sequence FROM action_provider_progress WHERE subscription_id=$1 AND request_id=$2", w.SubscriptionId, id).Scan(&saved)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	after = max(after, saved)
	limit := 100
	events, err := p.requests.Events(ctx, id, owner, store.EventsFilter{AfterSequence: after, Limit: &limit})
	if errors.Is(err, store.ErrNotFound) {
		return nil, notificationprovider.ErrDenied
	}
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) error {
		return p.publish(ctx, w, id, after, events, &source)
	}, nil
}

// A lost response replays the same bytes and key. Advance only past confirmed
// receipts, and never regress the checkpoint when two replicas race.
func (p provider) publish(ctx context.Context, w *pb.ProviderSubscription, id uuid.UUID, after int64, events []store.Event, source *npb.Source) error {
	for _, event := range events {
		if event.Sequence != after+1 {
			return errors.New("non-contiguous Action history")
		}
		payload, err := actionevent.ActionEvent(event).MarshalJSON()
		if err != nil {
			return err
		}
		got, err := p.client.Deliver(ctx, &pb.DeliverProviderObservationRequest{
			Provider: "actions", SourceEventKey: fmt.Sprintf("%s:%d", id, event.Sequence), Payload: payload, SubscriptionIds: []string{w.SubscriptionId},
		})
		if err != nil {
			return err
		}
		if !notificationprovider.Settled(got[0]) {
			return errors.New("Action observation unsettled")
		}
		after = event.Sequence
		_, err = p.db.ExecContext(ctx, `INSERT INTO action_provider_progress AS p(subscription_id,request_id,through_sequence,expires_at)
 VALUES ($1,$2,$3,$4) ON CONFLICT(subscription_id) DO UPDATE
 SET through_sequence=greatest(p.through_sequence,excluded.through_sequence),expires_at=greatest(p.expires_at,excluded.expires_at)`, w.SubscriptionId, id, after, w.ExpiresAt.AsTime())
		if err != nil {
			return err
		}
		p.checkpoints.Add(ctx, 1)
		if got[0].GetOutcome() == pb.ProviderDelivery_OUTCOME_DELIVERED {
			p.lag.Record(ctx, max(0, time.Since(event.At).Seconds()))
		}
	}
	_, err := p.client.Dispatcher.ReportProviderStatus(ctx, &npb.Subscription{Id: w.SubscriptionId, Source: source, LastSuccessAt: timestamppb.Now()})
	return err
}
