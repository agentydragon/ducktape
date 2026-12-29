// Package executionprofile describes the authority an Action can select.
package executionprofile

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
)

type Mode string

const (
	CallerIdentity Mode = "caller_identity"
	ActionService  Mode = "action_service"
	// Unknown represents a stored mode this process cannot execute.
	Unknown Mode = "unknown"
)

func (m Mode) Known() bool {
	return m == CallerIdentity || m == ActionService
}

// Profile holds non-secret authority metadata. Settings supply the ID as the map key. Requests retain a
// snapshot of the selected profile, including its ID, when they are admitted.
type Profile struct {
	ID          string
	Mode        Mode
	Description string
}

// ModeFromProto maps an API or settings mode to its Mode; an unspecified or unrecognized mode is Unknown.
func ModeFromProto(mode action_servicepb.ExecutionProfileMode) Mode {
	switch mode {
	case action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY:
		return CallerIdentity
	case action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE:
		return ActionService
	}
	return Unknown
}

// FromProto reads a profile; an unspecified or unrecognized mode is Unknown.
func FromProto(profile *action_servicepb.ExecutionProfile) Profile {
	return Profile{ID: profile.GetId(), Mode: ModeFromProto(profile.GetMode()), Description: profile.GetDescription()}
}

func (p *Profile) Proto() *action_servicepb.ExecutionProfile {
	if p == nil {
		return nil
	}
	var mode action_servicepb.ExecutionProfileMode
	switch p.Mode {
	case CallerIdentity:
		mode = action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY
	case ActionService:
		mode = action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE
	}
	return &action_servicepb.ExecutionProfile{
		Id: p.ID, Description: p.Description, Mode: mode,
	}
}

// SelectID resolves an Action's profile from its catalog allowlist. A nil
// allowlist means unprofiled. An explicit empty list is invalid. Callers still check
// the profile against the live catalog and authorize the submission.
func SelectID(allowed []string, requested *string) (*string, error) {
	if allowed == nil {
		if requested != nil {
			return nil, errors.New("this Action does not accept an execution profile")
		}
		return nil, nil
	}
	if requested == nil {
		if len(allowed) != 1 {
			return nil, fmt.Errorf("choose an execution_profile_id from: %s", strings.Join(allowed, ", "))
		}
		requested = &allowed[0]
	}
	if *requested == "" {
		return nil, errors.New("execution_profile_id must not be empty")
	}
	if !slices.Contains(allowed, *requested) {
		return nil, fmt.Errorf("execution profile is not allowed for this Action; choose from: %s", strings.Join(allowed, ", "))
	}
	return requested, nil
}
