package policycontroller

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/reference"
	environmentpb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/v1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/rpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
)

func runPolicyLoop(ctx context.Context, wake <-chan struct{}, description string, pass func(context.Context, time.Time) (time.Duration, error)) {
	for ctx.Err() == nil {
		start := time.Now()
		delay, err := pass(ctx, start)
		if err != nil && ctx.Err() == nil {
			ctrl.LoggerFrom(ctx).Error(err, description)
		}
		timer := time.NewTimer(max(0, delay-time.Since(start)))
		select {
		case <-ctx.Done():
		case <-timer.C:
		case <-wake:
		}
		timer.Stop()
	}
}

// withCurrentBinding accepts intervening status updates but rejects a new incarnation
// or spec. Always write against the latest conditions under the policy transaction.
func withCurrentBinding(ctx context.Context, store *identitystore.Store, binding *policyapi.PolicyBinding,
	apply func(*identitystore.PolicyTx, identitystore.PolicyRecord, *policyapi.PolicyBinding) error,
) error {
	return store.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
		record, err := tx.Policy(identitystore.Binding, binding.Name)
		if errors.Is(err, identitystore.ErrPolicyNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		var current policyapi.PolicyBinding
		if err := record.Decode(&current); err != nil {
			return err
		}
		if binding.UID != current.UID || binding.Generation != current.Generation {
			return identitystore.ErrPolicyChanged
		}
		return apply(tx, record, &current)
	})
}

func expireBinding(ctx context.Context, store *identitystore.Store, binding *policyapi.PolicyBinding, now time.Time) (time.Duration, bool, error) {
	if binding.Spec.ExpiresAt == nil {
		return 0, false, nil
	}
	if delay := binding.Spec.ExpiresAt.Sub(now); delay > 0 {
		return delay, false, nil
	}
	err := withCurrentBinding(ctx, store, binding, func(tx *identitystore.PolicyTx, record identitystore.PolicyRecord, _ *policyapi.PolicyBinding) error {
		return tx.Delete(record)
	})
	return 0, err == nil, err
}

// RunCatalogExpiry withdraws expired database grants independently of owner cleanup.
func RunCatalogExpiry(ctx context.Context, store *identitystore.Store, sweepInterval time.Duration) error {
	wake, release, err := store.SubscribePolicies()
	if err != nil {
		return err
	}
	defer release()
	runPolicyLoop(ctx, wake, "expiring database policies", func(ctx context.Context, now time.Time) (time.Duration, error) {
		return expireCatalogBindings(ctx, store, sweepInterval, now)
	})
	return nil
}

func expireCatalogBindings(ctx context.Context, store *identitystore.Store, sweepInterval time.Duration, now time.Time) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, sweepInterval)
	defer cancel()
	records, err := store.Policies(ctx, identitystore.Binding)
	if err != nil {
		return sweepInterval, err
	}
	delay := sweepInterval
	var failures []error
	for _, record := range records {
		var binding policyapi.PolicyBinding
		if err := record.Decode(&binding); err != nil {
			failures = append(failures, err)
			continue
		}
		if ctx.Err() != nil {
			return delay, errors.Join(append(failures, ctx.Err())...)
		}
		next, _, err := expireBinding(ctx, store, &binding, now)
		if next > 0 {
			delay = min(delay, next)
		}
		if err != nil && !errors.Is(err, identitystore.ErrPolicyChanged) {
			failures = append(failures, fmt.Errorf("expiring binding %q: %w", binding.Name, err))
		}
	}
	return delay, errors.Join(failures...)
}

// OwnerCleanup removes policies left behind when a Sandbox disappears.
type OwnerCleanup struct {
	Policies      *identitystore.Store
	Environments  rpc.EnvironmentReader
	SweepInterval time.Duration
}

func (r *OwnerCleanup) NeedLeaderElection() bool { return true }

func (r *OwnerCleanup) Start(ctx context.Context) error {
	wake, release, err := r.Policies.SubscribePolicies()
	if err != nil {
		return err
	}
	defer release()
	runPolicyLoop(ctx, wake, "checking Sandbox policy owners", func(ctx context.Context, _ time.Time) (time.Duration, error) {
		return r.SweepInterval, r.refresh(ctx)
	})
	return nil
}

func (r *OwnerCleanup) refresh(ctx context.Context) error {
	bindings, err := r.Policies.Policies(ctx, identitystore.Binding)
	if err != nil {
		return err
	}
	sets, err := r.Policies.Policies(ctx, identitystore.Set)
	if err != nil {
		return err
	}
	var orphaned []identitystore.PolicyRecord
	var failures []error
	for _, record := range bindings {
		var binding policyapi.PolicyBinding
		if err := record.Decode(&binding); err != nil {
			return err
		}
		live, err := r.ownersLive(ctx, binding.OwnerReferences)
		if err != nil {
			failures = append(failures, fmt.Errorf("checking owners of %s %q: %w", record.Kind, record.Name, err))
		} else if !live {
			orphaned = append(orphaned, record)
		}
	}
	for _, record := range sets {
		var set policyapi.PolicySet
		if err := record.Decode(&set); err != nil {
			return err
		}
		live, err := r.ownersLive(ctx, set.OwnerReferences)
		if err != nil {
			failures = append(failures, fmt.Errorf("checking owners of %s %q: %w", record.Kind, record.Name, err))
		} else if !live {
			orphaned = append(orphaned, record)
		}
	}
	if len(orphaned) != 0 {
		if err := r.Policies.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
			for _, prior := range orphaned {
				current, err := tx.Policy(prior.Kind, prior.Name)
				if errors.Is(err, identitystore.ErrPolicyNotFound) {
					continue
				}
				if err != nil {
					return err
				}
				if prior.UID == current.UID && prior.Revision == current.Revision {
					if err := tx.Delete(current); err != nil {
						return err
					}
				}
			}
			return nil
		}); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (r *OwnerCleanup) ownersLive(ctx context.Context, refs []metav1.OwnerReference) (bool, error) {
	if len(refs) == 0 {
		return true, nil
	}
	for _, ref := range refs {
		switch ref.Kind {
		case reference.SandboxKind:
			live, err := r.sandboxLive(ctx, ref)
			if err != nil || live {
				return live, err
			}
		default:
			return false, fmt.Errorf("unsupported owner %s/%s", ref.Kind, ref.Name)
		}
	}
	return false, nil
}

// sandboxLive asks EnvironmentService whether the Sandbox incarnation ref names is recorded, a deleting one included.
func (r *OwnerCleanup) sandboxLive(ctx context.Context, ref metav1.OwnerReference) (bool, error) {
	_, err := r.Environments.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{
		EnvironmentUid: string(ref.UID),
	})
	if status.Code(err) == codes.NotFound {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read Sandbox %s: %w", ref.Name, err)
	}
	return true, nil
}
