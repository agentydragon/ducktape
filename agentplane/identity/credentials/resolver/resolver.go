// Package resolver resolves a verified workload certificate to the subject its WorkloadCredential
// names. It reads only WorkloadCredentials and the subject they name, never an owner.
package resolver

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"slices"
	"time"

	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/spiffe/go-spiffe/v2/svid/x509svid"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var (
	// ErrRefused means the certificate names no live, current credential.
	ErrRefused = errors.New("workload credential refused")
	// ErrUnavailable means the API server could not answer; callers fail closed.
	ErrUnavailable = errors.New("workload credential lookup unavailable")
)

// Identity is an Identity in the policy namespace. A record naming the Identity's UID resolves only
// to that incarnation, so its credential gains nothing from a same-named successor; a record naming
// no UID (a standing record rendered from git) resolves to the live Identity of that name.
type Identity struct {
	Name string
	UID  types.UID
}

// Peer is a resolved workload.
type Peer struct {
	Workload workloadid.ID
	Subject  Identity
	// Owner is the Sandbox the record is for, as a controller owner reference; nil for any other
	// workload.
	Owner *metav1.OwnerReference
	// Binding is the accepted incarnation; nil for a standing workload.
	Binding *workloadapi.Binding
	// Pod is the Pod the accepted incarnation runs in, once its owner has named it; nil for a
	// standing workload.
	Pod *workloadapi.PodRef
}

// PeerResolver resolves a leaf already verified by the receiver's TLS listener against live
// workload registration state. It must recheck validity on each call, including inside a stream.
type PeerResolver interface {
	Resolve(context.Context, *x509.Certificate) (Peer, error)
}

// IdentityUIDReader returns the UID of the live Identity of that name in the policy namespace; a
// missing or deleting Identity is found=false. auth.IdentityUIDReader has the same method set and is
// declared there for delegation; this one exists because auth imports this package.
type IdentityUIDReader interface {
	GetIdentityUID(ctx context.Context, name string) (uid string, found bool, err error)
}

// Resolver reads the WorkloadCredentials of its allowed namespaces.
type Resolver struct {
	objects    client.Reader
	namespaces []string
	identities IdentityUIDReader
}

// New returns a Resolver. objects must read the API server directly, and identities must not vouch
// for an Identity it cannot see: a certificate never preserves the authority of a deleted record, a
// replaced credential ID or a deleted Identity.
func New(objects client.Reader, namespaces []string, identities IdentityUIDReader) (*Resolver, error) {
	if objects == nil || len(namespaces) == 0 || slices.Contains(namespaces, "") {
		return nil, errors.New("a WorkloadCredential reader and non-empty allowed namespaces are required")
	}
	if identities == nil {
		return nil, errors.New("an Identity reader is required to resolve Identity subjects")
	}
	return &Resolver{objects: objects, namespaces: slices.Clone(namespaces), identities: identities}, nil
}

// NewKubernetes returns a Resolver reading WorkloadCredentials through an uncached client.
func NewKubernetes(config *rest.Config, namespaces []string, identities IdentityUIDReader) (*Resolver, error) {
	scheme := runtime.NewScheme()
	if err := workloadapi.AddToScheme(scheme); err != nil {
		return nil, err
	}
	objects, err := client.New(config, client.Options{Scheme: scheme})
	if err != nil {
		return nil, err
	}
	return New(objects, namespaces, identities)
}

// Resolve takes a leaf whose chain the TLS listener verified against the workload CA, and rechecks
// it and the live record on every call. Headers, metadata and request bodies never select the
// subject.
func (r *Resolver) Resolve(ctx context.Context, leaf *x509.Certificate) (Peer, error) {
	workload, err := WorkloadIDFromCertificate(leaf)
	if err != nil {
		return Peer{}, err
	}
	return r.ResolveID(ctx, workload)
}

// WorkloadIDFromCertificate checks the leaf's validity, client EKU and canonical workload ID.
// The receiver must verify its signature and trust chain at the TLS boundary.
func WorkloadIDFromCertificate(leaf *x509.Certificate) (workloadid.ID, error) {
	now := time.Now()
	if leaf == nil || now.Before(leaf.NotBefore) || now.After(leaf.NotAfter) ||
		!slices.Contains(leaf.ExtKeyUsage, x509.ExtKeyUsageClientAuth) {
		return workloadid.ID{}, fmt.Errorf("%w: not a valid client certificate", ErrRefused)
	}
	id, err := x509svid.IDFromCert(leaf)
	if err != nil {
		return workloadid.ID{}, fmt.Errorf("%w: %w", ErrRefused, err)
	}
	workload, err := workloadid.Parse(id.String())
	if err != nil {
		return workloadid.ID{}, fmt.Errorf("%w: %w", ErrRefused, err)
	}
	return workload, nil
}

