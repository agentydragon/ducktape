// Package actionevent preserves the Session mailbox payload across provider handoff.
package actionevent

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionstate"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
)

var errInvalidActionActor = errors.New("invalid Action actor")

type actionActorIdentity struct {
	Name string `json:"name"`
	UID  string `json:"uid"`
}

type actionActorAccount struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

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
		if principal.CallerUid != nil || identity.CallerIdentity.GetName() == "" || identity.CallerIdentity.GetUid() == "" {
			return fmt.Errorf("%w: an Identity actor needs name and UID and no ServiceAccount UID", errInvalidActionActor)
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

// EncodeActionActor writes the legacy flat JSON document. Nil remains JSON null.
func EncodeActionActor(principal *action_servicepb.Principal) ([]byte, error) {
	if principal == nil {
		return []byte("null"), nil
	}
	if err := ValidateActionActor(principal); err != nil {
		return nil, err
	}
	switch identity := principal.GetPrincipal().(type) {
	case *action_servicepb.Principal_Caller:
		return json.Marshal(struct {
			Account actionActorAccount `json:"account"`
		}{actionActorAccount{Namespace: identity.Caller.GetNamespace(), Name: identity.Caller.GetName()}})
	case *action_servicepb.Principal_CallerIdentity:
		return json.Marshal(struct {
			Identity actionActorIdentity `json:"identity"`
		}{actionActorIdentity{Name: identity.CallerIdentity.GetName(), UID: identity.CallerIdentity.GetUid()}})
	case *action_servicepb.Principal_Operator:
		return json.Marshal(struct {
			Issuer  string `json:"issuer"`
			Subject string `json:"subject"`
		}{identity.Operator.GetIssuer(), identity.Operator.GetSubject()})
	default:
		panic("validated principal has unknown variant")
	}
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

func (e ActionEvent) MarshalJSON() ([]byte, error) {
	layout := "2006-01-02T15:04:05"
	if e.At.Nanosecond() != 0 {
		layout += ".000000"
	}
	state, known := actionstate.Stored(e.State)
	if !known {
		return nil, fmt.Errorf("unknown Action state %v", e.State)
	}
	actor, err := EncodeActionActor(e.Actor)
	if err != nil {
		return nil, err
	}
	return json.Marshal(struct {
		Sequence int64           `json:"sequence"`
		State    string          `json:"state"`
		At       string          `json:"at"`
		Actor    json.RawMessage `json:"actor"`
	}{e.Sequence, state, e.At.Format(layout + "Z07:00"), actor})
}
