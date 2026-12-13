package actions

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"sync"
	"time"

	pb "github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

// Catalog is an immutable view of the latest complete snapshot from each watch.
// All Session identities currently see the same tools. Partition the cache and
// watches by caller before introducing identity-specific discovery.
type Catalog struct {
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
	defer cache.mu.Unlock()
	return cache.view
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
	delay := 500 * time.Millisecond
	for ctx.Err() == nil {
		attempt, cancel := context.WithCancel(ctx)
		// Bound snapshot acquisition. An established watch can stay quiet indefinitely.
		timer := time.AfterFunc(timeout, cancel)
		err := follow(attempt, func() {
			timer.Stop()
			delay = 500 * time.Millisecond
		})
		timer.Stop()
		cancel()
		if ctx.Err() != nil {
			return
		}
		slog.WarnContext(ctx, "Action catalog watch ended, retrying", "resource", resource, "error", err, "delay", delay)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(2*delay, 30*time.Second)
	}
}

func (c *Client) followGroups(ctx context.Context, ready func()) error {
	stream, err := c.service.WatchActionGroups(ctx, &pb.WatchActionGroupsRequest{
		FieldMask: &fieldmaskpb.FieldMask{Paths: []string{"executor_kind", "available", "actions"}},
	})
	if err != nil {
		return err
	}
	// Discard incomplete snapshots on reconnect. Published maps are never mutated.
	pending := make(map[string]*pb.ActionGroup)
	for {
		frame, err := stream.Recv()
		if err != nil {
			return err
		}
		switch f := frame.Frame.(type) {
		case *pb.WatchActionGroupsResponse_Snapshot:
			if pending == nil {
				return errors.New("unexpected group snapshot after completion")
			}
			for _, group := range f.Snapshot.GetActionGroups() {
				pending[group.Key] = group
			}
		case *pb.WatchActionGroupsResponse_SnapshotComplete:
			if pending == nil {
				return errors.New("duplicate group snapshot completion")
			}
			c.catalog.mu.Lock()
			c.catalog.view.Groups = pending
			c.catalog.mu.Unlock()
			pending = nil
			ready()
		case *pb.WatchActionGroupsResponse_Upsert:
			if pending != nil {
				return errors.New("group update before snapshot completion")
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
