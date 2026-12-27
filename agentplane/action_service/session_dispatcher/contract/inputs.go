// Package contract defines the reviewed Actions on existing Sessions.
package contract

import (
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/google/uuid"
	"github.com/invopop/jsonschema"
)

const (
	GroupSessions = "sessions"

	ActionAttachSession     = "attach"
	ActionCreateSession     = "create"
	ActionSubmitInput       = "submit_input"
	ActionDispatcherSession = "get_session"
	ActionListSessions      = "list_sessions"
	ActionGitHubWatch       = "get_github_watch"
	ActionGetDispatch       = "get_dispatch"
	ActionCancelDispatch    = "cancel_dispatch"
	ActionInterruptTurn     = "interrupt_turn"
	ActionChangeModel       = "change_model"
	ActionChangeEffort      = "change_reasoning_effort"
)

// Harness is a named protobuf Harness enum value, as JSON Schema exposes it to a tool caller.
type Harness string

func (Harness) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Type: "string",
		Enum: []any{
			sessionpb.Harness_HARNESS_CLAUDE.String(),
			sessionpb.Harness_HARNESS_CODEX.String(),
			sessionpb.Harness_HARNESS_CENTRAL_SAMPLER.String(),
		},
	}
}

func (h Harness) Proto() (sessionpb.Harness, error) {
	value, ok := sessionpb.Harness_value[string(h)]
	if !ok || value == int32(sessionpb.Harness_HARNESS_UNSPECIFIED) {
		return sessionpb.Harness_HARNESS_UNSPECIFIED, fmt.Errorf("unsupported harness enum value")
	}
	return sessionpb.Harness(value), nil
}

type GitHubWatchArgs struct {
	SessionID      string    `json:"session_id" jsonschema:"minLength=1,maxLength=200"`
	SubscriptionID uuid.UUID `json:"subscription_id"`
}

func GitHubWatch(patternBudget time.Duration) (catalog.Input[GitHubWatchArgs], error) {
	readOnly := &catalog.ToolAnnotations{ReadOnlyHint: new(true), OpenWorldHint: new(false)}
	return catalog.NewServiceInput[GitHubWatchArgs](patternBudget, ActionGitHubWatch,
		"Read the last observed branch head or PR state, mergeability, checks and reviews from an active GitHub subscription owned by your Identity. Use the Session ID and subscription ID from notifications. Check each freshness timestamp; missing or stale data is advisory. Does not refresh GitHub.",
		"Read GitHub watch", readOnly)
}
