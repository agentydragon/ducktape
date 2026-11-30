package rpc

import (
	"context"
	"log/slog"

	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	toolscache "k8s.io/client-go/tools/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// kubernetesIdentities keeps the Identity record in Identity custom resources of namespace: the PolicyService
// of `identity_store: kubernetes`. The Policy Controller is the only component that reads them
// (agentplane/AGENTS.md § Identities). A deleting Identity is found; it is not live for GetIdentityUID.
type kubernetesIdentities struct {
	objects   client.WithWatch
	namespace string
	informer  toolscache.SharedIndexInformer
}

func newKubernetesIdentities(objects client.WithWatch, namespace string) (*kubernetesIdentities, error) {
	informer, err := newInformer(objects, namespace, "Identity", &policyapi.Identity{}, func() client.ObjectList { return &policyapi.IdentityList{} })
	if err != nil {
		return nil, err
	}
	return &kubernetesIdentities{objects: objects, namespace: namespace, informer: informer}, nil
}

func kubernetesRecord(identity *policyapi.Identity) identityRecord {
	record := identityRecord{
		Name: identity.Name, UID: string(identity.UID), Description: identity.Spec.Description, Labels: identity.Labels, Generation: identity.Generation,
		resourceVersion: identity.ResourceVersion,
	}
	if identity.DeletionTimestamp != nil {
		record.DeletionRequested = &identity.DeletionTimestamp.Time
	}
	return record
}

func (k *kubernetesIdentities) run(ctx context.Context) { k.informer.RunWithContext(ctx) }

func (k *kubernetesIdentities) ready() bool { return k.informer.HasSynced() }

func (k *kubernetesIdentities) get(ctx context.Context, name string) (identityRecord, bool, error) {
	var identity policyapi.Identity
	if err := k.objects.Get(ctx, types.NamespacedName{Namespace: k.namespace, Name: name}, &identity); apierrors.IsNotFound(err) {
		return identityRecord{}, false, nil
	} else if err != nil {
		return identityRecord{}, false, err
	}
	return kubernetesRecord(&identity), true, nil
}

func (k *kubernetesIdentities) GetIdentityUID(ctx context.Context, name string) (string, bool, error) {
	record, found, err := k.get(ctx, name)
	if err != nil || !found || record.DeletionRequested != nil {
		return "", false, err
	}
	return record.UID, true, nil
}

func (k *kubernetesIdentities) create(ctx context.Context, name, description string, keyed *identityKeyed) (identityRecord, error) {
	annotations := keyed.annotations()
	identity := &policyapi.Identity{
		TypeMeta:   metav1.TypeMeta{APIVersion: policyapi.SchemeGroupVersion.String(), Kind: "Identity"},
		ObjectMeta: metav1.ObjectMeta{Namespace: k.namespace, Name: name, Annotations: annotations},
		Spec:       policyapi.IdentitySpec{Description: description},
	}
	if err := k.objects.Create(ctx, identity); err != nil {
		switch {
		case apierrors.IsAlreadyExists(err) && keyed != nil:
			return k.retried(ctx, name, annotations)
		case apierrors.IsAlreadyExists(err):
			return identityRecord{}, status.Error(codes.AlreadyExists, "an Identity of that name exists")
		case apierrors.IsInvalid(err):
			return identityRecord{}, status.Error(codes.InvalidArgument, "Identity is invalid")
		default:
			slog.ErrorContext(ctx, "PolicyService Identity creation failed", "error", err)
			return identityRecord{}, status.Error(codes.Unavailable, "Identity could not be created")
		}
	}
	return kubernetesRecord(identity), nil
}

// retried is the Identity of name that an earlier CreateIdentity carrying record created, while it is not being
// deleted.
func (k *kubernetesIdentities) retried(ctx context.Context, name string, record map[string]string) (identityRecord, error) {
	var identity policyapi.Identity
	if err := k.objects.Get(ctx, types.NamespacedName{Namespace: k.namespace, Name: name}, &identity); err != nil {
		if apierrors.IsNotFound(err) {
			return identityRecord{}, status.Error(codes.Aborted, "Identity changed; try again")
		}
		slog.ErrorContext(ctx, "PolicyService Identity read failed", "error", err)
		return identityRecord{}, status.Error(codes.Unavailable, "Identity is unavailable")
	}
	if !recorded(identity.Annotations, record) {
		return identityRecord{}, status.Error(codes.AlreadyExists, "an Identity of that name exists and is not this idempotency_key's")
	}
	if !identity.DeletionTimestamp.IsZero() {
		return identityRecord{}, status.Error(codes.AlreadyExists, "this idempotency_key's Identity is being deleted")
	}
	return kubernetesRecord(&identity), nil
}

func (*kubernetesIdentities) protected(record identityRecord) error {
	if _, fromFlux := record.Labels[policyapi.FluxKustomizationNameLabel]; fromFlux {
		return status.Error(codes.FailedPrecondition, "Identity is managed by Flux")
	}
	return nil
}

func (k *kubernetesIdentities) remove(ctx context.Context, record identityRecord, validateOnly bool) (*int64, error) {
	if validateOnly {
		return nil, nil
	}
	if record.resourceVersion == "" {
		return nil, status.Error(codes.Aborted, "Identity changed; refresh the identities view")
	}
	uid, resourceVersion := types.UID(record.UID), record.resourceVersion
	identity := &policyapi.Identity{ObjectMeta: metav1.ObjectMeta{Namespace: k.namespace, Name: record.Name}}
	if err := k.objects.Delete(ctx, identity, client.Preconditions{UID: &uid, ResourceVersion: &resourceVersion}); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, status.Error(codes.NotFound, "Identity not found")
		}
		if apierrors.IsConflict(err) {
			return nil, status.Error(codes.Aborted, "Identity changed; refresh the identities view")
		}
		slog.ErrorContext(ctx, "PolicyService Identity deletion failed", "error", err)
		return nil, status.Error(codes.Unavailable, "Identity could not be deleted")
	}
	return nil, nil
}

