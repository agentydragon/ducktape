package sources

import (
	"context"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	model "github.com/agentydragon/ducktape/agentplane/notification_service/model"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Provider processes one due subscription and commits any resulting entries through fenced store operations.
type Provider interface {
	Process(ctx context.Context, claim subscriptionstore.Claim, due subscriptionstore.DueSubscription) error
}

// ProviderError is a source failure the coordinator records on the subscription and retries.
type ProviderError struct {
	Kind model.SourceFailureKind
	// Message is a safe description: never an upstream body, a bearer token or content from a native harness.
	Message    string
	RetryAfter time.Duration
}

func (e *ProviderError) Error() string { return e.Message }

// ProviderDeferred postpones a read without recording a failure.
type ProviderDeferred struct {
	Until  time.Time
	Reason subscriptionstore.DueReason
}

func (e *ProviderDeferred) Error() string {
	return "source deferred until " + e.Until.Format(time.RFC3339)
}

// DefaultRetry is the wait after a source failure that names no retry interval.
const DefaultRetry = 60 * time.Second

// UnclassifiedProviderError is a provider failure outside its contract. The claim is released before this is
// returned so the process can stop without holding source work until the lease expires.
type UnclassifiedProviderError struct {
	SubscriptionID uuid.UUID
	Err            error
}

func (e *UnclassifiedProviderError) Error() string {
	return fmt.Sprintf("subscription %s: %v", e.SubscriptionID, e.Err)
}

func (e *UnclassifiedProviderError) Unwrap() error { return e.Err }

// MailboxFailure is the source failure an unsuccessful append to a Session mailbox shows on the subscription: a
// transport failure is unavailable and retried, and a refusal (no such Session, no mailbox yet) is a processing
// error. A canceled context is returned as it is.
func MailboxFailure(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	switch status.Code(err) {
	case codes.Canceled, codes.DeadlineExceeded, codes.Internal, codes.Unknown, codes.Unavailable:
		return &ProviderError{Kind: model.FailureUnavailable, Message: "TransportError"}
	case codes.FailedPrecondition:
		for _, detail := range status.Convert(err).Details() {
			if refusal, ok := detail.(*dispatcherpb.MailboxAppendRefusal); ok {
				switch refusal.GetReason() {
				case dispatcherpb.MailboxAppendRefusal_REASON_SESSION_CLOSED:
					return &ProviderError{Kind: model.FailureProcessingError, Message: model.MailboxSessionClosed}
				case dispatcherpb.MailboxAppendRefusal_REASON_NO_MAILBOX:
					return &ProviderError{Kind: model.FailureProcessingError, Message: model.MailboxMissing}
				}
			}
		}
	}
	// Older Dispatchers have no detail. Leave those refusals unclassified.
	return &ProviderError{Kind: model.FailureProcessingError, Message: model.MailboxError}
}
