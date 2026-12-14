// Package mailbox records provider events in the Session mailboxes the Session Dispatcher owns.
package mailbox

import (
	"context"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/status"
)

// Appender is the part of the Session Dispatcher's API a source uses to record an event.
type Appender interface {
	AppendMailboxEvent(ctx context.Context, in *dispatcherpb.AppendMailboxEventRequest, opts ...grpc.CallOption) (*dispatcherpb.AppendMailboxEventResponse, error)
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
	Payload []byte
}

// Append records the event in the Session's mailbox.
func Append(ctx context.Context, appender Appender, sessionID string, event Event) error {
	_, err := appender.AppendMailboxEvent(ctx, &dispatcherpb.AppendMailboxEventRequest{
		SessionId: sessionID,
		Event: &dispatcherpb.MailboxEvent{
			Provider: event.Provider, SourceEventKey: event.SourceEventKey,
			SubscriptionIds: []string{event.SubscriptionID.String()}, Payload: event.Payload,
		},
	})
	transaction.RecordRPCCode(ctx, transaction.RPCCodeFromGRPC(status.Code(err)))
	return err
}

// Observations uses only subscription IDs; callers cannot name a destination.
// A terminal exclusion is a receipt too. Never checkpoint a pending or
// unconfirmed observation.
type Observations struct {
	Legacy bool
	Client dispatcherpb.SessionDispatcherClient
}

func (o Observations) AppendMailboxEvent(ctx context.Context, r *dispatcherpb.AppendMailboxEventRequest, opts ...grpc.CallOption) (*dispatcherpb.AppendMailboxEventResponse, error) {
	e := r.GetEvent()
	if len(e.GetSubscriptionIds()) != 1 {
		return nil, errors.New("expected one matching subscription")
	}
	if r.SessionId != "dispatcher:"+e.SubscriptionIds[0] {
		if !o.Legacy {
			return nil, errors.New("legacy watch has retired")
		}
		return o.Client.AppendMailboxEvent(ctx, r, opts...)
	}
	receipt, err := o.Client.DeliverProviderObservation(ctx, &dispatcherpb.DeliverProviderObservationRequest{
		Provider: e.GetProvider(), SourceEventKey: e.GetSourceEventKey(), SubscriptionIds: e.GetSubscriptionIds(), Payload: e.GetPayload(),
	}, opts...)
	if err != nil {
		return nil, err
	}
	if len(receipt.GetDeliveries()) != len(e.SubscriptionIds) {
		return nil, errors.New("missing provider delivery receipt")
	}
	for i, d := range receipt.GetDeliveries() {
		if d.GetSubscriptionId() != e.SubscriptionIds[i] {
			return nil, errors.New("provider delivery receipt mismatch")
		}
		switch d.GetOutcome() {
		case dispatcherpb.ProviderDelivery_OUTCOME_DELIVERED, dispatcherpb.ProviderDelivery_OUTCOME_BEFORE_DECISION,
			dispatcherpb.ProviderDelivery_OUTCOME_REJECTED, dispatcherpb.ProviderDelivery_OUTCOME_CANCELLED,
			dispatcherpb.ProviderDelivery_OUTCOME_EXPIRED:
		default:
			return nil, errors.New("provider observation not settled")
		}
	}
	return &dispatcherpb.AppendMailboxEventResponse{}, nil
}
