package policycontroller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const (
	localAPIServerHost       = "kubernetes.default.svc.cluster.local"
	EgressCredentialConflict = "EgressCredentialConflict"
	PolicySetConflict        = "PolicySetConflict"
)

type errForeignAccountUse struct{ reason, message string }

func (e *errForeignAccountUse) Error() string { return e.message }

func (r *Reconciler) ensureAccountUse(ctx context.Context, account *policyapi.ManagedServiceAccount, serviceAccount *corev1.ServiceAccount) error {
	name := identitystore.AccountCredentialName(account.Name)
	host := "https://" + localAPIServerHost
	credential := &policypb.EgressCredentialSpec{
		Description: fmt.Sprintf(
			"Kubernetes API server: %s, acting as the %s/%s ServiceAccount: %s Use kubectl --server %s --token %s "+
				"for Kubernetes commands. Check Agentplane egress rules for the live host and placeholder.",
			host, serviceAccount.Namespace, serviceAccount.Name, accountDescription(account), host, resources.Placeholder(name),
		),
		Source: &policypb.EgressCredentialSpec_Source{Source: &policypb.EgressCredentialSpec_Source_KubernetesServiceAccount_{KubernetesServiceAccount: &policypb.EgressCredentialSpec_Source_KubernetesServiceAccount{
			Namespace: serviceAccount.Namespace, Name: serviceAccount.Name,
		}}},
		Targets: []*policypb.EgressCredentialSpec_Target{{Header: "Authorization", Method: "schemeToken", Scheme: "Bearer"}},
	}
	if _, err := resources.CredentialFromAPI(&policypb.EgressCredential{Identity: &policypb.PolicyResourceIdentity{Name: name}, Spec: credential}); err != nil {
		return fmt.Errorf("generated account credential: %w", err)
	}
	spec := policyapi.PolicySetSpec{Rules: []policyapi.Rule{{
		Type: resources.EgressRuleType, Hosts: []string{localAPIServerHost}, ClusterInternal: true,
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
		if err := reconcileAccountUse(tx, account, r.PolicyNamespace, name, identitystore.Credential, EgressCredentialConflict,
			&identitystore.CredentialObject{}, credential, func(obj *identitystore.CredentialObject) **policypb.EgressCredentialSpec { return &obj.Spec }); err != nil {
			return err
		}
		return reconcileAccountUse(tx, account, r.PolicyNamespace, name, identitystore.Set, PolicySetConflict,
			&policyapi.PolicySet{}, spec, func(obj *policyapi.PolicySet) *policyapi.PolicySetSpec { return &obj.Spec })
	})
}

func reconcileAccountUse[Object metav1.Object, Spec any](tx *identitystore.PolicyTx, account *policyapi.ManagedServiceAccount,
	namespace, name string, kind identitystore.PolicyKind, conflict string, obj Object, desired Spec, spec func(Object) *Spec,
) error {
	record, err := tx.Policy(kind, name)
	exists := err == nil
	switch {
	case errors.Is(err, identitystore.ErrPolicyNotFound):
		record = identitystore.PolicyRecord{Kind: kind, Name: name, UID: uuid.New()}
		obj.SetNamespace(namespace)
		obj.SetName(name)
		obj.SetUID(types.UID(record.UID.String()))
		obj.SetGeneration(1)
		obj.SetCreationTimestamp(metav1.Now())
		ref := metav1.NewControllerRef(account, identitystore.ManagedAccountOwnerKind)
		block := false
		ref.BlockOwnerDeletion = &block
		obj.SetOwnerReferences([]metav1.OwnerReference{*ref})
	case err != nil:
		return err
	default:
		if err := record.Decode(obj); err != nil {
			return err
		}
		if !identitystore.OwnsAccountUse(obj, account) || obj.GetDeletionTimestamp() != nil || len(obj.GetOwnerReferences()) != 1 {
			return &errForeignAccountUse{reason: conflict, message: fmt.Sprintf("%s %s is not exclusively owned by this account", kind, name)}
		}
		if equalAccountUseSpec(*spec(obj), desired) {
			return nil
		}
		obj.SetGeneration(obj.GetGeneration() + 1)
	}
	*spec(obj) = desired
	record.Object, err = json.Marshal(obj)
	if err != nil {
		return err
	}
	if exists {
		return tx.Update(&record)
	}
	return tx.Insert(&record)
}

func accountDescription(account *policyapi.ManagedServiceAccount) string {
	if account.Spec.ExpiresAt == nil {
		return fmt.Sprintf("An account Agentplane created for ManagedServiceAccount %s.", account.Name)
	}
	return fmt.Sprintf("A temporary account Agentplane created for ManagedServiceAccount %s, deleted at %s.",
		account.Name, account.Spec.ExpiresAt.UTC().Format(time.RFC3339))
}

func equalAccountUseSpec[T any](a, b T) bool {
	if left, ok := any(a).(proto.Message); ok {
		right, ok := any(b).(proto.Message)
		return ok && proto.Equal(left, right)
	}
	return apiequality.Semantic.DeepEqual(a, b)
}
