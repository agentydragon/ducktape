package recordstore

import (
	"context"
	"database/sql"
	"errors"
	"time"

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

var ErrRetainedStore = errors.New("retained Session depends on this HarnessStore")

var ErrHarnessStoreIndexUnavailable = errors.New("Dispatcher continuation index requires verification")

var ErrVolumeConflict = errors.New("volume identity or backing claim conflicts with an existing record")

// ErrVolumeAllocationInProgress means an external PVC operation may still complete. Deletion must
// wait for the active lease or recover the uncertain result before retiring the Volume.
var ErrVolumeAllocationInProgress = errors.New("volume claim allocation is in progress")

const volumeAllocationLease = time.Minute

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
	return postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		var purpose VolumePurpose
		var sandboxUID sql.NullString
		var deleting, retired, allocationUncertain bool
		var allocationStarted sql.NullTime
		err := tx.QueryRowContext(ctx, `SELECT purpose, sandbox_uid::text, deleting, retired, allocation_started_at, allocation_uncertain
			FROM environment_volume WHERE uid=$1 FOR UPDATE`, uid).Scan(&purpose, &sandboxUID, &deleting, &retired, &allocationStarted, &allocationUncertain)
		if errors.Is(err, sql.ErrNoRows) || retired || sandboxUID.Valid {
			return ErrVolumeConflict
		}
		if err != nil {
			return err
		}
		if allocationStarted.Valid || allocationUncertain {
			return ErrVolumeAllocationInProgress
		}
		if purpose == HarnessStore && !deleting {
			var shared bool
			if err := tx.QueryRowContext(ctx, "SELECT current_schema()='environment_records'").Scan(&shared); err != nil {
				return err
			}
			if shared {
				if err := checkSessionReferences(ctx, tx, uid); err != nil {
					return err
				}
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE environment_volume SET deleting=true WHERE uid=$1 AND NOT retired`, uid)
		return err
	})
}

// RetireVolume keeps the UID reserved against late retries after verified removal.
func (s *Store) RetireVolume(ctx context.Context, uid uuid.UUID) error {
	r, err := s.db.ExecContext(ctx, `UPDATE environment_volume SET retired=true
		WHERE uid=$1 AND deleting AND allocation_started_at IS NULL AND NOT allocation_uncertain AND NOT retired`, uid)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err == nil && n != 1 {
		return ErrVolumeConflict
	}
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

// ClaimProvisioningStarted reports whether a PVC allocation may have reached the
// external provider without its pin having been committed.
func (s *Store) ClaimProvisioningStarted(ctx context.Context, id uuid.UUID) (bool, error) {
	var started bool
	err := s.db.QueryRowContext(ctx, `SELECT allocation_started_at IS NOT NULL OR allocation_uncertain
		FROM environment_volume WHERE uid=$1 AND NOT retired`, id).Scan(&started)
	return started, err
}

// EnsureClaim commits a recoverable attempt before calling the provider, then
// conditionally installs the exact PVC pin. The stable provision ID is reused
// after a lost reply; the attempt revision prevents an expired attempt from
// installing a result after a later retry has taken over.
func (s *Store) EnsureClaim(ctx context.Context, id uuid.UUID, create func(uuid.UUID) (ClaimPin, error)) (*ClaimPin, error) {
	var token uuid.UUID
	var revision int64
	var pin ClaimPin
	var pinned bool
	err := postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		var provisionID uuid.NullUUID
		var started sql.NullTime
		var deleting, retired bool
		var namespace, name, claimUID sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT v.provision_id, v.allocation_revision, v.allocation_started_at,
			v.deleting, v.retired, c.namespace, c.name, c.claim_uid
			FROM environment_volume v LEFT JOIN environment_volume_kubernetes_claim c ON c.volume_uid=v.uid
			WHERE v.uid=$1 FOR UPDATE OF v`, id).Scan(&provisionID, &revision, &started, &deleting, &retired, &namespace, &name, &claimUID)
		if errors.Is(err, sql.ErrNoRows) || deleting || retired {
			return ErrVolumeConflict
		}
		if err != nil {
			return err
		}
		if claimUID.Valid {
			pin = ClaimPin{Namespace: namespace.String, Name: name.String, UID: claimUID.String}
			pinned = true
			return nil
		}
		if !provisionID.Valid {
			return ErrVolumeConflict
		}
		var attemptID int64
		err = tx.QueryRowContext(ctx, `UPDATE environment_volume SET allocation_revision=allocation_revision+1,
			allocation_started_at=clock_timestamp(), allocation_uncertain=true
			WHERE uid=$1 AND (allocation_started_at IS NULL OR
			allocation_started_at <= clock_timestamp() - ($2 * interval '1 second'))
			RETURNING allocation_revision`, id, int64(volumeAllocationLease.Seconds())).Scan(&attemptID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrVolumeAllocationInProgress
		}
		if err != nil {
			return err
		}
		token, revision = provisionID.UUID, attemptID
		return nil
	})
	if err != nil {
		return nil, err
	}
	if pinned {
		return &pin, nil
	}
	pin, err = create(token)
	if err != nil {
		// The call has returned, so another attempt can safely re-read the stable
		// provision ID immediately. Keep allocation_uncertain until that retry pins
		// the claim; deletion must recover it before retiring the Volume.
		if finishErr := s.finishFailedClaimProvision(ctx, id, revision); finishErr != nil {
			return nil, errors.Join(err, finishErr)
		}
		return nil, err
	}
	err = postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		var currentRevision int64
		var deleting, retired bool
		if err := tx.QueryRowContext(ctx, `SELECT allocation_revision, deleting, retired
			FROM environment_volume WHERE uid=$1 FOR UPDATE`, id).Scan(&currentRevision, &deleting, &retired); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrVolumeConflict
			}
			return err
		}
		if currentRevision != revision || deleting || retired {
			return ErrVolumeConflict
		}
		var existing ClaimPin
		err := tx.QueryRowContext(ctx, `SELECT namespace,name,claim_uid FROM environment_volume_kubernetes_claim WHERE volume_uid=$1`, id).Scan(&existing.Namespace, &existing.Name, &existing.UID)
		if err == nil {
			if existing != pin {
				return ErrVolumeConflict
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		} else {
			if _, err := tx.ExecContext(ctx, `INSERT INTO environment_volume_kubernetes_claim (volume_uid,namespace,name,claim_uid) VALUES ($1,$2,$3,$4)`, id, pin.Namespace, pin.Name, pin.UID); err != nil {
				return err
			}
		}
		result, err := tx.ExecContext(ctx, `UPDATE environment_volume SET allocation_started_at=NULL, allocation_uncertain=false
			WHERE uid=$1 AND allocation_revision=$2`, id, revision)
		if err != nil {
			return err
		}
		if affected, err := result.RowsAffected(); err != nil || affected != 1 {
			if err != nil {
				return err
			}
			return ErrVolumeAllocationInProgress
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &pin, nil
}

func (s *Store) finishFailedClaimProvision(ctx context.Context, id uuid.UUID, revision int64) error {
	result, err := s.db.ExecContext(ctx, `UPDATE environment_volume SET allocation_started_at=NULL
		WHERE uid=$1 AND allocation_revision=$2 AND allocation_uncertain AND NOT deleting AND NOT retired`, id, revision)
	if err != nil {
		return err
	}
	if affected, err := result.RowsAffected(); err != nil || affected != 1 {
		if err != nil {
			return err
		}
		return ErrVolumeAllocationInProgress
	}
	return nil
}

// VolumeReservation reports the exclusive attachment, including suspended hosts.
func (s *Store) VolumeReservation(ctx context.Context, id uuid.UUID) (uid, name string, deleting bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT COALESCE(s.uid::text,''),COALESCE(s.name,''),v.deleting
FROM environment_volume v LEFT JOIN sandbox_record s ON v.sandbox_uid=s.uid WHERE v.uid=$1 AND NOT v.retired`, id).Scan(&uid, &name, &deleting)
	return
}

// Call after locking the Volume. The activity writer takes a conflicting
// lock before publishing a continuation. Do not filter by current placement,
// admission or archive status: a detached Session still needs its store.
func checkSessionReferences(ctx context.Context, tx *sql.Tx, uid uuid.UUID) error {
	// Keep the constraint in place through the reference check and the update
	// of the Volume's deleting flag. An independently deployed reader can reach
	// this code before Dispatcher migration 58 has applied.
	if _, err := tx.ExecContext(ctx, `LOCK TABLE public.session IN ACCESS SHARE MODE`); err != nil {
		return err
	}
	var verified bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
 SELECT FROM pg_catalog.pg_constraint WHERE conrelid='public.session'::regclass
 AND conname='session_continuation_is_indexed' AND contype='c' AND convalidated
 )`).Scan(&verified); err != nil {
		return err
	}
	if !verified {
		return ErrHarnessStoreIndexUnavailable
	}
	var retained bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
 SELECT FROM public.session WHERE harness_store_uid=$1
 )`, uid).Scan(&retained); err != nil {
		return err
	}
	if retained {
		return ErrRetainedStore
	}
	return nil
}
