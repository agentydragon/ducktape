package service

import (
	"context"
	"database/sql"
	"errors"

	pb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/util/validation"
)

func (s *Service) poolManager(ctx context.Context) (string, error) {
	a, err := auth.Admitted(ctx)
	if err != nil {
		return "", err
	}
	caller, ok := a.(auth.ServiceAdmission)
	if !ok || (!s.useMethodGrants && !s.serviceManagers.Has(caller.Caller.SPIFFEID) && !s.storagePoolWriters.Has(caller.Caller.SPIFFEID)) {
		return "", status.Error(codes.PermissionDenied, "storage pool manager required")
	}
	return caller.Caller.SPIFFEID, nil
}

func poolUID(raw string) (uuid.UUID, error) {
	uid, err := uuid.Parse(raw)
	if err != nil || uid == uuid.Nil {
		return uuid.Nil, status.Error(codes.InvalidArgument, "nonzero storage pool UUID required")
	}
	return uid, nil
}

func poolSpec(spec *pb.StoragePoolSpec) (recordstore.StoragePool, error) {
	k := spec.GetKubernetes()
	if k == nil || len(validation.IsDNS1123Subdomain(k.StorageClass)) != 0 || spec.GetCeilingBytes() < 0 {
		return recordstore.StoragePool{}, status.Error(codes.InvalidArgument, "Kubernetes storage class and nonnegative optional ceiling required")
	}
	return recordstore.StoragePool{Kubernetes: recordstore.KubernetesPool{StorageClass: k.StorageClass}, CeilingBytes: spec.CeilingBytes}, nil
}

func poolMessage(p recordstore.StoragePool) *pb.StoragePool {
	return &pb.StoragePool{Uid: p.UID.String(), Name: p.Name, RequestedBytes: p.RequestedBytes, Spec: &pb.StoragePoolSpec{
		Backend:      &pb.StoragePoolSpec_Kubernetes{Kubernetes: &pb.KubernetesStoragePool{StorageClass: p.Kubernetes.StorageClass}},
		CeilingBytes: p.CeilingBytes,
	}}
}

func poolError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return status.Error(codes.NotFound, "storage pool not found")
	case errors.Is(err, recordstore.ErrPoolExists):
		return status.Error(codes.AlreadyExists, err.Error())
	case errors.Is(err, recordstore.ErrPoolPlacement), errors.Is(err, recordstore.ErrPoolInUse):
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.Is(err, recordstore.ErrPoolFull):
		return status.Error(codes.ResourceExhausted, err.Error())
	default:
		return rpcerror.Fail(ctx, codes.Internal, "storage pool operation failed", err)
	}
}

func (s *Service) CreateStoragePool(ctx context.Context, r *pb.CreateStoragePoolRequest) (*pb.CreateStoragePoolResponse, error) {
	caller, err := s.poolManager(ctx)
	if err != nil {
		return nil, err
	}
	if len(validation.IsDNS1123Subdomain(r.GetName())) != 0 || r.IdempotencyKey == "" || len(r.IdempotencyKey) > 800 {
		return nil, status.Error(codes.InvalidArgument, "DNS pool name and 1-800 byte idempotency key required")
	}
	p, err := poolSpec(r.Spec)
	if err != nil {
		return nil, err
	}
	p.Name = r.Name
	p, err = s.records.CreateStoragePool(ctx, p, caller, r.IdempotencyKey)
	if err != nil {
		return nil, poolError(ctx, err)
	}
	return &pb.CreateStoragePoolResponse{Pool: poolMessage(p)}, nil
}

func (s *Service) poolReader(ctx context.Context, list bool, createKey string) (string, error) {
	caller, err := environmentSubject(ctx)
	if err != nil {
		return "", err
	}
	if caller.service != nil {
		if list {
			if !s.useMethodGrants && !s.poolListers.Has(caller.service.SPIFFEID) {
				return "", status.Error(codes.PermissionDenied, "storage pool listing requires a manager or the Action Service")
			}
			return "", nil
		}
		return s.poolManager(ctx)
	}
	if createKey != "" {
		return "", status.Error(codes.PermissionDenied, "storage pool manager required for keyed recovery")
	}
	return "", s.lifecycle.CheckStoragePoolRead(ctx, &identitypb.Identity{Name: caller.identity.Name, Uid: caller.identity.UID})
}

func (s *Service) GetStoragePool(ctx context.Context, r *pb.GetStoragePoolRequest) (*pb.GetStoragePoolResponse, error) {
	caller, err := s.poolReader(ctx, false, r.GetCreateIdempotencyKey())
	if err != nil {
		return nil, err
	}
	if len(validation.IsDNS1123Subdomain(r.GetName())) != 0 {
		return nil, status.Error(codes.InvalidArgument, "DNS pool name required")
	}
	p, err := s.records.StoragePool(ctx, r.Name, caller, r.CreateIdempotencyKey)
	if err != nil {
		return nil, poolError(ctx, err)
	}
	return &pb.GetStoragePoolResponse{Pool: poolMessage(p)}, nil
}

func (s *Service) ListStoragePools(ctx context.Context, r *pb.ListStoragePoolsRequest) (*pb.ListStoragePoolsResponse, error) {
	if _, err := s.poolReader(ctx, true, ""); err != nil {
		return nil, err
	}
	var after uuid.UUID
	if r.GetAfterUid() != "" {
		id, err := poolUID(r.AfterUid)
		if err != nil {
			return nil, err
		}
		after = id
	}
	pools, err := s.records.StoragePools(ctx, after, maxLimit+1)
	if err != nil {
		return nil, poolError(ctx, err)
	}
	out := new(pb.ListStoragePoolsResponse)
	if len(pools) > maxLimit {
		pools = pools[:maxLimit]
		out.NextAfterUid = pools[maxLimit-1].UID.String()
	}
	for _, p := range pools {
		out.Pools = append(out.Pools, poolMessage(p))
	}
	return out, nil
}

func (s *Service) UpdateStoragePool(ctx context.Context, r *pb.UpdateStoragePoolRequest) (*pb.UpdateStoragePoolResponse, error) {
	if _, err := s.poolManager(ctx); err != nil {
		return nil, err
	}
	id, err := poolUID(r.GetUid())
	if err != nil {
		return nil, err
	}
	p, err := poolSpec(r.Spec)
	if err != nil {
		return nil, err
	}
	p.UID = id
	p, err = s.records.UpdateStoragePool(ctx, p)
	if err != nil {
		return nil, poolError(ctx, err)
	}
	return &pb.UpdateStoragePoolResponse{Pool: poolMessage(p)}, nil
}

func (s *Service) DeleteStoragePool(ctx context.Context, r *pb.DeleteStoragePoolRequest) (*pb.DeleteStoragePoolResponse, error) {
	if _, err := s.poolManager(ctx); err != nil {
		return nil, err
	}
	id, err := poolUID(r.GetUid())
	if err != nil {
		return nil, err
	}
	if err := s.records.DeleteStoragePool(ctx, id); err != nil {
		return nil, poolError(ctx, err)
	}
	return &pb.DeleteStoragePoolResponse{}, nil
}
