package recordstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
	"github.com/agentydragon/ducktape/agentplane/proto/volumepb"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
)

// TODO: Store VolumePurpose in the database and retire this string mapping.
func storedPurpose(purpose volumepb.VolumePurpose) (string, error) {
	switch purpose {
	case volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE:
		return "Workspace", nil
	case volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE:
		return "HarnessStore", nil
	default:
		return "", fmt.Errorf("invalid volume purpose %d", purpose)
	}
}

func parsePurpose(value string) (volumepb.VolumePurpose, error) {
	switch value {
	case "Workspace":
		return volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE, nil
	case "HarnessStore":
		return volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE, nil
	default:
		return volumepb.VolumePurpose_VOLUME_PURPOSE_UNSPECIFIED, fmt.Errorf("unknown stored volume purpose %q", value)
	}
}

var ErrRetainedStore = errors.New("retained Session depends on this HarnessStore")

var ErrHarnessStoreIndexUnavailable = errors.New("Dispatcher continuation index requires verification")

var ErrVolumeConflict = errors.New("volume identity or backing claim conflicts with an existing record")

// ErrVolumeAllocationInProgress means an external PVC operation may still complete. Deletion must
// wait for the active lease or recover the uncertain result before retiring the Volume.
var ErrVolumeAllocationInProgress = errors.New("volume claim allocation is in progress")

const volumeAllocationLease = time.Minute

type Volume struct {
	UID           uuid.UUID
	PoolUID       uuid.UUID
	Purpose       volumepb.VolumePurpose
	Layout        templatespec.VolumeLayout
	Kubernetes    KubernetesVolume
	CapacityBytes int64
}

// KubernetesVolume holds the resolved PVC configuration, even before a claim is pinned.
type KubernetesVolume struct {
	StorageClass string
}

// ClaimPin identifies the PVC originally bound to a Volume. It says nothing
// about whether Kubernetes still has the claim or can mount it.
type ClaimPin struct {
	Namespace, Name, UID string
}

// CreateVolume accepts a stable caller-assigned UID so retries after a lost
// response cannot allocate another Volume or change the original intent.
func (s *Store) CreateVolume(ctx context.Context, v Volume) (Volume, error) {
	return s.createVolume(ctx, v)
}

func (s *Store) CreatePoolVolume(ctx context.Context, v Volume) (Volume, error) {
	if v.PoolUID == uuid.Nil || v.Kubernetes.StorageClass != "" {
		return Volume{}, ErrPoolPlacement
	}
	return s.createVolume(ctx, v)
}

func (s *Store) createVolume(ctx context.Context, v Volume) (Volume, error) {
	purpose, err := storedPurpose(v.Purpose)
	if err != nil {
		return Volume{}, err
	}
	err = s.transaction(ctx, func(_ *sql.Tx, q *sqlcdb.Queries) error {
		var pool StoragePool
		var poolUID *uuid.UUID
		if v.PoolUID != uuid.Nil {
			var err error
			pool, err = lockPool(ctx, q, v.PoolUID)
			if err != nil {
				return err
			}
			poolUID = &v.PoolUID
			v.Kubernetes.StorageClass = pool.Kubernetes.StorageClass
		}
		inserted, err := q.InsertVolume(ctx, sqlcdb.InsertVolumeParams{
			UID: v.UID, Purpose: purpose, Layout: string(v.Layout.Type), Filesystem: v.Layout.Filesystem, StorageClass: v.Kubernetes.StorageClass, CapacityBytes: v.CapacityBytes, PoolUID: poolUID,
		})
		if err != nil {
			return err
		}
		if inserted == 1 {
			// Only a new row spends capacity. A rejected insert rolls back before any PVC call.
			if poolUID != nil {
				return pool.checkCapacity(v.CapacityBytes)
			}
			return nil
		}
		existing, _, err := volume(ctx, q, v.UID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrVolumeConflict
		}
		if err != nil {
			return err
		}
		// Pool identity is part of the original request, even if the class
		// matches an unpooled Volume or another pool.
		if existing != v {
			return ErrVolumeConflict
		}
		return nil
	})
	return v, err
}

