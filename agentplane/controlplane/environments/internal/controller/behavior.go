package controller

import (
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"k8s.io/apimachinery/pkg/api/meta"
)

// environmentRunning reports whether the controller runs the Environment: `spec.running` holds and the Environment is not
// idle-suspended at the current wake generation.
func environmentRunning(s *environmentapi.Environment) bool {
	return s.Spec.Running && !s.IdleAtCurrentGeneration()
}

func environmentOperatingMode(s *environmentapi.Environment) environmentapi.OperatingMode {
	if environmentRunning(s) {
		return environmentapi.OperatingModeRunning
	}
	return environmentapi.OperatingModeSuspended
}

// environmentSuspension is why the Environment is suspended and, for an idle suspension, the wake generation it holds
// at: neither while the Environment runs. A requester that clears `spec.running` of an idle-suspended Environment
// takes over the reason.
func environmentSuspension(s *environmentapi.Environment) (*observedstate.SuspendedBy, *int64) {
	switch {
	case environmentRunning(s):
		return nil, nil
	case !s.Spec.Running:
		requested := observedstate.SuspendedByRequested
		return &requested, nil
	default:
		return s.Status.SuspendedBy, s.Status.SuspendedAtWakeGeneration
	}
}

// environmentSessionsQuiesced reports whether every Session was sealed.
func environmentSessionsQuiesced(s *environmentapi.Environment) bool {
	return meta.IsStatusConditionTrue(s.Status.Conditions, environmentapi.ConditionQuiesced)
}

// environmentQuiescedIncarnation reports whether uid is the incarnation whose Environment Runtime sealed
// every Session.
func environmentQuiescedIncarnation(s *environmentapi.Environment, uid string) bool {
	return s.Status.QuiescedIncarnation != nil && *s.Status.QuiescedIncarnation == uid
}

// environmentQuiescing reports whether the controller has begun quiescing the current incarnation's Runtime.
// A Runtime that has entered lameduck refuses every Session for good, so an Environment resumed meanwhile
// still waits for the quiesce to finish and replaces the incarnation, as for one resumed after it.
func environmentQuiescing(s *environmentapi.Environment) bool {
	return s.Status.StopStage == observedstate.StopStageQuiescing
}
