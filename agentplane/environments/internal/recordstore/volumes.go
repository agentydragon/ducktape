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
	UID     uuid.UUID
	Purpose VolumePurpose
	Layout  templatespec.VolumeLayout
}

// ClaimPin identifies the PVC originally bound to a Volume. It says nothing
// about whether Kubernetes still has the claim or can mount it.
type ClaimPin struct {
	ClusterID, Namespace, Name, UID string
}

// CreateVolume accepts a stable caller-assigned UID so retries after a lost
// response cannot allocate another Volume or change the original intent.
func (s *Store) CreateVolume(ctx context.Context, v Volume) error {
	result, err := s.db.ExecContext(ctx, `INSERT INTO environment_volume (uid, purpose, layout, filesystem)
		VALUES ($1, $2, $3, $4) ON CONFLICT (uid) DO NOTHING`, v.UID, v.Purpose, v.Layout.Type, v.Layout.Filesystem)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 1 {
		return err
	}
	existing, _, err := s.Volume(ctx, v.UID)
	if err != nil {
		return err
	}
	if existing != v {
		return ErrVolumeConflict
	}
	return nil
}

// PinClaim never changes a pin, even if a new PVC now occupies the same name.
func (s *Store) PinClaim(ctx context.Context, uid uuid.UUID, p ClaimPin) error {
	result, err := s.db.ExecContext(ctx, `INSERT INTO environment_volume_kubernetes_claim (volume_uid, cluster_id, namespace, name, claim_uid)
		VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, uid, p.ClusterID, p.Namespace, p.Name, p.UID)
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
	var cluster, namespace, name, claim sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT v.purpose, v.layout, v.filesystem, c.cluster_id, c.namespace, c.name, c.claim_uid
		FROM environment_volume v LEFT JOIN environment_volume_kubernetes_claim c ON c.volume_uid = v.uid
		WHERE v.uid = $1`, uid).Scan(&v.Purpose, &v.Layout.Type, &v.Layout.Filesystem, &cluster, &namespace, &name, &claim)
	if err != nil {
		return Volume{}, nil, err
	}
	if !claim.Valid {
		return v, nil, nil
	}
	return v, &ClaimPin{ClusterID: cluster.String, Namespace: namespace.String, Name: name.String, UID: claim.String}, nil
}
