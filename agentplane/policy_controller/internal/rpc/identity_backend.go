package rpc

import (
	"time"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// identityRecord is the PolicyService view of one Identity.
type identityRecord struct {
	Name        string
	UID         string
	Description string
	Labels      map[string]string
	// Generation is the metadata generation exposed on the wire.
	Generation int64
	// Revision is the catalog revision of the record's last change.
	Revision *int64
	// DeletionRequested records when a declared Identity was withdrawn.
	DeletionRequested *time.Time
}

// identityKeyed is an idempotent request: the caller's key and a digest of the rest of the request.
type identityKeyed struct{ Key, Digest string }

func identityMessage(record identityRecord, namespace string) *policypb.Identity {
	message := &policypb.Identity{
		Identity:   &policypb.PolicyResourceIdentity{Namespace: namespace, Name: record.Name, Uid: record.UID},
		Generation: record.Generation, Labels: record.Labels, Spec: &resourcepb.IdentitySpec{Description: record.Description},
		Revision: record.Revision,
	}
	if record.DeletionRequested != nil {
		message.DeletionTimestamp = timestamppb.New(*record.DeletionRequested)
	}
	return message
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
