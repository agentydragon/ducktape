package policy

import (
	"context"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	ctrl "sigs.k8s.io/controller-runtime"
)

func kubernetesReady(conditions []*resourcepb.Condition, generation int64) *resourcepb.Condition {
	for _, condition := range conditions {
		if condition.GetType() == "KubernetesReady" && condition.GetObservedGeneration() == generation {
			return condition
		}
	}
	return nil
}

func setupKubernetesIntents(mgr ctrl.Manager, service policypb.PolicyServiceClient) error {
	if err := ctrl.NewControllerManagedBy(mgr).Named("agentplane-egress-credential").For(&v1alpha1.EgressCredential{}).
		Complete(newReconciler(mgr, egressCredentialOperations(service))); err != nil {
		return err
	}
	if err := ctrl.NewControllerManagedBy(mgr).Named("agentplane-managed-service-account").For(&v1alpha1.ManagedServiceAccount{}).
		Complete(newReconciler(mgr, managedServiceAccountOperations(service))); err != nil {
		return err
	}
	if err := ctrl.NewControllerManagedBy(mgr).Named("agentplane-service-account-grant").For(&v1alpha1.ServiceAccountGrant{}).
		Complete(newReconciler(mgr, serviceAccountGrantOperations(service))); err != nil {
		return err
	}
	if err := ctrl.NewControllerManagedBy(mgr).Named("agentplane-kubernetes-role-set").For(&v1alpha1.KubernetesRoleSet{}).
		Complete(newReconciler(mgr, kubernetesRoleSetOperations(service))); err != nil {
		return err
	}
	return nil
}

func managedServiceAccountOperations(service policypb.PolicyServiceClient) operations[*v1alpha1.ManagedServiceAccount, *resourcepb.ManagedServiceAccountSpec] {
	return operations[*v1alpha1.ManagedServiceAccount, *resourcepb.ManagedServiceAccountSpec]{
		kind: v1alpha1.ManagedServiceAccountGroupVersionKind,
		desired: func(cr *v1alpha1.ManagedServiceAccount) (*resourcepb.ManagedServiceAccountSpec, error) {
			return toProto(cr.Spec.ForProvider, &resourcepb.ManagedServiceAccountSpec{})
		},
		get: func(ctx context.Context, name, createKey string) (record[*resourcepb.ManagedServiceAccountSpec], error) {
			response, err := service.GetManagedServiceAccount(ctx, &policypb.GetManagedServiceAccountRequest{Name: name, CreateIdempotencyKey: createKey})
			got := response.GetRecord()
			return record[*resourcepb.ManagedServiceAccountSpec]{
				identity: got.GetIdentity(), spec: got.GetSpec(),
				removing:        got.GetRemovalRequestedAt() != nil,
				targetCondition: kubernetesReady(got.GetConditions(), got.GetGeneration()), targetBacked: true,
			}, err
		},
		create: func(ctx context.Context, name, key string, spec *resourcepb.ManagedServiceAccountSpec) error {
			_, err := service.CreateManagedServiceAccount(ctx, &policypb.CreateManagedServiceAccountRequest{Name: name, IdempotencyKey: key, Spec: spec})
			return err
		},
		update: func(ctx context.Context, key recordKey, spec *resourcepb.ManagedServiceAccountSpec) error {
			_, err := service.UpdateManagedServiceAccount(ctx, &policypb.UpdateManagedServiceAccountRequest{Name: key.name, RecordUid: key.recordUID, Spec: spec})
			return err
		},
		delete: func(ctx context.Context, key recordKey) error {
			_, err := service.DeleteManagedServiceAccount(ctx, &policypb.DeleteManagedServiceAccountRequest{Name: key.name, RecordUid: key.recordUID})
			return err
		},
	}
}

func serviceAccountGrantOperations(service policypb.PolicyServiceClient) operations[*v1alpha1.ServiceAccountGrant, *resourcepb.ServiceAccountGrantSpec] {
	return operations[*v1alpha1.ServiceAccountGrant, *resourcepb.ServiceAccountGrantSpec]{
		kind: v1alpha1.ServiceAccountGrantGroupVersionKind,
		desired: func(cr *v1alpha1.ServiceAccountGrant) (*resourcepb.ServiceAccountGrantSpec, error) {
			return toProto(cr.Spec.ForProvider, &resourcepb.ServiceAccountGrantSpec{})
		},
		get: func(ctx context.Context, name, createKey string) (record[*resourcepb.ServiceAccountGrantSpec], error) {
			response, err := service.GetServiceAccountGrant(ctx, &policypb.GetServiceAccountGrantRequest{Name: name, CreateIdempotencyKey: createKey})
			got := response.GetRecord()
			return record[*resourcepb.ServiceAccountGrantSpec]{
				identity: got.GetIdentity(), spec: got.GetSpec(),
				removing:        got.GetRemovalRequestedAt() != nil,
				targetCondition: kubernetesReady(got.GetConditions(), got.GetGeneration()), targetBacked: true,
			}, err
		},
		create: func(ctx context.Context, name, key string, spec *resourcepb.ServiceAccountGrantSpec) error {
			_, err := service.CreateServiceAccountGrant(ctx, &policypb.CreateServiceAccountGrantRequest{Name: name, IdempotencyKey: key, Spec: spec})
			return err
		},
		update: func(ctx context.Context, key recordKey, spec *resourcepb.ServiceAccountGrantSpec) error {
			_, err := service.UpdateServiceAccountGrant(ctx, &policypb.UpdateServiceAccountGrantRequest{Name: key.name, RecordUid: key.recordUID, Spec: spec})
			return err
		},
		delete: func(ctx context.Context, key recordKey) error {
			_, err := service.DeleteServiceAccountGrant(ctx, &policypb.DeleteServiceAccountGrantRequest{Name: key.name, RecordUid: key.recordUID})
			return err
		},
	}
}

