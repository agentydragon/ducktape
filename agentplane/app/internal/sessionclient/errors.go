package sessionclient

import (
	"fmt"

	"github.com/google/uuid"
)

// SessionNotFoundError means the Dispatcher did not confirm the requested Session and Sandbox.
type SessionNotFoundError struct {
	SessionID uuid.UUID
	Sandbox   string
}

func (e *SessionNotFoundError) Error() string {
	return fmt.Sprintf("Session %s was not found in Sandbox %q", e.SessionID, e.Sandbox)
}
