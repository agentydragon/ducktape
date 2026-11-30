package rpc

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
	"k8s.io/apimachinery/pkg/util/sets"
)

// identityRecord is one Identity as either store holds it.
type identityRecord struct {
	Name        string
	UID         string
	Description string
	Labels      map[string]string
	// Generation is the object's metadata.generation. Kubernetes store only.
	Generation int64
	// Declared: a declaration owns the record, so only its provider deletes it. Database store only.
	Declared bool
	// Revision is the record-set revision of the record's last change. Database store only.
	Revision *int64
	// DeletionRequested is when deletion was requested of an object a finalizer still holds. Kubernetes store only.
	DeletionRequested *time.Time
	// resourceVersion is the Kubernetes delete precondition.
	resourceVersion string
}

// identityKeyed is an idempotent request: the caller's key and a digest of the rest of the request.
type identityKeyed struct{ Key, Digest string }

// identityBackend is where PolicyService keeps the Identity record: Kubernetes while `identity_store: kubernetes`,
// the Policy Controller's database while `identity_store: database`. Errors it returns are gRPC statuses, except
// get's, which the service maps.
type identityBackend interface {
	// GetIdentityUID is the live Identity's UID, for the Sandbox reader.
	auth.IdentityUIDReader
	get(ctx context.Context, name string) (record identityRecord, found bool, err error)
	create(ctx context.Context, name, description string, keyed *identityKeyed) (identityRecord, error)
	// protected is the refusal for a record that DeleteIdentity may not delete, nil when it may.
	protected(record identityRecord) error
	// remove deletes exactly the incarnation record and returns the deletion's revision, nil without one. With
	// validateOnly it makes the checks the deletion makes and deletes nothing.
	remove(ctx context.Context, record identityRecord, validateOnly bool) (*int64, error)
	declare(ctx context.Context, name, description, declaration string) (identityRecord, error)
	withdraw(ctx context.Context, name, uid, declaration string) (*int64, error)
	// registerClaim, releaseClaim and syncClaims are the claim methods; owner is the caller's kind. Database store only.
	registerClaim(ctx context.Context, owner ClaimOwnerKind, request *policypb.RegisterIdentityClaimRequest) (*policypb.RegisterIdentityClaimResponse, error)
	releaseClaim(ctx context.Context, owner ClaimOwnerKind, request *policypb.ReleaseIdentityClaimRequest) error
	syncClaims(owner ClaimOwnerKind, stream grpc.ClientStreamingServer[policypb.SyncIdentityClaimsRequest, policypb.SyncIdentityClaimsResponse]) error
	// liveUIDs are the UIDs of the Identities that exist.
	liveUIDs(ctx context.Context) (sets.Set[string], error)
	watch(stream grpc.ServerStreamingServer[policypb.WatchIdentitiesResponse]) error
	// run runs what the backend needs running until ctx ends.
	run(ctx context.Context)
	ready() bool
}

func identityMessage(record identityRecord, namespace string) *policypb.Identity {
	message := &policypb.Identity{
		Identity:   &policypb.PolicyResourceIdentity{Namespace: namespace, Name: record.Name, Uid: record.UID},
		Generation: record.Generation, Labels: record.Labels, Spec: &resourcepb.IdentitySpec{Description: record.Description},
		Declared: record.Declared, Revision: record.Revision,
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