func kubernetesRoleSetOperations(service policypb.PolicyServiceClient) operations[*v1alpha1.KubernetesRoleSet, *resourcepb.KubernetesRoleSetSpec] {
	return operations[*v1alpha1.KubernetesRoleSet, *resourcepb.KubernetesRoleSetSpec]{
		kind: v1alpha1.KubernetesRoleSetGroupVersionKind,
		desired: func(cr *v1alpha1.KubernetesRoleSet) (*resourcepb.KubernetesRoleSetSpec, error) {
			return toProto(cr.Spec.ForProvider, &resourcepb.KubernetesRoleSetSpec{})
		},
		get: func(ctx context.Context, name, createKey string) (record[*resourcepb.KubernetesRoleSetSpec], error) {
			response, err := service.GetKubernetesRoleSet(ctx, &policypb.GetKubernetesRoleSetRequest{Name: name, CreateIdempotencyKey: createKey})
			got := response.GetRecord()
			return record[*resourcepb.KubernetesRoleSetSpec]{
				identity: got.GetIdentity(), spec: got.GetSpec(),
				removing: got.GetRemovalRequestedAt() != nil,
			}, err
		},
		create: func(ctx context.Context, name, key string, spec *resourcepb.KubernetesRoleSetSpec) error {
			_, err := service.CreateKubernetesRoleSet(ctx, &policypb.CreateKubernetesRoleSetRequest{Name: name, IdempotencyKey: key, Spec: spec})
			return err
		},
		update: func(ctx context.Context, key recordKey, spec *resourcepb.KubernetesRoleSetSpec) error {
			_, err := service.UpdateKubernetesRoleSet(ctx, &policypb.UpdateKubernetesRoleSetRequest{Name: key.name, RecordUid: key.recordUID, Spec: spec})
			return err
		},
		delete: func(ctx context.Context, key recordKey) error {
			_, err := service.DeleteKubernetesRoleSet(ctx, &policypb.DeleteKubernetesRoleSetRequest{Name: key.name, RecordUid: key.recordUID})
			return err
		},
	}
}

func egressCredentialOperations(service policypb.PolicyServiceClient) operations[*v1alpha1.EgressCredential, *policypb.EgressCredentialSpec] {
	return operations[*v1alpha1.EgressCredential, *policypb.EgressCredentialSpec]{
		kind: v1alpha1.EgressCredentialGroupVersionKind,
		desired: func(cr *v1alpha1.EgressCredential) (*policypb.EgressCredentialSpec, error) {
			return toProto(cr.Spec.ForProvider, &policypb.EgressCredentialSpec{})
		},
		get: func(ctx context.Context, name, createKey string) (record[*policypb.EgressCredentialSpec], error) {
			response, err := service.GetEgressCredential(ctx, &policypb.GetEgressCredentialRequest{Name: name, CreateIdempotencyKey: createKey})
			got := response.GetRecord()
			return record[*policypb.EgressCredentialSpec]{
				identity: got.GetIdentity(), spec: got.GetSpec(),
			}, err
		},
		create: func(ctx context.Context, name, key string, spec *policypb.EgressCredentialSpec) error {
			_, err := service.CreateEgressCredential(ctx, &policypb.CreateEgressCredentialRequest{Name: name, IdempotencyKey: key, Spec: spec})
			return err
		},
		update: func(ctx context.Context, key recordKey, spec *policypb.EgressCredentialSpec) error {
			_, err := service.UpdateEgressCredential(ctx, &policypb.UpdateEgressCredentialRequest{Name: key.name, RecordUid: key.recordUID, Spec: spec})
			return err
		},
		delete: func(ctx context.Context, key recordKey) error {
			_, err := service.DeleteEgressCredential(ctx, &policypb.DeleteEgressCredentialRequest{Name: key.name, RecordUid: key.recordUID})
			return err
		},
	}
}
