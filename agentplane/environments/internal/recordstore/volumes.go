package recordstore

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/environments/templatespec"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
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

// BeginVolumeDeletion excludes concurrent attachments before a Kubernetes delete.
// Retrying a deletion is safe even after an uncertain Kubernetes response.
func (s *Store) BeginVolumeDeletion(ctx context.Context, uid uuid.UUID) error {
	r, err := s.db.ExecContext(ctx, `UPDATE environment_volume SET deleting=true WHERE uid=$1 AND sandbox_uid IS NULL AND NOT retired`, uid)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err == nil && n == 0 {
		return ErrVolumeConflict
	}
	return err
}

// RetireVolume keeps the UID reserved against late retries after verified removal.
func (s *Store) RetireVolume(ctx context.Context, uid uuid.UUID) error {
	_, err := s.db.ExecContext(ctx, `UPDATE environment_volume SET retired=true WHERE uid=$1 AND deleting`, uid)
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

// attachVolumes runs in the Sandbox insert transaction. Its row owns both
// reservations until teardown removes it, including while suspended.
func attachVolumes(ctx context.Context, tx *sql.Tx, sb *sandboxapi.Sandbox) error {
	if sb.Spec.HarnessStoreUID == "" && sb.Spec.WorkspaceVolumeUID == "" {
		return nil
	}
	tmpl, err := scanTemplate(tx.QueryRowContext(ctx, `SELECT name,uid,spec FROM environment_template WHERE name=$1 FOR SHARE`, sb.Spec.Template))
	if errors.Is(err, ErrTemplateNotFound) {
		return ErrVolumeConflict
	}
	if err != nil {
		return err
	}
	if err := templatespec.ValidateTemplateSpec(&tmpl.Spec); err != nil {
		return ErrVolumeConflict
	}
	reserve := func(raw string, purpose VolumePurpose, layout templatespec.VolumeLayout) (ClaimPin, error) {
		id, err := uuid.Parse(raw)
		if err != nil {
			return ClaimPin{}, ErrVolumeConflict
		}
		var p ClaimPin
		err = tx.QueryRowContext(ctx, `UPDATE environment_volume v SET sandbox_uid=$1
 FROM environment_volume_kubernetes_claim c
 WHERE v.uid=$2 AND v.uid=c.volume_uid AND c.namespace=$3
 AND v.purpose=$4 AND v.layout=$5 AND v.filesystem=$6
 AND v.sandbox_uid IS NULL AND NOT v.deleting AND NOT v.retired
 RETURNING c.namespace,c.name,c.claim_uid`, sb.UID, id, sb.Namespace, purpose, layout.Type, layout.Filesystem).Scan(&p.Namespace, &p.Name, &p.UID)
		if errors.Is(err, sql.ErrNoRows) {
			return ClaimPin{}, ErrVolumeConflict
		}
		return p, err
	}
	bindings := &sandboxapi.SandboxVolumes{}
	if raw := sb.Spec.HarnessStoreUID; raw != "" {
		layout := tmpl.Spec.StateVolume.Layout
		pin, err := reserve(raw, HarnessStore, layout)
		if err != nil {
			return err
		}
		bindings.State = &sandboxapi.StateBinding{Name: pin.Name, UID: pin.UID, Layout: layout}
	}
	if raw := sb.Spec.WorkspaceVolumeUID; raw != "" {
		w := tmpl.Spec.WorkspaceVolume
		if w == nil {
			return ErrVolumeConflict
		}
		pin, err := reserve(raw, Workspace, w.Layout)
		if err != nil {
			return err
		}
		bindings.Workspace = &sandboxapi.WorkspaceBinding{Name: pin.Name, UID: pin.UID, Layout: w.Layout}
	}
	sb.Status.Volumes = bindings
	object, err := record(sb)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE sandbox_record SET object=$2 WHERE uid=$1`, sb.UID, object)
	return err
}
