package actions

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"sync"
	"time"

	pb "github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/client/directtools"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

// Catalog is an immutable view of the latest complete snapshot from each watch.
// All Session identities currently see the same tools. Partition the cache and
// watches by caller before introducing identity-specific discovery.
type Catalog struct {
	direct   map[string]*directtools.Binding
	Groups   map[string]*pb.ActionGroup
	Profiles map[string]*pb.ExecutionProfile
}

type catalogCache struct {
	mu   sync.Mutex
	view Catalog
}

func (s *Session) Catalog() Catalog {
	cache := &s.client.catalog
	cache.mu.Lock()
	view := cache.view
	cache.mu.Unlock()
	return view.withDirectTools(s.client.direct.Bindings())
}

func (c Catalog) DirectTool(group, name string) *directtools.Binding { return c.direct[group+"/"+name] }

func (c Catalog) withDirectTools(bindings []*directtools.Binding) Catalog {
	if len(bindings) == 0 {
		return c
	}
	c.direct = make(map[string]*directtools.Binding)
	groups := make(map[string]*pb.ActionGroup)
	maps.Copy(groups, c.Groups)
	c.Groups = groups
	profiles := make(map[string]*pb.ExecutionProfile)
	maps.Copy(profiles, c.Profiles)
	c.Profiles = profiles
	copied := make(map[string]bool)
	for _, binding := range bindings {
		key := binding.Group
		group := groups[key]
		if binding.Check(group) != nil {
			continue
		}
		if !copied[key] {
			if group == nil {
				group = &pb.ActionGroup{Key: key, Available: true, ExecutorKind: pb.ExecutorKind_EXECUTOR_KIND_GRPC}
			} else {
				group = proto.CloneOf(group)
			}
			copied[key] = true
			groups[key] = group
		}
		if profiles[binding.CallerProfile] == nil {
			profiles[binding.CallerProfile] = &pb.ExecutionProfile{Id: binding.CallerProfile, Mode: pb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY, Description: "Run as the Session Identity."}
		}
		c.direct[key+"/"+binding.Name] = binding
		found := false
		for i, action := range group.Actions {
			if action.GetName() == binding.Name {
				found = true
				// Reflection owns the direct tool and its arguments. The
				// Actions watch can only add explicit service authority.
				combined := proto.CloneOf(binding.Action)
				for _, id := range action.GetAllowedProfileIds() {
					if c.Profiles[id].GetMode() == pb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE && id != binding.CallerProfile {
						combined.AllowedProfileIds = append(combined.AllowedProfileIds, id)
					}
				}
				group.Actions[i] = combined
				break
			}
		}
		if !found {
			group.Actions = append(group.Actions, binding.Action)
		}
	}
	return c
}

// Ready withholds only tools with unresolved profile references when the two
// streams arrive in different orders. Submission still checks current policy.
func (c Catalog) Ready(action *pb.Action) bool {
	for _, id := range action.GetAllowedProfileIds() {
		if c.Profiles[id] == nil {
			return false
		}
	}
	return true
}

func watchCatalog(ctx context.Context, resource string, timeout time.Duration, follow func(context.Context, func()) error) {
	_ = streaming.FollowSnapshots(ctx, func(stream context.Context) (bool, error) {
		attempt, cancel := context.WithCancel(stream)
		defer cancel()
		// Bound snapshot acquisition. An established watch can stay quiet indefinitely.
		timer := time.AfterFunc(timeout, cancel)
		defer timer.Stop()
		ready := false
		err := follow(attempt, func() {
			timer.Stop()
			ready = true
		})
		return ready, err
	}, func(err error) {
		slog.WarnContext(ctx, "Action catalog watch ended, retrying", "resource", resource, "error", err)
	})
}

func (c *Client) followGroups(ctx context.Context, ready func()) error {
	stream, err := c.service.WatchActionGroups(ctx, &pb.WatchActionGroupsRequest{
		FieldMask: &fieldmaskpb.FieldMask{Paths: []string{"executor_kind", "available", "actions"}},
	})
	if err != nil {
		return err
	}
	// The stream opens with every group, then caught_up; a later caught_up is a checkpoint. Discard incomplete
	// snapshots on reconnect. Published maps are never mutated.
	pending := make(map[string]*pb.ActionGroup)
	for {
		frame, err := stream.Recv()
		if err != nil {
			return err
		}
		switch f := frame.Frame.(type) {
		case *pb.WatchActionGroupsResponse_CaughtUp:
			if pending == nil {
				continue
			}
			c.catalog.mu.Lock()
			c.catalog.view.Groups = pending
			c.catalog.mu.Unlock()
			pending = nil
			ready()
		case *pb.WatchActionGroupsResponse_Upsert:
			if pending != nil {
				pending[f.Upsert.Key] = f.Upsert
				continue
			}
			c.catalog.mu.Lock()
			next := maps.Clone(c.catalog.view.Groups)
			next[f.Upsert.Key] = f.Upsert
			c.catalog.view.Groups = next
			c.catalog.mu.Unlock()
		case *pb.WatchActionGroupsResponse_ReconnectRequired:
			return nil
		default:
			return errors.New("unknown group watch frame")
		}
	}
}

func (c *Client) followProfiles(ctx context.Context, ready func()) error {
	stream, err := c.service.WatchExecutionProfiles(ctx, &pb.WatchExecutionProfilesRequest{})
	if err != nil {
		return err
	}
	for {
		frame, err := stream.Recv()
		if err != nil {
			return err
		}
		switch f := frame.Frame.(type) {
		case *pb.WatchExecutionProfilesResponse_Snapshot:
			profiles := make(map[string]*pb.ExecutionProfile)
			for _, profile := range f.Snapshot.GetExecutionProfiles() {
				profiles[profile.Id] = profile
			}
			c.catalog.mu.Lock()
			c.catalog.view.Profiles = profiles
			c.catalog.mu.Unlock()
			ready()
		case *pb.WatchExecutionProfilesResponse_ReconnectRequired:
			return nil
		default:
			return errors.New("unknown profile watch frame")
		}
	}
}
