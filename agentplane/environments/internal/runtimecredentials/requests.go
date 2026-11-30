// Package runtimecredentials decides which credential a Sandbox incarnation may use. It receives
// object snapshots and requests WorkloadCredentials; child and Sandbox writes belong to the controller.
package runtimecredentials

import (
	"context"
	"fmt"
	"time"

	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const runtimeCredentialRetry = 5 * time.Second

// Gate is why credentials do not yet permit running or publishing an incarnation.
type Gate struct {
	Reason, Message string
	RetryAfter      time.Duration
}

// IdentityLookup is what the Identity view says about the Identity a Sandbox names. Unknown is not
// Missing: a view that cannot answer says nothing about whether the Identity exists, so it must
// never be read as the Identity being gone.
type IdentityLookup interface{ isIdentityLookup() }

type (
	// LiveIdentity is the current incarnation of the named Identity.
	LiveIdentity struct{ Identity requester.Identity }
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
	Record    *workloadapi.WorkloadCredential
}

// Owner is the Sandbox as its WorkloadCredential's owner: the record takes the Sandbox's
// name and goes with it.
func Owner(sandbox *sandboxapi.Sandbox) requester.Owner {
	return requester.OwnedBy(sandbox, sandboxapi.GroupVersion.WithKind(sandboxapi.SandboxKind))
}

// RequestStart asks for the unbound credential the Sandbox's next incarnation starts
// with. A record naming another subject is revoked first, since a record's subject changes only
// with a new binding.
func (r Requests) RequestStart(ctx context.Context, sandbox *sandboxapi.Sandbox) (requester.Issued, *Gate, error) {
	subject, changed, blocked := r.credentialSubject(sandbox, false)
	if blocked != nil {
		return requester.Issued{}, blocked, nil
	}
	if changed {
		return requester.Issued{}, credentialPending("IdentityChanged", "the WorkloadCredential subject differs from the Sandbox's Identity and is being revoked"),
			r.Requester.Revoke(ctx, Owner(sandbox))
	}
	return r.requestCredential(ctx, sandbox, subject, nil)
}

// RequestIncarnation asks for the credential bound to the incarnation the Sandbox
// accepts. changed says the incarnation's recorded subject differs from the Sandbox's Identity,
// and must go instead.
func (r Requests) RequestIncarnation(ctx context.Context, sandbox *sandboxapi.Sandbox, binding requester.Binding) (issued requester.Issued, changed bool, pending *Gate, err error) {
	subject, changed, blocked := r.credentialSubject(sandbox, true)
	if changed {
		return requester.Issued{}, true, nil, nil
	}
	if blocked != nil {
		return requester.Issued{}, false, blocked, nil
	}
	issued, pending, err = r.requestCredential(ctx, sandbox, subject, binding)
	return issued, false, pending, err
}

// requestCredential asks for the credential the Sandbox's incarnation runs with: binding is the one
// it accepts, or nil before one exists.
func (r Requests) requestCredential(ctx context.Context, sandbox *sandboxapi.Sandbox, subject requester.Identity, binding requester.Binding) (requester.Issued, *Gate, error) {
	credential, err := r.Requester.Ensure(ctx, requester.Request{
		Owner: Owner(sandbox), Subject: subject, Binding: binding,
	})
	if err != nil {
		return requester.Issued{}, nil, err
	}
	switch credential := credential.(type) {
	case requester.Issued:
		return credential, nil, nil
	case requester.Pending:
		return requester.Issued{}, credentialPending(credential.Reason, credential.Message), nil
	default:
		return requester.Issued{}, nil, fmt.Errorf("unknown credential %T", credential)
	}
}

// Identity returns the live subject the Sandbox names, or a gate preventing the next start.
func Identity(sandbox *sandboxapi.Sandbox, lookup IdentityLookup) (requester.Identity, *Gate) {
	if sandbox.Spec.Identity == nil {
		return requester.Identity{}, &Gate{Reason: ReasonIdentityMissing, Message: "spec.identity names no Identity"}
	}
	switch lookup := lookup.(type) {
	case LiveIdentity:
		return lookup.Identity, nil
	case UnknownIdentity:
		return requester.Identity{}, &Gate{Reason: ReasonIdentityUnknown, Message: fmt.Sprintf("the Identity view is not current; Identity %s cannot be confirmed", sandbox.Spec.Identity.Name)}
	default:
		return requester.Identity{}, &Gate{Reason: ReasonIdentityMissing, Message: fmt.Sprintf("Identity %s does not exist", sandbox.Spec.Identity.Name)}
	}
}

// credentialSubject is who the Sandbox's WorkloadCredential is requested for. An incarnation keeps
// the Identity its record already names: a running workload never changes identity, even when that
// Identity goes. A non-Identity record is unsupported; changed says a running incarnation must be
// replaced, or an unbound record revoked before it is requested anew. blocked says no credential
// may be requested now: no incarnation may start (Identity missing or unknown), or, for a running
// incarnation, its credential cannot be requested while the Identity is unknown.
//
// Unknown never sets changed: only a current view that lacks the Identity may replace a workload.
func (r Requests) credentialSubject(sandbox *sandboxapi.Sandbox, incarnation bool) (subject requester.Identity, changed bool, blocked *Gate) {
	desired, gate := Identity(sandbox, r.Identity)
	var recorded requester.Identity
	recordExists := r.Record != nil && metav1.IsControlledBy(r.Record, sandbox)
	if recordExists {
		recorded = recordedSubject(r.Record.Spec.Subject)
	}
	_, unknown := r.Identity.(UnknownIdentity)
	unknown = unknown && sandbox.Spec.Identity != nil
	switch {
	case incarnation && recorded.Name != "":
		return recorded, gate == nil && recorded != desired, nil
	case incarnation && recordExists:
		// A Sandbox credential must name an Identity. An owned record with another subject cannot
		// authenticate this incarnation, so replace it instead of carrying a legacy subject. This holds
		// whatever the view says, stale included: it never depends on the Identity.
		return desired, true, nil
	case incarnation && unknown:
		// Whether the incarnation's credential record is gone for good cannot be told without the
		// Identity; keep the workload and decide once the view answers.
		return requester.Identity{}, false, gate
	case incarnation:
		// The incarnation's record is gone, so its credential no longer verifies.
		return desired, gate != nil, nil
	case gate != nil:
		return requester.Identity{}, false, gate
	default:
		return desired, recordExists && (recorded.Name == "" || recorded != desired), nil
	}
}

// recordedSubject recognizes the Identity subjects supported for Sandbox credentials.
func recordedSubject(subject workloadapi.Subject) requester.Identity {
	if subject.Identity != nil {
		return requester.Identity{Name: subject.Identity.Name, UID: subject.Identity.UID}
	}
	return requester.Identity{}
}

func credentialPending(reason, message string) *Gate {
	return &Gate{Reason: reason, Message: message, RetryAfter: runtimeCredentialRetry}
}
