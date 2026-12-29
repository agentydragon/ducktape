// Package runtimecredentials decides which credential an Environment incarnation may use. It receives
// object snapshots and requests WorkloadCredentials; child and Environment writes belong to the controller.
package runtimecredentials

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
)

const runtimeCredentialRetry = 5 * time.Second

// Gate is why credentials do not yet permit running or publishing an incarnation.
type Gate struct {
	Reason, Message string
	RetryAfter      time.Duration
}

// IdentityLookup is what the Identity view says about the Identity an Environment names. Unknown is not
// Missing: a view that cannot answer says nothing about whether the Identity exists, so it must
// never be read as the Identity being gone.
type IdentityLookup interface{ isIdentityLookup() }

type (
	// LiveIdentity is the current incarnation of the named Identity.
	LiveIdentity struct{ Identity registration.Identity }
	// MissingIdentity says the view is current and holds no live Identity of that name.
	MissingIdentity struct{}
	// UnknownIdentity says the view cannot vouch for any Identity right now.
	UnknownIdentity struct{}
)

func (LiveIdentity) isIdentityLookup()    {}
func (MissingIdentity) isIdentityLookup() {}
func (UnknownIdentity) isIdentityLookup() {}

// Gate reasons for an Identity that cannot start a workload.
const (
	ReasonIdentityMissing = "IdentityMissing"
	ReasonIdentityUnknown = "IdentityUnknown"
)

// Requests uses the controller's snapshots. Record is nil when absent; it is read uncached.
// Only Requester writes, and only to WorkloadCredentials.
type Requests struct {
	Requester requester.Requester
	Identity  IdentityLookup
	Record    *requester.Snapshot
	// OnPending schedules a fresh reconciliation if issuance finishes before the retry.
	OnPending func(time.Duration)
}

// Owner is the Environment as its WorkloadCredential's holder: the record takes the Environment's name,
// and teardown revokes it.
func Owner(environment *environmentapi.Environment) requester.Owner {
	return requester.ForEnvironment(environment.Namespace, environment.Name, environment.UID)
}

func (r Requests) observedOwner(environment *environmentapi.Environment) requester.Owner {
	owner := Owner(environment)
	if r.Record != nil {
		owner.ExpectedUID = r.Record.UID
		owner.ExpectedVersion = r.Record.ResourceVersion
	}
	return owner
}

// Revoke never targets a registration created or changed after Inspect.
func (r Requests) Revoke(ctx context.Context, environment *environmentapi.Environment) error {
	if r.Record == nil {
		return nil
	}
	return r.Requester.Revoke(ctx, r.observedOwner(environment))
}

// RequestStart asks for the unbound credential the Environment's next incarnation starts
// with. A record naming another subject is revoked first, since a record's subject changes only
// with a new binding.
func (r Requests) RequestStart(ctx context.Context, environment *environmentapi.Environment) (requester.Issued, *Gate, error) {
	subject, changed, blocked := r.credentialSubject(environment, false)
	if blocked != nil {
		return requester.Issued{}, blocked, nil
	}
	if changed {
		return requester.Issued{}, credentialPending("IdentityChanged", "the WorkloadCredential subject differs from the Environment's Identity and is being revoked"),
			r.Revoke(ctx, environment)
	}
	return r.requestCredential(ctx, environment, subject, nil)
}

// RequestIncarnation asks for the credential bound to the incarnation the Environment
// accepts. changed says the incarnation's credential no longer verifies, and it must go instead:
// its recorded subject differs from the Environment's Identity, or its registration was replaced or is
// gone. PolicyService binds only an existing registration, so an incarnation started before its
// record was lost cannot recover it.
func (r Requests) RequestIncarnation(ctx context.Context, environment *environmentapi.Environment, binding registration.Binding) (issued requester.Issued, changed bool, pending *Gate, err error) {
	subject, changed, blocked := r.credentialSubject(environment, true)
	if changed {
		return requester.Issued{}, true, nil, nil
	}
	if blocked != nil {
		return requester.Issued{}, false, blocked, nil
	}
	issued, pending, err = r.requestCredential(ctx, environment, subject, binding)
	if errors.Is(err, requester.ErrRecordChanged) {
		return requester.Issued{}, true, nil, nil
	}
	return issued, false, pending, err
}

