// Package environmentreader reads a namespace's Environments by name and holds a request to the exact incarnation
// it names: a name can be reused by a later Environment, so the UID is what says which one was meant.
package environmentreader

import (
	"context"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/types"
)

// Identity is the exact Environment incarnation named by an authenticated Environment Runtime or proxy
// request. Namespace/name alone are not sufficient because names can be reused.
type Identity = identitypb.EnvironmentTarget

// View is an Environment as read, with the identity that was checked complete.
type View struct {
	Identity *Identity
	Resource *environmentapi.Environment
}

// Records reads current Environment records without an informer cache.
type Records interface {
	Get(context.Context, types.NamespacedName) (*environmentapi.Environment, error)
}

// Reader checks Environment incarnations and their policy Identity bindings.
type Reader struct {
	namespace  string
	records    Records
	identities auth.IdentityUIDReader
}

func New(namespace string, records Records, identities auth.IdentityUIDReader) (*Reader, error) {
	if namespace == "" || records == nil || identities == nil {
		return nil, fmt.Errorf("Environment namespace, Environment records and Identity reader are required")
	}
	return &Reader{namespace: namespace, records: records, identities: identities}, nil
}

// Get reads the named Environment: `NotFound` when there is none, `Unavailable` when what is stored has no usable identity.
func (r *Reader) Get(ctx context.Context, name string) (View, error) {
	resource, err := r.records.Get(ctx, types.NamespacedName{Namespace: r.namespace, Name: name})
	if errors.Is(err, recordstore.ErrNotFound) {
		return View{}, status.Error(codes.NotFound, "environment not found")
	}
	if err != nil {
		return View{}, fmt.Errorf("read Environment: %w", err)
	}
	if resource.UID == "" || resource.Name == "" || resource.Name != name || resource.Namespace != r.namespace {
		return View{}, status.Error(codes.Unavailable, "Environment identity is incomplete")
	}
	return View{
		Identity: &Identity{Namespace: resource.Namespace, Name: resource.Name, Uid: string(resource.UID)},
		Resource: resource,
	}, nil
}

// Incarnation reads the Environment recorded under name only if it is still the incarnation uid names (`NotFound`
// otherwise): a name resolved from a UID may meanwhile belong to a later Environment.
func (r *Reader) Incarnation(ctx context.Context, name, uid string) (View, error) {
	if name == "" || uid == "" {
		return View{}, status.Error(codes.InvalidArgument, "Environment name and UID are required")
	}
	view, err := r.Get(ctx, name)
	if err != nil {
		return View{}, err
	}
	if view.Identity.Uid != uid {
		return View{}, status.Error(codes.NotFound, "environment incarnation not found")
	}
	return view, nil
}

// ExecutionIdentity reads the Identity an exact live Environment incarnation names in `spec.identity`,
// when the live UID matches its stored binding. It returns nil and found=true when the Environment
// names none, and found=false when the Environment or bound Identity is unavailable or the binding is
// unverified.
func (r *Reader) ExecutionIdentity(ctx context.Context, environment *Identity) (*identitypb.Identity, bool, error) {
	if environment == nil || environment.Namespace != r.namespace || environment.Name == "" || environment.Uid == "" {
		return nil, false, fmt.Errorf("exact Environment identity in namespace %q is required", r.namespace)
	}
	view, err := r.Incarnation(ctx, environment.Name, environment.Uid)
	if status.Code(err) == codes.NotFound {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read Environment execution identity: %w", err)
	}
	current := view.Resource
	if current.DeletionTimestamp != nil {
		return nil, false, nil
	}
	if current.Spec.Identity == nil {
		return nil, true, nil
	}
	if current.Spec.Identity.UID == "" {
		return nil, false, nil
	}
	// Resolve by UID: spec.identity's name only confirms the incarnation the UID names.
	// r.identities serves whichever policy namespace its caller configured; workload placement
	// never changes that policy lookup.
	name, found, err := r.identities.GetIdentityName(ctx, current.Spec.Identity.UID)
	if err != nil {
		return nil, false, fmt.Errorf("read Environment Identity: %w", err)
	}
	if !found || name == "" || name != current.Spec.Identity.Name {
		return nil, false, nil
	}
	return &identitypb.Identity{Name: name, Uid: current.Spec.Identity.UID}, true, nil
}
