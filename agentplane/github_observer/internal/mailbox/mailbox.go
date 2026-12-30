// Package mailbox records provider events in the Session mailboxes the Session Dispatcher owns.
package mailbox

import (
	"context"
	"errors"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/notificationprovider"
	"github.com/google/uuid"
	"google.golang.org/grpc/status"
)

// Appender is the part of the Session Dispatcher's API a source uses to record an event.
type Appender interface {
	AppendObservation(context.Context, *dispatcherpb.DeliverProviderObservationRequest) error
}

// Event is a provider event to record in one Session's mailbox.
type Event struct {
	Provider string
	// SourceEventKey names the event within its Session and provider. Appending it again with the same payload
	// stores nothing new and adds SubscriptionID to the entry, so a retry after a crash and a second
	// subscription matching the event are both safe.
	SourceEventKey string
	SubscriptionID uuid.UUID
	// Payload is the provider's record of the event. The Dispatcher stores it as opaque bytes.
	Payload   []byte
	Batchable bool
}

// Append records the event in the mailbox of the Session the Dispatcher routes its subscription to.
func Append(ctx context.Context, appender Appender, event Event) error {
	class := dispatcherpb.BatchingClass_BATCHING_CLASS_DEFAULT
	if event.Batchable {
		class = dispatcherpb.BatchingClass_BATCHING_CLASS_BATCHABLE
	}
	err := appender.AppendObservation(ctx, &dispatcherpb.DeliverProviderObservationRequest{
		Provider: event.Provider, SourceEventKey: event.SourceEventKey, SubscriptionIds: []string{event.SubscriptionID.String()}, Payload: event.Payload, BatchingClass: class,
	})
	transaction.RecordRPCCode(ctx, transaction.RPCCodeFromGRPC(status.Code(err)))
	return err
}

// Observations uses only subscription IDs; callers cannot name a destination.
// A terminal exclusion is a receipt too. Never checkpoint a pending or
// unconfirmed observation.
type Observations struct {
	Client dispatcherpb.SessionDispatcherServiceClient
}

func (o Observations) AppendObservation(ctx context.Context, r *dispatcherpb.DeliverProviderObservationRequest) error {
	if len(r.GetSubscriptionIds()) != 1 {
		return errors.New("expected one matching subscription")
	}
	deliveries, err := (notificationprovider.Client{Dispatcher: o.Client}).Deliver(ctx, r)
	if err != nil {
		return err
	}
	if !notificationprovider.Settled(deliveries[0]) {
		return errors.New("provider observation not settled")
	}
	return nil
}
