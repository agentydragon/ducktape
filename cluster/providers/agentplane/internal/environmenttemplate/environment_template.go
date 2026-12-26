// Package environmenttemplate reconciles EnvironmentTemplate declarations into Environments' template records
// through EnvironmentService.
package environmenttemplate

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/proto/resourceproto"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/internal/records"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/structpb"
	ctrl "sigs.k8s.io/controller-runtime"
)

// EnvironmentService is the part of EnvironmentService the provider calls.
type EnvironmentService interface {
	GetEnvironmentTemplate(context.Context, *environmentpb.GetEnvironmentTemplateRequest, ...grpc.CallOption) (*environmentpb.GetEnvironmentTemplateResponse, error)
	CreateEnvironmentTemplate(context.Context, *environmentpb.CreateEnvironmentTemplateRequest, ...grpc.CallOption) (*environmentpb.CreateEnvironmentTemplateResponse, error)
	UpdateEnvironmentTemplate(context.Context, *environmentpb.UpdateEnvironmentTemplateRequest, ...grpc.CallOption) (*environmentpb.UpdateEnvironmentTemplateResponse, error)
	DeleteEnvironmentTemplate(context.Context, *environmentpb.DeleteEnvironmentTemplateRequest, ...grpc.CallOption) (*environmentpb.DeleteEnvironmentTemplateResponse, error)
}

// operations compare specs as the JSON of the same SandboxTemplateSpec type on both sides, so an unchanged
// declaration matches its record.
func operations(service EnvironmentService) records.Operations[*v1alpha1.EnvironmentTemplate, *structpb.Struct] {
	return records.Operations[*v1alpha1.EnvironmentTemplate, *structpb.Struct]{
		Kind: v1alpha1.EnvironmentTemplateGroupVersionKind,
		Desired: func(_ context.Context, cr *v1alpha1.EnvironmentTemplate, _ *structpb.Struct) (*structpb.Struct, error) {
			return resourceproto.Encode(cr.Spec.ForProvider, &structpb.Struct{})
		},
		Get: func(ctx context.Context, name, createKey string) (records.Record[*structpb.Struct], error) {
			response, err := service.GetEnvironmentTemplate(ctx, &environmentpb.GetEnvironmentTemplateRequest{Name: name, CreateIdempotencyKey: createKey})
			got := response.GetTemplate()
			return records.Record[*structpb.Struct]{Key: records.Key{Name: got.GetName(), UID: got.GetUid()}, Spec: got.GetSpec()}, err
		},
		Create: func(ctx context.Context, name, key string, spec *structpb.Struct) error {
			_, err := service.CreateEnvironmentTemplate(ctx, &environmentpb.CreateEnvironmentTemplateRequest{Name: name, IdempotencyKey: key, Spec: spec})
			return err
		},
		Update: func(ctx context.Context, key records.Key, spec *structpb.Struct) error {
			_, err := service.UpdateEnvironmentTemplate(ctx, &environmentpb.UpdateEnvironmentTemplateRequest{Name: key.Name, Uid: key.UID, Spec: spec})
			return err
		},
		Delete: func(ctx context.Context, key records.Key) error {
			_, err := service.DeleteEnvironmentTemplate(ctx, &environmentpb.DeleteEnvironmentTemplateRequest{Name: key.Name, Uid: key.UID})
			return err
		},
	}
}

// Setup registers the EnvironmentTemplate controller.
func Setup(mgr ctrl.Manager, service EnvironmentService) error {
	return ctrl.NewControllerManagedBy(mgr).Named("agentplane-environment-template").For(&v1alpha1.EnvironmentTemplate{}).
		Complete(records.NewReconciler(mgr, operations(service)))
}
