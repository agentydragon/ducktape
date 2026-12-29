package controller

import (
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/runtimecredentials"
	corev1 "k8s.io/api/core/v1"
)

type workloadAction int

const (
	keepWorkload workloadAction = iota
	stopWorkload
	replaceIncarnation
	launchVM
	launchPod
)

type workloadDecision struct {
	action         workloadAction
	checkWorkspace bool
	status         *unready
}

// specMissing holds an Environment being deleted since before specs whose Runtime went away with Sessions unsealed.
func specMissing() *unready {
	return &unready{reason: "SpecMissing", message: "an Environment without a spec cannot start again to seal its Sessions"}
}

func decideWorkload(environment *environmentapi.Environment, w workload, running bool, gate *unready, kubeVirt bool) workloadDecision {
	if !running {
		return workloadDecision{action: stopWorkload}
	}
	pod := w.incarnation()
	sealed := pod != nil && environmentQuiescedIncarnation(environment, string(pod.UID))
	ended := w.pod != nil && (w.pod.Status.Phase == corev1.PodSucceeded || w.pod.Status.Phase == corev1.PodFailed)
	if gate != nil && (sealed || ended) {
		return workloadDecision{status: gate}
	}

	vmRunning := runtimecredentials.VMRunning(w.vm)
	d := workloadDecision{checkWorkspace: gate == nil && (sealed || ended || (w.pod == nil && !vmRunning && w.vmi == nil))}
	switch {
	case sealed:
		d.action = replaceIncarnation
		d.status = &unready{reason: "Starting", message: fmt.Sprintf("Pod %s is sealed and is being replaced", pod.Name)}
	case ended:
		d.action = replaceIncarnation
	case w.pod != nil || vmRunning || w.vmi != nil || (w.vm != nil && !w.vm.DeletionTimestamp.IsZero()):
	// KubeVirt replaces a running VM's instance. Wait for any stopping instance.
	case gate != nil:
		d.status = gate
	case environment.Spec.Backend == nil:
		d.status = specMissing()
	case environment.Spec.Backend.KubernetesVM != nil:
		if kubeVirt {
			d.action = launchVM
		} else {
			d.status = &unready{reason: "KubeVirtMissing", message: "the cluster does not serve KubeVirt's API, so a VM Environment cannot run"}
		}
	case !runtimecredentials.ValidID(w.credential.ID):
		d.status = &unready{reason: "RunnerCredentialMissing", message: "no Environment Runtime credential is issued for the next Pod"}
	default:
		d.action = launchPod
	}
	return d
}
