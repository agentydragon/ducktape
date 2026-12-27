package sandboxcontroller

import (
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/compute"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/kubeobserve"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
)

// Publish only accepted incarnations for the Runtime gateway to dial.
func expectedRuntime(sb *environmentapi.Environment, w workload, snapshot RuntimeSnapshot, ready bool, now time.Time) *environmentapi.RuntimeAssignment {
	draining := sb.DeletionTimestamp != nil || !environmentRunning(sb) || environmentQuiescing(sb)
	return runtimeAssignmentForMode(sb, w, snapshot, ready, draining, now)
}

func runtimeAssignmentForMode(sb *environmentapi.Environment, w workload, snapshot RuntimeSnapshot, ready, draining bool, now time.Time) *environmentapi.RuntimeAssignment {
	previous := sb.Status.RuntimeAssignment
	var next environmentapi.RuntimeAssignment
	if previous != nil {
		next.Generation = previous.Generation
	}
	evidence := kubeobserve.Workload{Pod: w.pod, VM: w.vm, VMI: w.vmi, Launcher: w.launcher}
	state := evidence.State(compute.Assignment{EnvironmentUID: string(sb.UID), Installation: sb.Namespace, Epoch: string(sb.UID)})
	if candidate := state.Candidate; candidate != nil && w.runtimeIncarnationPublished && !environmentQuiescedIncarnation(sb, state.Workload.IncarnationUID) {
		peer, err := (workloadid.ID{Namespace: sb.Namespace, Name: sb.Name, CredentialID: candidate.CredentialID}).URI()
		if err == nil {
			next.Host = candidate.Address
			next.Port = environmentapi.EnvironmentRuntimeServicePort
			next.IncarnationUID = state.Workload.IncarnationUID
			next.ExpectedPeerURI = peer
			next.Admission = environmentapi.RuntimeObserveOnly
			if draining {
				next.Admission = environmentapi.RuntimeDraining
			}
			// Draining can drop readiness while the controller still observes the same boot.
			if (ready || draining) && snapshot.fresh(now) && snapshot.Target == runtimeTarget(sb, w.incarnation(), candidate.CredentialID) {
				next.AcceptedBootID = snapshot.BootID
				if !draining {
					next.Admission = environmentapi.RuntimeServing
				}
			}
		}
	}
	if previous == nil && next.IncarnationUID == "" {
		return nil
	}
	previousAssignmentChanged := previous == nil
	if previous != nil {
		previousValue := *previous
		// The listener port was implicit in pre-column JSON assignments.
		if previousValue.IncarnationUID != "" && previousValue.Port == 0 {
			previousValue.Port = environmentapi.EnvironmentRuntimeServicePort
		}
		previousAssignmentChanged = next != previousValue
	}
	if previousAssignmentChanged {
		next.Generation++
	}
	return &next
}
