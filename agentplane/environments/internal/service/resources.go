package service

import (
	"context"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/resourcemetrics"
	"github.com/agentydragon/ducktape/agentplane/environments/templatespec"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
)

const (
	available              = environmentpb.ResourceStatus_RESOURCE_STATUS_AVAILABLE
	unavailableResources   = environmentpb.ResourceStatus_RESOURCE_STATUS_UNAVAILABLE
	notConfigured          = environmentpb.ResourceStatus_RESOURCE_STATUS_NOT_CONFIGURED
	resourceTargetNotFound = environmentpb.ResourceStatus_RESOURCE_STATUS_NOT_FOUND
)

func checkResourceCaller(ctx context.Context) error {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return err
	}
	if peer, ok := admission.(auth.ServiceAdmission); !ok || peer.Caller.SPIFFEID != peertls.AppURI {
		return status.Error(codes.PermissionDenied, "resource diagnostics require the App service peer")
	}
	return nil
}

func (s *Service) GetEnvironmentResources(ctx context.Context, request *environmentpb.GetEnvironmentRequest) (*environmentpb.EnvironmentResources, error) {
	if err := checkResourceCaller(ctx); err != nil {
		return nil, err
	}
	target, err := s.requestTarget(ctx, request)
	if err != nil {
		return nil, err
	}
	series := s.currentResourceMetrics(ctx)
	return s.environmentResources(ctx, target, series)
}

