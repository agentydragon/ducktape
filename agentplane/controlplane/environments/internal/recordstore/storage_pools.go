package recordstore

import (
	"context"
	"database/sql"
	"errors"
	"math"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sqlcdb"
	"github.com/google/uuid"
)

var (
	ErrPoolExists    = errors.New("storage pool name or create key already used")
	ErrPoolPlacement = errors.New("storage pool cluster or storage class mismatch")
	ErrPoolFull      = errors.New("storage pool requested capacity exceeded")
	ErrPoolInUse     = errors.New("storage pool still has active volumes")
)

type StoragePool struct {
	UID            uuid.UUID
	Name           string
	Kubernetes     KubernetesPool
	CeilingBytes   *int64
	RequestedBytes int64
}

type KubernetesPool struct{ Cluster, StorageClass string }

func poolUsage(ctx context.Context, q *sqlcdb.Queries, row sqlcdb.StoragePool) (StoragePool, error) {
	k, err := q.KubernetesPool(ctx, row.UID)
	if err != nil {
		return StoragePool{}, err
	}
	used, err := q.StoragePoolUsage(ctx, &row.UID)
	return StoragePool{UID: row.UID, Name: row.Name, Kubernetes: KubernetesPool{Cluster: k.ClusterName, StorageClass: k.StorageClass}, CeilingBytes: row.CeilingBytes, RequestedBytes: used}, err
}

func (s *Store) CreateStoragePool(ctx context.Context, p StoragePool, caller, key string) (StoragePool, error) {
	var created StoragePool
	err := s.transaction(ctx, func(_ *sql.Tx, q *sqlcdb.Queries) error {
		uid, err := q.InsertStoragePool(ctx, sqlcdb.InsertStoragePoolParams{
			Name: p.Name, CeilingBytes: p.CeilingBytes, Caller: caller, CreateKey: []byte(key),
		})
		if err == nil {
			created = p
			created.UID = uid
			return q.InsertKubernetesPool(ctx, uid, p.Kubernetes.Cluster, p.Kubernetes.StorageClass)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		row, err := q.CreatedStoragePool(ctx, caller, []byte(key))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrPoolExists
		}
		if err != nil {
			return err
		}
		created, err = poolUsage(ctx, q, row)
		if err != nil {
			return err
		}
		// An exact retry after a ceiling edit returns the current pool without undoing the edit.
		initial := row.InitialCeilingBytes
		if row.Name != p.Name || created.Kubernetes != p.Kubernetes ||
			(initial == nil) != (p.CeilingBytes == nil) || initial != nil && *initial != *p.CeilingBytes {
			return ErrPoolExists
		}
		return nil
	})
	return created, err
}

func (s *Store) StoragePool(ctx context.Context, name, caller, key string) (StoragePool, error) {
	var row sqlcdb.StoragePool
	var err error
	if key != "" {
		row, err = s.queries.CreatedStoragePool(ctx, caller, []byte(key))
	} else {
		row, err = s.queries.StoragePoolByName(ctx, name)
	}
	if err != nil {
		return StoragePool{}, err
	}
	if row.Name != name {
		return StoragePool{}, sql.ErrNoRows
	}
	return poolUsage(ctx, s.queries, row)
}

func (s *Store) StoragePools(ctx context.Context, after uuid.UUID, limit int32) ([]StoragePool, error) {
	rows, err := s.queries.ListStoragePools(ctx, after, limit)
	if err != nil {
		return nil, err
	}
	pools := make([]StoragePool, 0, len(rows))
	for _, r := range rows {
		pools = append(pools, StoragePool{UID: r.UID, Name: r.Name, Kubernetes: KubernetesPool{Cluster: r.ClusterName, StorageClass: r.StorageClass}, CeilingBytes: r.CeilingBytes, RequestedBytes: r.RequestedBytes})
	}
	return pools, nil
}

// All increases to usage, ceiling edits and retirement lock this row first.
// A separate READ COMMITTED statement sees charges committed while waiting.
// Concurrent Volume retirement can only reduce usage; no counter to refund.
func lockPool(ctx context.Context, q *sqlcdb.Queries, uid uuid.UUID) (StoragePool, error) {
	row, err := q.LockStoragePool(ctx, uid)
	if err != nil {
		return StoragePool{}, err
	}
	return poolUsage(ctx, q, row)
}

func (p StoragePool) checkCapacity(bytes int64) error {
	limit := int64(math.MaxInt64)
	if p.CeilingBytes != nil {
		limit = *p.CeilingBytes
	}
	if bytes > limit-p.RequestedBytes {
		return ErrPoolFull
	}
	return nil
}

func (s *Store) UpdateStoragePool(ctx context.Context, p StoragePool) (StoragePool, error) {
	err := s.transaction(ctx, func(_ *sql.Tx, q *sqlcdb.Queries) error {
		current, err := lockPool(ctx, q, p.UID)
		if err != nil {
			return err
		}
		if p.Kubernetes != current.Kubernetes {
			return ErrPoolPlacement
		}
		p.Name, p.RequestedBytes = current.Name, current.RequestedBytes
		if err := p.checkCapacity(0); err != nil {
			return err
		}
		return q.SetStoragePoolCeiling(ctx, p.UID, p.CeilingBytes)
	})
	return p, err
}

func (s *Store) DeleteStoragePool(ctx context.Context, uid uuid.UUID) error {
	return s.transaction(ctx, func(_ *sql.Tx, q *sqlcdb.Queries) error {
		p, err := lockPool(ctx, q, uid)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if p.RequestedBytes != 0 {
			return ErrPoolInUse
		}
		return q.RetireStoragePool(ctx, uid)
	})
}

// AssignVolumePool is a one-way migration. The Volume UID and its pin, class,
// and request are immutable. Race deletion and other assignments on the Volume
// row; race new reservations and pool edits on the pool row.
func (s *Store) AssignVolumePool(ctx context.Context, uid, poolUID uuid.UUID, cluster string) error {
	return s.transaction(ctx, func(_ *sql.Tx, q *sqlcdb.Queries) error {
		p, err := lockPool(ctx, q, poolUID)
		if err != nil {
			return err
		}
		row, err := q.LockVolume(ctx, uid)
		if err != nil {
			return err
		}
		if row.Retired || row.Deleting {
			return ErrVolumeConflict
		}
		v, pin, err := volume(ctx, q, uid)
		if err != nil {
			return err
		}
		if pin == nil || p.Kubernetes.Cluster != cluster || p.Kubernetes.StorageClass != v.Kubernetes.StorageClass {
			return ErrPoolPlacement
		}
		if v.PoolUID == poolUID {
			return nil
		}
		if v.PoolUID != uuid.Nil {
			return ErrVolumeConflict
		}
		if err := p.checkCapacity(v.CapacityBytes); err != nil {
			return err
		}
		count, err := q.AssignVolumePool(ctx, uid, &poolUID)
		if err != nil {
			return err
		}
		if count != 1 {
			return ErrVolumeConflict
		}
		return nil
	})
}
