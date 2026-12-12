package rpc

import (
	"context"
	"log/slog"
	"maps"
	"time"

	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

// identityView is one WatchIdentities stream's reads of the database. Only follow's goroutine uses it.
type identityView struct {
	ctx       context.Context
	store     *identitystore.Store
	namespace string
	// revision is the record-set revision of the last read, current its result; unread until current is set.
	revision int64
	current  map[string]*policypb.Identity
	// held are the incarnations current holds; deletions are the revisions at which the held ones that the last read
	// no longer found were deleted, by UID.
	held      []uuid.UUID
	deletions map[string]int64
}

// read returns the Identities by name. While the revision has not moved since the last read, that read still stands.
func (v *identityView) read() (map[string]*policypb.Identity, error) {
	if v.current != nil {
		if revision, err := v.store.Revision(v.ctx); err != nil {
			return nil, status.Error(codes.Unavailable, "Identities are unavailable; reconnect for a snapshot")
		} else if revision == v.revision {
			return v.current, nil
		}
	}
	snapshot, err := v.store.Snapshot(v.ctx, v.held)
	if err != nil {
		if v.ctx.Err() != nil {
			return nil, status.FromContextError(v.ctx.Err()).Err()
		}
		slog.WarnContext(v.ctx, "PolicyService Identity watch read failed", "error", err)
		return nil, status.Error(codes.Unavailable, "Identities are unavailable; reconnect for a snapshot")
	}
	current := make(map[string]*policypb.Identity, len(snapshot.Live))
	v.held = v.held[:0]
	for _, record := range snapshot.Live {
		current[record.Name] = identityMessage(record, v.namespace)
		v.held = append(v.held, record.UID)
	}
	v.deletions = map[string]int64{}
	for uid, revision := range snapshot.Deleted {
		v.deletions[uid.String()] = revision
	}
	v.revision, v.current = snapshot.Revision, current
	return maps.Clone(current), nil
}

func (s *Service) watchIdentities(stream grpc.ServerStreamingServer[policypb.WatchIdentitiesResponse]) error {
	ctx := stream.Context()
	// Subscribed before the first read, so no change between that read and the wait is missed.
	changes, unsubscribe, err := s.policies.Subscribe()
	if err != nil {
		return status.Error(codes.Internal, "policy watch could not subscribe")
	}
	defer unsubscribe()
	// A NOTIFY lost in a way the listener cannot see is recovered by the next tick's re-read.
	wake := make(chan struct{}, 1)
	signal := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	ticker := time.NewTicker(recheckInterval)
	defer ticker.Stop()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-changes:
			case <-ticker.C:
			}
			signal()
		}
	}()
	view := &identityView{ctx: ctx, store: s.policies, namespace: s.namespace}
	return follow(ctx, wake, view.read, func(frame *policypb.WatchIdentitiesResponse) error { return send(ctx, stream, frame) }, view.frames(), false)
}

// frames are the stream's frames: a snapshot_complete carries the revision of the snapshot, an upsert its Identity's
// revision, a removed the revision at which that incarnation was deleted.
func (v *identityView) frames() watchFrames[*policypb.Identity, policypb.WatchIdentitiesResponse] {
	return identityFrames(
		func(item *policypb.Identity) *int64 { return item.Revision },
		func() *int64 { revision := v.revision; return &revision },
		func(id *policypb.PolicyResourceIdentity) *int64 {
			if revision, ok := v.deletions[id.GetUid()]; ok {
				return &revision
			}
			return nil
		},
	)
}

// identityFrames builds the WatchIdentities frames. The functions give the revision a frame carries, nil for none.
func identityFrames(upserted func(*policypb.Identity) *int64, complete func() *int64, removed func(*policypb.PolicyResourceIdentity) *int64) watchFrames[*policypb.Identity, policypb.WatchIdentitiesResponse] {
	return watchFrames[*policypb.Identity, policypb.WatchIdentitiesResponse]{
		snapshot: func(items []*policypb.Identity) *policypb.WatchIdentitiesResponse {
			return &policypb.WatchIdentitiesResponse{Frame: &policypb.WatchIdentitiesResponse_Snapshot{Snapshot: &policypb.IdentityChunk{Identities: items}}}
		},
		complete: func() *policypb.WatchIdentitiesResponse {
			return &policypb.WatchIdentitiesResponse{Frame: &policypb.WatchIdentitiesResponse_SnapshotComplete{SnapshotComplete: &emptypb.Empty{}}, Revision: complete()}
		},
		upsert: func(item *policypb.Identity) *policypb.WatchIdentitiesResponse {
			return &policypb.WatchIdentitiesResponse{Frame: &policypb.WatchIdentitiesResponse_Upsert{Upsert: item}, Revision: upserted(item)}
		},
		removed: func(id *policypb.PolicyResourceIdentity) *policypb.WatchIdentitiesResponse {
			return &policypb.WatchIdentitiesResponse{Frame: &policypb.WatchIdentitiesResponse_Removed{Removed: id}, Revision: removed(id)}
		},
	}
}
