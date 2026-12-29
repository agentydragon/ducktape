// Package executionprofile describes the authority an Action can select.
package executionprofile

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
)

// Known reports whether this release can run an Action under mode. A stored profile from a newer release may carry
// a mode it cannot.
func Known(mode action_servicepb.ExecutionProfileMode) bool {
	return mode == action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY ||
		mode == action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE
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
