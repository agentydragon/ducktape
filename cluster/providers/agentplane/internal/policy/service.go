// Package policy reconciles declarative policy records through PolicyService.
package policy

import (
	"context"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/internal/records"
	"google.golang.org/grpc"
	ctrl "sigs.k8s.io/controller-runtime"
)

type PolicyService interface {
	GetPolicySet(context.Context, *policypb.GetPolicySetRequest, ...grpc.CallOption) (*policypb.GetPolicySetResponse, error)
	CreatePolicySet(context.Context, *policypb.CreatePolicySetRequest, ...grpc.CallOption) (*policypb.CreatePolicySetResponse, error)
	UpdatePolicySet(context.Context, *policypb.UpdatePolicySetRequest, ...grpc.CallOption) (*policypb.UpdatePolicySetResponse, error)
	DeletePolicySet(context.Context, *policypb.DeletePolicySetRequest, ...grpc.CallOption) (*policypb.DeletePolicySetResponse, error)
	GetPolicyBinding(context.Context, *policypb.GetPolicyBindingRequest, ...grpc.CallOption) (*policypb.GetPolicyBindingResponse, error)
	CreatePolicyBinding(context.Context, *policypb.CreatePolicyBindingRequest, ...grpc.CallOption) (*policypb.CreatePolicyBindingResponse, error)
	UpdatePolicyBinding(context.Context, *policypb.UpdatePolicyBindingRequest, ...grpc.CallOption) (*policypb.UpdatePolicyBindingResponse, error)
	DeletePolicyBinding(context.Context, *policypb.DeletePolicyBindingRequest, ...grpc.CallOption) (*policypb.DeletePolicyBindingResponse, error)
}

func keyOf(identity *policypb.PolicyResourceIdentity) records.Key {
	return records.Key{Name: identity.GetName(), UID: identity.GetUid()}
}

func sets(service PolicyService) records.Operations[*v1alpha1.PolicySet, *resourcepb.PolicySetSpec] {
	return records.Operations[*v1alpha1.PolicySet, *resourcepb.PolicySetSpec]{
		Kind: v1alpha1.PolicySetGroupVersionKind,
		Desired: func(cr *v1alpha1.PolicySet) (*resourcepb.PolicySetSpec, error) {
			return records.ToProto(cr.Spec.ForProvider, &resourcepb.PolicySetSpec{})
		},
		Get: func(ctx context.Context, name, createKey string) (records.Record[*resourcepb.PolicySetSpec], error) {
			response, err := service.GetPolicySet(ctx, &policypb.GetPolicySetRequest{Name: name, CreateIdempotencyKey: createKey})
			got := response.GetPolicySet()
			return records.Record[*resourcepb.PolicySetSpec]{Key: keyOf(got.GetIdentity()), Spec: got.GetSpec()}, err
		},
		Create: func(ctx context.Context, name, key string, spec *resourcepb.PolicySetSpec) error {
			_, err := service.CreatePolicySet(ctx, &policypb.CreatePolicySetRequest{Name: name, IdempotencyKey: key, Spec: spec})
			return err
		},
		Update: func(ctx context.Context, key records.Key, spec *resourcepb.PolicySetSpec) error {
			_, err := service.UpdatePolicySet(ctx, &policypb.UpdatePolicySetRequest{Name: key.Name, RecordUid: key.UID, Spec: spec})
			return err
		},
		Delete: func(ctx context.Context, key records.Key) error {
			_, err := service.DeletePolicySet(ctx, &policypb.DeletePolicySetRequest{Name: key.Name, RecordUid: key.UID})
			return err
		},
	}
}

func bindings(service PolicyService) records.Operations[*v1alpha1.PolicyBinding, *resourcepb.PolicyBindingSpec] {
	return records.Operations[*v1alpha1.PolicyBinding, *resourcepb.PolicyBindingSpec]{
		Kind: v1alpha1.PolicyBindingGroupVersionKind,
		Desired: func(cr *v1alpha1.PolicyBinding) (*resourcepb.PolicyBindingSpec, error) {
			return records.ToProto(cr.Spec.ForProvider, &resourcepb.PolicyBindingSpec{})
		},
		Get: func(ctx context.Context, name, createKey string) (records.Record[*resourcepb.PolicyBindingSpec], error) {
			response, err := service.GetPolicyBinding(ctx, &policypb.GetPolicyBindingRequest{Name: name, CreateIdempotencyKey: createKey})
			got := response.GetBinding()
			return records.Record[*resourcepb.PolicyBindingSpec]{Key: keyOf(got.GetIdentity()), Spec: got.GetSpec()}, err
		},
		Create: func(ctx context.Context, name, key string, spec *resourcepb.PolicyBindingSpec) error {
			_, err := service.CreatePolicyBinding(ctx, &policypb.CreatePolicyBindingRequest{Name: name, IdempotencyKey: key, Spec: spec})
			return err
		},
		Update: func(ctx context.Context, key records.Key, spec *resourcepb.PolicyBindingSpec) error {
			_, err := service.UpdatePolicyBinding(ctx, &policypb.UpdatePolicyBindingRequest{Name: key.Name, RecordUid: key.UID, Spec: spec})
			return err
		},
		Delete: func(ctx context.Context, key records.Key) error {
			_, err := service.DeletePolicyBinding(ctx, &policypb.DeletePolicyBindingRequest{Name: key.Name, RecordUid: key.UID})
			return err
		},
	}
}

func Setup(mgr ctrl.Manager, service policypb.PolicyServiceClient) error {
	if err := ctrl.NewControllerManagedBy(mgr).Named("agentplane-policy-binding").For(&v1alpha1.PolicyBinding{}).
		Complete(records.NewReconciler(mgr, bindings(service))); err != nil {
		return err
	}
	if err := ctrl.NewControllerManagedBy(mgr).Named("agentplane-policy-set").For(&v1alpha1.PolicySet{}).
		Complete(records.NewReconciler(mgr, sets(service))); err != nil {
		return err
	}
	return setupKubernetesIntents(mgr, service)
}
