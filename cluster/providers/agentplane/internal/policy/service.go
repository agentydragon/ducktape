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
	GetPolicyBinding(context.Context, *policypb.GetPolicyBindingRequest, ...grpc.CallOption) (*policypb.GetPolicyBindingResponse, error)
	PutPolicyBinding(context.Context, *policypb.PutPolicyBindingRequest, ...grpc.CallOption) (*policypb.PutPolicyBindingResponse, error)
	DeletePolicyBinding(context.Context, *policypb.DeletePolicyBindingRequest, ...grpc.CallOption) (*policypb.DeletePolicyBindingResponse, error)
	GetPolicySet(context.Context, *policypb.GetPolicySetRequest, ...grpc.CallOption) (*policypb.GetPolicySetResponse, error)
	PutPolicySet(context.Context, *policypb.PutPolicySetRequest, ...grpc.CallOption) (*policypb.PutPolicySetResponse, error)
	DeletePolicySet(context.Context, *policypb.DeletePolicySetRequest, ...grpc.CallOption) (*policypb.DeletePolicySetResponse, error)
}

// Proto field JSON names come from the same Kubernetes API structs used in spec.forProvider.
func toProto[S proto.Message](from any, to S) (S, error) {
	data, err := json.Marshal(from)
	if err != nil {
		return to, err
	}
	return to, protojson.Unmarshal(data, to)
}

func bindings(service PolicyService) operations[*v1alpha1.PolicyBinding, *resourcepb.PolicyBindingSpec] {
	return operations[*v1alpha1.PolicyBinding, *resourcepb.PolicyBindingSpec]{
		kind: v1alpha1.PolicyBindingGroupVersionKind,
		desired: func(cr *v1alpha1.PolicyBinding) (*resourcepb.PolicyBindingSpec, error) {
			return toProto(cr.Spec.ForProvider, &resourcepb.PolicyBindingSpec{})
		},
		get: func(ctx context.Context, name string) (record[*resourcepb.PolicyBindingSpec], error) {
			response, err := service.GetPolicyBinding(ctx, &policypb.GetPolicyBindingRequest{Name: name})
			return record[*resourcepb.PolicyBindingSpec]{
				identity: response.GetBinding().GetIdentity(), declarationUID: response.GetDeclarationUid(),
				legacy: response.GetLegacyDeclaration(), spec: response.GetBinding().GetSpec(),
			}, err
		},
		put: func(ctx context.Context, in mutation[*resourcepb.PolicyBindingSpec]) error {
			_, err := service.PutPolicyBinding(ctx, &policypb.PutPolicyBindingRequest{
				Name: in.name, DeclarationUid: in.declarationUID, RecordUid: in.recordUID, Spec: in.spec,
				DeclarationNamespace: in.declarationNamespace, AdoptLegacy: in.adoptLegacy,
			})
			return err
		},
		delete: func(ctx context.Context, key recordKey) error {
			_, err := service.DeletePolicyBinding(ctx, &policypb.DeletePolicyBindingRequest{
				Name: key.name, DeclarationUid: key.declarationUID, RecordUid: key.recordUID,
			})
			return err
		},
	}
}

func sets(service PolicyService) operations[*v1alpha1.PolicySet, *resourcepb.PolicySetSpec] {
	return operations[*v1alpha1.PolicySet, *resourcepb.PolicySetSpec]{
		kind: v1alpha1.PolicySetGroupVersionKind,
		desired: func(cr *v1alpha1.PolicySet) (*resourcepb.PolicySetSpec, error) {
			return toProto(cr.Spec.ForProvider, &resourcepb.PolicySetSpec{})
		},
		get: func(ctx context.Context, name string) (record[*resourcepb.PolicySetSpec], error) {
			response, err := service.GetPolicySet(ctx, &policypb.GetPolicySetRequest{Name: name})
			return record[*resourcepb.PolicySetSpec]{
				identity: response.GetPolicySet().GetIdentity(), declarationUID: response.GetDeclarationUid(),
				legacy: response.GetLegacyDeclaration(), spec: response.GetPolicySet().GetSpec(),
			}, err
		},
		put: func(ctx context.Context, in mutation[*resourcepb.PolicySetSpec]) error {
			_, err := service.PutPolicySet(ctx, &policypb.PutPolicySetRequest{
				Name: in.name, DeclarationUid: in.declarationUID, RecordUid: in.recordUID, Spec: in.spec,
				DeclarationNamespace: in.declarationNamespace, AdoptLegacy: in.adoptLegacy,
			})
			return err
		},
		delete: func(ctx context.Context, key recordKey) error {
			_, err := service.DeletePolicySet(ctx, &policypb.DeletePolicySetRequest{
				Name: key.name, DeclarationUid: key.declarationUID, RecordUid: key.recordUID,
			})
			return err
		},
	}
}

func Setup(mgr ctrl.Manager, service PolicyService) error {
	if err := ctrl.NewControllerManagedBy(mgr).Named("agentplane-policy-binding").For(&v1alpha1.PolicyBinding{}).
		Complete(newReconciler(mgr, bindings(service))); err != nil {
		return err
	}
	return ctrl.NewControllerManagedBy(mgr).Named("agentplane-policy-set").For(&v1alpha1.PolicySet{}).
		Complete(newReconciler(mgr, sets(service)))
}