func (s *Service) BatchGetEnvironmentResourceSummaries(ctx context.Context, request *environmentpb.BatchGetEnvironmentResourceSummariesRequest) (*environmentpb.BatchGetEnvironmentResourceSummariesResponse, error) {
	if err := checkResourceCaller(ctx); err != nil {
		return nil, err
	}
	targets := request.GetTargets()
	if uids := request.GetEnvironmentUids(); len(uids) > 0 {
		if len(targets) > 0 || len(uids) > 100 {
			return nil, status.Error(codes.InvalidArgument, "supply only one list of 1..100 Environment UIDs")
		}
		for _, uid := range uids {
			targets = append(targets, &identitypb.EnvironmentTarget{Uid: uid})
		}
	}
	if selectors := request.GetEnvironments(); len(selectors) > 0 {
		if len(targets) > 0 || len(selectors) > 100 {
			return nil, status.Error(codes.InvalidArgument, "supply only one list of 1..100 Environment selectors")
		}
		for _, selector := range selectors {
			targets = append(targets, &identitypb.EnvironmentTarget{Uid: selector.GetUid()})
		}
	}
	if len(targets) == 0 || len(targets) > 100 {
		return nil, status.Error(codes.InvalidArgument, "1..100 targets are required")
	}
	for _, target := range targets {
		if target.GetUid() == "" {
			return nil, status.Error(codes.InvalidArgument, "target UIDs are required")
		}
	}
	series := s.currentResourceMetrics(ctx)
	result := &environmentpb.BatchGetEnvironmentResourceSummariesResponse{}
	for _, target := range targets {
		if ctx.Err() != nil {
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		summary := &environmentpb.EnvironmentResourceSummary{Target: target, Status: resourceTargetNotFound}
		resolved, err := s.exactTarget(ctx, target)
		if err != nil && status.Code(err) != codes.NotFound {
			return nil, err
		}
		if err == nil {
			target = resolved
			summary.Target = resolved
			details, err := s.environmentResources(ctx, target, series)
			switch status.Code(err) {
			case codes.OK:
				summary.Status = details.Status
				for _, reading := range details.Readings {
					if reading.SampledAt != nil {
						summary.SampledResourceIds = append(summary.SampledResourceIds, reading.Id)
					}
					if reading.Warning != nil {
						summary.Warnings = append(summary.Warnings, reading.Warning)
					}
				}
			case codes.NotFound:
			default:
				summary.Status = unavailableResources
			}
		}
		result.Items = append(result.Items, summary)
	}
	return result, nil
}

func (s *Service) currentResourceMetrics(ctx context.Context) []resourcemetrics.Series {
	if s.resourceMetrics == nil {
		return nil
	}
	series, err := s.resourceMetrics.Current(ctx, s.namespace)
	if err != nil {
		slog.WarnContext(ctx, "Sandbox resource query failed", "error", err)
		return nil
	}
	return series
}

func (s *Service) environmentResources(ctx context.Context, target *identitypb.EnvironmentTarget, series []resourcemetrics.Series) (*environmentpb.EnvironmentResources, error) {
	view, err := s.diagnosticEnvironment(ctx, target)
	if err != nil {
		return nil, err
	}
	result := &environmentpb.EnvironmentResources{Target: target, Status: unavailableResources}
	if s.resourceMetrics == nil {
		result.Status = notConfigured
		return result, nil
	}

	observed := view.Resource.Status
	if incarnation := observed.Incarnation; incarnation != nil {
		var pod corev1.Pod
		if err := s.objects.Get(ctx, types.NamespacedName{Namespace: target.Namespace, Name: incarnation.Name}, &pod); err == nil &&
			string(pod.UID) == incarnation.UID && pod.DeletionTimestamp == nil && pod.Status.Phase == corev1.PodRunning {
			result.Readings = append(result.Readings, containerReadings(&pod, series)...)
			_, firecracker := pod.Annotations[sandboxapi.FirecrackerRunningAnnotation]
			credential := observed.RunnerCredential
			if observed.OperatingMode == sandboxapi.OperatingModeRunning &&
				(firecracker || (credential != nil && credential.Kind == sandboxapi.RunnerCredentialKindVM)) {
				result.Readings = append(result.Readings, s.guestReadings(target, incarnation.UID)...)
			}
		}
	}
	if volumes := observed.Volumes; volumes != nil {
		if v := volumes.State; v != nil && v.Layout.Type != templatespec.BlockFilesystem {
			result.Readings = append(result.Readings, s.backingReading(ctx, target.Namespace, "State", v.Name, v.UID, series))
		}
		if v := volumes.Workspace; v != nil && v.Layout.Type != templatespec.BlockFilesystem {
			result.Readings = append(result.Readings, s.backingReading(ctx, target.Namespace, "Workspace", v.Name, v.UID, series))
		}
	}
	for _, reading := range result.Readings {
		if reading.SampledAt != nil {
			result.Status = available
			break
		}
	}
	after, err := s.diagnosticEnvironment(ctx, target)
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(after.Resource.Status.Incarnation, observed.Incarnation) ||
		!reflect.DeepEqual(after.Resource.Status.Volumes, observed.Volumes) || after.Resource.Status.OperatingMode != observed.OperatingMode {
		return nil, status.Error(codes.Aborted, "environment resources changed")
	}
	return result, nil
}

// Require the immutable Pod UID in the cAdvisor cgroup path, and fence out earlier runs of the same container.
func containerReadings(pod *corev1.Pod, series []resourcemetrics.Series) []*environmentpb.ResourceReading {
	var readings []*environmentpb.ResourceReading
	containers := slices.Clone(pod.Spec.Containers)
	for _, container := range pod.Spec.InitContainers {
		if container.RestartPolicy != nil && *container.RestartPolicy == corev1.ContainerRestartPolicyAlways {
			containers = append(containers, container)
		}
	}
	statuses := slices.Concat(pod.Status.ContainerStatuses, pod.Status.InitContainerStatuses)
	for _, container := range containers {
		memory := &environmentpb.ContainerMemory{IncarnationUid: string(pod.UID), Container: container.Name}
		reading := &environmentpb.ResourceReading{
			Id: "container/" + container.Name, Label: container.Name,
			Resource: &environmentpb.ResourceReading_ContainerMemory{ContainerMemory: memory},
		}
		if limit := container.Resources.Limits.Memory(); limit != nil && limit.Value() > 0 {
			value := limit.Value()
			memory.LimitBytes = &value
		}
		for _, current := range statuses {
			if current.Name != container.Name || current.State.Running == nil {
				continue
			}
			for _, candidate := range series {
				labels := candidate.Labels
				id := strings.NewReplacer("_", "-", ".slice", "").Replace(labels["id"])
				if labels["__name__"] != resourcemetrics.MemoryWorkingSet || labels["pod"] != pod.Name ||
					labels["container"] != container.Name || !strings.Contains(id, "pod"+string(pod.UID)+"/") ||
					candidate.Latest.At.Before(current.State.Running.StartedAt.Time) {
					continue
				}
				if reading.SampledAt == nil || candidate.Latest.At.After(reading.SampledAt.AsTime()) {
					value := candidate.Latest.Value
					memory.WorkingSetBytes = &value
					reading.SampledAt = timestamppb.New(candidate.Latest.At)
				}
			}
		}
		if memory.WorkingSetBytes != nil && memory.LimitBytes != nil {
			used := float64(*memory.WorkingSetBytes) / float64(*memory.LimitBytes)
			if used >= .85 {
				reading.Warning = resourceWarning(reading, environmentpb.EnvironmentResourceWarning_REASON_LOW_MEMORY, used >= .95)
			}
		}
		readings = append(readings, reading)
	}
	return readings
}

func (s *Service) backingReading(ctx context.Context, namespace, role, name, uid string, series []resourcemetrics.Series) *environmentpb.ResourceReading {
	fs := &environmentpb.BackingFilesystem{PvcUid: uid}
	reading := &environmentpb.ResourceReading{
		Id: "volume/" + strings.ToLower(role), Label: role + " backing filesystem",
		Resource: &environmentpb.ResourceReading_BackingFilesystem{BackingFilesystem: fs},
	}
	var pvc corev1.PersistentVolumeClaim
	if err := s.objects.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &pvc); err != nil ||
		string(pvc.UID) != uid || pvc.DeletionTimestamp != nil || pvc.Status.Phase != corev1.ClaimBound {
		return reading
	}
	// Kubelet volume series use claim names. Ignore observations from before the
	// verified current claim existed, and only combine fields from one scrape source.
	samples := map[string]map[string]resourcemetrics.Sample{}
	for _, candidate := range series {
		if candidate.Labels["persistentvolumeclaim"] != name ||
			candidate.Latest.At.Before(pvc.CreationTimestamp.Time) {
			continue
		}
		key := candidate.Labels["instance"] + "/" + candidate.Labels["node"]
		if samples[key] == nil {
			samples[key] = map[string]resourcemetrics.Sample{}
		}
		samples[key][candidate.Labels["__name__"]] = candidate.Latest
	}
	var selected map[string]resourcemetrics.Sample
	var at time.Time
	for _, candidate := range samples {
		free, ok := candidate[resourcemetrics.VolumeAvailable]
		if ok && (free.At.After(at) || (free.At.Equal(at) && free.Value < selected[resourcemetrics.VolumeAvailable].Value)) {
			at, selected = free.At, candidate
		}
	}
	if selected == nil {
		return reading
	}
	value := func(name string) *int64 {
		if sample, ok := selected[name]; ok {
			return &sample.Value
		}
		return nil
	}
	fs.CapacityBytes = value(resourcemetrics.VolumeCapacity)
	fs.AvailableBytes = value(resourcemetrics.VolumeAvailable)
	fs.InodesFree = value(resourcemetrics.VolumeInodesFree)
	fs.InodesTotal = value(resourcemetrics.VolumeInodes)
	reading.SampledAt = timestamppb.New(at)
	reading.Warning = filesystemWarning(reading, fs.GetCapacityBytes(), fs.GetAvailableBytes(), fs.InodesTotal, fs.InodesFree)
	return reading
}

func filesystemWarning(reading *environmentpb.ResourceReading, capacity, free int64, inodes, freeInodes *int64) *environmentpb.EnvironmentResourceWarning {
	var warning *environmentpb.EnvironmentResourceWarning
	if capacity > 0 && (free < 512<<20 || float64(free)/float64(capacity) < .10) {
		warning = resourceWarning(reading, environmentpb.EnvironmentResourceWarning_REASON_LOW_DISK_SPACE, free == 0)
	}
	if inodes != nil && *inodes > 0 && freeInodes != nil && *freeInodes >= 0 &&
		float64(*freeInodes)/float64(*inodes) < .05 &&
		(warning == nil || (*freeInodes == 0 && !warning.Critical)) {
		warning = resourceWarning(reading, environmentpb.EnvironmentResourceWarning_REASON_LOW_INODES, *freeInodes == 0)
	}
	return warning
}

func resourceWarning(reading *environmentpb.ResourceReading, reason environmentpb.EnvironmentResourceWarning_Reason, critical bool) *environmentpb.EnvironmentResourceWarning {
	return &environmentpb.EnvironmentResourceWarning{ResourceId: reading.Id, Label: reading.Label, Reason: reason, Critical: critical}
}
