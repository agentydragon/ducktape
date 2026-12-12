package sandboxcontroller

import (
	"context"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/runtimecredentials"
	"github.com/agentydragon/ducktape/agentplane/environments/observedstate"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// identityGate is why no workload may start, or nil: the Sandbox names no live Identity, or the
// Identity view cannot say. It gates only starts: a running workload is never stopped or has its
// credential revoked for it, and a stale view is never read as the Identity being gone. With no
// workload and no live Identity, nothing runs, which admission reads to allow binding it.
func (r *Reconciler) identityGate(ctx context.Context, sandbox *sandboxapi.Sandbox, w workload) (*unready, error) {
	lookup, err := r.readIdentity(sandbox)
	if err != nil {
		return nil, err
	}
	_, gate := runtimecredentials.Identity(sandbox, lookup)
	blocked := credentialGate(gate)
	claimGate, err := r.holdClaim(ctx, sandbox, lookup)
	if err != nil {
		return nil, err
	}
	if blocked == nil {
		blocked = claimGate
	}
	if blocked != nil && w.pod == nil && w.vm == nil && w.vmi == nil {
		blocked.stage = observedstate.StopStageStopped
	}
	return blocked, nil
}

// readIdentity looks up the Identity the Sandbox names in the view's current Snapshot, one per reconcile read, not
// the Snapshot a wakeup carried: the work queue coalesces and does not carry versions, and a reconcile should act on
// the newest state. A Snapshot that is not current answers UnknownIdentity rather than an error, so lifecycle work
// that needs no Identity proceeds.
func (r *Reconciler) readIdentity(sandbox *sandboxapi.Sandbox) (runtimecredentials.IdentityLookup, error) {
	ref := sandbox.Spec.Identity
	if ref == nil || ref.UID == "" {
		return runtimecredentials.MissingIdentity{}, nil
	}
	identity, found, err := r.Identities.Snapshot().Lookup(ref.Name)
	switch {
	case errors.Is(err, identitycache.ErrStale):
		return runtimecredentials.UnknownIdentity{}, nil
	case err != nil:
		return nil, err
	case !found || !ref.Matches(identity.Name, identity.UID):
		return runtimecredentials.MissingIdentity{}, nil
	}
	return runtimecredentials.LiveIdentity{Identity: requester.Identity{Name: identity.Name, UID: types.UID(identity.UID)}}, nil
}

// pinLegacyIdentity recovers the already-bound incarnation from a durable claim or an exact
// WorkloadRegistration. The row's resource version fences concurrent rebinds while those are read.
func (r *Reconciler) pinLegacyIdentity(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	ref := sandbox.Spec.Identity
	if ref == nil || ref.UID != "" {
		return nil
	}
	uid, claimErr := r.Claims.ClaimedUID(ctx, sandbox)
	if uid == "" {
		record, err := r.Credentials.Inspect(ctx, runtimecredentials.Owner(sandbox))
		if err != nil {
			return errors.Join(claimErr, err)
		}
		if record == nil || record.Deleting || record.Subject.Name != ref.Name || record.Subject.UID == "" {
			return claimErr
		}
		uid = string(record.Subject.UID)
	}
	sandbox.Spec.Identity.UID = uid
	if err := r.Rows.WriteSpec(ctx, sandbox); err != nil {
		return fmt.Errorf("pin the Sandbox's acting Identity: %w", err)
	}
	return nil
}

// owned is the metadata of an object named after the Sandbox and labeled with it.
func owned(sandbox *sandboxapi.Sandbox) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: sandbox.Name, Namespace: sandbox.Namespace, Labels: sandboxLabels(sandbox)}
}
