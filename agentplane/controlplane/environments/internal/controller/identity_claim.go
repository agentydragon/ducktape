package controller

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/runtimecredentials"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identityclaims"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
)

const (
	// reasonIdentityClaimUnavailable is why no workload starts: PolicyService did not take the Environment's claim on its
	// Identity, so the Identity could still be deleted under it.
	reasonIdentityClaimUnavailable = "IdentityClaimUnavailable"
	reasonIdentityHasOIDCLogin     = "IdentityHasOIDCLogin"
	// claimRetry is how long a failed bind waits: no watch event ends it.
	claimRetry = 5 * time.Second
)

// holdClaim makes the Environment's claim match what the Identity view says it names: held on a live Identity, released
// when it names none, and left alone while the view cannot say. It is the repair path for an Environment written by Flux
// or `kubectl`, which never went through the EnvironmentService. A failed bind gates the next start only (the
// returned gate); a running workload is never stopped for it.
func (r *Reconciler) holdClaim(ctx context.Context, environment *environmentapi.Environment, lookup runtimecredentials.IdentityLookup) (*unready, error) {
	switch lookup := lookup.(type) {
	case runtimecredentials.UnknownIdentity:
		return nil, nil
	case runtimecredentials.LiveIdentity:
		identity := auth.Identity{Name: lookup.Identity.Name, UID: string(lookup.Identity.UID)}
		err := r.Claims.Hold(ctx, environment, identity)
		switch {
		case err == nil:
			return nil, nil
		case errors.Is(err, identityclaims.ErrIdentityGone):
			return &unready{reason: runtimecredentials.ReasonIdentityMissing, message: fmt.Sprintf("Identity %s does not exist", identity.Name), retryAfter: claimRetry}, nil
		case errors.Is(err, identityclaims.ErrLoginIdentity):
			return &unready{reason: reasonIdentityHasOIDCLogin, message: fmt.Sprintf("Identity %s has an OIDC login and cannot back an Environment", identity.Name)}, nil
		default:
			return &unready{reason: reasonIdentityClaimUnavailable, message: fmt.Sprintf("claiming Identity %s failed: %v", identity.Name, err), retryAfter: claimRetry}, nil
		}
	default:
		return nil, r.Claims.Drop(ctx, types.NamespacedName{Namespace: environment.Namespace, Name: environment.Name})
	}
}

// claimSync runs the claim Sync at startup and on a ticker. The namespace lock serializes replicas.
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
		if err := s.reconciler.withWriter(ctx, "", func(ctx context.Context) error { return owner.Sync(ctx, s.reconciler.listBindings) }); err != nil && ctx.Err() == nil {
			log.Error(err, "Identity claim sync failed; the next tick retries")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// listBindings is every Environment that names a live Identity, read from the rows with the Identity incarnation the view
// resolves. An Environment whose Identity is gone has no claim. A view that is not current fails the sync rather than
// dropping claims.
func (r *Reconciler) listBindings(ctx context.Context) ([]environmentclaims.Binding, error) {
	environments, _, err := r.Rows.ListPage(ctx, r.Namespace, "", 0)
	if err != nil {
		return nil, fmt.Errorf("list Environments: %w", err)
	}
	snapshot := r.Identities.Snapshot()
	var bindings []environmentclaims.Binding
	for i := range environments {
		environment := &environments[i]
		ref := environment.Spec.Identity
		if ref == nil {
			continue
		}
		identity, found, err := snapshot.LookupUID(ref.UID)
		if err != nil {
			return nil, err
		}
		if found {
			bindings = append(bindings, environmentclaims.Binding{Environment: environment.Key(), Key: environmentclaims.Key(environment), Identity: identity})
		}
	}
	return bindings, nil
}
