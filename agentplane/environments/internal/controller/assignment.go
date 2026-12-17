package sandboxcontroller

import (
	"github.com/agentydragon/ducktape/agentplane/environments/internal/compute"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/kubeobserve"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
)

// Publish only accepted incarnations. The stored endpoint is diagnostic during
// shadow discovery; the existing proxy still resolves and verifies every route.
func expectedRuntime(sb *sandboxapi.Sandbox, w workload, snapshot RuntimeSnapshot, ready bool) *sandboxapi.RuntimeAssignment {
	previous := sb.Status.RuntimeAssignment
	var next sandboxapi.RuntimeAssignment
	if previous != nil {
		next.Generation = previous.Generation
	}
	evidence := kubeobserve.Workload{Pod: w.pod, VM: w.vm, VMI: w.vmi, Launcher: w.launcher}
	state := evidence.State(compute.Assignment{EnvironmentUID: string(sb.UID), Installation: sb.Namespace, Epoch: string(sb.UID)})
	if candidate := state.Candidate; candidate != nil && w.runtimeIncarnationPublished && !sandboxQuiescedIncarnation(sb, state.Workload.IncarnationUID) {
		peer, err := (workloadid.ID{Namespace: sb.Namespace, Name: sb.Name, CredentialID: candidate.CredentialID}).URI()
		if err == nil {
			next.Host = candidate.Address
			next.Port = sandboxapi.EnvironmentRuntimeServicePort
			next.IncarnationUID = state.Workload.IncarnationUID
			next.ExpectedPeerURI = peer
			next.Admission = sandboxapi.RuntimeObserveOnly
			if snapshot.Target == runtimeTarget(sb, w.incarnation(), candidate.CredentialID) && ready && snapshot.BootID != "" {
				next.AcceptedBootID = snapshot.BootID
				next.Admission = sandboxapi.RuntimeServing
			}
			if sb.DeletionTimestamp != nil || !sandboxRunning(sb) || sandboxQuiescing(sb) || firecrackerSuspending(sb) {
				next.Admission = sandboxapi.RuntimeDraining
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
			previousValue.Port = sandboxapi.EnvironmentRuntimeServicePort
		}
		previousAssignmentChanged = next != previousValue
	}
	if previousAssignmentChanged {
		next.Generation++
	}
	return &next
}
