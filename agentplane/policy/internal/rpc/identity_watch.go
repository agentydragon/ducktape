package rpc

import (
	"context"
	"log/slog"

	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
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
	return current, nil
}

func (s *Service) watchIdentities(stream grpc.ServerStreamingServer[policypb.WatchIdentitiesResponse]) error {
	ctx := stream.Context()
	// Subscribed before the first read, so no change between that read and the wait is missed.
	changes, unsubscribe, err := s.policies.Subscribe()
	if err != nil {
		return rpcerror.Withhold(ctx, codes.Internal, "policy watch could not subscribe", err)
	}
	defer unsubscribe()
	view := &identityView{ctx: ctx, store: s.policies, namespace: s.namespace}
	return follow(ctx, changes, view.read, func(frame *policypb.WatchIdentitiesResponse) error { return send(ctx, stream, frame) }, view.frames())
}

// frames are the stream's frames: a snapshot_complete carries the revision of the snapshot, an upsert its Identity's
// revision, a removed the revision at which that incarnation was deleted.
func (v *identityView) frames() watchFrames[*policypb.Identity, policypb.WatchIdentitiesResponse] {
	return watchFrames[*policypb.Identity, policypb.WatchIdentitiesResponse]{
		snapshot: func(items []*policypb.Identity) *policypb.WatchIdentitiesResponse {
			return &policypb.WatchIdentitiesResponse{Frame: &policypb.WatchIdentitiesResponse_Snapshot{Snapshot: &policypb.IdentityChunk{Identities: items}}}
		},
		complete: func() *policypb.WatchIdentitiesResponse {
			return &policypb.WatchIdentitiesResponse{Frame: &policypb.WatchIdentitiesResponse_SnapshotComplete{SnapshotComplete: &emptypb.Empty{}}, Revision: proto.Int64(v.revision)}
		},
		upsert: func(item *policypb.Identity) *policypb.WatchIdentitiesResponse {
			return &policypb.WatchIdentitiesResponse{Frame: &policypb.WatchIdentitiesResponse_Upsert{Upsert: item}, Revision: item.Revision}
		},
		removed: func(id *policypb.PolicyResourceIdentity) *policypb.WatchIdentitiesResponse {
			var revision *int64
			if deleted, ok := v.deletions[id.GetUid()]; ok {
				revision = &deleted
			}
			return &policypb.WatchIdentitiesResponse{Frame: &policypb.WatchIdentitiesResponse_Removed{Removed: id}, Revision: revision}
		},
	}
}
