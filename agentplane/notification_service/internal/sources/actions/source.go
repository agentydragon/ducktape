// Package actions is the Notification service's Actions source: an Action request's events, read from the Action
// Service into the mailboxes of the Sessions that follow them.
package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/storagecodec"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionstate"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/grpc/bearer"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/mailbox"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

const (
	// eventsPageSize is the most events one read asks for, which is the most the Action Service returns.
	eventsPageSize   = 128
	maxEventSequence = int64(math.MaxInt32)
)

// Source is the worker's Provider for Actions subscriptions.
type Source struct {
	Service action_servicepb.ActionServiceClient
	Store   *subscriptionstore.Store
	// Mailbox records the events in the Session's mailbox, which the Session Dispatcher owns.
	Mailbox mailbox.Appender
}

// errHistoryGap is a read of an Action request's events that skips a sequence the subscription has not recorded.
var errHistoryGap = errors.New("action event history has a gap")

var _ sources.Provider = (*Source)(nil)

// Events returns the next page of the Action request's events after afterSequence, if owner submitted the
// request, and otherwise fails with a *sources.ProviderError of kind access denied. The Action Service lets the
// service read every account's requests, which must not become authority to follow another account's.
//
// The subscription servicer calls it when a subscription is created and shows an access denied failure as
// PERMISSION_DENIED: authorization precedes persistence even when replay starts after the last event.
//
// An Owner follows only the requests its exact Identity incarnation submitted.
func (s *Source) Events(ctx context.Context, owner subscriptionstore.Owner, requestID uuid.UUID, afterSequence int64) ([]storagecodec.ActionEvent, error) {
	if owner.Identity.Name == "" || owner.Identity.UID == "" {
		return nil, &sources.ProviderError{Kind: model.FailureAccessDenied, Message: "SourceNotOwnedError"}
	}
	request, err := s.Service.GetActionRequest(ctx, &action_servicepb.GetActionRequestRequest{RequestId: requestID.String()})
	if err != nil {
		return nil, rpcFailure(ctx, err)
	}
	if request == nil || request.GetActionRequest() == nil {
		return nil, validationFailure()
	}
	submitted := request.GetActionRequest()
	caller := submitted.GetCallerIdentity()
	if caller.GetName() != owner.Identity.Name || caller.GetUid() != owner.Identity.UID {
		return nil, &sources.ProviderError{Kind: model.FailureAccessDenied, Message: "SourceNotOwnedError"}
	}
	if afterSequence < 0 || afterSequence > maxEventSequence {
		return nil, validationFailure()
	}
	page, err := s.Service.ListActionRequestEvents(ctx, &action_servicepb.ListActionRequestEventsRequest{
		RequestId: requestID.String(), AfterSequence: int32(afterSequence), Limit: proto.Int32(eventsPageSize),
	})
	if err != nil {
		return nil, rpcFailure(ctx, err)
	}
	if page == nil {
		return nil, validationFailure()
	}
	events := make([]storagecodec.ActionEvent, len(page.GetEvents()))
	for i, event := range page.GetEvents() {
		if events[i], err = actionEvent(event); err != nil {
			return nil, err
		}
	}
	return events, nil
}

// Process reads the next page of events of the subscription's Action request, appends the ones it has not
// recorded yet to the Session's mailbox, and then moves the subscription past them, so a long log takes several
// reads. Appending comes first and is idempotent: a crash between the two repeats the append.
func (s *Source) Process(ctx context.Context, claim subscriptionstore.Claim, due subscriptionstore.DueSubscription) error {
	request, sourceOK := due.Source.(sourceadapter.ActionsSource)
	state, stateOK := due.SourceState.(sourceadapter.ActionsDueState)
	if !sourceOK || !stateOK || state.AfterSequence == nil {
		return fmt.Errorf("subscription %s is not an Actions subscription", due.ID)
	}
	events, err := s.Events(ctx, claim.Owner, request.RequestID, *state.AfterSequence)
	if err != nil {
		return err
	}
	fresh, err := eventsAfter(events, *state.AfterSequence)
	if errors.Is(err, errHistoryGap) {
		return &sources.ProviderError{Kind: model.FailureProcessingError, Message: "ConflictError"}
	}
	if err != nil {
		return err
	}
	through := *state.AfterSequence
	for _, event := range fresh {
		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}
		if err := mailbox.Append(ctx, s.Mailbox, claim.SessionID, mailbox.Event{
			Provider:       "actions",
			SourceEventKey: fmt.Sprintf("%s:%d", request.RequestID, event.Sequence),
			SubscriptionID: due.ID,
			Payload:        payload,
		}); err != nil {
			return sources.MailboxFailure(ctx, err)
		}
		through = event.Sequence
	}
	return s.Store.RecordActionProgress(ctx, claim, due, through)
}

// eventsAfter is the events the subscription has not recorded: those past its sequence. The first of them must
// follow that sequence directly, or none is returned and the read fails with errHistoryGap.
func eventsAfter(events []storagecodec.ActionEvent, recorded int64) ([]storagecodec.ActionEvent, error) {
	var fresh []storagecodec.ActionEvent
	sequence := recorded
	for _, event := range events {
		if event.Sequence <= sequence {
			continue
		}
		if event.Sequence != sequence+1 {
			return nil, errHistoryGap
		}
		fresh = append(fresh, event)
		sequence = event.Sequence
	}
	return fresh, nil
}

func actionEvent(event *action_servicepb.ActionEvent) (storagecodec.ActionEvent, error) {
	if event == nil || event.GetSequence() < 1 || event.GetAt() == nil || event.GetAt().CheckValid() != nil {
		return storagecodec.ActionEvent{}, validationFailure()
	}
	state := event.GetState()
	if !actionstate.Valid(state) {
		return storagecodec.ActionEvent{}, validationFailure()
	}
	actor := event.GetActor()
	if err := storagecodec.ValidateActionActor(actor); err != nil {
		return storagecodec.ActionEvent{}, validationFailure()
	}
	return storagecodec.ActionEvent{
		Sequence: int64(event.GetSequence()), State: state, At: event.GetAt().AsTime().UTC().Truncate(time.Microsecond), Actor: actor,
	}, nil
}

func rpcFailure(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if bearer.IsTokenFileError(err) {
		return err
	}
	code := status.Code(err)
	kind := model.FailureProcessingError
	message := code.String()
	switch code {
	case codes.ResourceExhausted:
		kind = model.FailureRateLimited
	case codes.Unauthenticated, codes.PermissionDenied, codes.NotFound:
		kind = model.FailureAccessDenied
	case codes.Canceled, codes.DeadlineExceeded, codes.Internal, codes.Unknown, codes.Unavailable:
		kind, message = model.FailureUnavailable, "TransportError"
	}
	return &sources.ProviderError{Kind: kind, Message: message}
}

func validationFailure() error {
	return &sources.ProviderError{Kind: model.FailureProcessingError, Message: "ValidationError"}
}
