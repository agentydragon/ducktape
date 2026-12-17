package sandboxcontroller

import (
	"context"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/environments/workloadtype"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// KubernetesBackend owns cluster operations for the Environment controller.
// The manager client reads watched objects. Ownership checks on potentially
// unlabelled resources must use the uncached API reader.
type KubernetesBackend struct {
	client    client.Client
	uncached  client.Reader
	kubeVirt  bool
	workloads workloadtype.Policy
}

func NewKubernetesBackend(managed client.Client, uncached client.Reader, kubeVirt bool, policies ...workloadtype.Policy) KubernetesBackend {
	policy := workloadtype.Policy{
		Managed: []workloadtype.Type{workloadtype.Pod, workloadtype.KubeVirtVM, workloadtype.Firecracker},
		Enabled: []workloadtype.Type{workloadtype.Pod, workloadtype.KubeVirtVM, workloadtype.Firecracker},
		Readiness: map[workloadtype.Type]workloadtype.Readiness{
			workloadtype.KubeVirtVM: {Available: kubeVirt, Reason: "KubeVirtMissing", Message: "KubeVirt VM and VMI APIs are not served"},
		},
	}
	if len(policies) == 1 {
		policy = policies[0]
	}
	return KubernetesBackend{client: managed, uncached: uncached, kubeVirt: kubeVirt, workloads: policy}
}

// deleteUnscheduled must conflict if the scheduler bound the Pod after observation.
func (k *KubernetesBackend) deleteUnscheduled(ctx context.Context, pod *corev1.Pod) error {
	uid, version := pod.UID, pod.ResourceVersion
	return client.IgnoreNotFound(k.client.Delete(ctx, pod, client.Preconditions{UID: &uid, ResourceVersion: &version}))
}

func (k *KubernetesBackend) createPod(ctx context.Context, sandbox *sandboxapi.Sandbox, template *recordstore.Template, credential requester.Issued) (*corev1.Pod, *unready, error) {
	pod, blocked := render(sandbox, template, credential)
	if blocked != nil {
		return nil, blocked, nil
	}
	if err := k.client.Create(ctx, pod); err != nil {
		if apierrors.IsAlreadyExists(err) {
			// A Pod this Sandbox does not control holds the name.
			return nil, &unready{reason: "PodConflict", message: fmt.Sprintf("Pod %s exists and is not this Sandbox's", pod.Name)}, nil
		}
		return nil, nil, err
	}
	return pod, nil, nil
}
