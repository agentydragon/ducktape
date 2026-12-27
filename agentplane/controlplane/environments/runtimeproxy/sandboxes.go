package runtimeproxy

import (
	"context"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sandboxreader"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	sandboxVMIAPIVer = "kubevirt.io/v1"
	sandboxVMIKind   = "VirtualMachineInstance"
	phaseRunning     = "Running"
	phaseQuiescing   = "Quiescing"
	modeSuspended    = "Suspended"
	phaseCreate      = "Creating"
	phaseSuspend     = "Suspending"
	phaseTearDown    = "TearingDown"
)

type sandboxView struct {
	identity    *sandboxreader.Identity
	phase       string
	incarnation *sandboxapi.Incarnation
}

// sandboxResolver reads current Sandbox records and checks the corresponding
// workloads only while the Kubernetes informer cache is healthy.
type sandboxResolver struct {
	namespace string
	rows      *recordstore.Store
	sandboxes *sandboxreader.Reader
	objects   client.Reader
	health    *watchhealth.Health
}

func newSandboxResolver(namespace string, objects client.Reader, rows *recordstore.Store, health *watchhealth.Health, identities auth.IdentityUIDReader) (*sandboxResolver, error) {
	if health == nil || rows == nil || objects == nil {
		return nil, fmt.Errorf("Kubernetes cache, health and Sandbox records are required")
	}
	sandboxes, err := sandboxreader.New(namespace, rows, identities)
	if err != nil {
		return nil, err
	}
	return &sandboxResolver{namespace: namespace, rows: rows, sandboxes: sandboxes, objects: objects, health: health}, nil
}

func routingView(view sandboxreader.View) sandboxView {
	return sandboxView{identity: view.Identity, phase: sandboxPhase(view.Resource), incarnation: view.Resource.Status.Incarnation}
}

func unavailable(err error) error {
	if err == nil {
		return nil
	}
	if rpcStatus, ok := status.FromError(err); ok && rpcStatus.Code() != codes.Unknown {
		return err
	}
	return status.Error(codes.Unavailable, "Sandbox or Environment Runtime routing is unavailable")
}

type executionEnvironmentUnavailableError struct {
	state executorpb.ExecutionEnvironmentFailure_State
	code  codes.Code
	msg   string
}

func (e *executionEnvironmentUnavailableError) Error() string { return e.msg }

func (e *executionEnvironmentUnavailableError) GRPCStatus() *status.Status {
	return status.New(e.code, e.msg)
}

func environmentUnavailable(state executorpb.ExecutionEnvironmentFailure_State) *executionEnvironmentUnavailableError {
	switch state {
	case executorpb.ExecutionEnvironmentFailure_STATE_SUSPENDED,
		executorpb.ExecutionEnvironmentFailure_STATE_STARTING,
		executorpb.ExecutionEnvironmentFailure_STATE_NOT_READY:
		return &executionEnvironmentUnavailableError{
			state: state, code: codes.Unavailable, msg: "destination unavailable; no offline admission",
		}
	case executorpb.ExecutionEnvironmentFailure_STATE_QUIESCING:
		return &executionEnvironmentUnavailableError{
			state: state, code: codes.FailedPrecondition, msg: "Environment Runtime or Sandbox state refused the request",
		}
	case executorpb.ExecutionEnvironmentFailure_STATE_CONTROL_ROUTE_UNAVAILABLE:
		return &executionEnvironmentUnavailableError{
			state: state, code: codes.Unavailable, msg: "Sandbox Environment Runtime control route is unavailable",
		}
	default:
		return nil
	}
}

func sandboxPhase(resource *sandboxapi.Sandbox) string {
	stage := resource.Status.StopStage
	incarnated := resource.Status.Incarnation != nil
	if resource.DeletionTimestamp != nil && !resource.DeletionTimestamp.IsZero() {
		if meta.IsStatusConditionTrue(resource.Status.Conditions, sandboxapi.ConditionQuiesced) || stage == observedstate.StopStageDeleting {
			return phaseTearDown
		}
		return phaseQuiescing
	}
	if resource.Status.OperatingMode == "" {
		return ""
	}
	if resource.Status.OperatingMode == sandboxapi.OperatingModeRunning {
		if incarnated {
			return phaseRunning
		}
		return phaseCreate
	}
	if resource.Status.OperatingMode != sandboxapi.OperatingModeSuspended {
		return ""
	}
	if !incarnated || stage == observedstate.StopStageStopped {
		return modeSuspended
	}
	if stage == observedstate.StopStageQuiescing {
		return phaseQuiescing
	}
	return phaseSuspend
}

