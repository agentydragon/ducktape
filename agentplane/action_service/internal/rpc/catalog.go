package rpc

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/grpcgate"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/mennanov/fmutils"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/structpb"
)

// The catalog reads answer every principal alike, but for McpHealth.detail: it can name backend addresses, so only an
// operator's view carries it.

// errCatalogAction is an Action of the catalog no message can show: a fault of the service, not of the caller.
var errCatalogAction = errors.New("catalog Action cannot be shown")

// showsHealthDetail is whether the call's principal reads McpHealth.detail.
func showsHealthDetail(ctx context.Context) bool {
	_, operator := grpcgate.Admitted(ctx).Principal.(store.OperatorPrincipal)
	return operator
}

func actionView(group, name string, action catalog.ActionDefinition, directProfileID *string) (*action_servicepb.Action, error) {
	schema := &structpb.Struct{}
	if err := schema.UnmarshalJSON(action.InputSchema); err != nil {
		return nil, fmt.Errorf("%w: %s/%s input schema: %w", errCatalogAction, group, name, err)
	}
	view := &action_servicepb.Action{
		Group: group, Name: name, Description: action.Description, InputSchema: schema, Title: action.Title, DirectToolProfileId: directProfileID,
	}
	view.ProfileMode = action_servicepb.ActionProfileMode_ACTION_PROFILE_MODE_UNPROFILED
	if action.AllowedProfiles != nil {
		view.ProfileMode = action_servicepb.ActionProfileMode_ACTION_PROFILE_MODE_PROFILED
		view.AllowedProfileIds = slices.Clone(action.AllowedProfiles)
	}
	if action.InputSchemaValidation != nil {
		view.InputSchemaValidation = proto.CloneOf(action.InputSchemaValidation)
	}
	if hints := action.Annotations; hints != nil {
		view.Annotations = &action_servicepb.ToolAnnotations{
			ReadOnlyHint: hints.ReadOnlyHint, DestructiveHint: hints.DestructiveHint,
			IdempotentHint: hints.IdempotentHint, OpenWorldHint: hints.OpenWorldHint,
		}
	}
	return view, nil
}

// groupView is the group with its Actions in name order; an unavailable group lists none, and so no direct tool.
func groupView(key string, group *catalog.Group, healthDetail bool) (*action_servicepb.ActionGroup, error) {
	view := &action_servicepb.ActionGroup{
		Key: key, Title: group.Title, Description: group.Description, Available: group.Available,
	}
	switch executor := group.Executor.(type) {
	case catalog.MCPBinding:
		view.ExecutorKind, view.ExecutorDescription = action_servicepb.ExecutorKind_EXECUTOR_KIND_MCP, executor.Description
	case catalog.PodBinding:
		view.ExecutorKind, view.ExecutorDescription = action_servicepb.ExecutorKind_EXECUTOR_KIND_POD, executor.Description
	case catalog.OrchestrationBinding:
		view.ExecutorKind = action_servicepb.ExecutorKind_EXECUTOR_KIND_ORCHESTRATION_V1
		view.ExecutorDescription = executor.Description
	case catalog.ServiceBinding:
		switch executor.Kind {
		case catalog.Environments:
			view.ExecutorKind = action_servicepb.ExecutorKind_EXECUTOR_KIND_ENVIRONMENTS
		case catalog.SessionDispatcher:
			view.ExecutorKind = action_servicepb.ExecutorKind_EXECUTOR_KIND_SESSION_DISPATCHER
		case catalog.Threads:
			view.ExecutorKind = action_servicepb.ExecutorKind_EXECUTOR_KIND_THREADS
		case catalog.History:
			view.ExecutorKind = action_servicepb.ExecutorKind_EXECUTOR_KIND_HISTORY
		default:
			return nil, fmt.Errorf("unknown service executor %q for group %q", executor.Kind, key)
		}
		view.ExecutorDescription = executor.Description
	}
	if group.Health != nil {
		view.Health = proto.CloneOf(group.Health)
		if !healthDetail {
			view.Health.Detail = nil
		}
	}
	if !group.Available {
		return view, nil
	}
	for _, name := range slices.Sorted(maps.Keys(group.Actions)) {
		if _, hidden := group.HiddenActions[name]; hidden {
			continue
		}
		action, err := actionView(key, name, group.Actions[name], group.DirectTools[name])
		if err != nil {
			return nil, err
		}
		view.Actions = append(view.Actions, action)
		if _, direct := group.DirectTools[name]; direct {
			view.DirectTools = append(view.DirectTools, name)
		}
	}
	return view, nil
}

