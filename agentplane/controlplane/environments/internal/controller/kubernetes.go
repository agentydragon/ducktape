package controller

import (
	"context"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// KubernetesBackend owns cluster operations for the Environment controller.
// The manager client reads watched objects. Ownership checks on potentially
// unlabelled resources must use the uncached API reader.
type KubernetesBackend struct {
	rows     *recordstore.Store
	client   client.Client
	uncached client.Reader
	kubeVirt bool
}

func NewKubernetesBackend(managed client.Client, uncached client.Reader, kubeVirt bool, rows *recordstore.Store) KubernetesBackend {
	return KubernetesBackend{rows: rows, client: managed, uncached: uncached, kubeVirt: kubeVirt}
}

// deleteUnscheduled must conflict if the scheduler bound the Pod after observation.
func (k *KubernetesBackend) deleteUnscheduled(ctx context.Context, pod *corev1.Pod) error {
	uid, version := pod.UID, pod.ResourceVersion
	return client.IgnoreNotFound(k.client.Delete(ctx, pod, client.Preconditions{UID: &uid, ResourceVersion: &version}))
}

func (k *KubernetesBackend) createPod(ctx context.Context, environment *environmentapi.Environment, template *recordstore.Template, credential requester.Issued) (*corev1.Pod, *unready, error) {
	pod, blocked := render(environment, template, credential)
	if blocked != nil {
		return nil, blocked, nil
	}
	if err := k.createChild(ctx, environment, "Pod", pod); err != nil {
		if apierrors.IsAlreadyExists(err) {
			// A Pod this Environment does not control holds the name.
			return nil, &unready{reason: "PodConflict", message: fmt.Sprintf("Pod %s exists and is not this Environment's", pod.Name)}, nil
		}
		return nil, nil, err
	}
	return pod, nil, nil
}
