package service

import (
	"context"
	"log/slog"
	"reflect"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/hostresources"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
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

func (s *Service) environmentResources(ctx context.Context, request *environmentpb.WatchEnvironmentResourcesRequest) (*environmentpb.WatchEnvironmentResourcesResponse, error) {
	if err := checkResourceCaller(ctx); err != nil {
		return nil, err
	}
	target, err := s.requestTarget(ctx, request)
	if err != nil {
		return nil, err
	}
	snapshot, err := s.prepareResourceSnapshot(ctx, target)
	if err != nil {
		return nil, err
	}
	if s.hostResources == nil {
		return &environmentpb.WatchEnvironmentResourcesResponse{EnvironmentUid: target.GetUid(), Status: notConfigured}, nil
	}
	results, err := s.hostResources.ReadBatch(ctx, []hostresources.Target{hostResourceTarget(target, snapshot.status)})
	if err != nil || len(results) != 1 {
		if err != nil {
			slog.WarnContext(ctx, "Kubernetes host resource attribution failed", "environment_uid", target.GetUid(), "error", err)
		}
		return s.finishEnvironmentResources(ctx, target, snapshot, hostresources.Result{})
	}
	return s.finishEnvironmentResources(ctx, target, snapshot, results[0])
}

func (s *Service) environmentResourceSummaries(ctx context.Context, request *environmentpb.WatchEnvironmentResourceSummariesRequest) (*environmentpb.WatchEnvironmentResourceSummariesResponse, error) {
	if err := checkResourceCaller(ctx); err != nil {
		return nil, err
	}
	uids := request.GetEnvironmentUids()
	if len(uids) == 0 || len(uids) > 100 {
		return nil, status.Error(codes.InvalidArgument, "1..100 targets are required")
	}
	for _, uid := range uids {
		if uid == "" {
			return nil, status.Error(codes.InvalidArgument, "target UIDs are required")
		}
	}

	type prepared struct {
		target   *identitypb.EnvironmentTarget
		snapshot resourceSnapshot
		err      error
	}
	items := make([]prepared, len(uids))
	var hostTargets []hostresources.Target
	var hostIndexes []int
	for i, uid := range uids {
		if ctx.Err() != nil {
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		target, err := s.exactTarget(ctx, uid)
		if err != nil {
			if status.Code(err) != codes.NotFound {
				return nil, err
			}
			items[i].err = err
			continue
		}
		snapshot, err := s.prepareResourceSnapshot(ctx, target)
		items[i] = prepared{target: target, snapshot: snapshot, err: err}
		if err == nil && s.hostResources != nil {
			hostIndexes = append(hostIndexes, i)
			hostTargets = append(hostTargets, hostResourceTarget(target, snapshot.status))
		}
	}

	hostResults := make([]hostresources.Result, len(uids))
	if len(hostTargets) > 0 {
		results, err := s.hostResources.ReadBatch(ctx, hostTargets)
		if err != nil {
			slog.WarnContext(ctx, "Kubernetes host resource batch attribution failed", "targets", len(hostTargets), "error", err)
		} else if len(results) == len(hostIndexes) {
			for i, itemIndex := range hostIndexes {
				hostResults[itemIndex] = results[i]
			}
		} else {
			slog.WarnContext(ctx, "Kubernetes host resource batch returned an incomplete result", "targets", len(hostTargets), "results", len(results))
		}
	}

	response := &environmentpb.WatchEnvironmentResourceSummariesResponse{}
	for i, uid := range uids {
		if ctx.Err() != nil {
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		summary := &environmentpb.EnvironmentResourceSummary{EnvironmentUid: uid, Status: resourceTargetNotFound}
		item := items[i]
		if item.err != nil {
			if status.Code(item.err) != codes.NotFound {
				summary.Status = unavailableResources
			}
			response.Items = append(response.Items, summary)
			continue
		}
		if s.hostResources == nil {
			summary.Status = notConfigured
		} else {
			details, err := s.finishEnvironmentResources(ctx, item.target, item.snapshot, hostResults[i])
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
		response.Items = append(response.Items, summary)
	}
	return response, nil
}

type resourceSnapshot struct {
	status environmentapi.EnvironmentStatus
}

func (s *Service) prepareResourceSnapshot(ctx context.Context, target *identitypb.EnvironmentTarget) (resourceSnapshot, error) {
	view, err := s.diagnosticEnvironment(ctx, target)
	if err != nil {
		return resourceSnapshot{}, err
	}
	return resourceSnapshot{status: view.Resource.Status}, nil
}

func hostResourceTarget(target *identitypb.EnvironmentTarget, observed environmentapi.EnvironmentStatus) hostresources.Target {
	hostTarget := hostresources.Target{EnvironmentUID: target.GetUid(), Namespace: target.GetNamespace()}
	if incarnation := observed.Incarnation; incarnation != nil {
		hostTarget.Incarnation = &hostresources.Incarnation{Name: incarnation.Name, UID: incarnation.UID}
	}
	if volumes := observed.Volumes; volumes != nil {
		if v := volumes.State; v != nil && v.Layout.Type != templatespec.BlockFilesystem {
			hostTarget.Backings = append(hostTarget.Backings, hostresources.Backing{Role: "State", Name: v.Name, UID: v.UID})
		}
		if v := volumes.Workspace; v != nil && v.Layout.Type != templatespec.BlockFilesystem {
			hostTarget.Backings = append(hostTarget.Backings, hostresources.Backing{Role: "Workspace", Name: v.Name, UID: v.UID})
		}
	}
	return hostTarget
}

func (s *Service) finishEnvironmentResources(ctx context.Context, target *identitypb.EnvironmentTarget, snapshot resourceSnapshot, host hostresources.Result) (*environmentpb.WatchEnvironmentResourcesResponse, error) {
	result := &environmentpb.WatchEnvironmentResourcesResponse{EnvironmentUid: target.GetUid(), Status: unavailableResources}
	result.Readings = append(result.Readings, host.Readings...)
	observed := snapshot.status
	credential := observed.RunnerCredential
	if host.WorkloadRunning && observed.OperatingMode == environmentapi.OperatingModeRunning &&
		credential != nil && credential.Kind == environmentapi.RunnerCredentialKindVM {
		result.Readings = append(result.Readings, s.guestReadings(target, observed.Incarnation.UID)...)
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

func resourceWarning(reading *environmentpb.ResourceReading, reason environmentpb.EnvironmentResourceWarning_Reason, critical bool) *environmentpb.EnvironmentResourceWarning {
	return &environmentpb.EnvironmentResourceWarning{ResourceId: reading.Id, Label: reading.Label, Reason: reason, Critical: critical}
}

func filesystemWarning(reading *environmentpb.ResourceReading, capacity, free int64, inodes, freeInodes *int64) *environmentpb.EnvironmentResourceWarning {
	var result *environmentpb.EnvironmentResourceWarning
	if capacity > 0 && (free < 512<<20 || float64(free)/float64(capacity) < .10) {
		result = resourceWarning(reading, environmentpb.EnvironmentResourceWarning_REASON_LOW_DISK_SPACE, free == 0)
	}
	if inodes != nil && *inodes > 0 && freeInodes != nil && *freeInodes >= 0 &&
		float64(*freeInodes)/float64(*inodes) < .05 &&
		(result == nil || (*freeInodes == 0 && !result.Critical)) {
		result = resourceWarning(reading, environmentpb.EnvironmentResourceWarning_REASON_LOW_INODES, *freeInodes == 0)
	}
	return result
}

// Resource measurements are point samples. Each stream has at most one read in flight.
func watchResources[Request, Response any](timeout time.Duration, request *Request, stream grpc.ServerStreamingServer[Response], read func(context.Context, *Request) (*Response, error)) error {
	ctx := stream.Context()
	for {
		if err := auth.RevalidateStream(ctx); err != nil {
			return err
		}
		call, cancel := context.WithTimeout(ctx, 30*time.Second)
		value, err := read(call, request)
		cancel()
		if err != nil {
			return err
		}
		if err := sendEnvironmentWatch(ctx, timeout, stream.Send, value); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		case <-time.After(30 * time.Second):
		}
	}
}

func (s *Service) WatchEnvironmentResources(request *environmentpb.WatchEnvironmentResourcesRequest, stream grpc.ServerStreamingServer[environmentpb.WatchEnvironmentResourcesResponse]) error {
	return watchResources(s.watchWriteTimeout, request, stream, s.environmentResources)
}

func (s *Service) WatchEnvironmentResourceSummaries(request *environmentpb.WatchEnvironmentResourceSummariesRequest, stream grpc.ServerStreamingServer[environmentpb.WatchEnvironmentResourceSummariesResponse]) error {
	return watchResources(s.watchWriteTimeout, request, stream, s.environmentResourceSummaries)
}
