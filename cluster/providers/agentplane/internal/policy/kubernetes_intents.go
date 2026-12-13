package policy

import (
	"context"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/proto/resourceproto"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/internal/records"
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
		Complete(records.NewReconciler(mgr, egressCredentialOperations(service))); err != nil {
		return err
	}
	if err := ctrl.NewControllerManagedBy(mgr).Named("agentplane-managed-service-account").For(&v1alpha1.ManagedServiceAccount{}).
		Complete(records.NewReconciler(mgr, managedServiceAccountOperations(service))); err != nil {
		return err
	}
	if err := ctrl.NewControllerManagedBy(mgr).Named("agentplane-service-account-grant").For(&v1alpha1.ServiceAccountGrant{}).
		Complete(records.NewReconciler(mgr, serviceAccountGrantOperations(service))); err != nil {
		return err
	}
	if err := ctrl.NewControllerManagedBy(mgr).Named("agentplane-kubernetes-role-set").For(&v1alpha1.KubernetesRoleSet{}).
		Complete(records.NewReconciler(mgr, kubernetesRoleSetOperations(service))); err != nil {
		return err
	}
	return nil
}

func managedServiceAccountOperations(service policypb.PolicyServiceClient) records.Operations[*v1alpha1.ManagedServiceAccount, *resourcepb.ManagedServiceAccountSpec] {
	return records.Operations[*v1alpha1.ManagedServiceAccount, *resourcepb.ManagedServiceAccountSpec]{
		Kind: v1alpha1.ManagedServiceAccountGroupVersionKind,
		Desired: func(_ context.Context, cr *v1alpha1.ManagedServiceAccount, _ *resourcepb.ManagedServiceAccountSpec) (*resourcepb.ManagedServiceAccountSpec, error) {
			return resourceproto.Encode(cr.Spec.ForProvider, &resourcepb.ManagedServiceAccountSpec{})
		},
		Get: func(ctx context.Context, name, createKey string) (records.Record[*resourcepb.ManagedServiceAccountSpec], error) {
			response, err := service.GetManagedServiceAccount(ctx, &policypb.GetManagedServiceAccountRequest{Name: name, CreateIdempotencyKey: createKey})
			got := response.GetRecord()
			return records.Record[*resourcepb.ManagedServiceAccountSpec]{
				Key: keyOf(got.GetIdentity()), Spec: got.GetSpec(),
				Removing:        got.GetRemovalRequestedAt() != nil,
				TargetCondition: kubernetesReady(got.GetConditions(), got.GetGeneration()), TargetBacked: true,
			}, err
		},
		Create: func(ctx context.Context, name, key string, spec *resourcepb.ManagedServiceAccountSpec) error {
			_, err := service.CreateManagedServiceAccount(ctx, &policypb.CreateManagedServiceAccountRequest{Name: name, IdempotencyKey: key, Spec: spec})
			return err
		},
		Update: func(ctx context.Context, key records.Key, spec *resourcepb.ManagedServiceAccountSpec) error {
			_, err := service.UpdateManagedServiceAccount(ctx, &policypb.UpdateManagedServiceAccountRequest{Name: key.Name, RecordUid: key.UID, Spec: spec})
			return err
		},
		Delete: func(ctx context.Context, key records.Key) error {
			_, err := service.DeleteManagedServiceAccount(ctx, &policypb.DeleteManagedServiceAccountRequest{Name: key.Name, RecordUid: key.UID})
			return err
		},
	}
}

func serviceAccountGrantOperations(service policypb.PolicyServiceClient) records.Operations[*v1alpha1.ServiceAccountGrant, *resourcepb.ServiceAccountGrantSpec] {
	return records.Operations[*v1alpha1.ServiceAccountGrant, *resourcepb.ServiceAccountGrantSpec]{
		Kind:                    v1alpha1.ServiceAccountGrantGroupVersionKind,
		ResolvePreviousOnUpdate: true,
		Desired: func(ctx context.Context, cr *v1alpha1.ServiceAccountGrant, previous *resourcepb.ServiceAccountGrantSpec) (*resourcepb.ServiceAccountGrantSpec, error) {
			desired := cr.Spec.ForProvider
			if err := desired.ProjectReferences(); err != nil {
				return nil, err
			}
			names, explicit := desired.RoleSets, desired.RoleSetUIDs
			spec, err := resourceproto.Encode(policyapi.ServiceAccountGrantSpec{
				ServiceAccount: desired.ServiceAccount, ExpiresAt: desired.ExpiresAt,
			}, &resourcepb.ServiceAccountGrantSpec{})
			if err != nil {
				return nil, err
			}
			var roleSetPolicies map[string]v1alpha1.ReferencePolicy
			if cr.Spec.ReferencePolicies != nil {
				roleSetPolicies = cr.Spec.ReferencePolicies.RoleSets
			}
			spec.RoleSetRefs, err = resolveSetReferences(
				ctx, names, explicit, previous != nil, previous.GetRoleSetRefs(),
				roleSetPolicies,
				"roleSets",
				func(ctx context.Context, name string) (string, error) {
					response, err := service.GetKubernetesRoleSet(ctx, &policypb.GetKubernetesRoleSetRequest{Name: name})
					if err != nil {
						return "", err
					}
					return requireReferenceIdentity("KubernetesRoleSet", name, response.GetRecord().GetIdentity())
				},
			)
			if err != nil {
				return nil, err
			}
			return spec, nil
		},
		Get: func(ctx context.Context, name, createKey string) (records.Record[*resourcepb.ServiceAccountGrantSpec], error) {
			response, err := service.GetServiceAccountGrant(ctx, &policypb.GetServiceAccountGrantRequest{Name: name, CreateIdempotencyKey: createKey})
			got := response.GetRecord()
			// Compare only the ordered references, even on a server that projects both forms.
			spec := got.GetSpec()
			if spec != nil {
				spec = &resourcepb.ServiceAccountGrantSpec{ServiceAccount: spec.ServiceAccount, ExpiresAt: spec.ExpiresAt, RoleSetRefs: spec.RoleSetRefs}
			}
			return records.Record[*resourcepb.ServiceAccountGrantSpec]{
				Key: keyOf(got.GetIdentity()), Spec: spec,
				Removing:        got.GetRemovalRequestedAt() != nil,
				TargetCondition: kubernetesReady(got.GetConditions(), got.GetGeneration()), TargetBacked: true,
			}, err
		},
		Create: func(ctx context.Context, name, key string, spec *resourcepb.ServiceAccountGrantSpec) error {
			_, err := service.CreateServiceAccountGrant(ctx, &policypb.CreateServiceAccountGrantRequest{Name: name, IdempotencyKey: key, Spec: spec})
			return err
		},
		Update: func(ctx context.Context, key records.Key, spec *resourcepb.ServiceAccountGrantSpec) error {
			_, err := service.UpdateServiceAccountGrant(ctx, &policypb.UpdateServiceAccountGrantRequest{Name: key.Name, RecordUid: key.UID, Spec: spec})
			return err
		},
		Delete: func(ctx context.Context, key records.Key) error {
			_, err := service.DeleteServiceAccountGrant(ctx, &policypb.DeleteServiceAccountGrantRequest{Name: key.Name, RecordUid: key.UID})
			return err
		},
	}
}

