package recordstore

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/environments/templatespec"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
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
// response cannot allocate another Volume or change the original intent.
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
func attachVolumes(ctx context.Context, tx *sql.Tx, sb *sandboxapi.Sandbox, defaults bool) error {
	if !defaults && sb.Spec.HarnessStoreUID == "" && sb.Spec.WorkspaceVolumeUID == "" {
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
	// Snapshot the two independent requests now, before a template edit or
	// a controller restart. Only plain dynamically provisioned RWO is supported.
	allocate := func(target *string, purpose VolumePurpose, layout templatespec.VolumeLayout, claim corev1.PersistentVolumeClaimSpec) error {
		size, ok := claim.Resources.Requests.Storage().AsInt64()
		if !ok || size <= 0 || claim.StorageClassName == nil || *claim.StorageClassName == "" ||
			len(claim.AccessModes) != 1 || claim.AccessModes[0] != corev1.ReadWriteOnce ||
			claim.Selector != nil || claim.VolumeName != "" || claim.DataSource != nil || claim.DataSourceRef != nil || claim.VolumeAttributesClassName != nil ||
			len(claim.Resources.Requests) != 1 || len(claim.Resources.Limits) != 0 {
			return ErrVolumeConflict
		}
		id := uuid.New()
		_, err := tx.ExecContext(ctx, `INSERT INTO environment_volume (uid,sandbox_uid,purpose,layout,filesystem,storage_class,capacity_bytes)
 VALUES ($1,$2,$3,$4,$5,$6,$7)`, id, sb.UID, purpose, layout.Type, layout.Filesystem, *claim.StorageClassName, size)
		*target = id.String()
		return err
	}
	bindings := &sandboxapi.SandboxVolumes{}
	if raw := sb.Spec.HarnessStoreUID; raw != "" {
		layout := tmpl.Spec.StateVolume.Layout
		pin, err := reserve(raw, HarnessStore, layout)
		if err != nil {
			return err
		}
		bindings.State = &sandboxapi.StateBinding{Name: pin.Name, UID: pin.UID, Layout: layout}
	} else if defaults {
		state := tmpl.Spec.StateVolume
		if err := allocate(&sb.Spec.HarnessStoreUID, HarnessStore, state.Layout, state.Claim); err != nil {
			return err
		}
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
	} else if w := tmpl.Spec.WorkspaceVolume; defaults && w != nil {
		if err := allocate(&sb.Spec.WorkspaceVolumeUID, Workspace, w.Layout, w.Claim); err != nil {
			return err
		}
	}
	sb.Spec.ScopeRuntimeState = sb.Spec.HarnessStoreUID != ""
	sb.Status.Volumes = bindings
	object, err := record(sb)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE sandbox_record SET object=$2 WHERE uid=$1`, sb.UID, object)
	return err
}

// EnsureClaim serializes provisioning with other attempts and deletion. The
// provisioning ID survives rollback if Kubernetes accepted a create but its
// reply or the pin commit was lost. Never call create after a pin exists.
func (s *Store) EnsureClaim(ctx context.Context, id uuid.UUID, create func(uuid.UUID) (ClaimPin, error)) (*ClaimPin, error) {
	var pin ClaimPin
	err := postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		var token uuid.NullUUID
		if err := tx.QueryRowContext(ctx, `SELECT provision_id FROM environment_volume WHERE uid=$1 AND NOT retired AND NOT deleting FOR UPDATE`, id).Scan(&token); err != nil {
			return err
		}
		err := tx.QueryRowContext(ctx, `SELECT namespace,name,claim_uid FROM environment_volume_kubernetes_claim WHERE volume_uid=$1`, id).Scan(&pin.Namespace, &pin.Name, &pin.UID)
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if !token.Valid {
			return ErrVolumeConflict
		}
		pin, err = create(token.UUID)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO environment_volume_kubernetes_claim (volume_uid,namespace,name,claim_uid) VALUES ($1,$2,$3,$4)`, id, pin.Namespace, pin.Name, pin.UID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &pin, nil
}

// VolumeReservation reports the exclusive attachment, including suspended hosts.
func (s *Store) VolumeReservation(ctx context.Context, id uuid.UUID) (uid, name string, deleting bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT COALESCE(s.uid::text,''),COALESCE(s.name,''),v.deleting
FROM environment_volume v LEFT JOIN sandbox_record s ON v.sandbox_uid=s.uid WHERE v.uid=$1 AND NOT v.retired`, id).Scan(&uid, &name, &deleting)
	return
}

// VolumeIntent is a consistent read of desired storage and its immutable pin.
type VolumeIntent struct {
	Volume
	Deleting bool
	Pin      ClaimPin
}

// VolumeIntents reads all non-retired Volumes (including unattached storage)
// or just one for report comparison. Unpinned Volumes belong to the installation's
// single configured provisioning namespace, not to a caller-selected namespace.
func (s *Store) VolumeIntents(ctx context.Context, namespace string, only *uuid.UUID) ([]VolumeIntent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT v.uid, v.purpose, v.layout, v.filesystem,
		v.storage_class, v.capacity_bytes, v.deleting, COALESCE(c.namespace, $1),
		COALESCE(c.name, 'volume-' || v.uid::text), COALESCE(c.claim_uid, '')
		FROM environment_volume v LEFT JOIN environment_volume_kubernetes_claim c ON c.volume_uid = v.uid
		WHERE NOT v.retired AND (c.namespace IS NULL OR c.namespace = $1)
		AND ($2::uuid IS NULL OR v.uid = $2) ORDER BY v.uid`, namespace, only)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []VolumeIntent
	for rows.Next() {
		var v VolumeIntent
		if err := rows.Scan(&v.UID, &v.Purpose, &v.Layout.Type, &v.Layout.Filesystem,
			&v.StorageClass, &v.CapacityBytes, &v.Deleting, &v.Pin.Namespace, &v.Pin.Name, &v.Pin.UID); err != nil {
			return nil, err
		}
		result = append(result, v)
	}
	return result, rows.Err()
}
