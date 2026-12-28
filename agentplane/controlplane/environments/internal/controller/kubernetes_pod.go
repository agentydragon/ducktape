package sandboxcontroller

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/podsetup"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The Pod setup mounts these volumes and runs commands in this container: cluster/cdk8s/agentplane/template_storage.py
// (STATE, WORKSPACE) and environment_pod.py (_EXECUTOR_CONTAINER_NAME).
const (
	setupStateVolume       = "state"
	setupWorkspaceVolume   = "workspace"
	setupExecutorContainer = "codex-executor"
)

// podSetupRetry bounds how long a corrected setup goes unnoticed: nothing watches its ConfigMap.
const podSetupRetry = time.Minute

// kubernetesPodStateVolume needs no setup, so a broken one cannot disturb an Environment that already runs.
func kubernetesPodStateVolume() templatespec.StateVolume {
	return templatespec.StateVolume{Name: setupStateVolume, Layout: templatespec.VolumeLayout{Type: templatespec.DirectoryTree}}
}

// kubernetesPodTemplate combines Agentplane's Pod setup with what the Environment's spec chose, in the form templates
// have, so both start the same way.
func (r *Reconciler) kubernetesPodTemplate(ctx context.Context, environment *environmentapi.Environment) (*recordstore.Template, *unready, error) {
	key := client.ObjectKey{Namespace: environment.Namespace, Name: r.PodSetup}
	pod, err := podsetup.Load(ctx, r.Kube.uncached, key)
	var invalid *podsetup.InvalidError
	if apierrors.IsNotFound(err) || errors.As(err, &invalid) {
		return nil, podSetupInvalid(err.Error()), nil
	}
	if err != nil {
		return nil, nil, err
	}
	executor := slices.IndexFunc(pod.Spec.Containers, func(c corev1.Container) bool { return c.Name == setupExecutorContainer })
	if executor < 0 {
		return nil, podSetupInvalid(fmt.Sprintf("Environment Pod setup has no %s container", setupExecutorContainer)), nil
	}
	pod.Spec.Containers[executor].Resources = *environment.Spec.KubernetesPod.Resources.DeepCopy()
	return &recordstore.Template{Name: key.Name, Spec: templatespec.EnvironmentTemplateSpec{
		Pod: pod, StateVolume: kubernetesPodStateVolume(),
		WorkspaceVolume: &templatespec.WorkspaceVolume{
			Name: setupWorkspaceVolume, Layout: templatespec.VolumeLayout{Type: templatespec.DirectoryTree},
		},
	}}, nil, nil
}

func podSetupInvalid(message string) *unready {
	return &unready{reason: "PodSetupInvalid", message: message, retryAfter: podSetupRetry}
}