// requestCredential asks for the credential the Environment's incarnation runs with: binding is the one
// it accepts, or nil before one exists.
func (r Requests) requestCredential(ctx context.Context, environment *environmentapi.Environment, subject registration.Identity, binding registration.Binding) (requester.Issued, *Gate, error) {
	credential, err := r.Requester.Ensure(ctx, requester.Request{
		Owner: r.observedOwner(environment), RequireAbsent: r.Record == nil, Subject: subject, Binding: binding,
	})
	if err != nil {
		return requester.Issued{}, nil, err
	}
	switch credential := credential.(type) {
	case requester.Issued:
		return credential, nil, nil
	case requester.Pending:
		if r.OnPending != nil {
			r.OnPending(runtimeCredentialRetry)
		}
		return requester.Issued{}, credentialPending(credential.Reason, credential.Message), nil
	default:
		return requester.Issued{}, nil, fmt.Errorf("unknown credential %T", credential)
	}
}

// Identity returns the live subject the Environment names, or a gate preventing the next start.
func Identity(environment *environmentapi.Environment, lookup IdentityLookup) (registration.Identity, *Gate) {
	ref := environment.Spec.Identity
	if ref == nil {
		return registration.Identity{}, &Gate{Reason: ReasonIdentityMissing, Message: "spec.identity names no Identity"}
	}
	if ref.UID == "" {
		return registration.Identity{}, &Gate{Reason: ReasonIdentityMissing, Message: fmt.Sprintf("the binding to Identity %s could not be verified; rebind while stopped", ref.Name)}
	}
	switch lookup := lookup.(type) {
	case LiveIdentity:
		if ref.Matches(lookup.Identity.Name, string(lookup.Identity.UID)) {
			return lookup.Identity, nil
		}
	case UnknownIdentity:
		return registration.Identity{}, &Gate{Reason: ReasonIdentityUnknown, Message: fmt.Sprintf("the Identity view is not current; Identity %s cannot be confirmed", ref.Name)}
	}
	return registration.Identity{}, &Gate{Reason: ReasonIdentityMissing, Message: fmt.Sprintf("the bound incarnation of Identity %s is unavailable", ref.Name)}
}

// credentialSubject is who the Environment's WorkloadCredential is requested for. An incarnation keeps
// the Identity its record already names: a running workload never changes identity, even when that
// Identity goes. changed says a running incarnation must be replaced, or an unbound record revoked
// before it is requested anew. blocked says no credential may be requested now: no incarnation may
// start (Identity missing or unknown), or, for a running incarnation, its credential cannot be
// requested while the Identity is unknown.
//
// Unknown never sets changed: only a current view that lacks the Identity may replace a workload.
func (r Requests) credentialSubject(environment *environmentapi.Environment, incarnation bool) (subject registration.Identity, changed bool, blocked *Gate) {
	desired, gate := Identity(environment, r.Identity)
	var recorded registration.Identity
	recordExists := r.Record != nil
	if recordExists {
		recorded = r.Record.Subject
	}
	_, unknown := r.Identity.(UnknownIdentity)
	unknown = unknown && environment.Spec.Identity != nil
	switch {
	case incarnation && recordExists:
		if ref := environment.Spec.Identity; ref != nil && ref.UID != "" {
			return recorded, !ref.Matches(recorded.Name, string(recorded.UID)), nil
		}
		return recorded, gate == nil && recorded != desired, nil
	case incarnation && unknown:
		// Whether the incarnation's credential record is gone for good cannot be told without the
		// Identity; keep the workload and decide once the view answers.
		return registration.Identity{}, false, gate
	case incarnation:
		// The incarnation's record is gone, so its credential no longer verifies.
		return desired, gate != nil, nil
	case gate != nil:
		return registration.Identity{}, false, gate
	default:
		return desired, recordExists && recorded != desired, nil
	}
}

func credentialPending(reason, message string) *Gate {
	return &Gate{Reason: reason, Message: message, RetryAfter: runtimeCredentialRetry}
}