// groupViews are the catalog's groups in key order.
func groupViews(ctx context.Context, groups *catalog.Catalog, healthDetail, refresh bool) ([]*action_servicepb.ActionGroup, error) {
	type entry struct {
		key   string
		group *catalog.Group
	}
	var entries []*entry
	var wg sync.WaitGroup
	for key, group := range groups.Groups() {
		item := &entry{key, group}
		entries = append(entries, item)
		if group.Discover == nil {
			continue
		}
		if refresh {
			wg.Go(func() { item.group = group.Current(ctx) })
			continue
		}
		// A watch wakeup must not trigger more reflection: during a rolling
		// update, alternating upstream versions could keep waking each other.
		observed := *group
		observed.Actions = group.ObservedActions
		observed.ResolveDirectTools()
		observed.Available = group.Available && observed.Actions != nil
		item.group = &observed
	}
	wg.Wait()
	var views []*action_servicepb.ActionGroup
	for _, item := range entries {
		view, err := groupView(item.key, item.group, healthDetail)
		if err != nil {
			return nil, err
		}
		views = append(views, view)
	}
	return views, nil
}

func (s *Service) ListActionGroups(ctx context.Context, _ *action_servicepb.ListActionGroupsRequest) (*action_servicepb.ListActionGroupsResponse, error) {
	views, err := groupViews(ctx, s.catalog, showsHealthDetail(ctx), true)
	if err != nil {
		return nil, err
	}
	return &action_servicepb.ListActionGroupsResponse{ActionGroups: views}, nil
}

func (s *Service) GetAction(ctx context.Context, request *action_servicepb.GetActionRequest) (*action_servicepb.GetActionResponse, error) {
	group, name := request.GetGroupKey(), request.GetActionKey()
	resolvedGroup, definition, err := s.catalog.Resolve(ctx, group, name)
	if err != nil {
		return nil, err
	}
	view, err := actionView(group, name, definition, resolvedGroup.DirectTools[name])
	if err != nil {
		return nil, err
	}
	return &action_servicepb.GetActionResponse{Action: view}, nil
}

func (s *Service) ListExecutionProfiles(context.Context, *action_servicepb.ListExecutionProfilesRequest) (*action_servicepb.ListExecutionProfilesResponse, error) {
	response := &action_servicepb.ListExecutionProfilesResponse{}
	for _, profile := range s.catalog.Profiles() {
		response.ExecutionProfiles = append(response.ExecutionProfiles, profile.Proto())
	}
	return response, nil
}

func (s *Service) GetExecutionProfile(_ context.Context, request *action_servicepb.GetExecutionProfileRequest) (*action_servicepb.GetExecutionProfileResponse, error) {
	profile, found := s.catalog.Profile(request.GetProfileId())
	if !found {
		return nil, status.Error(codes.NotFound, "unknown execution profile")
	}
	return &action_servicepb.GetExecutionProfileResponse{ExecutionProfile: profile.Proto()}, nil
}

// catalogMask applies after authorization and before comparing watched views.
func catalogMask(requested *fieldmaskpb.FieldMask, resource proto.Message, key string) (fmutils.NestedMask, error) {
	if requested == nil {
		return nil, nil
	}
	mask := proto.CloneOf(requested)
	if len(mask.Paths) == 0 || !mask.IsValid(resource) {
		return nil, status.Errorf(codes.InvalidArgument, "invalid field_mask for %s: %q", resource.ProtoReflect().Descriptor().Name(), mask.Paths)
	}
	mask.Paths = append(mask.Paths, key)
	mask.Normalize()
	return fmutils.NestedMaskFromPaths(mask.Paths), nil
}