func kubernetesRoleSetOperations(service policypb.PolicyServiceClient) records.Operations[*v1alpha1.KubernetesRoleSet, *resourcepb.KubernetesRoleSetSpec] {
	return records.Operations[*v1alpha1.KubernetesRoleSet, *resourcepb.KubernetesRoleSetSpec]{
		Kind: v1alpha1.KubernetesRoleSetGroupVersionKind,
		Desired: func(_ context.Context, cr *v1alpha1.KubernetesRoleSet, _ *resourcepb.KubernetesRoleSetSpec) (*resourcepb.KubernetesRoleSetSpec, error) {
			return resourceproto.Encode(cr.Spec.ForProvider, &resourcepb.KubernetesRoleSetSpec{})
		},
		Get: func(ctx context.Context, name, createKey string) (records.Record[*resourcepb.KubernetesRoleSetSpec], error) {
			response, err := service.GetKubernetesRoleSet(ctx, &policypb.GetKubernetesRoleSetRequest{Name: name, CreateIdempotencyKey: createKey})
			got := response.GetRecord()
			return records.Record[*resourcepb.KubernetesRoleSetSpec]{
				Key: keyOf(got.GetIdentity()), Spec: got.GetSpec(),
				Removing: got.GetRemovalRequestedAt() != nil,
			}, err
		},
		Create: func(ctx context.Context, name, key string, spec *resourcepb.KubernetesRoleSetSpec) error {
			_, err := service.CreateKubernetesRoleSet(ctx, &policypb.CreateKubernetesRoleSetRequest{Name: name, IdempotencyKey: key, Spec: spec})
			return err
		},
		Update: func(ctx context.Context, key records.Key, spec *resourcepb.KubernetesRoleSetSpec) error {
			_, err := service.UpdateKubernetesRoleSet(ctx, &policypb.UpdateKubernetesRoleSetRequest{Name: key.Name, RecordUid: key.UID, Spec: spec})
			return err
		},
		Delete: func(ctx context.Context, key records.Key) error {
			_, err := service.DeleteKubernetesRoleSet(ctx, &policypb.DeleteKubernetesRoleSetRequest{Name: key.Name, RecordUid: key.UID})
			return err
		},
	}
}

func egressCredentialOperations(service policypb.PolicyServiceClient) records.Operations[*v1alpha1.EgressCredential, *policypb.EgressCredentialSpec] {
	return records.Operations[*v1alpha1.EgressCredential, *policypb.EgressCredentialSpec]{
		Kind: v1alpha1.EgressCredentialGroupVersionKind,
		Desired: func(_ context.Context, cr *v1alpha1.EgressCredential, _ *policypb.EgressCredentialSpec) (*policypb.EgressCredentialSpec, error) {
			return resourceproto.Encode(cr.Spec.ForProvider, &policypb.EgressCredentialSpec{})
		},
		Get: func(ctx context.Context, name, createKey string) (records.Record[*policypb.EgressCredentialSpec], error) {
			response, err := service.GetEgressCredential(ctx, &policypb.GetEgressCredentialRequest{Name: name, CreateIdempotencyKey: createKey})
			got := response.GetRecord()
			return records.Record[*policypb.EgressCredentialSpec]{
				Key: keyOf(got.GetIdentity()), Spec: got.GetSpec(),
			}, err
		},
		Create: func(ctx context.Context, name, key string, spec *policypb.EgressCredentialSpec) error {
			_, err := service.CreateEgressCredential(ctx, &policypb.CreateEgressCredentialRequest{Name: name, IdempotencyKey: key, Spec: spec})
			return err
		},
		Update: func(ctx context.Context, key records.Key, spec *policypb.EgressCredentialSpec) error {
			_, err := service.UpdateEgressCredential(ctx, &policypb.UpdateEgressCredentialRequest{Name: key.Name, RecordUid: key.UID, Spec: spec})
			return err
		},
		Delete: func(ctx context.Context, key records.Key) error {
			_, err := service.DeleteEgressCredential(ctx, &policypb.DeleteEgressCredentialRequest{Name: key.Name, RecordUid: key.UID})
			return err
		},
	}
}
