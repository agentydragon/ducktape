// Package storagepool reconciles StoragePool declarations into Environments' pool records
// through EnvironmentService.
package storagepool

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/internal/records"
	"google.golang.org/grpc"
	ctrl "sigs.k8s.io/controller-runtime"
)

// EnvironmentService is the part of EnvironmentService the provider calls.
type EnvironmentService interface {
	GetStoragePool(context.Context, *environmentpb.GetStoragePoolRequest, ...grpc.CallOption) (*environmentpb.GetStoragePoolResponse, error)
	CreateStoragePool(context.Context, *environmentpb.CreateStoragePoolRequest, ...grpc.CallOption) (*environmentpb.CreateStoragePoolResponse, error)
	UpdateStoragePool(context.Context, *environmentpb.UpdateStoragePoolRequest, ...grpc.CallOption) (*environmentpb.UpdateStoragePoolResponse, error)
	DeleteStoragePool(context.Context, *environmentpb.DeleteStoragePoolRequest, ...grpc.CallOption) (*environmentpb.DeleteStoragePoolResponse, error)
}

func operations(service EnvironmentService) records.Operations[*v1alpha1.StoragePool, *environmentpb.StoragePoolSpec] {
	return records.Operations[*v1alpha1.StoragePool, *environmentpb.StoragePoolSpec]{
		Kind: v1alpha1.StoragePoolGroupVersionKind,
		Desired: func(_ context.Context, cr *v1alpha1.StoragePool, _ *environmentpb.StoragePoolSpec) (*environmentpb.StoragePoolSpec, error) {
			p := cr.Spec.ForProvider
			return &environmentpb.StoragePoolSpec{
				Backend:      &environmentpb.StoragePoolSpec_Kubernetes{Kubernetes: &environmentpb.KubernetesStoragePool{Cluster: p.Kubernetes.Cluster, StorageClass: p.Kubernetes.StorageClass}},
				CeilingBytes: p.CeilingBytes,
			}, nil
		},
		Get: func(ctx context.Context, name, createKey string) (records.Record[*environmentpb.StoragePoolSpec], error) {
			response, err := service.GetStoragePool(ctx, &environmentpb.GetStoragePoolRequest{Name: name, CreateIdempotencyKey: createKey})
			got := response.GetPool()
			return records.Record[*environmentpb.StoragePoolSpec]{Key: records.Key{Name: got.GetName(), UID: got.GetUid()}, Spec: got.GetSpec()}, err
		},
		Create: func(ctx context.Context, name, key string, spec *environmentpb.StoragePoolSpec) error {
			_, err := service.CreateStoragePool(ctx, &environmentpb.CreateStoragePoolRequest{Name: name, IdempotencyKey: key, Spec: spec})
			return err
		},
		Update: func(ctx context.Context, uid string, spec *environmentpb.StoragePoolSpec) error {
			_, err := service.UpdateStoragePool(ctx, &environmentpb.UpdateStoragePoolRequest{Uid: uid, Spec: spec})
			return err
		},
		Delete: func(ctx context.Context, uid string) error {
			_, err := service.DeleteStoragePool(ctx, &environmentpb.DeleteStoragePoolRequest{Uid: uid})
			return err
		},
	}
}

// Setup registers the StoragePool controller.
func Setup(mgr ctrl.Manager, service EnvironmentService) error {
	return ctrl.NewControllerManagedBy(mgr).Named("agentplane-storage-pool").For(&v1alpha1.StoragePool{}).
		Complete(records.NewReconciler(mgr, operations(service)))
}
