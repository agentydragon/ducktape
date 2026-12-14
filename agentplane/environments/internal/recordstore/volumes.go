package recordstore

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/environments/templatespec"
	"github.com/google/uuid"
)

type VolumePurpose string

const (
	Workspace    VolumePurpose = "Workspace"
	HarnessStore VolumePurpose = "HarnessStore"
)

var ErrVolumeConflict = errors.New("volume identity or backing claim conflicts with an existing record")

type Volume struct {
	UID           uuid.UUID
	Purpose       VolumePurpose
	Layout        templatespec.VolumeLayout
	StorageClass  string
	CapacityBytes int64
}

// ClaimPin identifies the PVC originally bound to a Volume. It says nothing
// about whether Kubernetes still has the claim or can mount it.
type ClaimPin struct {
	Namespace, Name, UID string
}

// CreateVolume accepts a stable caller-assigned UID so retries after a lost
// response cannot allocate another Volume or change the original intent. Only the
// caller that inserted the row may issue the initial PVC create.
func (s *Store) CreateVolume(ctx context.Context, v Volume) (bool, error) {
	result, err := s.db.ExecContext(ctx, `INSERT INTO environment_volume (uid, purpose, layout, filesystem, storage_class, capacity_bytes)
		VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (uid) DO NOTHING`, v.UID, v.Purpose, v.Layout.Type, v.Layout.Filesystem, v.StorageClass, v.CapacityBytes)
	if err != nil {
		return false, err
	}
	if n, err := result.RowsAffected(); err != nil || n == 1 {
		return n == 1, err
	}
	existing, _, err := s.Volume(ctx, v.UID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrVolumeConflict
	}
	if err != nil {
		return false, err
	}
	if existing != v {
		return false, ErrVolumeConflict
	}
	return false, nil
}

// PinClaim never changes a pin, even if a new PVC now occupies the same name.
func (s *Store) PinClaim(ctx context.Context, uid uuid.UUID, p ClaimPin) error {
	result, err := s.db.ExecContext(ctx, `INSERT INTO environment_volume_kubernetes_claim (volume_uid, namespace, name, claim_uid)
		VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`, uid, p.Namespace, p.Name, p.UID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 1 {
		return err
	}
	_, pin, err := s.Volume(ctx, uid)
	if err != nil {
		return err
	}
	if pin == nil || *pin != p {
		return ErrVolumeConflict
	}
	return nil
}

// Volume returns sql.ErrNoRows for an unknown UID and a nil pin for a Volume
// that has not yet been bound.
func (s *Store) Volume(ctx context.Context, uid uuid.UUID) (Volume, *ClaimPin, error) {
	v := Volume{UID: uid}
	var namespace, name, claim sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT v.purpose, v.layout, v.filesystem, v.storage_class, v.capacity_bytes, c.namespace, c.name, c.claim_uid
		FROM environment_volume v LEFT JOIN environment_volume_kubernetes_claim c ON c.volume_uid = v.uid
		WHERE v.uid = $1 AND NOT v.retired`, uid).Scan(&v.Purpose, &v.Layout.Type, &v.Layout.Filesystem, &v.StorageClass, &v.CapacityBytes, &namespace, &name, &claim)
	if err != nil {
		return Volume{}, nil, err
	}
	if !claim.Valid {
		return v, nil, nil
	}
	return v, &ClaimPin{Namespace: namespace.String, Name: name.String, UID: claim.String}, nil
}

// RetireVolume keeps the UID reserved against late retries after verified removal.
func (s *Store) RetireVolume(ctx context.Context, uid uuid.UUID) error {
	_, err := s.db.ExecContext(ctx, `UPDATE environment_volume SET retired=true WHERE uid=$1`, uid)
	return err
}

func (s *Store) VolumeIDs(ctx context.Context, after uuid.UUID, limit int) ([]uuid.UUID, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT uid FROM environment_volume WHERE NOT retired AND uid>$1 ORDER BY uid LIMIT $2`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
