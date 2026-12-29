package runtimeproxy

import (
	"context"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeproxy/forwarding"
	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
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
	environmentVMIAPIVer = "kubevirt.io/v1"
	environmentVMIKind   = "VirtualMachineInstance"
	phaseRunning         = "Running"
	phaseQuiescing       = "Quiescing"
	modeSuspended        = "Suspended"
	phaseCreate          = "Creating"
	phaseSuspend         = "Suspending"
	phaseTearDown        = "TearingDown"
)

type environmentView struct {
	identity    *identitypb.EnvironmentTarget
	phase       string
	incarnation *environmentapi.Incarnation
}

// environmentResolver reads current Environment records and checks the corresponding
// workloads only while the Kubernetes informer cache is healthy.
type environmentResolver struct {
	namespace string
	rows      *recordstore.Store
	objects   client.Reader
	health    *watchhealth.Health
}

func newEnvironmentResolver(namespace string, objects client.Reader, rows *recordstore.Store, health *watchhealth.Health) (*environmentResolver, error) {
	if health == nil || rows == nil || objects == nil {
		return nil, fmt.Errorf("Kubernetes cache, health and Environment records are required")
	}
	return &environmentResolver{namespace: namespace, rows: rows, objects: objects, health: health}, nil
}

func routingView(record *environmentapi.Environment) environmentView {
	return environmentView{
		identity: &identitypb.EnvironmentTarget{Namespace: record.Namespace, Name: record.Name, Uid: string(record.UID)},
		phase:    environmentPhase(record), incarnation: record.Status.Incarnation,
	}
}

func environmentPhase(resource *environmentapi.Environment) string {
	stage := resource.Status.StopStage
	incarnated := resource.Status.Incarnation != nil
	if resource.DeletionTimestamp != nil && !resource.DeletionTimestamp.IsZero() {
		if meta.IsStatusConditionTrue(resource.Status.Conditions, environmentapi.ConditionQuiesced) || stage == observedstate.StopStageDeleting {
			return phaseTearDown
		}
		return phaseQuiescing
	}
	if resource.Status.OperatingMode == "" {
		return ""
	}
	if resource.Status.OperatingMode == environmentapi.OperatingModeRunning {
		if incarnated {
			return phaseRunning
		}
		return phaseCreate
	}
	if resource.Status.OperatingMode != environmentapi.OperatingModeSuspended {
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
func (r *environmentResolver) destination(ctx context.Context, environmentUID string, writes, allowSuspending bool) (environmentView, error) {
	record, err := r.record(ctx, environmentUID)
	if err != nil {
		return environmentView{}, err
	}
	return r.readyDestination(ctx, record, writes, allowSuspending)
}

func (r *environmentResolver) record(ctx context.Context, environmentUID string) (*environmentapi.Environment, error) {
	if environmentUID == "" {
		return nil, status.Error(codes.InvalidArgument, "environment UID is required")
	}
	if !r.health.Available() {
		return nil, status.Error(codes.Unavailable, "Environment inventory is not synchronized")
	}
	record, err := r.rows.GetByUID(ctx, r.namespace, environmentUID)
	if errors.Is(err, recordstore.ErrNotFound) {
		return nil, status.Error(codes.NotFound, "environment not found")
	}
	if err != nil {
		return nil, fmt.Errorf("resolve environment UID: %w", err)
	}
	return record, nil
}

func (r *environmentResolver) readyDestination(ctx context.Context, record *environmentapi.Environment, writes, allowSuspending bool) (environmentView, error) {
	view := routingView(record)
	span := trace.SpanFromContext(ctx)
	span.SetAttributes(
		attribute.String("environment.phase", view.phase),
		attribute.Bool("runtime.proxy.allow_suspending", allowSuspending),
	)
	if view.incarnation != nil {
		span.SetAttributes(attribute.String("environment.incarnation_uid", view.incarnation.UID))
	}
	if view.phase == modeSuspended || view.phase == phaseSuspend && !allowSuspending {
		return environmentView{}, forwarding.EnvironmentUnavailable(executorpb.ExecutionEnvironmentFailure_STATE_SUSPENDED)
	}
	if view.phase == phaseCreate {
		return environmentView{}, forwarding.EnvironmentUnavailable(executorpb.ExecutionEnvironmentFailure_STATE_STARTING)
	}
	if view.phase == phaseTearDown || writes && view.phase == phaseQuiescing {
		return environmentView{}, forwarding.EnvironmentUnavailable(executorpb.ExecutionEnvironmentFailure_STATE_QUIESCING)
	}
	if view.phase != phaseRunning && view.phase != phaseQuiescing && !(allowSuspending && view.phase == phaseSuspend) {
		return environmentView{}, status.Error(codes.Unavailable, "destination unavailable; no offline admission")
	}
	if view.incarnation == nil {
		return environmentView{}, forwarding.EnvironmentUnavailable(executorpb.ExecutionEnvironmentFailure_STATE_STARTING)
	}
	var pod corev1.Pod
	err := r.objects.Get(ctx, client.ObjectKey{Namespace: r.namespace, Name: view.incarnation.Name}, &pod)
	if apierrors.IsNotFound(err) {
		return environmentView{}, forwarding.EnvironmentUnavailable(executorpb.ExecutionEnvironmentFailure_STATE_NOT_READY)
	}
	if err != nil {
		return environmentView{}, fmt.Errorf("read Environment Runtime Pod: %w", err)
	}
	podReady := podIsReadyForEnvironment(&pod, view)
	span.SetAttributes(attribute.Bool("runtime.proxy.pod_ready", podReady))
	if !podReady {
		return environmentView{}, forwarding.EnvironmentUnavailable(executorpb.ExecutionEnvironmentFailure_STATE_NOT_READY)
	}
	return view, nil
}

func podIsReadyForEnvironment(pod *corev1.Pod, environment environmentView) bool {
	if pod == nil || pod.UID == "" || string(pod.UID) != environment.incarnation.UID || pod.Namespace != environment.identity.Namespace ||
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
	// A virt-launcher Pod is its VMI's, which runtimeDestination follows to the Environment's VM; any other Pod of the
	// Environment carries its UID label.
	if owner := metav1.GetControllerOf(pod); owner != nil && owner.APIVersion == environmentVMIAPIVer && owner.Kind == environmentVMIKind {
		return pod.Labels[reference.EnvironmentLabel] == environment.identity.Name
	}
	return pod.Labels[reference.EnvironmentLabel] == environment.identity.Name && pod.Labels[reference.EnvironmentUIDLabel] == environment.identity.Uid
}
