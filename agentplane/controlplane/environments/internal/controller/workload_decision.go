package sandboxcontroller

import (
	"fmt"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/runtimecredentials"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	corev1 "k8s.io/api/core/v1"
	kubevirtv1 "kubevirt.io/api/core/v1"
)

type workloadAction int

const (
	keepWorkload workloadAction = iota
	loadTemplate
	stopWorkload
	replaceIncarnation
	removeHaltedVM
	launchVM
	launchPod
)

type workloadDecision struct {
	action         workloadAction
	checkWorkspace bool
	status         *unready
}

// decideWorkload requests a template only when the current incarnation needs
// replacement, storage validation or a check for a lost Firecracker checkpoint.
func decideWorkload(sandbox *sandboxapi.Sandbox, w workload, running bool, gate *unready, template *recordstore.Template, kubeVirt bool) workloadDecision {
	if !running {
		return workloadDecision{action: stopWorkload}
	}
	pod := w.incarnation()
	sealed := pod != nil && sandboxQuiescedIncarnation(sandbox, string(pod.UID))
	ended := w.pod != nil && (w.pod.Status.Phase == corev1.PodSucceeded || w.pod.Status.Phase == corev1.PodFailed)
	if gate != nil && (sealed || ended) {
		return workloadDecision{status: gate}
	}

	// A cold boot after launcher loss could repeat external effects.
	missingPod := w.pod == nil && (sandbox.Status.Incarnation != nil || (sandbox.Status.RunnerCredential != nil && sandbox.Status.RunnerCredential.PodUID != ""))
	vmRunning := runtimecredentials.VMRunning(w.vm)
	checkWorkspace := gate == nil && (sealed || ended || (w.pod == nil && !vmRunning && w.vmi == nil))
	if template == nil && (missingPod || checkWorkspace) {
		return workloadDecision{action: loadTemplate}
	}
	if missingPod && template.Spec.Firecracker != nil {
		return workloadDecision{status: &unready{reason: "FirecrackerLauncherLost", message: "launcher Pod is missing; preserving the checkpoint for operator recovery"}}
	}

	d := workloadDecision{checkWorkspace: checkWorkspace}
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
	case template.Spec.VM != nil:
		if kubeVirt {
			d.action = launchVM
		} else {
			d.status = &unready{reason: "KubeVirtMissing", message: "the cluster does not serve KubeVirt's API, so a VM Sandbox cannot run"}
		}
	case w.vm != nil:
		if len(w.vm.Spec.DataVolumeTemplates) != 0 || slices.ContainsFunc(w.vm.Spec.Template.Spec.Volumes, func(v kubevirtv1.Volume) bool { return v.DataVolume != nil }) {
			d.status = layoutMismatch("a Pod transition cannot discard the retained VM's DataVolume disks")
		} else {
			d.action = removeHaltedVM
			d.status = &unready{reason: "Starting", message: fmt.Sprintf("VM %s is being deleted for the Pod template", w.vm.Name)}
		}
	case !runtimecredentials.ValidID(w.credential.ID):
		d.status = &unready{reason: "RunnerCredentialMissing", message: "no Environment Runtime credential is issued for the next Pod"}
	default:
		d.action = launchPod
	}
	return d
}
