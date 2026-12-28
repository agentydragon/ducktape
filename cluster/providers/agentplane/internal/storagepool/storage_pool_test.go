package storagepool

import (
	"context"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/internal/records"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/internal/records/recordstest"
	"google.golang.org/grpc"
)

type service struct {
	*recordstest.Store[*environmentpb.StoragePoolSpec]
}

func (f service) GetStoragePool(_ context.Context, in *environmentpb.GetStoragePoolRequest, _ ...grpc.CallOption) (*environmentpb.GetStoragePoolResponse, error) {
	got, err := f.Get(in.GetName(), in.GetCreateIdempotencyKey())
	return &environmentpb.GetStoragePoolResponse{Pool: &environmentpb.StoragePool{Name: got.Name, Uid: got.UID, Spec: got.Spec}}, err
}

func (f service) CreateStoragePool(_ context.Context, in *environmentpb.CreateStoragePoolRequest, _ ...grpc.CallOption) (*environmentpb.CreateStoragePoolResponse, error) {
	return &environmentpb.CreateStoragePoolResponse{}, f.Create(in.GetName(), in.GetIdempotencyKey(), in.GetSpec())
}

func (f service) UpdateStoragePool(_ context.Context, in *environmentpb.UpdateStoragePoolRequest, _ ...grpc.CallOption) (*environmentpb.UpdateStoragePoolResponse, error) {
	return &environmentpb.UpdateStoragePoolResponse{}, f.Update(records.Key{UID: in.GetUid()}, in.GetSpec())
}

func (f service) DeleteStoragePool(_ context.Context, in *environmentpb.DeleteStoragePoolRequest, _ ...grpc.CallOption) (*environmentpb.DeleteStoragePoolResponse, error) {
	return &environmentpb.DeleteStoragePoolResponse{}, f.Delete(records.Key{UID: in.GetUid()})
}

func TestStoragePoolLifecycle(t *testing.T) {
	const ceiling int64 = 20 << 30
	message := func(limit *int64) *environmentpb.StoragePoolSpec {
		return &environmentpb.StoragePoolSpec{Backend: &environmentpb.StoragePoolSpec_Kubernetes{Kubernetes: &environmentpb.KubernetesStoragePool{Cluster: "local", StorageClass: "ssd"}}, CeilingBytes: limit}
	}
	recordstest.CheckLifecycle(t, func() *v1alpha1.StoragePool {
		return &v1alpha1.StoragePool{Spec: v1alpha1.StoragePoolSpec{ForProvider: v1alpha1.StoragePoolParameters{Kubernetes: v1alpha1.KubernetesStoragePool{Cluster: "local", StorageClass: "ssd"}}}}
	}, func(store *recordstest.Store[*environmentpb.StoragePoolSpec]) records.Operations[*v1alpha1.StoragePool, *environmentpb.StoragePoolSpec] {
		return operations(service{store})
	}, message(nil), message(new(ceiling)), func(cr *v1alpha1.StoragePool) {
		cr.Spec.ForProvider.CeilingBytes = new(ceiling)
	})
}
