package controller

import (
	"context"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/runtimecredentials"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// identityGate is why no workload may start, or nil: the Environment names no live Identity, or the
// Identity view cannot say. It gates only starts: a running workload is never stopped or has its
// credential revoked for it, and a stale view is never read as the Identity being gone. With no
// workload and no live Identity, nothing runs, which admission reads to allow binding it.
func (r *Reconciler) identityGate(ctx context.Context, environment *environmentapi.Environment, w workload) (*unready, error) {
	lookup, err := r.readIdentity(environment)
	if err != nil {
		return nil, err
	}
	_, gate := runtimecredentials.Identity(environment, lookup)
	blocked := credentialGate(gate)
	claimGate, err := r.holdClaim(ctx, environment, lookup)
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

// readIdentity looks up the Identity the Environment names in the view's current Snapshot, one per reconcile read, not
// the Snapshot a wakeup carried: the work queue coalesces and does not carry versions, and a reconcile should act on
// the newest state. A Snapshot that is not current answers UnknownIdentity rather than an error, so lifecycle work
// that needs no Identity proceeds.
func (r *Reconciler) readIdentity(environment *environmentapi.Environment) (runtimecredentials.IdentityLookup, error) {
	ref := environment.Spec.Identity
	if ref == nil || ref.UID == "" {
		return runtimecredentials.MissingIdentity{}, nil
	}
	identity, found, err := r.Identities.Snapshot().LookupUID(ref.UID)
	switch {
	case errors.Is(err, identitycache.ErrStale):
		return runtimecredentials.UnknownIdentity{}, nil
	case err != nil:
		return nil, err
	case !found || !ref.Matches(identity.Name, identity.UID):
		return runtimecredentials.MissingIdentity{}, nil
	}
	return runtimecredentials.LiveIdentity{Identity: registration.Identity{Name: identity.Name, UID: types.UID(identity.UID)}}, nil
}

// owned is the metadata of an object named after the Environment and labeled with it.
func owned(environment *environmentapi.Environment) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: environment.Name, Namespace: environment.Namespace, Labels: environmentLabels(environment)}
}