func (*kubernetesIdentities) declare(context.Context, string, string, string) (identityRecord, error) {
	return identityRecord{}, status.Error(codes.Unimplemented, "declared Identities need identity_store: database")
}

func (*kubernetesIdentities) withdraw(context.Context, string, string, string) (*int64, error) {
	return nil, status.Error(codes.Unimplemented, "declared Identities need identity_store: database")
}

var errClaimsNeedDatabase = status.Error(codes.Unimplemented, "Identity claims need identity_store: database")

func (*kubernetesIdentities) registerClaim(context.Context, ClaimOwnerKind, *policypb.RegisterIdentityClaimRequest) (*policypb.RegisterIdentityClaimResponse, error) {
	return nil, errClaimsNeedDatabase
}

func (*kubernetesIdentities) releaseClaim(context.Context, ClaimOwnerKind, *policypb.ReleaseIdentityClaimRequest) error {
	return errClaimsNeedDatabase
}

func (*kubernetesIdentities) syncClaims(ClaimOwnerKind, grpc.ClientStreamingServer[policypb.SyncIdentityClaimsRequest, policypb.SyncIdentityClaimsResponse]) error {
	return errClaimsNeedDatabase
}

func (k *kubernetesIdentities) liveUIDs(ctx context.Context) (sets.Set[string], error) {
	var identities policyapi.IdentityList
	if err := k.objects.List(ctx, &identities, client.InNamespace(k.namespace)); err != nil {
		return nil, err
	}
	live := sets.New[string]()
	for _, identity := range identities.Items {
		live.Insert(string(identity.UID))
	}
	return live, nil
}

func (k *kubernetesIdentities) watch(stream grpc.ServerStreamingServer[policypb.WatchIdentitiesResponse]) error {
	// Kubernetes holds no record-set revision.
	frames := identityFrames(
		func(*policypb.Identity) *int64 { return nil }, func() *int64 { return nil },
		func(*policypb.PolicyResourceIdentity) *int64 { return nil },
	)
	return serveWatch(stream, k.informer, every, func(identity *policyapi.Identity) (*policypb.Identity, error) {
		return identityMessage(kubernetesRecord(identity), k.namespace), nil
	}, "invalid identity", frames)
}
