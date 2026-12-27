// Package resolver resolves a verified workload certificate to the subject its registration names.
// It reads only registrations and the subject they name, never an owner.
package resolver

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/spiffe/go-spiffe/v2/svid/x509svid"
)

var (
	// ErrRefused means the certificate names no live, current credential.
	ErrRefused = errors.New("workload credential refused")
	// ErrUnavailable means the registration or Identity store could not answer; callers fail closed.
	ErrUnavailable = errors.New("workload credential lookup unavailable")
)

// Peer is a resolved workload.
type Peer struct {
	Workload workloadid.ID
	// Subject is the exact Identity incarnation the registration names: its credential gains
	// nothing from a same-named successor.
	Subject registration.Identity
	// Environment is present only for an Environment-owned registration.
	Environment *registration.Environment
	// Binding is the accepted incarnation; nil for a standing workload.
	Binding registration.Incarnation
	// Pod is the Pod the accepted incarnation runs in, once its owner has named it; nil for a
	// standing workload.
	Pod *registration.Pod
}

// PeerResolver resolves a leaf already verified by the receiver's TLS listener against live
// workload registration state. It must recheck validity on each call, including inside a stream.
type PeerResolver interface {
	Resolve(context.Context, *x509.Certificate) (Peer, error)
}

// IdentityUIDReader resolves the UID pinned at registration, excluding deleting Identities.
type IdentityUIDReader interface {
	GetIdentityName(ctx context.Context, uid string) (name string, found bool, err error)
}

// Records follows the issued URI to the registration UID. Missing and revoked
// records return registration.ErrNotFound.
type Records interface {
	GetByIssuedURI(ctx context.Context, uri string) (registration.Registration, error)
}

// Resolver reads the registrations of its allowed namespaces.
type Resolver struct {
	records    Records
	namespaces []string
	identities IdentityUIDReader
}

// New returns a Resolver. records must read without a cache, and identities must not vouch for an
// Identity it cannot see: a certificate never preserves the authority of a revoked registration, a
// replaced credential ID or a deleted Identity.
func New(records Records, namespaces []string, identities IdentityUIDReader) (*Resolver, error) {
	if records == nil || len(namespaces) == 0 || slices.Contains(namespaces, "") {
		return nil, errors.New("a registration reader and non-empty allowed namespaces are required")
	}
	if identities == nil {
		return nil, errors.New("an Identity reader is required to resolve Identity subjects")
	}
	return &Resolver{records: records, namespaces: slices.Clone(namespaces), identities: identities}, nil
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
	key := workload.Namespace + "/" + workload.Name
	record, err := r.records.GetByIssuedURI(ctx, uri)
	if errors.Is(err, registration.ErrNotFound) {
		return Peer{}, fmt.Errorf("%w: no workload registration %s", ErrRefused, key)
	} else if err != nil {
		return Peer{}, fmt.Errorf("%w: read workload registration %s: %w", ErrUnavailable, key, err)
	}
	if record.Namespace != workload.Namespace || record.Status.CredentialID != workload.CredentialID {
		return Peer{}, fmt.Errorf("%w: workload registration %s no longer issues credential %s", ErrRefused, key, workload.CredentialID)
	}
	peer := Peer{Workload: workload}
	environment, owned := record.Holder.(registration.Environment)
	if owned {
		if environment.Name == "" || environment.UID == "" {
			return Peer{}, fmt.Errorf("%w: incomplete Environment holder", ErrRefused)
		}
		peer.Environment = &environment
	}
	// An owned incarnation is proven only through its accepted binding, and clearing or replacing
	// the binding revokes it before the component has rotated the ID. Only an ownerless record with
	// no binding, a standing workload, needs none.
	bound := registration.IncarnationOf(record.Binding)
	if owned || bound != nil || record.Status.Accepted != nil {
		if record.Status.Accepted == nil || bound != record.Status.Accepted {
			return Peer{}, fmt.Errorf("%w: workload registration %s has no accepted binding", ErrRefused, key)
		}
		peer.Binding, peer.Pod = bound, registration.CallerPod(record.Binding)
	}
	if record.Subject.UID == "" {
		return Peer{}, fmt.Errorf("%w: workload registration %s has no pinned Identity subject", ErrRefused, key)
	}
	name, found, err := r.identities.GetIdentityName(ctx, string(record.Subject.UID))
	if err != nil {
		return Peer{}, fmt.Errorf("%w: read Identity %q: %w", ErrUnavailable, record.Subject.UID, err)
	}
	if !found || name == "" {
		return Peer{}, fmt.Errorf("%w: subject Identity %q is gone or being deleted", ErrRefused, record.Subject.UID)
	}
	peer.Subject = registration.Identity{Name: name, UID: record.Subject.UID}
	return peer, nil
}
