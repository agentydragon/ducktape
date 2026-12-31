// Package actionevent converts validated Action history to its wire message.
package actionevent

import (
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/client/actionstate"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var errInvalidActionActor = errors.New("invalid Action actor")

// ValidateActionActor validates a recorded identity. It grants no read or decision authority.
func ValidateActionActor(principal *action_servicepb.Principal) error {
	if principal == nil {
		return nil
	}
	switch identity := principal.GetPrincipal().(type) {
	case *action_servicepb.Principal_Caller:
		account := identity.Caller
		if account == nil || account.GetNamespace() == "" || account.GetName() == "" {
			err := errors.New("a ServiceAccount needs a namespace and a name")
			return fmt.Errorf("invalid caller actor: %w: %v", errInvalidActionActor, err)
		}
	case *action_servicepb.Principal_CallerIdentity:
		if principal.CallerUid != nil || identity.CallerIdentity.GetUid() == "" {
			return fmt.Errorf("%w: an Identity actor needs a UID and no ServiceAccount UID", errInvalidActionActor)
		}
	case *action_servicepb.Principal_Operator:
		if identity.Operator == nil || identity.Operator.GetIssuer() == "" || identity.Operator.GetSubject() == "" {
			return fmt.Errorf("%w: an operator needs an issuer and a subject", errInvalidActionActor)
		}
	default:
		return fmt.Errorf("%w: principal has no caller, Identity or operator", errInvalidActionActor)
	}
	return nil
}

// ActionEvent is an event of an Action request as the Action Service returns it, and the payload of the
// mailbox entry it becomes.
type ActionEvent struct {
	// Sequence is the event's position in the request's own log, from 1.
	Sequence int64
	State    action_servicepb.ActionState
	At       time.Time
	// Actor is who cancelled the request, or nil for an event nobody caused.
	Actor *action_servicepb.Principal
}

func (e ActionEvent) Proto() (*action_servicepb.ActionEvent, error) {
	if !actionstate.Valid(e.State) {
		return nil, fmt.Errorf("unknown Action state %v", e.State)
	}
	if err := ValidateActionActor(e.Actor); err != nil {
		return nil, err
	}
	return &action_servicepb.ActionEvent{
		Sequence: e.Sequence, State: e.State, At: timestamppb.New(e.At), Actor: e.Actor,
	}, nil
}
