// Package sandboxreader reads a namespace's Sandboxes by name and holds a request to the exact incarnation
// it names: a name can be reused by a later Sandbox, so the UID is what says which one was meant.
package sandboxreader

import (
	"context"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Identity is the exact Sandbox incarnation named by an authenticated Environment Runtime or proxy
// request. Namespace/name alone are not sufficient because Kubernetes permits name reuse.
type Identity = identitypb.EnvironmentTarget

// View is a Sandbox as read, with the identity that was checked complete.
type View struct {
	Identity *Identity
	Resource *sandboxapi.Sandbox
}

// ServiceAccountIdentity is the controller-owned execution account for one Sandbox incarnation.
type ServiceAccountIdentity = identitypb.ServiceAccountIdentity

// Reader reads the Sandboxes of one namespace from Kubernetes, and the Identities they name from
// identities.
type Reader struct {
	namespace  string
	objects    client.Reader
	identities auth.IdentityUIDReader
}

func New(namespace string, objects client.Reader, identities auth.IdentityUIDReader) (*Reader, error) {
	if namespace == "" || objects == nil || identities == nil {
		return nil, fmt.Errorf("Sandbox namespace, Kubernetes client and Identity reader are required")
	}
	return &Reader{namespace: namespace, objects: objects, identities: identities}, nil
}

// Get reads the named Sandbox: `NotFound` when there is none, `Unavailable` when what is stored has no usable identity.
func (r *Reader) Get(ctx context.Context, name string) (View, error) {
	var resource sandboxapi.Sandbox
	err := r.objects.Get(ctx, types.NamespacedName{Namespace: r.namespace, Name: name}, &resource)
	if apierrors.IsNotFound(err) {
		return View{}, status.Error(codes.NotFound, "sandbox not found")
	}
	if err != nil {
		return View{}, fmt.Errorf("read Sandbox: %w", err)
	}
	if resource.UID == "" || resource.Name == "" || resource.Namespace != r.namespace {
		return View{}, status.Error(codes.Unavailable, "Sandbox identity is incomplete")
	}
	return View{
		Identity: &Identity{Namespace: resource.Namespace, Name: resource.Name, Uid: string(resource.UID)},
		Resource: &resource,
	}, nil
}

// Incarnation reads the Sandbox a destination names, only if it is still that incarnation (`NotFound` otherwise)
// and runs as that owner: a Sandbox runs as the ServiceAccount of its own name.
func (r *Reader) Incarnation(ctx context.Context, destination *identitypb.SandboxDestination) (View, error) {
	if destination == nil || destination.Target == nil || destination.Target.Namespace == "" || destination.Target.Name == "" || destination.Target.Uid == "" || destination.Owner == nil ||
		destination.Owner.Namespace == "" || destination.Owner.Name == "" {
		return View{}, status.Error(codes.InvalidArgument, "Sandbox name, UID, and owner are required")
	}
	if destination.Target.Namespace != destination.Owner.Namespace || destination.Owner.Namespace != r.namespace || destination.Owner.Name != destination.Target.Name {
		return View{}, status.Error(codes.NotFound, "sandbox incarnation not found")
	}
	view, err := r.Get(ctx, destination.Target.Name)
	if err != nil {
		return View{}, err
	}
	if view.Identity.Uid != destination.Target.Uid {
		return View{}, status.Error(codes.NotFound, "sandbox incarnation not found")
	}
	return view, nil
}

// ExecutionAccount reads the live controller-owned ServiceAccount for an exact Sandbox
// incarnation. Reader must be backed by an uncached API reader for this authorization check.
// Missing or replaced Sandboxes/accounts return found=false; API errors fail closed.
func (r *Reader) ExecutionAccount(ctx context.Context, sandbox *Identity) (*ServiceAccountIdentity, bool, error) {
	if sandbox == nil {
		return nil, false, fmt.Errorf("exact Sandbox identity in namespace %q is required", r.namespace)
	}
	if sandbox.Namespace != r.namespace || sandbox.Name == "" || sandbox.Uid == "" {
		return nil, false, fmt.Errorf("exact Sandbox identity in namespace %q is required", r.namespace)
	}
	key := types.NamespacedName{Namespace: sandbox.Namespace, Name: sandbox.Name}
	var current sandboxapi.Sandbox
	if err := r.objects.Get(ctx, key, &current); apierrors.IsNotFound(err) {
		return nil, false, nil
	} else if err != nil {
		return nil, false, fmt.Errorf("read Sandbox execution owner: %w", err)
	}
	if current.Name != sandbox.Name || current.Namespace != sandbox.Namespace || string(current.UID) != sandbox.Uid || current.DeletionTimestamp != nil {
		return nil, false, nil
	}
	return r.ownedExecutionAccount(ctx, &current)
}

// ExecutionIdentity reads the Identity an exact live Sandbox incarnation names in `spec.identity`,
// when the live UID matches its stored binding. It returns nil and found=true when the Sandbox
// names none, and found=false when the Sandbox or bound Identity is unavailable or the binding is
// unverified. Like ExecutionAccount, this requires uncached Sandbox reads.
func (r *Reader) ExecutionIdentity(ctx context.Context, sandbox *Identity) (*identitypb.Identity, bool, error) {
	if sandbox == nil || sandbox.Namespace != r.namespace || sandbox.Name == "" || sandbox.Uid == "" {
		return nil, false, fmt.Errorf("exact Sandbox identity in namespace %q is required", r.namespace)
	}
	var current sandboxapi.Sandbox
	if err := r.objects.Get(ctx, types.NamespacedName{Namespace: sandbox.Namespace, Name: sandbox.Name}, &current); apierrors.IsNotFound(err) {
		return nil, false, nil
	} else if err != nil {
		return nil, false, fmt.Errorf("read Sandbox execution identity: %w", err)
	}
	if string(current.UID) != sandbox.Uid || current.DeletionTimestamp != nil {
		return nil, false, nil
	}
	if current.Spec.Identity == nil {
		return nil, true, nil
	}
	if current.Spec.Identity.UID == "" {
		return nil, false, nil
	}
	// spec.identity names an Identity in the Sandbox's namespace, while r.identities serves whichever
	// policy namespace its caller configured, the one SVID verifiers read. Assumption: the two are the
	// same namespace, as staging renders them (cluster/cdk8s/agentplane: both are the environment
	// namespace); name and UID still match exactly.
	name := current.Spec.Identity.Name
	uid, found, err := r.identities.GetIdentityUID(ctx, name)
	if err != nil {
		return nil, false, fmt.Errorf("read Sandbox Identity: %w", err)
	}
	if !found {
		return nil, false, nil
	}
	if uid == "" {
		return nil, false, fmt.Errorf("Identity %q has no UID", name)
	}
	if uid != current.Spec.Identity.UID {
		return nil, false, nil
	}
	return &identitypb.Identity{Name: name, Uid: uid}, true, nil
}

func (r *Reader) ownedExecutionAccount(ctx context.Context, current *sandboxapi.Sandbox) (*ServiceAccountIdentity, bool, error) {
	var account corev1.ServiceAccount
	if err := r.objects.Get(ctx, client.ObjectKeyFromObject(current), &account); apierrors.IsNotFound(err) {
		return nil, false, nil
	} else if err != nil {
		return nil, false, fmt.Errorf("read Sandbox execution ServiceAccount: %w", err)
	}
	controlled := false
	for _, owner := range account.OwnerReferences {
		if owner.APIVersion == sandboxapi.GroupVersion.String() && owner.Kind == "Sandbox" &&
			owner.Name == current.Name && owner.UID == current.UID && owner.Controller != nil && *owner.Controller {
			controlled = true
			break
		}
	}
	if !controlled || account.Name != current.Name || account.Namespace != current.Namespace || account.UID == "" || account.DeletionTimestamp != nil {
		return nil, false, nil
	}
	return &ServiceAccountIdentity{Account: &identitypb.ServiceAccount{Namespace: account.Namespace, Name: account.Name}, Uid: string(account.UID)}, true, nil
}
