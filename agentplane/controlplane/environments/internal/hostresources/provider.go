// Package hostresources attributes Kubernetes host measurements to exact Environment resources.
package hostresources

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/resourcemetrics"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	"google.golang.org/protobuf/types/known/timestamppb"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const maxBatchSize = 100

// Metrics returns only samples inside its configured freshness window.
type Metrics interface {
	Current(context.Context, string) ([]resourcemetrics.Series, error)
}

// Reader is the host-resource boundary consumed by the resource API.
type Reader interface {
	ReadBatch(context.Context, []Target) ([]Result, error)
}

type Target struct {
	EnvironmentUID string
	Namespace      string
	Incarnation    *Incarnation
	Backings       []Backing
}

type Incarnation struct {
	Name string
	UID  string
}

type Backing struct {
	Role string
	Name string
	UID  string
}

type Result struct {
	EnvironmentUID  string
	Readings        []*environmentpb.ResourceReading
	WorkloadRunning bool
	Firecracker     bool
}

type Provider struct {
	objects client.Reader
	metrics Metrics
}

func New(objects client.Reader, metrics Metrics) *Provider {
	return &Provider{objects: objects, metrics: metrics}
}

// ReadBatch keeps result order aligned with targets and performs one Mimir query per namespace.
// Kubernetes or Mimir failures leave that source unsampled while preserving independent readings.
func (p *Provider) ReadBatch(ctx context.Context, targets []Target) ([]Result, error) {
	if len(targets) > maxBatchSize {
		return nil, fmt.Errorf("host resource batch exceeds %d targets", maxBatchSize)
	}
	results := make([]Result, len(targets))
	for i, target := range targets {
		results[i].EnvironmentUID = target.EnvironmentUID
	}
	if len(targets) == 0 {
		return results, nil
	}
	if p == nil || p.objects == nil || p.metrics == nil {
		return nil, errors.New("Kubernetes objects and resource metrics are required")
	}

	seriesByNamespace := make(map[string][]resourcemetrics.Series)
	queried := make(map[string]bool)
	for _, target := range targets {
		if target.Namespace == "" || queried[target.Namespace] {
			continue
		}
		queried[target.Namespace] = true
		series, err := p.metrics.Current(ctx, target.Namespace)
		if err != nil {
			slog.WarnContext(ctx, "Kubernetes host resource query failed", "namespace", target.Namespace, "error", err)
			continue
		}
		seriesByNamespace[target.Namespace] = series
	}

	for i, target := range targets {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		series := seriesByNamespace[target.Namespace]
		result := &results[i]
		if target.Incarnation != nil {
			var pod corev1.Pod
			err := p.objects.Get(ctx, types.NamespacedName{Namespace: target.Namespace, Name: target.Incarnation.Name}, &pod)
			if err == nil && string(pod.UID) == target.Incarnation.UID && pod.DeletionTimestamp == nil && pod.Status.Phase == corev1.PodRunning {
				result.WorkloadRunning = true
				_, result.Firecracker = pod.Annotations[sandboxapi.FirecrackerRunningAnnotation]
				result.Readings = append(result.Readings, containerReadings(&pod, series)...)
			} else if err != nil && !apierrors.IsNotFound(err) {
				slog.WarnContext(ctx, "Kubernetes workload resource lookup failed", "namespace", target.Namespace, "pod", target.Incarnation.Name, "error", err)
			}
		}
		for _, backing := range target.Backings {
			result.Readings = append(result.Readings, p.backingReading(ctx, target.Namespace, backing, series))
		}
	}
	return results, nil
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
				reading.Warning = warning(reading, environmentpb.EnvironmentResourceWarning_REASON_LOW_MEMORY, used >= .95)
			}
		}
		readings = append(readings, reading)
	}
	return readings
}

func (p *Provider) backingReading(ctx context.Context, namespace string, backing Backing, series []resourcemetrics.Series) *environmentpb.ResourceReading {
	fs := &environmentpb.BackingFilesystem{PvcUid: backing.UID}
	reading := &environmentpb.ResourceReading{
		Id: "volume/" + strings.ToLower(backing.Role), Label: backing.Role + " backing filesystem",
		Resource: &environmentpb.ResourceReading_BackingFilesystem{BackingFilesystem: fs},
	}
	var pvc corev1.PersistentVolumeClaim
	err := p.objects.Get(ctx, types.NamespacedName{Namespace: namespace, Name: backing.Name}, &pvc)
	if err != nil || string(pvc.UID) != backing.UID || pvc.DeletionTimestamp != nil || pvc.Status.Phase != corev1.ClaimBound || pvc.Spec.VolumeMode != nil && *pvc.Spec.VolumeMode == corev1.PersistentVolumeBlock {
		if err != nil && !apierrors.IsNotFound(err) {
			slog.WarnContext(ctx, "Kubernetes backing resource lookup failed", "namespace", namespace, "claim", backing.Name, "error", err)
		}
		return reading
	}
	// Kubelet volume series use claim names. Ignore observations from before the
	// verified current claim existed, and only combine fields from one scrape source.
	samples := map[string]map[string]resourcemetrics.Sample{}
	for _, candidate := range series {
		if candidate.Labels["persistentvolumeclaim"] != backing.Name || candidate.Latest.At.Before(pvc.CreationTimestamp.Time) {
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
		if ok && (selected == nil || free.At.After(at) || (free.At.Equal(at) && free.Value < selected[resourcemetrics.VolumeAvailable].Value)) {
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
	var result *environmentpb.EnvironmentResourceWarning
	if capacity > 0 && (free < 512<<20 || float64(free)/float64(capacity) < .10) {
		result = warning(reading, environmentpb.EnvironmentResourceWarning_REASON_LOW_DISK_SPACE, free == 0)
	}
	if inodes != nil && *inodes > 0 && freeInodes != nil && *freeInodes >= 0 &&
		float64(*freeInodes)/float64(*inodes) < .05 &&
		(result == nil || (*freeInodes == 0 && !result.Critical)) {
		result = warning(reading, environmentpb.EnvironmentResourceWarning_REASON_LOW_INODES, *freeInodes == 0)
	}
	return result
}

func warning(reading *environmentpb.ResourceReading, reason environmentpb.EnvironmentResourceWarning_Reason, critical bool) *environmentpb.EnvironmentResourceWarning {
	return &environmentpb.EnvironmentResourceWarning{ResourceId: reading.Id, Label: reading.Label, Reason: reason, Critical: critical}
}

var (
	_ Reader  = (*Provider)(nil)
	_ Metrics = (*resourcemetrics.Client)(nil)
)
