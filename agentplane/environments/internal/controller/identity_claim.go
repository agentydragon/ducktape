package sandboxcontroller

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/runtimecredentials"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/sandboxclaims"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/identityclaims"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// reasonIdentityClaimUnavailable is why no workload starts: PolicyService did not take the Sandbox's claim on its
	// Identity, so the Identity could still be deleted under it.
	reasonIdentityClaimUnavailable = "IdentityClaimUnavailable"
	// claimRetry is how long a failed bind waits: no watch event ends it.
	claimRetry = 5 * time.Second
)

// holdClaim makes the Sandbox's claim match what the Identity view says it names: held on a live Identity, released
// when it names none, and left alone while the view cannot say. It is the repair path for a Sandbox written by Flux
// or `kubectl`, which never went through the EnvironmentService. A failed bind gates the next start only (the
// returned gate); a running workload is never stopped for it.
func (r *Reconciler) holdClaim(ctx context.Context, sandbox *sandboxapi.Sandbox, lookup runtimecredentials.IdentityLookup) (*unready, error) {
	switch lookup := lookup.(type) {
	case runtimecredentials.UnknownIdentity:
		return nil, nil
	case runtimecredentials.LiveIdentity:
		identity := auth.Identity{Name: lookup.Identity.Name, UID: string(lookup.Identity.UID)}
		err := r.Claims.Hold(ctx, sandbox, identity)
		switch {
		case err == nil:
			return nil, nil
		case errors.Is(err, identityclaims.ErrIdentityGone):
			return &unready{reason: runtimecredentials.ReasonIdentityMissing, message: fmt.Sprintf("Identity %s does not exist", identity.Name), retryAfter: claimRetry}, nil
		default:
			return &unready{reason: reasonIdentityClaimUnavailable, message: fmt.Sprintf("claiming Identity %s failed: %v", identity.Name, err), retryAfter: claimRetry}, nil
		}
	default:
		return nil, r.Claims.Drop(ctx, types.NamespacedName{Namespace: sandbox.Namespace, Name: sandbox.Name})
	}
}

// claimSync runs the claim Sync at startup and on a ticker. Only the leader runs it.
type claimSync struct{ reconciler *Reconciler }

func (s claimSync) Start(ctx context.Context) error {
	owner := s.reconciler.Claims
	if !owner.Enabled() {
		return nil
	}
	log := ctrl.Log.WithName("identity-claims")
	// A view that has not synced yet cannot say which Identities exist, and a sync built from it would drop claims.
	if err := s.reconciler.Identities.WaitCurrent(ctx); err != nil {
		return nil // Only ctx ending fails it: the manager is stopping.
	}
	ticker := time.NewTicker(owner.SyncInterval())
	defer ticker.Stop()
	for {
		if err := owner.Sync(ctx, s.reconciler.listBindings); err != nil && ctx.Err() == nil {
			log.Error(err, "Identity claim sync failed; the next tick retries")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// listBindings is every Sandbox that names a live Identity, read from the API server or the rows (not the cache,
// which can lag a bind that registered its claim just before the write), with the Identity incarnation the view
// resolves. A Sandbox whose Identity is gone has no claim. A view that is not current fails the sync rather than
// dropping claims.
func (r *Reconciler) listBindings(ctx context.Context) ([]sandboxclaims.Binding, error) {
	var sandboxes sandboxapi.SandboxList
	if err := r.sandboxes(r.Objects).List(ctx, &sandboxes, client.InNamespace(r.Namespace)); err != nil {
		return nil, fmt.Errorf("list Sandboxes: %w", err)
	}
	snapshot := r.Identities.Snapshot()
	var bindings []sandboxclaims.Binding
	for i := range sandboxes.Items {
		sandbox := &sandboxes.Items[i]
		ref := sandbox.Spec.Identity
		if ref == nil {
			continue
		}
		uid := ref.UID
		if uid == "" {
			// Preserve an existing claim until reconcile can pin it. A failed read stops the
			// sync before it can sweep any claims.
			var err error
			uid, err = r.Claims.ClaimedUID(ctx, sandbox)
			if err != nil {
				return nil, err
			}
			if uid == "" {
				continue
			}
		}
		identity, found, err := snapshot.Lookup(ref.Name)
		if err != nil {
			return nil, err
		}
		if found && identity.UID == uid {
			bindings = append(bindings, sandboxclaims.Binding{Sandbox: client.ObjectKeyFromObject(sandbox), Key: sandboxclaims.Key(sandbox), Identity: identity})
		}
	}
	return bindings, nil
}
