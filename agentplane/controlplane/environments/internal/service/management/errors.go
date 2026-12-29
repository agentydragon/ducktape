package management

import "fmt"

// EnvironmentConflictError means a name is already owned by a different Create intent.
type EnvironmentConflictError struct{ Name string }

func (e *EnvironmentConflictError) Error() string { return e.Name }

// InvalidEnvironmentError is a rejected create request.
type InvalidEnvironmentError struct{ Reason string }

func (e *InvalidEnvironmentError) Error() string { return e.Reason }

// EnvironmentRunningError means teardown is refused until the operator suspends the Environment.
type EnvironmentRunningError struct{ Name string }

func (e *EnvironmentRunningError) Error() string {
	return fmt.Sprintf("environment %s is running; suspend it before deleting it", e.Name)
}

// EnvironmentNotStoppedError means the Environment's Identity changes only once nothing runs as it.
type EnvironmentNotStoppedError struct{ Name string }

func (e *EnvironmentNotStoppedError) Error() string {
	return fmt.Sprintf("environment %s is not stopped; suspend it before changing its Identity", e.Name)
}

// EnvironmentModeUnknownError means the controller has not reported a usable operating mode.
type EnvironmentModeUnknownError struct{ Name string }

func (e *EnvironmentModeUnknownError) Error() string {
	return fmt.Sprintf("environment %s has no controller-reported operating mode yet", e.Name)
}

// EnvironmentTearingDownError means deletion has started and the Environment no longer accepts changes.
type EnvironmentTearingDownError struct{ Name string }

func (e *EnvironmentTearingDownError) Error() string {
	return fmt.Sprintf("environment %s is being deleted", e.Name)
}

// EnvironmentNotFoundError means the requested name is absent or now belongs to another UID.
type EnvironmentNotFoundError struct{ Name string }

func (e *EnvironmentNotFoundError) Error() string {
	return fmt.Sprintf("no Agentplane environment name='%s'", e.Name)
}