// ResolveID checks a verified workload ID against the live registration and Identity.
// Its caller must obtain the ID from the locally verified TLS peer.
func (r *Resolver) ResolveID(ctx context.Context, workload workloadid.ID) (Peer, error) {
	uri, err := workload.URI()
	if err != nil {
		return Peer{}, fmt.Errorf("%w: %w", ErrRefused, err)
	}
	if !slices.Contains(r.namespaces, workload.Namespace) {
		return Peer{}, fmt.Errorf("%w: namespace %q is not served", ErrRefused, workload.Namespace)
	}
	key := types.NamespacedName{Namespace: workload.Namespace, Name: workload.Name}
	var record workloadapi.WorkloadCredential
	if err := r.objects.Get(ctx, key, &record); apierrors.IsNotFound(err) {
		return Peer{}, fmt.Errorf("%w: no WorkloadCredential %s", ErrRefused, key)
	} else if err != nil {
		return Peer{}, fmt.Errorf("%w: read WorkloadCredential %s: %w", ErrUnavailable, key, err)
	}
	if !record.DeletionTimestamp.IsZero() {
		return Peer{}, fmt.Errorf("%w: WorkloadCredential %s is being deleted", ErrRefused, key)
	}
	if record.Status.CredentialID != workload.CredentialID || record.Status.URI != uri {
		return Peer{}, fmt.Errorf("%w: WorkloadCredential %s no longer issues credential %s", ErrRefused, key, workload.CredentialID)
	}
	peer := Peer{Workload: workload}
	if name, uid, ok := record.Sandbox(); ok {
		peer.Owner = &metav1.OwnerReference{
			APIVersion: sandboxapi.GroupVersion.String(), Kind: sandboxapi.SandboxKind, Name: name, UID: uid, Controller: new(true),
		}
	}
	// An owned incarnation is proven only through its accepted binding, and clearing or replacing
	// the binding revokes it before the component has rotated the ID. Only an ownerless record with
	// no binding, a standing workload, needs none.
	if peer.Owner != nil || record.Spec.Binding != nil || record.Status.AcceptedBinding != nil {
		if record.Status.AcceptedBinding == nil || record.Spec.Binding == nil || *record.Spec.Binding != *record.Status.AcceptedBinding {
			return Peer{}, fmt.Errorf("%w: WorkloadCredential %s has no accepted binding", ErrRefused, key)
		}
		binding := *record.Status.AcceptedBinding
		peer.Binding = &binding
		peer.Pod = record.Spec.Pod.DeepCopy()
	}
	subject, err := r.subject(ctx, &record)
	if err != nil {
		return Peer{}, err
	}
	peer.Subject = subject
	return peer, nil
}

// subject reads the record's subject live and checks it is still the incarnation the record names.
func (r *Resolver) subject(ctx context.Context, record *workloadapi.WorkloadCredential) (Identity, error) {
	// An old ServiceAccount-subject record decodes without identity. Keep the record, but do not
	// derive authority from any other field.
	named := record.Spec.Subject.Identity
	if named == nil || named.Name == "" {
		return Identity{}, fmt.Errorf("%w: WorkloadCredential %s has no Identity subject", ErrRefused,
			types.NamespacedName{Namespace: record.Namespace, Name: record.Name})
	}
	uid, found, err := r.identities.GetIdentityUID(ctx, named.Name)
	if err != nil {
		return Identity{}, fmt.Errorf("%w: read Identity %q: %w", ErrUnavailable, named.Name, err)
	}
	if !found {
		return Identity{}, fmt.Errorf("%w: subject Identity %q is gone or being deleted", ErrRefused, named.Name)
	}
	// Pinning the incarnation is the requester's choice (workloadapi.IdentitySubject).
	if named.UID != "" && types.UID(uid) != named.UID {
		return Identity{}, fmt.Errorf("%w: subject Identity %q is not the incarnation the record names", ErrRefused, named.Name)
	}
	return Identity{Name: named.Name, UID: types.UID(uid)}, nil
}
