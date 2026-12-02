package policycontroller

import (
	"context"
	"fmt"
	"time"

	egressapi "github.com/agentydragon/ducktape/agentplane/egress/api/v1alpha1"
	egressapplyv1 "github.com/agentydragon/ducktape/agentplane/egress/client/applyconfigurations/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	localAPIServerHost      = "kubernetes.default.svc.cluster.local"
	accountCredentialPrefix = "k8s-account-"

	EgressCredentialConflict = "EgressCredentialConflict"
	PolicySetConflict        = "PolicySetConflict"
)

func AccountCredentialName(name string) string { return accountCredentialPrefix + name }

type errForeignAccountUse struct{ reason, message string }

func (e *errForeignAccountUse) Error() string { return e.message }

func (r *Reconciler) ensureAccountUse(ctx context.Context, account *policyapi.ManagedServiceAccount, serviceAccount *corev1.ServiceAccount) error {
	name := AccountCredentialName(account.Name)
	host := "https://" + localAPIServerHost
	credential := egressapplyv1.EgressCredential(name, r.PolicyNamespace).
		WithLabels(r.accountLabels(account)).
		WithAnnotations(map[string]string{ManagedAccountAnnotation: account.Name, IntentSourceAnn: intentSource}).
		WithSpec(egressapplyv1.EgressCredentialSpec().
			WithDescription(fmt.Sprintf(
				"Kubernetes API server: %s, acting as the %s/%s ServiceAccount: %s Use kubectl --server %s --token %s "+
					"for Kubernetes commands. Check Agentplane egress rules for the live host and placeholder.",
				host, serviceAccount.Namespace, serviceAccount.Name, accountDescription(account), host, resources.Placeholder(name),
			)).
			WithSource(egressapplyv1.CredentialSource().WithKubernetesServiceAccount(
				egressapplyv1.KubernetesServiceAccountSource().WithNamespace(serviceAccount.Namespace).WithName(serviceAccount.Name),
			)).
			WithTargets(egressapplyv1.Target().WithHeader("Authorization").WithMethod(egressapi.SchemeToken).WithScheme("Bearer")))
	fields, err := runtime.DefaultUnstructuredConverter.ToUnstructured(credential)
	if err != nil {
		return err
	}
	desired := &unstructured.Unstructured{Object: fields}
	var current egressapi.EgressCredential
	err = r.APIReader.Get(ctx, client.ObjectKeyFromObject(desired), &current)
	switch {
	case apierrors.IsNotFound(err):
		err = r.Create(ctx, desired, client.FieldOwner(FieldManager))
	case err != nil:
		return err
	case !r.ownsAccount(&current, account) || !current.DeletionTimestamp.IsZero() || len(current.OwnerReferences) != 0:
		return &errForeignAccountUse{reason: EgressCredentialConflict, message: fmt.Sprintf("EgressCredential %s is not owned by this account or is being deleted", name)}
	default:
		desired.SetUID(current.UID)
		desired.SetResourceVersion(current.ResourceVersion)
		err = r.Apply(ctx, client.ApplyConfigurationFromUnstructured(desired), client.FieldOwner(FieldManager), client.ForceOwnership)
	}
	if err != nil {
		return err
	}
	return r.ensureDatabaseAccountSet(ctx, account, name)
}

func (r *Reconciler) removeAccountUse(ctx context.Context, account *policyapi.ManagedServiceAccount) error {
	var current egressapi.EgressCredential
	err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: r.PolicyNamespace, Name: AccountCredentialName(account.Name)}, &current)
	if apierrors.IsNotFound(err) || (err == nil && !r.ownsAccount(&current, account)) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := r.deleteNative(ctx, &current); err != nil {
		return err
	}
	return errCleanupPending
}

func accountDescription(account *policyapi.ManagedServiceAccount) string {
	if account.Spec.ExpiresAt == nil {
		return fmt.Sprintf("An account Agentplane created for ManagedServiceAccount %s.", account.Name)
	}
	return fmt.Sprintf("A temporary account Agentplane created for ManagedServiceAccount %s, deleted at %s.",
		account.Name, account.Spec.ExpiresAt.UTC().Format(time.RFC3339))
}
