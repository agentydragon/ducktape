// Package executionprofile describes the authority an Action can select.
package executionprofile

import "github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"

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
	ID                       string `json:"id" yaml:"-"`
	Mode                     Mode   `json:"mode" yaml:"mode"`
	Title                    string `json:"title" yaml:"title"`
	Description              string `json:"description" yaml:"description"`
	RequiresOperatorDecision bool   `json:"requires_operator_decision" yaml:"requires_operator_decision"`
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
		Id: p.ID, Title: p.Title, Description: p.Description, Mode: mode,
		RequiresOperatorDecision: p.RequiresOperatorDecision,
	}
}
