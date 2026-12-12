package sandboxcontroller

import (
	"github.com/agentydragon/ducktape/agentplane/environments/observedstate"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"k8s.io/apimachinery/pkg/api/meta"
)

// sandboxRunning reports whether the controller runs the Sandbox: `spec.running` holds and the Sandbox is not
// idle-suspended at the current wake generation.
func sandboxRunning(s *sandboxapi.Sandbox) bool {
	idle := s.Status.SuspendedBy != nil && *s.Status.SuspendedBy == observedstate.SuspendedByIdle &&
		s.Status.SuspendedAtWakeGeneration != nil && *s.Status.SuspendedAtWakeGeneration == s.Spec.WakeGeneration
	return s.Spec.Running && !idle
}

func sandboxOperatingMode(s *sandboxapi.Sandbox) sandboxapi.OperatingMode {
	if firecrackerSuspending(s) {
		return sandboxapi.OperatingModeSuspended
	}
	if sandboxRunning(s) {
		return sandboxapi.OperatingModeRunning
	}
	return sandboxapi.OperatingModeSuspended
}

// sandboxSuspension is why the Sandbox is suspended and, for an idle suspension, the wake generation it holds
// at: neither while the Sandbox runs. A requester that clears `spec.running` of an idle-suspended Sandbox
// takes over the reason.
func sandboxSuspension(s *sandboxapi.Sandbox) (*observedstate.SuspendedBy, *int64) {
	switch {
	case sandboxRunning(s):
		return nil, nil
	case !s.Spec.Running:
		requested := observedstate.SuspendedByRequested
		return &requested, nil
	default:
		return s.Status.SuspendedBy, s.Status.SuspendedAtWakeGeneration
	}
}

// sandboxSessionsQuiesced reports whether every Session was sealed.
func sandboxSessionsQuiesced(s *sandboxapi.Sandbox) bool {
	return meta.IsStatusConditionTrue(s.Status.Conditions, sandboxapi.ConditionQuiesced)
}

// sandboxQuiescedIncarnation reports whether uid is the incarnation whose Environment Runtime sealed
// every Session.
func sandboxQuiescedIncarnation(s *sandboxapi.Sandbox, uid string) bool {
	return s.Status.QuiescedIncarnation != nil && *s.Status.QuiescedIncarnation == uid
}

// sandboxQuiescing reports whether the controller has begun quiescing the current incarnation's Runtime.
// A Runtime that has entered lameduck refuses every Session for good, so a Sandbox resumed meanwhile
// still waits for the quiesce to finish and replaces the incarnation, as for one resumed after it.
func sandboxQuiescing(s *sandboxapi.Sandbox) bool {
	return s.Status.StopStage == observedstate.StopStageQuiescing
}
