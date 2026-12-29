package sandboxcontroller

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/kubernetessetup"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The setups mount or attach these volumes, and the Pod setup runs commands in this container:
// cluster/cdk8s/agentplane/template_storage.py (STATE, WORKSPACE) and environment_pod.py (_EXECUTOR_CONTAINER_NAME).
const (
	setupStateVolume       = "state"
	setupWorkspaceVolume   = "workspace"
	setupExecutorContainer = "codex-executor"
)

// setupRetry bounds how long a corrected setup goes unnoticed: nothing watches the ConfigMaps.
const setupRetry = time.Minute

// typedStateVolume needs no setup, so a broken one cannot disturb an Environment that already runs.
func typedStateVolume(backend *environmentapi.Backend) templatespec.StateVolume {
	return templatespec.StateVolume{Name: setupStateVolume, Layout: backend.StateLayout()}
}

// typedTemplate combines Agentplane's setup with what the Environment's spec chose, in the form templates have, so
// both start the same way.
func (r *Reconciler) typedTemplate(ctx context.Context, namespace string, backend *environmentapi.Backend) (*recordstore.Template, *unready, error) {
	workspace := &templatespec.WorkspaceVolume{Name: setupWorkspaceVolume, Layout: backend.WorkspaceLayout()}
	spec := templatespec.EnvironmentTemplateSpec{StateVolume: typedStateVolume(backend), WorkspaceVolume: workspace}
	name := r.PodSetup
	var err error
	if backend.KubernetesVM != nil {
		if name = r.VMSetup; name == "" {
			return nil, setupInvalid("this deployment has no VMs"), nil
		}
		// The Volume's own claim is attached; the template form still states its mode.
		block := corev1.PersistentVolumeBlock
		workspace.Claim.VolumeMode = &block
		spec.VM, err = kubernetessetup.LoadVM(ctx, r.Kube.uncached, client.ObjectKey{Namespace: namespace, Name: name})
	} else {
		spec.Pod, err = kubernetessetup.LoadPod(ctx, r.Kube.uncached, client.ObjectKey{Namespace: namespace, Name: name})
	}
	var invalid *kubernetessetup.InvalidError
	if apierrors.IsNotFound(err) || errors.As(err, &invalid) {
		return nil, setupInvalid(err.Error()), nil
	}
	if err != nil {
		return nil, nil, err
	}
	if pod := backend.KubernetesPod; pod != nil {
		executor := slices.IndexFunc(spec.Pod.Spec.Containers, func(c corev1.Container) bool { return c.Name == setupExecutorContainer })
		if executor < 0 {
			return nil, setupInvalid(fmt.Sprintf("the Pod setup has no %s container", setupExecutorContainer)), nil
		}
		spec.Pod.Spec.Containers[executor].Resources = *pod.Resources.DeepCopy()
	}
	return &recordstore.Template{Name: name, Spec: spec}, nil, nil
}

func setupInvalid(message string) *unready {
	return &unready{reason: "SetupInvalid", message: message, retryAfter: setupRetry}
}
