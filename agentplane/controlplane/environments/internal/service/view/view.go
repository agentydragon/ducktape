package view

import (
	"encoding/json"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	kubernetespb "github.com/agentydragon/ducktape/agentplane/proto/kubernetes"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	environmentlifecyclepb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func environmentView(resource *environmentapi.Environment, pod *corev1.Pod) (*environmentpb.EnvironmentDescriptor, error) {
	configuration := &environmentpb.EnvironmentConfiguration{
		Template: resource.Spec.Template, WakeOnSend: resource.Spec.WakeOnSend, InboxTags: resource.Spec.InboxTags,
		Running: resource.Spec.Running, HarnessStoreUid: resource.Spec.HarnessStoreUID,
	}
	if pod := resource.Spec.KubernetesPod; pod != nil {
		configuration.Spec = &environmentpb.EnvironmentSpec{
			Workspace:       &environmentpb.WorkspaceSource{Source: &environmentpb.WorkspaceSource_VolumeUid{VolumeUid: resource.Spec.WorkspaceVolumeUID}},
			HarnessStoreUid: resource.Spec.HarnessStoreUID,
			Backend:         &environmentpb.EnvironmentSpec_KubernetesPod{KubernetesPod: pod.Message()},
		}
	}
	observedState := &environmentpb.EnvironmentObservedState{
		Phase: environmentPhase(resource), StopStage: string(resource.Status.StopStage),
		AutosuspendBlockers: make([]*environmentlifecyclepb.AutosuspendBlocker, 0, len(resource.Status.IdleSuspendBlockers)),
	}
	diagnostics := &environmentpb.KubernetesDiagnostics{}
	view := &environmentpb.EnvironmentDescriptor{
		Uid: string(resource.UID), Name: resource.Name,
		Configuration: configuration, ObservedState: observedState, KubernetesDiagnostics: diagnostics,
	}
	if ref := resource.Spec.Identity; ref != nil {
		view.IdentityName = &ref.Name
		if ref.UID != "" {
			view.IdentityUid = &ref.UID
		}
	}
	observedState.Readiness = &environmentpb.Readiness{State: environmentpb.ReadinessState_READINESS_STATE_NOT_READY}
	if condition := meta.FindStatusCondition(resource.Status.Conditions, environmentapi.ConditionReady); condition != nil {
		observedState.Readiness.Reason, observedState.Readiness.Detail = condition.Reason, condition.Message
		if condition.Status == metav1.ConditionTrue {
			observedState.Readiness.State = environmentpb.ReadinessState_READINESS_STATE_READY
		}
	} else {
		observedState.Readiness.Reason = "ReadyConditionUnavailable"
	}
	if resource.Status.Incarnation != nil {
		observedState.RuntimeIncarnationName = resource.Status.Incarnation.Name
		observedState.RuntimeIncarnationUid = resource.Status.Incarnation.UID
	}
	for _, blocker := range resource.Status.IdleSuspendBlockers {
		observedState.AutosuspendBlockers = append(observedState.AutosuspendBlockers, &environmentlifecyclepb.AutosuspendBlocker{
			Reason: string(blocker.Reason), SessionId: blocker.SessionID,
		})
	}
	if !resource.CreationTimestamp.IsZero() {
		observedState.CreatedAt = timestamppb.New(resource.CreationTimestamp.Time)
	}
	if resource.DeletionTimestamp != nil {
		observedState.DeletionRequestedAt = timestamppb.New(resource.DeletionTimestamp.Time)
	}
	configuration.Preset = resource.Preset
	if resource.Status.OperatingMode != "" {
		switch resource.Status.OperatingMode {
		case environmentapi.OperatingModeRunning:
			observedState.OperatingMode = environmentpb.OperatingMode_OPERATING_MODE_RUNNING
		case environmentapi.OperatingModeSuspended:
			observedState.OperatingMode = environmentpb.OperatingMode_OPERATING_MODE_SUSPENDED
		}
	}
	if resource.Status.SuspendedBy != nil {
		suspendedBy := string(*resource.Status.SuspendedBy)
		observedState.SuspendedBy = &suspendedBy
	}
	if resource.Status.IdleSuspendAt != nil {
		observedState.IdleSuspendAt = timestamppb.New(resource.Status.IdleSuspendAt.Time)
	}
	if resource.Spec.IdleSuspendAfter != nil {
		configuration.IdleSuspendAfter = durationpb.New(resource.Spec.IdleSuspendAfter.Duration)
	}
	observedState.QuiescedIncarnationUid = resource.Status.QuiescedIncarnation
	observedState.SuspendedAtWakeGeneration = resource.Status.SuspendedAtWakeGeneration
	if credential := resource.Status.RunnerCredential; credential != nil {
		kind := string(credential.Kind)
		observedState.RunnerCredentialKind = &kind
	}
	if volumes := resource.Status.Volumes; volumes != nil && volumes.Workspace != nil {
		workspace := volumes.Workspace
		observedState.WorkspaceBinding = &environmentpb.WorkspaceBinding{
			Name: workspace.Name, Uid: workspace.UID, LayoutType: string(workspace.Layout.Type), Filesystem: workspace.Layout.Filesystem,
		}
	}
	for _, condition := range resource.Status.Conditions {
		fact := &environmentpb.EnvironmentCondition{
			Type: condition.Type, Status: string(condition.Status), Reason: condition.Reason,
			Message: condition.Message, ObservedGeneration: condition.ObservedGeneration,
		}
		if !condition.LastTransitionTime.IsZero() {
			fact.LastTransitionTime = timestamppb.New(condition.LastTransitionTime.Time)
		}
		observedState.Conditions = append(observedState.Conditions, fact)
	}
	if pod != nil && resource.Status.Incarnation != nil && string(pod.UID) == resource.Status.Incarnation.UID {
		projection, err := environmentPodView(pod)
		if err != nil {
			return nil, err
		}
		diagnostics.Pod = projection
	}
	return view, nil
}

// View projects one Sandbox and its Pod only when the Pod is the Sandbox's currently reported
// incarnation.
func View(resource *environmentapi.Environment, pod *corev1.Pod) (*environmentpb.EnvironmentDescriptor, error) {
	if resource == nil {
		return nil, fmt.Errorf("Sandbox is required")
	}
	incarnation := resource.Status.Incarnation
	if pod != nil && (incarnation == nil || pod.Name != incarnation.Name || pod.Namespace != resource.Namespace ||
		string(pod.UID) != incarnation.UID) {
		pod = nil
	}
	return environmentView(resource, pod)
}

func environmentPodView(pod *corev1.Pod) (*environmentpb.EnvironmentPod, error) {
	view := &environmentpb.EnvironmentPod{
		Name: pod.Name, Namespace: pod.Namespace, Uid: string(pod.UID),
		Deleting: pod.DeletionTimestamp != nil,
	}
	if pod.Spec.NodeName != "" {
		nodeName := pod.Spec.NodeName
		view.NodeName = &nodeName
	}
	for _, owner := range pod.OwnerReferences {
		view.OwnerReferences = append(view.OwnerReferences, &kubernetespb.OwnerReference{
			ApiVersion: owner.APIVersion, Kind: owner.Kind, Name: owner.Name,
			Uid: string(owner.UID), Controller: owner.Controller != nil && *owner.Controller,
		})
	}
	statusValue, err := podStatusValue(pod.Status)
	if err != nil {
		return nil, fmt.Errorf("marshal Pod status: %w", err)
	}
	view.Status, err = structpb.NewStruct(statusValue)
	if err != nil {
		return nil, fmt.Errorf("encode Pod status: %w", err)
	}
	return view, nil
}

func environmentPhase(resource *environmentapi.Environment) environmentpb.EnvironmentPhase {
	if resource.DeletionTimestamp != nil {
		sealed := resource.Status.StopStage == observedstate.StopStageDeleting
		for _, condition := range resource.Status.Conditions {
			if condition.Type == environmentapi.ConditionQuiesced && condition.Status == metav1.ConditionTrue {
				sealed = true
			}
		}
		if sealed {
			return environmentpb.EnvironmentPhase_ENVIRONMENT_PHASE_TEARING_DOWN
		}
		return environmentpb.EnvironmentPhase_ENVIRONMENT_PHASE_QUIESCING
	}
	incarnated := resource.Status.Incarnation != nil
	switch resource.Status.OperatingMode {
	case environmentapi.OperatingModeRunning:
		if incarnated {
			return environmentpb.EnvironmentPhase_ENVIRONMENT_PHASE_RUNNING
		}
		return environmentpb.EnvironmentPhase_ENVIRONMENT_PHASE_CREATING
	case environmentapi.OperatingModeSuspended:
		if !incarnated || resource.Status.StopStage == observedstate.StopStageStopped {
			return environmentpb.EnvironmentPhase_ENVIRONMENT_PHASE_SUSPENDED
		}
		if resource.Status.StopStage == observedstate.StopStageQuiescing {
			return environmentpb.EnvironmentPhase_ENVIRONMENT_PHASE_QUIESCING
		}
		return environmentpb.EnvironmentPhase_ENVIRONMENT_PHASE_SUSPENDING
	default:
		return environmentpb.EnvironmentPhase_ENVIRONMENT_PHASE_UNSPECIFIED
	}
}

func podStatusValue(value corev1.PodStatus) (map[string]any, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var object map[string]any
	if err := json.Unmarshal(encoded, &object); err != nil {
		return nil, err
	}
	if object == nil {
		return map[string]any{}, nil
	}
	return object, nil
}
