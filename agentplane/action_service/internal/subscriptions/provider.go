// Package subscriptions delivers committed Action history to Dispatcher.
package subscriptions

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/sqlcdb"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionevent"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	pb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	npb "github.com/agentydragon/ducktape/agentplane/subscriptions/api/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/notificationprovider"
	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protojson"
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

func newProvider(db *sql.DB, dispatcher pb.SessionDispatcherServiceClient) (provider, error) {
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

func Run(ctx context.Context, db *sql.DB, dispatcher pb.SessionDispatcherServiceClient, timeout time.Duration) error {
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
	if err != nil || a.GetAfterSequence() < 0 || w.Identity.GetUid() == "" {
		return nil, notificationprovider.ErrDenied
	}
	owner := store.IdentityPrincipal{Identity: store.Identity{Name: w.Identity.Name, UID: w.Identity.Uid}}
	after := a.AfterSequence
	subscriptionID, err := uuid.Parse(w.SubscriptionId)
	if err != nil {
		return nil, err
	}
	saved, err := sqlcdb.New(p.db).LoadProgress(ctx, subscriptionID, id)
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
		return p.publish(ctx, w, subscriptionID, id, after, events, &source)
	}, nil
}

// A lost response replays the same bytes and key. Advance only past confirmed
// receipts, and never regress the checkpoint when two replicas race.
func (p provider) publish(ctx context.Context, w *pb.ProviderSubscription, subscriptionID, id uuid.UUID, after int64, events []store.Event, source *npb.Source) error {
	for _, event := range events {
		if event.Sequence != after+1 {
			return errors.New("non-contiguous Action history")
		}
		wire, err := actionevent.ActionEvent(event).Proto()
		if err != nil {
			return err
		}
		payload, err := (protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: true}).Marshal(wire)
		if err != nil {
			return err
		}
		// ProtoJSON whitespace can vary between builds. Dispatcher replays compare bytes.
		var compact bytes.Buffer
		if err := json.Compact(&compact, payload); err != nil {
			return err
		}
		// A replay from the JSON cutover must not conflict with the legacy key in a retained mailbox.
		got, err := p.client.Deliver(ctx, &pb.DeliverProviderObservationRequest{
			Provider: "actions", SourceEventKey: fmt.Sprintf("%s:%d:protojson-v1", id, event.Sequence), Payload: compact.Bytes(), SubscriptionIds: []string{w.SubscriptionId},
		})
		if err != nil {
			return err
		}
		if !notificationprovider.Settled(got[0]) {
			return errors.New("Action observation unsettled")
		}
		after = event.Sequence
		err = sqlcdb.New(p.db).SaveProgress(ctx, sqlcdb.SaveProgressParams{
			SubscriptionID:  subscriptionID,
			RequestID:       id,
			ThroughSequence: after,
			ExpiresAt:       w.ExpiresAt.AsTime(),
		})
		if err != nil {
			return err
		}
		p.checkpoints.Add(ctx, 1)
		if got[0].GetOutcome() == pb.ProviderDelivery_OUTCOME_DELIVERED {
			p.lag.Record(ctx, max(0, time.Since(event.At).Seconds()))
		}
	}
	_, err := p.client.Dispatcher.ReportProviderStatus(ctx, &pb.ReportProviderStatusRequest{
		Subscription: &npb.Subscription{Id: w.SubscriptionId, Source: source, LastSuccessAt: timestamppb.Now()},
	})
	return err
}
