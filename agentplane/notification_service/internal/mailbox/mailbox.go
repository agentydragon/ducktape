// Package mailbox records provider events in the Session mailboxes the Session Dispatcher owns.
package mailbox

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/status"
)

// Appender is the part of the Session Dispatcher's API a source uses to record an event.
type Appender interface {
	AppendMailboxEntry(ctx context.Context, in *dispatcherpb.AppendMailboxEntryRequest, opts ...grpc.CallOption) (*dispatcherpb.AppendMailboxEntryResponse, error)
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
	_, err := appender.AppendMailboxEntry(ctx, &dispatcherpb.AppendMailboxEntryRequest{
		SessionId: sessionID,
		Content: &dispatcherpb.AppendMailboxEntryRequest_Event{Event: &dispatcherpb.MailboxEvent{
			Provider: event.Provider, SourceEventKey: event.SourceEventKey,
			SubscriptionIds: []string{event.SubscriptionID.String()}, Payload: event.Payload,
		}},
	})
	transaction.RecordRPCCode(ctx, transaction.RPCCodeFromGRPC(status.Code(err)))
	return err
}
