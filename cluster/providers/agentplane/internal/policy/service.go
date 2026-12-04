package policy

import (
	"context"
	"encoding/json"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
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

// Proto field JSON names come from the same Kubernetes API structs used in spec.forProvider.
func toProto[S proto.Message](from any, to S) (S, error) {
	data, err := json.Marshal(from)
	if err != nil {
		return to, err
	}
	return to, protojson.Unmarshal(data, to)
}

func sets(service PolicyService) operations[*v1alpha1.PolicySet, *resourcepb.PolicySetSpec] {
	return operations[*v1alpha1.PolicySet, *resourcepb.PolicySetSpec]{
		kind: v1alpha1.PolicySetGroupVersionKind,
		desired: func(cr *v1alpha1.PolicySet) (*resourcepb.PolicySetSpec, error) {
			return toProto(cr.Spec.ForProvider, &resourcepb.PolicySetSpec{})
		},
		get: func(ctx context.Context, name, createKey string) (record[*resourcepb.PolicySetSpec], error) {
			response, err := service.GetPolicySet(ctx, &policypb.GetPolicySetRequest{Name: name, CreateIdempotencyKey: createKey})
			got := response.GetPolicySet()
			return record[*resourcepb.PolicySetSpec]{identity: got.GetIdentity(), spec: got.GetSpec()}, err
		},
		create: func(ctx context.Context, name, key string, spec *resourcepb.PolicySetSpec) error {
			_, err := service.CreatePolicySet(ctx, &policypb.CreatePolicySetRequest{Name: name, IdempotencyKey: key, Spec: spec})
			return err
		},
		update: func(ctx context.Context, key recordKey, spec *resourcepb.PolicySetSpec) error {
			_, err := service.UpdatePolicySet(ctx, &policypb.UpdatePolicySetRequest{Name: key.name, RecordUid: key.recordUID, Spec: spec})
			return err
		},
		delete: func(ctx context.Context, key recordKey) error {
			_, err := service.DeletePolicySet(ctx, &policypb.DeletePolicySetRequest{Name: key.name, RecordUid: key.recordUID})
			return err
		},
	}
}

func bindings(service PolicyService) operations[*v1alpha1.PolicyBinding, *resourcepb.PolicyBindingSpec] {
	return operations[*v1alpha1.PolicyBinding, *resourcepb.PolicyBindingSpec]{
		kind: v1alpha1.PolicyBindingGroupVersionKind,
		desired: func(cr *v1alpha1.PolicyBinding) (*resourcepb.PolicyBindingSpec, error) {
			return toProto(cr.Spec.ForProvider, &resourcepb.PolicyBindingSpec{})
		},
		get: func(ctx context.Context, name, createKey string) (record[*resourcepb.PolicyBindingSpec], error) {
			response, err := service.GetPolicyBinding(ctx, &policypb.GetPolicyBindingRequest{Name: name, CreateIdempotencyKey: createKey})
			got := response.GetBinding()
			return record[*resourcepb.PolicyBindingSpec]{identity: got.GetIdentity(), spec: got.GetSpec()}, err
		},
		create: func(ctx context.Context, name, key string, spec *resourcepb.PolicyBindingSpec) error {
			_, err := service.CreatePolicyBinding(ctx, &policypb.CreatePolicyBindingRequest{Name: name, IdempotencyKey: key, Spec: spec})
			return err
		},
		update: func(ctx context.Context, key recordKey, spec *resourcepb.PolicyBindingSpec) error {
			_, err := service.UpdatePolicyBinding(ctx, &policypb.UpdatePolicyBindingRequest{Name: key.name, RecordUid: key.recordUID, Spec: spec})
			return err
		},
		delete: func(ctx context.Context, key recordKey) error {
			_, err := service.DeletePolicyBinding(ctx, &policypb.DeletePolicyBindingRequest{Name: key.name, RecordUid: key.recordUID})
			return err
		},
	}
}

func Setup(mgr ctrl.Manager, service policypb.PolicyServiceClient) error {
	if err := ctrl.NewControllerManagedBy(mgr).Named("agentplane-policy-binding").For(&v1alpha1.PolicyBinding{}).
		Complete(newReconciler(mgr, bindings(service))); err != nil {
		return err
	}
	if err := ctrl.NewControllerManagedBy(mgr).Named("agentplane-policy-set").For(&v1alpha1.PolicySet{}).
		Complete(newReconciler(mgr, sets(service))); err != nil {
		return err
	}
	return setupKubernetesIntents(mgr, service)
}
