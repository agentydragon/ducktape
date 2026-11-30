package rpc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// sweepInterval is how often the leader looks for bindings that no live Identity owns.
const sweepInterval = time.Minute

// deleteIdentityBindings deletes every PolicyBinding the Identity incarnation uid owns by label; one already gone
// is fine.
func (s *Service) deleteIdentityBindings(ctx context.Context, uid types.UID) error {
	var bindings policyapi.PolicyBindingList
	if err := s.objects.List(ctx, &bindings, client.InNamespace(s.namespace), client.MatchingLabels{policyapi.IdentityUIDLabel: string(uid)}); err != nil {
		return fmt.Errorf("listing PolicyBindings of Identity %s: %w", uid, err)
	}
	return s.deleteBindings(ctx, bindings.Items)
}

func (s *Service) deleteBindings(ctx context.Context, bindings []policyapi.PolicyBinding) error {
	var failures []error
	for _, binding := range bindings {
		if err := s.objects.Delete(ctx, &binding, client.Preconditions{UID: &binding.UID}); err != nil && !apierrors.IsNotFound(err) {
			failures = append(failures, fmt.Errorf("deleting PolicyBinding %s: %w", binding.Name, err))
		}
	}
	return errors.Join(failures...)
}

// SweepOrphanedBindings deletes the PolicyBindings that carry an identity-uid label naming no live Identity. It
// repairs a crash between DeleteIdentity's commit and its cascade, and a grant that raced the delete and created its
// binding after the cascade listed.
func (s *Service) SweepOrphanedBindings(ctx context.Context) error {
	// Bindings first: a binding's Identity existed when the binding was created, so one missing from the later
	// Identity list was deleted, never merely not yet created.
	var bindings policyapi.PolicyBindingList
	if err := s.objects.List(ctx, &bindings, client.InNamespace(s.namespace), client.HasLabels{policyapi.IdentityUIDLabel}); err != nil {
		return fmt.Errorf("listing labeled PolicyBindings: %w", err)
	}
	var identities policyapi.IdentityList
	if err := s.objects.List(ctx, &identities, client.InNamespace(s.namespace)); err != nil {
		return fmt.Errorf("listing Identities: %w", err)
	}
	live := map[string]bool{}
	for _, identity := range identities.Items {
		live[string(identity.UID)] = true
	}
	var orphaned []policyapi.PolicyBinding
	for _, binding := range bindings.Items {
		if !live[binding.Labels[policyapi.IdentityUIDLabel]] {
			orphaned = append(orphaned, binding)
		}
	}
	return s.deleteBindings(ctx, orphaned)
}

// BindingSweeper runs SweepOrphanedBindings every sweepInterval on the elected leader replica.
//
// CLEANUP(added 2026-11-30): Replace the controller-runtime leader election with a postgres/lease once slice 4.2
// of agentplane/plans/identity_ownership.md lands it.
type BindingSweeper struct{ Service *Service }

func (BindingSweeper) NeedLeaderElection() bool { return true }

func (b BindingSweeper) Start(ctx context.Context) error {
	ticker := time.NewTicker(sweepInterval)
	defer ticker.Stop()
	for {
		if err := b.Service.SweepOrphanedBindings(ctx); err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "PolicyService orphaned PolicyBinding sweep failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
