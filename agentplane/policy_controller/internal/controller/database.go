package policycontroller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"
)

func (r *Reconciler) readBinding(ctx context.Context, name client.ObjectKey, binding *policyapi.PolicyBinding) error {
	if kubePolicyFixtures && r.Policies == nil {
		return r.Get(ctx, name, binding)
	}
	record, err := r.Policies.Policy(ctx, identitystore.Binding, name.Name)
	if err != nil {
		return err
	}
	return record.Decode(binding)
}

func (r *Reconciler) readSet(ctx context.Context, name client.ObjectKey, set *policyapi.PolicySet) error {
	if kubePolicyFixtures && r.Policies == nil {
		return r.Get(ctx, name, set)
	}
	record, err := r.Policies.Policy(ctx, identitystore.Set, name.Name)
	if err != nil {
		return err
	}
	return record.Decode(set)
}

func (r *Reconciler) listBindings(ctx context.Context) ([]policyapi.PolicyBinding, error) {
	if kubePolicyFixtures && r.Policies == nil {
		var list policyapi.PolicyBindingList
		err := r.List(ctx, &list, client.InNamespace(r.PolicyNamespace))
		return list.Items, err
	}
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

func (r *Reconciler) expireBinding(ctx context.Context, binding *policyapi.PolicyBinding) (time.Duration, bool, error) {
	if kubePolicyFixtures && r.Policies == nil {
		return r.expire(ctx, binding, binding.Spec.ExpiresAt)
	}
	if binding.Spec.ExpiresAt == nil {
		return 0, false, nil
	}
	if delay := time.Until(binding.Spec.ExpiresAt.Time); delay > 0 {
		return delay, false, nil
	}
	err := r.Policies.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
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
		return tx.Delete(record)
	})
	return 0, err == nil, err
}

func (r *Reconciler) databaseBindingStatus(ctx context.Context, binding *policyapi.PolicyBinding, e expansion) error {
	return r.Policies.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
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
		if current.UID != binding.UID || current.Generation != binding.Generation {
			return identitystore.ErrPolicyChanged
		}
		condition := e.condition()
		condition.ObservedGeneration = current.Generation
		if !apimeta.SetStatusCondition(&current.Status.Conditions, condition) && slices.Equal(current.Status.MissingRoles, e.missingRoles) {
			return nil
		}
		current.Status.MissingRoles = e.missingRoles
		record.Object, err = json.Marshal(&current)
		if err != nil {
			return err
		}
		return tx.Update(&record)
	})
}

func (r *Reconciler) ensureDatabaseAccountSet(ctx context.Context, account *policyapi.ManagedServiceAccount, name string) error {
	spec := policyapi.PolicySetSpec{Rules: []policyapi.Rule{{
		Type: "egress", Hosts: []string{localAPIServerHost}, ClusterInternal: true,
		CredentialRef: &policyapi.CredentialRef{Name: name},
	}}}
	return r.Policies.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
		current, err := tx.Policy(identitystore.Account, account.Name)
		if err != nil {
			return err
		}
		var live policyapi.ManagedServiceAccount
		if err := current.Decode(&live); err != nil {
			return err
		}
		if live.UID != account.UID || live.Generation != account.Generation || live.DeletionTimestamp != nil ||
			!policyapi.Live(live.Spec.ExpiresAt, time.Now()) {
			return identitystore.ErrPolicyChanged
		}
		var set policyapi.PolicySet
		record, err := tx.Policy(identitystore.Set, name)
		switch {
		case errors.Is(err, identitystore.ErrPolicyNotFound):
			uid := uuid.New()
			set = policyapi.PolicySet{ObjectMeta: metav1.ObjectMeta{
				Name: name, Namespace: r.PolicyNamespace, UID: types.UID(uid.String()), Generation: 1,
				CreationTimestamp: metav1.Now(),
				OwnerReferences:   []metav1.OwnerReference{*metav1.NewControllerRef(account, databaseAccountOwnerKind)},
			}, Spec: spec}
			block := false
			set.OwnerReferences[0].BlockOwnerDeletion = &block
			object, err := json.Marshal(&set)
			if err != nil {
				return err
			}
			return tx.Insert(&identitystore.PolicyRecord{Kind: identitystore.Set, Name: name, UID: uid, Object: object})
		case err != nil:
			return err
		}
		if err := record.Decode(&set); err != nil {
			return err
		}
		if !metav1.IsControlledBy(&set, account) {
			return &errForeignAccountUse{
				reason:  PolicySetConflict,
				message: fmt.Sprintf("refusing to adopt PolicySet %s for ManagedServiceAccount %s uid=%s: it is not controlled by this account", set.Name, account.Name, account.UID),
			}
		}
		if apiequality.Semantic.DeepEqual(set.Spec, spec) {
			return nil
		}
		set.Spec = spec
		set.Generation++
		record.Object, err = json.Marshal(&set)
		if err != nil {
			return err
		}
		return tx.Update(&record)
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
		var object client.Object
		switch ref.Kind {
		case sandboxapi.SandboxKind:
			object = &sandboxapi.Sandbox{}
		case "ManagedServiceAccount":
			// Legacy record UID references cannot be carried across this cutover.
			continue
		case "PostgresManagedServiceAccount":
			if ref.APIVersion != databaseAccountOwnerKind.GroupVersion().String() {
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
			continue
		default:
			return false, fmt.Errorf("unsupported owner %s/%s", ref.Kind, ref.Name)
		}
		err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: r.PolicyNamespace, Name: ref.Name}, object)
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return false, err
		}
		if object.GetUID() == ref.UID {
			return true, nil
		}
	}
	return false, nil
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
