package policycontroller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"
)

func (r *Reconciler) readBinding(ctx context.Context, name client.ObjectKey, binding *policyapi.PolicyBinding) error {
	record, err := r.Policies.Policy(ctx, identitystore.Binding, name.Name)
	if err != nil {
		return err
	}
	return record.Decode(binding)
}

func (r *Reconciler) readSet(ctx context.Context, name client.ObjectKey, set *policyapi.PolicySet) error {
	record, err := r.Policies.Policy(ctx, identitystore.Set, name.Name)
	if err != nil {
		return err
	}
	return record.Decode(set)
}

func (r *Reconciler) listBindings(ctx context.Context) ([]policyapi.PolicyBinding, error) {
	records, err := r.Policies.Policies(ctx, identitystore.Binding)
	if err != nil {
		return nil, err
	}
	items := make([]policyapi.PolicyBinding, len(records))
	for i, record := range records {
		if err := record.Decode(&items[i]); err != nil {
			return nil, err
		}
	}
	return items, nil
}

func policyNotFound(err error) bool {
	return apierrors.IsNotFound(err) || errors.Is(err, identitystore.ErrPolicyNotFound)
}

func updatePolicyObject(tx *identitystore.PolicyTx, record *identitystore.PolicyRecord, obj metav1.Object) error {
	var err error
	record.Object, err = json.Marshal(obj)
	if err != nil {
		return err
	}
	return tx.Update(record)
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

// RunCatalogExpiry withdraws expired database grants when Kubernetes reconciliation is disabled.
func RunCatalogExpiry(ctx context.Context, store *identitystore.Store, sweepInterval time.Duration) error {
	wake, release, err := store.SubscribePolicies()
	if err != nil {
		return err
	}
	defer release()
	runPolicyLoop(ctx, wake, "expiring database policies", func(ctx context.Context, now time.Time) (time.Duration, error) {
		bindingDelay, bindingErr := expireCatalogBindings(ctx, store, sweepInterval, now)
		intentDelay, intentErr := expireKubernetesIntents(ctx, store, sweepInterval, now)
		return min(bindingDelay, intentDelay), errors.Join(bindingErr, intentErr)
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
		if conflictingExpiry(&binding, binding.Spec.ExpiresAt) {
			continue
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

func (r *Reconciler) databaseBindingStatus(ctx context.Context, binding *policyapi.PolicyBinding, e expansion) error {
	return withCurrentBinding(ctx, r.Policies, binding, func(tx *identitystore.PolicyTx, record identitystore.PolicyRecord, current *policyapi.PolicyBinding) error {
		condition := e.condition()
		condition.ObservedGeneration = current.Generation
		if !apimeta.SetStatusCondition(&current.Status.Conditions, condition) && slices.Equal(current.Status.MissingRoles, e.missingRoles) {
			return nil
		}
		current.Status.MissingRoles = e.missingRoles
		return updatePolicyObject(tx, &record, current)
	})
}

// databasePolicyQueue reconciles the DB catalog and the Kubernetes owners it refers to. Change
// notifications wake it across replicas. Periodic sweeps cover owner and role changes even when
// the database catalog has stayed the same, including owners deleted during controller downtime.
type databasePolicyQueue struct {
	reconciler *Reconciler
	events     chan event.GenericEvent
}

func (q databasePolicyQueue) NeedLeaderElection() bool { return true }

func (q databasePolicyQueue) Start(ctx context.Context) error {
	wake, release, err := q.reconciler.Policies.SubscribePolicies()
	if err != nil {
		return err
	}
	defer release()
	ticker := time.NewTicker(q.reconciler.PolicySweepInterval)
	defer ticker.Stop()
	previous := map[string]struct{}{}
	for {
		next, err := q.refresh(ctx, previous)
		if err != nil && ctx.Err() == nil {
			ctrl.LoggerFrom(ctx).Error(err, "refreshing database policies")
		}
		if next != nil {
			previous = next
		}
		select {
		case <-ctx.Done():
			return nil
		case <-wake:
		case <-ticker.C:
		}
	}
}

func (q databasePolicyQueue) refresh(ctx context.Context, previous map[string]struct{}) (map[string]struct{}, error) {
	r := q.reconciler
	bindings, err := r.Policies.Policies(ctx, identitystore.Binding)
	if err != nil {
		return nil, err
	}
	sets, err := r.Policies.Policies(ctx, identitystore.Set)
	if err != nil {
		return nil, err
	}
	next := make(map[string]struct{}, len(bindings))
	pending := make(map[string]struct{}, len(bindings)+len(previous))
	for name := range previous {
		pending[name] = struct{}{}
	}
	var orphaned []identitystore.PolicyRecord
	var failures []error
	for _, record := range bindings {
		var binding policyapi.PolicyBinding
		if err := record.Decode(&binding); err != nil {
			return nil, err
		}
		live, err := r.ownersLive(ctx, binding.OwnerReferences)
		if err != nil {
			failures = append(failures, fmt.Errorf("checking owners of %s %q: %w", record.Kind, record.Name, err))
		} else if !live {
			orphaned = append(orphaned, record)
		}
		next[record.Name] = struct{}{}
		pending[record.Name] = struct{}{}
	}
	for _, record := range sets {
		var set policyapi.PolicySet
		if err := record.Decode(&set); err != nil {
			return nil, err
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
				if sameRecord(prior, current) {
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
	for name := range pending {
		object := &policyapi.PolicyBinding{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: r.PolicyNamespace}}
		select {
		case q.events <- event.GenericEvent{Object: object}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return next, errors.Join(failures...)
}

func (r *Reconciler) ownersLive(ctx context.Context, refs []metav1.OwnerReference) (bool, error) {
	if len(refs) == 0 {
		return true, nil
	}
	for _, ref := range refs {
		switch ref.Kind {
		case sandboxapi.SandboxKind:
			live, err := r.sandboxLive(ctx, ref)
			if err != nil || live {
				return live, err
			}
		case "ManagedServiceAccount":
			// Legacy record UID references cannot be carried across this cutover.
			continue
		case "PostgresManagedServiceAccount":
			if ref.APIVersion != identitystore.ManagedAccountOwnerKind.GroupVersion().String() {
				return false, fmt.Errorf("unsupported account owner API %s", ref.APIVersion)
			}
			record, err := r.Policies.Policy(ctx, identitystore.Account, ref.Name)
			if errors.Is(err, identitystore.ErrPolicyNotFound) {
				continue
			}
			if err != nil {
				return false, err
			}
			var account policyapi.ManagedServiceAccount
			if err := record.Decode(&account); err != nil {
				return false, err
			}
			if account.UID == ref.UID && account.DeletionTimestamp == nil && policyapi.Live(account.Spec.ExpiresAt, time.Now()) {
				return true, nil
			}
		default:
			return false, fmt.Errorf("unsupported owner %s/%s", ref.Kind, ref.Name)
		}
	}
	return false, nil
}

// sandboxLive asks EnvironmentService whether the Sandbox incarnation ref names is recorded, a deleting one included.
func (r *Reconciler) sandboxLive(ctx context.Context, ref metav1.OwnerReference) (bool, error) {
	_, err := r.Environments.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{
		Target: &identitypb.EnvironmentTarget{Namespace: r.PolicyNamespace, Name: ref.Name, Uid: string(ref.UID)},
	})
	if status.Code(err) == codes.NotFound {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read Sandbox %s: %w", ref.Name, err)
	}
	return true, nil
}

func (r *Reconciler) setupDatabaseBindings(mgr manager.Manager) error {
	queue := databasePolicyQueue{reconciler: r, events: make(chan event.GenericEvent, 64)}
	if err := mgr.Add(queue); err != nil {
		return err
	}
	return ctrl.NewControllerManagedBy(mgr).
		Named("database-policy-binding").
		WatchesRawSource(source.Channel(queue.events, &handler.EnqueueRequestForObject{})).
		Watches(&corev1.ServiceAccount{}, r.databaseBindingsBy(func(binding policyapi.PolicyBinding, account client.Object) bool {
			subject := binding.Spec.Subject
			return subject.Identity == nil && subject.Namespace == account.GetNamespace() && subject.Name == account.GetName()
		})).
		WatchesMetadata(&rbacv1.Role{}, r.databaseBindingsBy(missingDatabaseRole(roleKey))).
		WatchesMetadata(&rbacv1.ClusterRole{}, r.databaseBindingsBy(missingDatabaseRole(clusterRoleKey))).
		Watches(&rbacv1.RoleBinding{}, r.toOwner(bindingOwner)).
		Watches(&rbacv1.ClusterRoleBinding{}, r.toOwner(bindingOwner)).
		Complete(r)
}

func (r *Reconciler) databaseBindingsBy(matches func(policyapi.PolicyBinding, client.Object) bool) handler.EventHandler {
	return handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, object client.Object) []reconcile.Request {
		bindings, err := r.listBindings(ctx)
		if err != nil {
			ctrl.LoggerFrom(ctx).Error(err, "listing database bindings affected by Kubernetes event")
			return nil
		}
		var requests []reconcile.Request
		for _, binding := range bindings {
			if matches(binding, object) {
				requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&binding)})
			}
		}
		return requests
	})
}

func missingDatabaseRole(key func(client.Object) string) func(policyapi.PolicyBinding, client.Object) bool {
	return func(binding policyapi.PolicyBinding, role client.Object) bool {
		roleName := key(role)
		return slices.ContainsFunc(binding.Status.MissingRoles, func(missing policyapi.MissingRole) bool {
			return missingRoleKey(missing) == roleName
		})
	}
}
