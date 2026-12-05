package policycontroller

import (
	"context"
	"errors"
	"fmt"

	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	IntentSourceAnn = "policy.agentplane.allegedly.works/intent-source"
	intentSource    = "postgres"
)

var errForeignServiceAccount = errors.New("ServiceAccount is not owned by this PostgreSQL account record")

func (r *Reconciler) accountLabels(account *policyapi.ManagedServiceAccount) map[string]string {
	return map[string]string{
		ManagedByLabel: FieldManager, PolicyNamespaceLbl: r.PolicyNamespace,
		ManagedAccountUIDLabel: string(account.UID),
	}
}

func (r *Reconciler) ownsAccount(obj client.Object, account *policyapi.ManagedServiceAccount) bool {
	if obj.GetAnnotations()[IntentSourceAnn] != intentSource ||
		obj.GetAnnotations()[ManagedAccountAnnotation] != account.Name {
		return false
	}
	for key, value := range r.accountLabels(account) {
		if obj.GetLabels()[key] != value {
			return false
		}
	}
	return true
}

// PostgreSQL owns intent, so the native object has no Kubernetes owner reference. A foreign
// same-named object is never adopted, including one provisioned by the legacy controller.
func (r *Reconciler) ensureServiceAccount(ctx context.Context, account *policyapi.ManagedServiceAccount) (*corev1.ServiceAccount, error) {
	key := types.NamespacedName{Namespace: r.AccountsNamespace, Name: account.Name}
	var existing corev1.ServiceAccount
	err := r.APIReader.Get(ctx, key, &existing)
	if err == nil {
		if !r.ownsAccount(&existing, account) || !existing.DeletionTimestamp.IsZero() {
			return nil, fmt.Errorf("%s: %w", key, errForeignServiceAccount)
		}
		return &existing, nil
	}
	if !apierrors.IsNotFound(err) {
		return nil, err
	}
	automount := false
	created := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: key.Namespace, Name: key.Name, Labels: r.accountLabels(account),
			Annotations: map[string]string{ManagedAccountAnnotation: account.Name, IntentSourceAnn: intentSource},
		},
		// Agentplane impersonates the ServiceAccount; Pods do not run as it.
		AutomountServiceAccountToken: &automount,
	}
	if err := r.Create(ctx, created); err != nil {
		return nil, err
	}
	return created, nil
}

func (r *Reconciler) removeServiceAccount(ctx context.Context, account *policyapi.ManagedServiceAccount) error {
	var current corev1.ServiceAccount
	err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: r.AccountsNamespace, Name: account.Name}, &current)
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	if err == nil && r.ownsAccount(&current, account) {
		if err := r.deleteNative(ctx, &current); err != nil {
			return err
		}
		if err := r.pruneNativesFor(ctx, current.UID); err != nil {
			return err
		}
		// A successful DELETE can be asynchronous (e.g. a finalizer).
		return errCleanupPending
	}
	// In case the ServiceAccount was deleted independently while the worker was down.
	if prior := account.Status.ServiceAccount; prior != nil {
		return r.pruneNativesFor(ctx, prior.UID)
	}
	return nil
}

func (r *Reconciler) pruneNativesFor(ctx context.Context, uid types.UID) error {
	labels := client.MatchingLabels{ManagedByLabel: FieldManager, PolicyNamespaceLbl: r.PolicyNamespace}
	var roleBindings rbacv1.RoleBindingList
	var clusterBindings rbacv1.ClusterRoleBindingList
	if err := r.APIReader.List(ctx, &roleBindings, labels); err != nil {
		return err
	}
	if err := r.APIReader.List(ctx, &clusterBindings, labels); err != nil {
		return err
	}
	var natives []client.Object
	for i := range roleBindings.Items {
		natives = append(natives, &roleBindings.Items[i])
	}
	for i := range clusterBindings.Items {
		natives = append(natives, &clusterBindings.Items[i])
	}
	var pending error
	for _, native := range natives {
		if native.GetAnnotations()[SubjectUIDAnn] != string(uid) {
			continue
		}
		pending = errors.Join(pending, errCleanupPending, r.deleteNative(ctx, native))
	}
	return pending
}