// allowSuspending admits the controller's Quiesce through a held suspend: the controller calls it
// right after publishing `Quiescing`, while this replica can still read the prior `Suspending`
// snapshot, which otherwise returned UNAVAILABLE until the controller's one-minute retry.
func (r *sandboxResolver) destination(ctx context.Context, environmentUID string, writes, allowSuspending bool) (sandboxView, error) {
	if environmentUID == "" {
		return sandboxView{}, status.Error(codes.InvalidArgument, "environment UID is required")
	}
	if !r.health.Available() {
		return sandboxView{}, status.Error(codes.Unavailable, "Sandbox inventory is not synchronized")
	}
	record, err := r.rows.GetByUID(ctx, r.namespace, environmentUID)
	if errors.Is(err, recordstore.ErrNotFound) {
		return sandboxView{}, status.Error(codes.NotFound, "environment not found")
	}
	if err != nil {
		return sandboxView{}, fmt.Errorf("resolve environment UID: %w", err)
	}
	view := routingView(sandboxreader.View{Identity: &sandboxreader.Identity{Namespace: record.Namespace, Name: record.Name, Uid: string(record.UID)}, Resource: record})
	span := trace.SpanFromContext(ctx)
	span.SetAttributes(
		attribute.String("sandbox.phase", view.phase),
		attribute.Bool("runtime.proxy.allow_suspending", allowSuspending),
	)
	if view.incarnation != nil {
		span.SetAttributes(attribute.String("sandbox.incarnation_uid", view.incarnation.UID))
	}
	if view.phase == modeSuspended || view.phase == phaseSuspend && !allowSuspending {
		return sandboxView{}, environmentUnavailable(executorpb.ExecutionEnvironmentFailure_STATE_SUSPENDED)
	}
	if view.phase == phaseCreate {
		return sandboxView{}, environmentUnavailable(executorpb.ExecutionEnvironmentFailure_STATE_STARTING)
	}
	if view.phase == phaseTearDown || writes && view.phase == phaseQuiescing {
		return sandboxView{}, environmentUnavailable(executorpb.ExecutionEnvironmentFailure_STATE_QUIESCING)
	}
	if view.phase != phaseRunning && view.phase != phaseQuiescing && !(allowSuspending && view.phase == phaseSuspend) {
		return sandboxView{}, status.Error(codes.Unavailable, "destination unavailable; no offline admission")
	}
	if view.incarnation == nil {
		return sandboxView{}, environmentUnavailable(executorpb.ExecutionEnvironmentFailure_STATE_STARTING)
	}
	var pod corev1.Pod
	err = r.objects.Get(ctx, client.ObjectKey{Namespace: r.namespace, Name: view.incarnation.Name}, &pod)
	if apierrors.IsNotFound(err) {
		return sandboxView{}, environmentUnavailable(executorpb.ExecutionEnvironmentFailure_STATE_NOT_READY)
	}
	if err != nil {
		return sandboxView{}, fmt.Errorf("read Sandbox Environment Runtime Pod: %w", err)
	}
	podReady := podIsReadyForSandbox(&pod, view)
	span.SetAttributes(attribute.Bool("runtime.proxy.pod_ready", podReady))
	if !podReady {
		return sandboxView{}, environmentUnavailable(executorpb.ExecutionEnvironmentFailure_STATE_NOT_READY)
	}
	return view, nil
}

func podIsReadyForSandbox(pod *corev1.Pod, sandbox sandboxView) bool {
	if pod == nil || pod.UID == "" || string(pod.UID) != sandbox.incarnation.UID || pod.Namespace != sandbox.identity.Namespace ||
		pod.DeletionTimestamp != nil && !pod.DeletionTimestamp.IsZero() || pod.Status.Phase != corev1.PodRunning {
		return false
	}
	ready := false
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue {
			ready = true
		}
	}
	if !ready {
		return false
	}
	// A virt-launcher Pod is its VMI's, which runtimeDestination follows to the Sandbox's VM; any other Pod of the
	// Sandbox carries its UID label.
	if owner := metav1.GetControllerOf(pod); owner != nil && owner.APIVersion == sandboxVMIAPIVer && owner.Kind == sandboxVMIKind {
		return pod.Labels[reference.SandboxLabel] == sandbox.identity.Name
	}
	return pod.Labels[reference.SandboxLabel] == sandbox.identity.Name && pod.Labels[reference.SandboxUIDLabel] == sandbox.identity.Uid
}