// PinClaim never changes a pin, even if a new PVC now occupies the same name.
func (s *Store) PinClaim(ctx context.Context, uid uuid.UUID, p ClaimPin) error {
	result, err := s.queries.InsertClaim(ctx, sqlcdb.InsertClaimParams{
		VolumeUID: uid,
		Namespace: p.Namespace,
		Name:      p.Name,
		ClaimUID:  string(p.UID),
	})
	if err != nil {
		return err
	}
	if result == 1 {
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
	return volume(ctx, s.queries, uid)
}

func volume(ctx context.Context, q *sqlcdb.Queries, uid uuid.UUID) (Volume, *ClaimPin, error) {
	row, err := q.Volume(ctx, uid)
	if err != nil {
		return Volume{}, nil, err
	}
	purpose, err := parsePurpose(row.Purpose)
	if err != nil {
		return Volume{}, nil, err
	}
	v := Volume{UID: uid, Purpose: purpose, Kubernetes: KubernetesVolume{StorageClass: row.StorageClass}, CapacityBytes: row.CapacityBytes}
	if row.PoolUID != nil {
		v.PoolUID = *row.PoolUID
	}
	v.Layout.Type, v.Layout.Filesystem = templatespec.VolumeLayoutType(row.Layout), row.Filesystem
	if row.ClaimUID == nil {
		return v, nil, nil
	}
	return v, &ClaimPin{Namespace: *row.Namespace, Name: *row.Name, UID: *row.ClaimUID}, nil
}

// BeginVolumeDeletion excludes concurrent attachments before a Kubernetes delete.
// Retrying a deletion is safe even after an uncertain Kubernetes response.
func (s *Store) BeginVolumeDeletion(ctx context.Context, uid uuid.UUID) error {
	return s.transaction(ctx, func(_ *sql.Tx, q *sqlcdb.Queries) error {
		row, err := q.LockVolume(ctx, uid)
		if errors.Is(err, sql.ErrNoRows) || row.Retired || row.SandboxUID != nil {
			return ErrVolumeConflict
		}
		if err != nil {
			return err
		}
		if row.AllocationStartedAt.Valid || row.AllocationUncertain {
			return ErrVolumeAllocationInProgress
		}
		purpose, err := parsePurpose(row.Purpose)
		if err != nil {
			return err
		}
		if purpose == volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE && !row.Deleting {
			shared, err := q.SharedVolumeSchema(ctx)
			if err != nil {
				return err
			}
			if shared {
				if err := checkSessionReferences(ctx, q, uid); err != nil {
					return err
				}
			}
		}
		return q.MarkDeleting(ctx, uid)
	})
}

// RetireVolume keeps the UID reserved against late retries after verified removal.
func (s *Store) RetireVolume(ctx context.Context, uid uuid.UUID) error {
	r, err := s.queries.RetireVolume(ctx, uid)
	if err != nil {
		return err
	}
	if r != 1 {
		return ErrVolumeConflict
	}
	return err
}

func (s *Store) VolumeIDs(ctx context.Context, after uuid.UUID, limit int) ([]uuid.UUID, error) {
	return s.queries.ActiveVolumes(ctx, after, int32(limit))
}

// attachVolumes runs in the Sandbox insert transaction. Its row owns both
// reservations until teardown removes it, including while suspended.
func attachVolumes(ctx context.Context, q *sqlcdb.Queries, sb *environmentapi.Environment, defaults bool) error {
	if a := sb.Spec.Attachments; a != nil {
		if a.WorkspaceVolumeUID == "" || sb.Spec.HarnessStoreUID != "" || sb.Spec.WorkspaceVolumeUID != "" {
			return ErrVolumeConflict
		}
		defaults = false
	}
	volumes := sb.Spec.Volumes()
	if !defaults && volumes.HarnessStoreUID == "" && volumes.WorkspaceVolumeUID == "" {
		return nil
	}
	tmpl, err := scanTemplate(q.VolumeTemplate(ctx, sb.Spec.Template))
	if errors.Is(err, ErrTemplateNotFound) {
		return ErrVolumeConflict
	}
	if err != nil {
		return err
	}
	if err := templatespec.ValidateTemplateSpec(&tmpl.Spec); err != nil {
		return ErrVolumeConflict
	}
	if !sb.Spec.HasHarnessStore() && (tmpl.Spec.Pod == nil || tmpl.Spec.WorkspaceVolume == nil) {
		return ErrVolumeConflict
	}
	reserve := func(raw string, purpose volumepb.VolumePurpose, layout templatespec.VolumeLayout) (ClaimPin, error) {
		id, err := uuid.Parse(raw)
		if err != nil {
			return ClaimPin{}, ErrVolumeConflict
		}
		value, err := storedPurpose(purpose)
		if err != nil {
			return ClaimPin{}, err
		}
		var p ClaimPin
		bindVolumeRow, err := q.BindVolume(ctx, sqlcdb.BindVolumeParams{
			SandboxUID: new(string(sb.UID)),
			UID:        id,
			Namespace:  sb.Namespace,
			Purpose:    value,
			Layout:     string(layout.Type),
			Filesystem: layout.Filesystem,
		})
		p.Namespace, p.Name, p.UID = bindVolumeRow.Namespace, bindVolumeRow.Name, bindVolumeRow.ClaimUID
		if errors.Is(err, sql.ErrNoRows) {
			return ClaimPin{}, ErrVolumeConflict
		}
		return p, err
	}
	// Snapshot the two independent requests now, before a template edit or
	// a controller restart. Only plain dynamically provisioned RWO is supported.
	allocate := func(target *string, purpose volumepb.VolumePurpose, layout templatespec.VolumeLayout, claim corev1.PersistentVolumeClaimSpec) error {
		size, ok := claim.Resources.Requests.Storage().AsInt64()
		if !ok || size <= 0 || claim.StorageClassName == nil || *claim.StorageClassName == "" ||
			len(claim.AccessModes) != 1 || claim.AccessModes[0] != corev1.ReadWriteOnce ||
			claim.Selector != nil || claim.VolumeName != "" || claim.DataSource != nil || claim.DataSourceRef != nil || claim.VolumeAttributesClassName != nil ||
			len(claim.Resources.Requests) != 1 || len(claim.Resources.Limits) != 0 {
			return ErrVolumeConflict
		}
		id := uuid.New()
		value, err := storedPurpose(purpose)
		if err != nil {
			return err
		}
		err = q.AllocateVolume(ctx, sqlcdb.AllocateVolumeParams{
			UID:           id,
			SandboxUID:    new(string(sb.UID)),
			Purpose:       value,
			Layout:        string(layout.Type),
			Filesystem:    layout.Filesystem,
			StorageClass:  *claim.StorageClassName,
			CapacityBytes: size,
		})
		*target = id.String()
		return err
	}
	bindings := &environmentapi.EnvironmentVolumes{}
	if raw := volumes.HarnessStoreUID; raw != "" {
		layout := tmpl.Spec.StateVolume.Layout
		pin, err := reserve(raw, volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE, layout)
		if err != nil {
			return err
		}
		bindings.State = &environmentapi.StateBinding{Name: pin.Name, UID: pin.UID, Layout: layout}
	} else if defaults {
		state := tmpl.Spec.StateVolume
		if err := allocate(&sb.Spec.HarnessStoreUID, volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE, state.Layout, state.Claim); err != nil {
			return err
		}
	}
	if raw := volumes.WorkspaceVolumeUID; raw != "" {
		w := tmpl.Spec.WorkspaceVolume
		if w == nil {
			return ErrVolumeConflict
		}
		pin, err := reserve(raw, volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE, w.Layout)
		if err != nil {
			return err
		}
		bindings.Workspace = &environmentapi.WorkspaceBinding{Name: pin.Name, UID: pin.UID, Layout: w.Layout}
	} else if w := tmpl.Spec.WorkspaceVolume; defaults && w != nil {
		if err := allocate(&sb.Spec.WorkspaceVolumeUID, volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE, w.Layout, w.Claim); err != nil {
			return err
		}
	}
	sb.Spec.ScopeRuntimeState = sb.Spec.Volumes().HarnessStoreUID != ""
	sb.Status.Volumes = bindings
	return nil
}

// ClaimProvisioningStarted reports whether a PVC allocation may have reached the
// external provider without its pin having been committed.
func (s *Store) ClaimProvisioningStarted(ctx context.Context, id uuid.UUID) (bool, error) {
	started, err := s.queries.AllocationStarted(ctx, id)
	return started.Bool, err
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
	err := s.transaction(ctx, func(_ *sql.Tx, q *sqlcdb.Queries) error {
		row, err := q.AllocationStatus(ctx, id)
		if errors.Is(err, sql.ErrNoRows) || row.Deleting || row.Retired {
			return ErrVolumeConflict
		}
		if err != nil {
			return err
		}
		if row.ClaimUID != nil {
			pin = ClaimPin{Namespace: *row.Namespace, Name: *row.Name, UID: *row.ClaimUID}
			pinned = true
			return nil
		}
		if row.ProvisionID == nil {
			return ErrVolumeConflict
		}
		var attemptID int64
		attemptID, err = q.BeginAllocation(ctx, id, int64(volumeAllocationLease.Seconds()))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrVolumeAllocationInProgress
		}
		if err != nil {
			return err
		}
		token, revision = *row.ProvisionID, attemptID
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
	err = s.transaction(ctx, func(_ *sql.Tx, q *sqlcdb.Queries) error {
		var currentRevision int64
		var deleting, retired bool
		lockAllocationRow, err := q.LockAllocation(ctx, id)
		currentRevision, deleting, retired = lockAllocationRow.AllocationRevision, lockAllocationRow.Deleting, lockAllocationRow.Retired
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrVolumeConflict
			}
			return err
		}
		if currentRevision != revision || deleting || retired {
			return ErrVolumeConflict
		}
		var existing ClaimPin
		readClaimRow, err := q.ReadClaim(ctx, id)
		existing.Namespace, existing.Name, existing.UID = readClaimRow.Namespace, readClaimRow.Name, readClaimRow.ClaimUID
		if err == nil {
			if existing != pin {
				return ErrVolumeConflict
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		} else {
			if err := q.CreateClaim(ctx, sqlcdb.CreateClaimParams{
				VolumeUID: id,
				Namespace: pin.Namespace,
				Name:      pin.Name,
				ClaimUID:  string(pin.UID),
			}); err != nil {
				return err
			}
		}
		result, err := q.CompleteAllocation(ctx, id, revision)
		if err != nil {
			return err
		}
		if result != 1 {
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
	result, err := s.queries.FailAllocation(ctx, id, revision)
	if err != nil {
		return err
	}
	if result != 1 {
		return ErrVolumeAllocationInProgress
	}
	return nil
}

// VolumeReservation reports the exclusive attachment, including suspended hosts.
func (s *Store) VolumeReservation(ctx context.Context, id uuid.UUID) (uid string, deleting bool, err error) {
	row, err := s.queries.VolumeOwner(ctx, id)
	return row.SandboxUID, row.Deleting, err
}

// Call after locking the Volume. The activity writer takes a conflicting
// lock before publishing a continuation. Do not filter by current placement,
// admission or archive status: a detached Session still needs its store.
func checkSessionReferences(ctx context.Context, q *sqlcdb.Queries, uid uuid.UUID) error {
	// Keep the constraint in place through the reference check and the update
	// of the Volume's deleting flag. An independently deployed reader can reach
	// this code before Dispatcher migration 58 has applied.
	if err := q.LockSessionTable(ctx); err != nil {
		return err
	}
	verified, err := q.ContinuationIndexVerified(ctx)
	if err != nil {
		return err
	}
	if !verified {
		return ErrHarnessStoreIndexUnavailable
	}
	retained, err := q.SessionRetainsVolume(ctx, uid)
	if err != nil {
		return err
	}
	if retained {
		return ErrRetainedStore
	}
	return nil
}
