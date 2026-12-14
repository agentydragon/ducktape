package policycontroller

import (
	"context"
	"errors"
	"slices"
	"time"

	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
)

var errCleanupPending = errors.New("target cleanup not yet confirmed")

// The leader is the only process that materializes grant intent. PostgreSQL records are the
// durable work queue, including after a crash between sending a target delete and observing it.
type kubernetesIntentWorker struct{ r *Reconciler }

func (k kubernetesIntentWorker) NeedLeaderElection() bool { return true }

func (k kubernetesIntentWorker) Start(ctx context.Context) error {
	targetWake, releaseTarget, err := k.r.Policies.SubscribePolicies()
	if err != nil {
		return err
	}
	defer releaseTarget()
	expiryWake, releaseExpiry, err := k.r.Policies.SubscribePolicies()
	if err != nil {
		return err
	}
	defer releaseExpiry()

	// Expiry is a database-only operation. Its timer must run even while the
	// target worker is blocked on a request or walking many unrelated records.
	expiryDone := make(chan struct{})
	go func() {
		defer close(expiryDone)
		runPolicyLoop(ctx, expiryWake, "marking Kubernetes intent expiries", func(ctx context.Context, now time.Time) (time.Duration, error) {
			return expireKubernetesIntents(ctx, k.r.Policies, k.r.PolicySweepInterval, now)
		})
	}()
	runPolicyLoop(ctx, targetWake, "reconciling Kubernetes grant intent", func(ctx context.Context, _ time.Time) (time.Duration, error) {
		return k.r.PolicySweepInterval, k.reconcileTargets(ctx)
	})
	<-expiryDone
	return nil
}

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

func expireKubernetesIntents(ctx context.Context, store *identitystore.Store, sweepInterval time.Duration, now time.Time) (time.Duration, error) {
	delay := sweepInterval
	ctx, cancel := context.WithTimeout(ctx, delay)
	defer cancel()
	grants, err := store.Policies(ctx, identitystore.Grant)
	if err != nil {
		return delay, err
	}

	var expired []pendingExpiry
	for _, record := range grants {
		var grant policyapi.ServiceAccountGrant
		if err := record.Decode(&grant); err != nil {
			return delay, err
		}
		if expires := grant.Spec.ExpiresAt; grant.DeletionTimestamp == nil && expires != nil {
			if remaining := expires.Sub(now); remaining > 0 {
				delay = min(delay, remaining)
			} else {
				expired = append(expired, pendingExpiry{record, &grant})
			}
		}
	}
	if len(expired) != 0 {
		err := store.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
			for _, entry := range expired {
				current, err := tx.Policy(entry.record.Kind, entry.record.Name)
				if errors.Is(err, identitystore.ErrPolicyNotFound) {
					continue
				}
				if err != nil {
					return err
				}
				if sameRecord(current, entry.record) {
					entry.object.SetDeletionTimestamp(&metav1.Time{Time: now})
					if err := updatePolicyObject(tx, &current, entry.object); err != nil {
						return err
					}
				}
			}
			return nil
		})
		return delay, err
	}
	return delay, nil
}

func (k kubernetesIntentWorker) reconcileTargets(ctx context.Context) error {
	grants, err := k.r.Policies.Policies(ctx, identitystore.Grant)
	if err != nil {
		return err
	}
	sets, err := k.r.Policies.Policies(ctx, identitystore.RoleSet)
	if err != nil {
		return err
	}
	// Each target operation is bounded; continue to process other intents after failures.
	var failures []error
	run := func(f func(context.Context) error) error {
		targetCtx, cancel := context.WithTimeout(ctx, k.r.PolicySweepInterval)
		defer cancel()
		err := f(targetCtx)
		if err != nil && !errors.Is(err, errCleanupPending) {
			failures = append(failures, err)
		}
		return err
	}
	grantsConverged := true
	for _, record := range grants {
		if run(func(ctx context.Context) error { return k.grant(ctx, record) }) != nil {
			grantsConverged = false
		}
	}
	// Active grants exclude deleted sets. Only confirm set removal after all grants have
	// converged against that absence. An unrelated grant error conservatively delays this.
	if grantsConverged {
		for _, record := range sets {
			var set policyapi.KubernetesRoleSet
			if err := record.Decode(&set); err != nil {
				return err
			}
			if set.DeletionTimestamp != nil {
				failures = append(failures, k.confirmRemoval(ctx, record))
			}
		}
	}
	return errors.Join(failures...)
}

type pendingExpiry struct {
	record identitystore.PolicyRecord
	object *policyapi.ServiceAccountGrant
}

func sameRecord(a, b identitystore.PolicyRecord) bool {
	return a.UID == b.UID && a.Revision == b.Revision
}

func (k kubernetesIntentWorker) finish(ctx context.Context, prior identitystore.PolicyRecord, save func(*identitystore.PolicyTx, identitystore.PolicyRecord) error) error {
	return k.r.Policies.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
		record, err := tx.Policy(prior.Kind, prior.Name)
		if err != nil {
			return err
		}
		if !sameRecord(prior, record) {
			return identitystore.ErrPolicyChanged
		}
		return save(tx, record)
	})
}

func (k kubernetesIntentWorker) confirmRemoval(ctx context.Context, record identitystore.PolicyRecord) error {
	return k.finish(ctx, record, func(tx *identitystore.PolicyTx, current identitystore.PolicyRecord) error {
		return tx.Delete(current)
	})
}

func (k kubernetesIntentWorker) grant(ctx context.Context, record identitystore.PolicyRecord) error {
	var grant policyapi.ServiceAccountGrant
	if err := record.Decode(&grant); err != nil {
		return err
	}
	if grant.DeletionTimestamp != nil {
		if err := k.r.converge(ctx, grantOwner, grant.Name, nil); err != nil {
			return err
		}
		return k.confirmRemoval(ctx, record)
	}
	if !policyapi.Live(grant.Spec.ExpiresAt, time.Now()) {
		return errCleanupPending
	}
	e, err := k.r.expandGrant(ctx, &grant)
	if err == nil {
		err = k.r.converge(ctx, grantOwner, grant.Name, e.desired)
	}
	if err != nil {
		e.reason, e.message = "ApplyFailed", err.Error()
	}
	condition := e.condition()
	condition.ObservedGeneration = grant.Generation
	changed := apimeta.SetStatusCondition(&grant.Status.Conditions, condition)
	if !changed && slices.Equal(grant.Status.MissingRoles, e.missingRoles) {
		return err
	}
	grant.Status.MissingRoles = e.missingRoles
	return errors.Join(err, k.finish(ctx, record, func(tx *identitystore.PolicyTx, current identitystore.PolicyRecord) error {
		return updatePolicyObject(tx, &current, &grant)
	}))
}
