package runtimeproxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeproxy/forwarding"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// runtimeDestination derives the Environment identity and address from its active Environment Runtime workload.
func (g *Server) runtimeDestination(ctx context.Context, environment *environmentapi.Environment) (forwarding.Destination, error) {
	ref := environment.Status.Incarnation
	if ref == nil {
		return forwarding.Destination{}, status.Error(codes.Unavailable, "Environment has no Environment Runtime incarnation")
	}
	var pod corev1.Pod
	if err := g.readWorkload(ctx, environment.Namespace, ref.Name, &pod); err != nil {
		return forwarding.Destination{}, err
	}
	view := routingView(environment)
	if !podIsReadyForEnvironment(&pod, view) || pod.Status.PodIP == "" {
		return forwarding.Destination{}, status.Error(codes.Unavailable, "Environment Runtime Pod is unavailable")
	}
	credentialID := pod.Labels[environmentapi.EnvironmentRuntimeCredentialMetadataKey]
	if owner := metav1.GetControllerOf(&pod); owner != nil && owner.APIVersion == environmentVMIAPIVer && owner.Kind == environmentVMIKind {
		var vmi kubevirtv1.VirtualMachineInstance
		if err := g.readWorkload(ctx, pod.Namespace, owner.Name, &vmi); err != nil {
			return forwarding.Destination{}, err
		}
		if vmi.UID != owner.UID || !vmi.DeletionTimestamp.IsZero() || vmi.Labels[reference.EnvironmentUIDLabel] != string(environment.UID) {
			return forwarding.Destination{}, status.Error(codes.PermissionDenied, "Environment workload VM incarnation changed")
		}
		vmOwner := metav1.GetControllerOf(&vmi)
		if vmOwner == nil || vmOwner.APIVersion != environmentVMIAPIVer || vmOwner.Kind != "VirtualMachine" || vmOwner.Name != environment.Name {
			return forwarding.Destination{}, status.Error(codes.PermissionDenied, "workload VMI is not owned by its Environment VM")
		}
		var vm kubevirtv1.VirtualMachine
		if err := g.readWorkload(ctx, pod.Namespace, vmOwner.Name, &vm); err != nil {
			return forwarding.Destination{}, err
		}
		if vm.UID != vmOwner.UID || vm.Labels[reference.EnvironmentUIDLabel] != string(environment.UID) {
			return forwarding.Destination{}, status.Error(codes.PermissionDenied, "workload VM is not owned by its Environment")
		}
		credentialID = vmi.Labels[environmentapi.EnvironmentRuntimeCredentialMetadataKey]
	}
	var uri string
	if g.config.RunnerSecurity.Mode == peertls.MutualTLS {
		var err error
		uri, err = workloadid.ID{Namespace: environment.Namespace, Name: environment.Name, CredentialID: credentialID}.URI()
		if err != nil {
			return forwarding.Destination{}, err
		}
	}
	return forwarding.Destination{
		Identity: view.identity, PodUID: ref.UID, PeerURI: uri,
		Target: net.JoinHostPort(pod.Status.PodIP, strconv.Itoa(environmentapi.EnvironmentRuntimeServicePort)),
	}, nil
}

// readWorkload reads one object used to route to an Environment's Environment Runtime. A missing object
// means that route is unavailable; any other failure is retried.
func (g *Server) readWorkload(ctx context.Context, namespace, name string, object client.Object) error {
	err := g.objects.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, object)
	if apierrors.IsNotFound(err) {
		return status.Errorf(codes.Unavailable, "Environment Runtime workload %T is gone", object)
	}
	if err != nil {
		return fmt.Errorf("read Environment Runtime workload %T: %w", object, err)
	}
	return nil
}

// validateRuntimeDestination rechecks the workload on every Environment Runtime heartbeat, independently of
// transport authentication. Cached reads reject replaced workloads locally; the Runtime checks
// Environment UID, incarnation and boot ID on every forwarded call, including from a stale replica.
func (g *Server) validateRuntimeDestination(ctx context.Context, expected forwarding.Destination) error {
	if expected.Identity.Namespace != g.config.Namespace {
		return status.Error(codes.PermissionDenied, "Environment Runtime is outside the Environments namespace")
	}
	environment, err := g.environments.rows.Get(ctx, client.ObjectKey{Namespace: expected.Identity.Namespace, Name: expected.Identity.Name})
	if errors.Is(err, recordstore.ErrNotFound) {
		return status.Error(codes.Unavailable, "Environment is gone")
	}
	if err != nil {
		return err
	}
	if string(environment.UID) != expected.Identity.Uid {
		return status.Error(codes.PermissionDenied, "Environment incarnation was replaced")
	}
	current, err := g.runtimeDestination(ctx, environment)
	if err != nil {
		return err
	}
	if !proto.Equal(current.Identity, expected.Identity) || current.PodUID != expected.PodUID || current.PeerURI != expected.PeerURI {
		return status.Error(codes.PermissionDenied, "Environment Runtime incarnation or credential changed")
	}
	return nil
}
