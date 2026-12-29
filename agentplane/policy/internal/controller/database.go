package policycontroller

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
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
func withCurrentBinding(ctx context.Context, store *identitystore.Store, prior identitystore.PolicyRecord,
	apply func(*identitystore.PolicyTx, identitystore.PolicyRecord) error,
) error {
	stored, err := storedBinding(prior)
	if err != nil {
		return err
	}
	return store.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
		record, err := tx.Policy(identitystore.Binding, prior.Name)
		if errors.Is(err, identitystore.ErrPolicyNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		current, err := storedBinding(record)
		if err != nil {
			return err
		}
		if record.UID != prior.UID || current.GetGeneration() != stored.GetGeneration() {
			return identitystore.ErrPolicyChanged
		}
		return apply(tx, record)
	})
}

func storedBinding(record identitystore.PolicyRecord) (*recordspb.PolicyBinding, error) {
	stored, ok := record.Proto.(*recordspb.PolicyBinding)
	if !ok {
		return nil, fmt.Errorf("%s %q record is %T", record.Kind, record.Name, record.Proto)
	}
	return stored, nil
}

func expireBinding(ctx context.Context, store *identitystore.Store, binding identitystore.PolicyRecord, now time.Time) (time.Duration, bool, error) {
	stored, err := storedBinding(binding)
	if err != nil {
		return 0, false, err
	}
	expires := stored.GetSpec().GetExpiresAt()
	if expires == nil {
		return 0, false, nil
	}
	if delay := expires.AsTime().Sub(now); delay > 0 {
		return delay, false, nil
	}
	err = withCurrentBinding(ctx, store, binding, func(tx *identitystore.PolicyTx, current identitystore.PolicyRecord) error {
		return tx.Delete(current)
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
		if ctx.Err() != nil {
			return delay, errors.Join(append(failures, ctx.Err())...)
		}
		next, _, err := expireBinding(ctx, store, record, now)
		if next > 0 {
			delay = min(delay, next)
		}
		if err != nil && !errors.Is(err, identitystore.ErrPolicyChanged) {
			failures = append(failures, fmt.Errorf("expiring binding %q: %w", record.Name, err))
		}
	}
	return delay, errors.Join(failures...)
}