func (s *Service) WatchActionGroups(request *action_servicepb.WatchActionGroupsRequest, stream grpc.ServerStreamingServer[action_servicepb.WatchActionGroupsResponse]) error {
	kinds := request.GetExecutorKinds()
	for _, kind := range kinds {
		if _, known := action_servicepb.ExecutorKind_name[int32(kind)]; !known || kind == action_servicepb.ExecutorKind_EXECUTOR_KIND_UNSPECIFIED {
			return status.Errorf(codes.InvalidArgument, "invalid executor kind %d", kind)
		}
	}
	mask, err := catalogMask(request.GetFieldMask(), &action_servicepb.ActionGroup{}, "key")
	if err != nil {
		return err
	}
	ctx := stream.Context()
	writeCtx, stopWrites := watchWriteContext(ctx, s.gate)
	defer stopWrites()
	healthDetail := showsHealthDetail(ctx)
	// shown is each group as the client holds it; nil until the snapshot is sent.
	var shown map[string]*action_servicepb.ActionGroup
	for {
		changed := s.catalog.Changed()
		views, err := groupViews(ctx, s.catalog, healthDetail, shown == nil)
		if err != nil {
			return err
		}
		views = slices.DeleteFunc(views, func(view *action_servicepb.ActionGroup) bool {
			return len(kinds) != 0 && !slices.Contains(kinds, view.GetExecutorKind())
		})
		if mask != nil {
			for _, view := range views {
				mask.Filter(view)
			}
		}
		if shown == nil {
			if err := s.sendGroupOpening(ctx, writeCtx, stream, views); err != nil {
				return err
			}
			shown = make(map[string]*action_servicepb.ActionGroup, len(views))
			for _, view := range views {
				shown[view.GetKey()] = view
			}
		} else {
			for _, view := range views {
				if proto.Equal(shown[view.GetKey()], view) {
					continue
				}
				if err := send(ctx, writeCtx, s.gate, s.WatchWriteTimeout, stream, &action_servicepb.WatchActionGroupsResponse{
					Frame: &action_servicepb.WatchActionGroupsResponse_Upsert{Upsert: view},
				}); err != nil {
					return err
				}
				shown[view.GetKey()] = view
			}
		}
		if err := (follower{gate: s.gate, updates: changed}).changed(ctx); err != nil {
			if errors.Is(err, grpcgate.ErrDraining) {
				// A planned renewal, as for WatchActionRequests.
				return send(ctx, ctx, s.gate, s.WatchWriteTimeout, stream, &action_servicepb.WatchActionGroupsResponse{
					Frame: &action_servicepb.WatchActionGroupsResponse_ReconnectRequired{ReconnectRequired: &emptypb.Empty{}},
				})
			}
			return err
		}
	}
}

// sendGroupOpening sends an upsert of each group, then caught_up.
func (s *Service) sendGroupOpening(ctx, writeCtx context.Context, stream grpc.ServerStreamingServer[action_servicepb.WatchActionGroupsResponse], groups []*action_servicepb.ActionGroup) error {
	for _, group := range groups {
		if err := send(ctx, writeCtx, s.gate, s.WatchWriteTimeout, stream, &action_servicepb.WatchActionGroupsResponse{
			Frame: &action_servicepb.WatchActionGroupsResponse_Upsert{Upsert: group},
		}); err != nil {
			return err
		}
	}
	return send(ctx, writeCtx, s.gate, s.WatchWriteTimeout, stream, &action_servicepb.WatchActionGroupsResponse{
		Frame: &action_servicepb.WatchActionGroupsResponse_CaughtUp{CaughtUp: &emptypb.Empty{}},
	})
}

func (s *Service) WatchExecutionProfiles(request *action_servicepb.WatchExecutionProfilesRequest, stream grpc.ServerStreamingServer[action_servicepb.WatchExecutionProfilesResponse]) error {
	mask, err := catalogMask(request.GetFieldMask(), &action_servicepb.ExecutionProfile{}, "id")
	if err != nil {
		return err
	}
	ctx := stream.Context()
	writeCtx, stopWrites := watchWriteContext(ctx, s.gate)
	defer stopWrites()
	snapshot, err := s.ListExecutionProfiles(ctx, &action_servicepb.ListExecutionProfilesRequest{})
	if err != nil {
		return err
	}
	if mask != nil {
		for _, profile := range snapshot.ExecutionProfiles {
			mask.Filter(profile)
		}
	}
	if err := send(ctx, writeCtx, s.gate, s.WatchWriteTimeout, stream, &action_servicepb.WatchExecutionProfilesResponse{
		Frame: &action_servicepb.WatchExecutionProfilesResponse_Snapshot{Snapshot: snapshot},
	}); err != nil {
		return err
	}
	// Profiles only change on a service roll. Keep checking authorization until renewal.
	err = (follower{gate: s.gate}).changed(ctx)
	if errors.Is(err, grpcgate.ErrDraining) {
		return send(ctx, ctx, s.gate, s.WatchWriteTimeout, stream, &action_servicepb.WatchExecutionProfilesResponse{
			Frame: &action_servicepb.WatchExecutionProfilesResponse_ReconnectRequired{ReconnectRequired: &emptypb.Empty{}},
		})
	}
	return err
}
