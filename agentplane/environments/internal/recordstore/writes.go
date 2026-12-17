package recordstore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/templatespec"
	"github.com/agentydragon/ducktape/agentplane/environments/workloadtype"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/google/uuid"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// A Sandbox's record goes through Create, any number of WriteSpec and WriteStatus calls, RequestDeletion and, once its
// teardown ended, Remove. Every write but Create takes the Sandbox as its caller read it, and applies only while the
// record is still that incarnation at that resource version. A write that changes the row takes the next resource
// version and notifies Channel in its transaction. Callers validate the content. The store requires an exact acting
// Identity on create and spec writes.

var (
	// ErrNameTaken: a Sandbox of that name is recorded, a deleting one included.
	ErrNameTaken = errors.New("a Sandbox of that name is recorded")
	// ErrChanged: another incarnation holds the name, or a later write changed the record since the caller read it.
	ErrChanged = errors.New("the recorded Sandbox changed since it was read")
	// ErrTemplateReferenceChanged: a write tried to change the template a recorded Sandbox is pinned to.
	ErrTemplateReferenceChanged = errors.New("the recorded Sandbox template reference is immutable")
	// ErrRuntimeAssignmentChanged: a write would overwrite a newer or conflicting assignment generation.
	ErrRuntimeAssignmentChanged = errors.New("the recorded Runtime assignment changed since it was read")
	// ErrNotDeleting: nobody requested the Sandbox's deletion, so its record stays.
	ErrNotDeleting = errors.New("the Sandbox's deletion was not requested")
)

// Create records a new Sandbox with sandbox's name, labels, annotations and spec, under a new UID, with generation 1,
// the creation time and no status, and sets sandbox to the record. It resolves the template name once in the insert
// transaction; a name with no current template stays unresolved.
func (s *Store) Create(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	return s.create(ctx, sandbox, false, nil)
}

func (s *Store) create(ctx context.Context, sandbox *sandboxapi.Sandbox, defaults bool, placement *workloadPlacement) error {
	if err := validateIdentityPin(sandbox); err != nil {
		return err
	}
	return postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		var now time.Time
		if err := tx.QueryRowContext(ctx, `SELECT now()`).Scan(&now); err != nil {
			return err
		}
		created := &sandboxapi.Sandbox{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: sandbox.Namespace, Name: sandbox.Name, UID: types.UID(uuid.NewString()), Generation: 1,
				CreationTimestamp: metav1.NewTime(now).Rfc3339Copy(),
				Labels:            sandbox.Labels, Annotations: sandbox.Annotations,
			},
			Spec: *sandbox.Spec.DeepCopy(),
		}
		object, err := record(created)
		if err != nil {
			return err
		}
		var templateUID sql.NullString
		identityName, identityUID := identityColumns(created)
		var insertErr error
		if placement != nil {
			var currentUID string
			var encodedSpec []byte
			err := tx.QueryRowContext(ctx, `SELECT uid::text, spec FROM environment_template WHERE name = $1 FOR SHARE`, created.Spec.Template).Scan(&currentUID, &encodedSpec)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrTemplateNotFound
			}
			if err != nil {
				return err
			}
			if currentUID != placement.templateUID {
				return ErrTemplateReferenceChanged
			}
			var spec templatespec.SandboxTemplateSpec
			if err := json.Unmarshal(encodedSpec, &spec); err != nil {
				return fmt.Errorf("decode template %s while placing Sandbox: %w", created.Spec.Template, err)
			}
			workload, err := templatespec.WorkloadTypeOf(&spec)
			if err != nil {
				return fmt.Errorf("template %s is invalid: %w", created.Spec.Template, err)
			}
			if err := placement.policy.CheckPlacement(workload); err != nil {
				return err
			}
			templateUID.String, templateUID.Valid = currentUID, true
			insertErr = tx.QueryRowContext(ctx, `INSERT INTO sandbox_record
				(uid, namespace, name, object, resource_version, template_uid, acting_identity_name, acting_identity_uid)
				VALUES ($1, $2, $3, $4, nextval('sandbox_record_version'), $5, NULLIF($6, ''), NULLIF($7, '')::uuid)
				ON CONFLICT DO NOTHING RETURNING resource_version::text, template_uid::text`,
				created.UID, created.Namespace, created.Name, object, currentUID, identityName, identityUID).
				Scan(&created.ResourceVersion, &templateUID)
		} else {
			insertErr = tx.QueryRowContext(ctx, `INSERT INTO sandbox_record
			(uid, namespace, name, object, resource_version, template_uid, acting_identity_name, acting_identity_uid)
			VALUES ($1, $2, $3, $4, nextval('sandbox_record_version'),
				(SELECT uid FROM environment_template WHERE name = $5 FOR KEY SHARE), NULLIF($6, ''), NULLIF($7, '')::uuid)
			ON CONFLICT DO NOTHING RETURNING resource_version::text, template_uid::text`,
				created.UID, created.Namespace, created.Name, object, created.Spec.Template, identityName, identityUID).
				Scan(&created.ResourceVersion, &templateUID)
		}
		if errors.Is(insertErr, sql.ErrNoRows) {
			return fmt.Errorf("create Sandbox %s/%s: %w", created.Namespace, created.Name, ErrNameTaken)
		}
		if insertErr != nil {
			return insertErr
		}
		created.Spec.TemplateUID = templateUID.String
		if err := attachVolumes(ctx, tx, created, defaults); err != nil {
			return err
		}
		*sandbox = *created
		return postgres.Notify(ctx, tx, Channel, key(created.Namespace, created.Name))
	})
}

type workloadPlacement struct {
	templateUID string
	policy      workloadtype.Policy
}

// WriteSpec writes sandbox's spec over its record; a changed spec takes the next generation.
func (s *Store) WriteSpec(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	if err := validateIdentityPin(sandbox); err != nil {
		return err
	}
	spec := sandbox.Spec.DeepCopy()
	return s.write(ctx, sandbox, true, func(next *sandboxapi.Sandbox, _ time.Time) { next.Spec = *spec })
}

// WriteStatus writes sandbox's status over its record.
func (s *Store) WriteStatus(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	status := sandbox.Status.DeepCopy()
	return s.write(ctx, sandbox, false, func(next *sandboxapi.Sandbox, _ time.Time) { next.Status = *status })
}

// RequestDeletion marks the Sandbox deleted at the database's time, with the next generation. Its record stays until
// Remove. A Sandbox already marked stays as it is.
func (s *Store) RequestDeletion(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	return s.write(ctx, sandbox, true, func(next *sandboxapi.Sandbox, now time.Time) {
		if next.DeletionTimestamp == nil {
			deleted := metav1.NewTime(now).Rfc3339Copy()
			next.DeletionTimestamp = &deleted
		}
	})
}

// Remove deletes the record of a Sandbox whose deletion was requested, once its teardown ended.
func (s *Store) Remove(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	return postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		current, _, err := lockRead(ctx, tx, sandbox)
		if err != nil {
			return err
		}
		if current.DeletionTimestamp == nil {
			return fmt.Errorf("remove Sandbox %s/%s: %w", current.Namespace, current.Name, ErrNotDeleting)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sandbox_record WHERE uid = $1`, current.UID); err != nil {
			return err
		}
		return postgres.Notify(ctx, tx, Channel, key(current.Namespace, current.Name))
	})
}

// write stores what change makes of sandbox's record, unless that is the same record, and sets sandbox to the result.
// It preserves the exact persisted template name and UID pair. With generational, a changed record takes the next
// generation, as a spec change or deletion does.
func (s *Store) write(
	ctx context.Context, sandbox *sandboxapi.Sandbox, generational bool, change func(next *sandboxapi.Sandbox, now time.Time),
) error {
	return postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		current, now, err := lockRead(ctx, tx, sandbox)
		if err != nil {
			return err
		}
		next := current.DeepCopy()
		change(next, now)
		// Close shadow admission in the same transaction as a stop or deletion.
		if a := next.Status.RuntimeAssignment; a != nil && a.IncarnationUID != "" && a.Admission != sandboxapi.RuntimeDraining && (next.DeletionTimestamp != nil || !next.Spec.Running) {
			a.Admission = sandboxapi.RuntimeDraining
			a.Generation++
		}
		if next.Spec.ScopeRuntimeState != current.Spec.ScopeRuntimeState || next.Spec.HarnessStoreUID != current.Spec.HarnessStoreUID || next.Spec.WorkspaceVolumeUID != current.Spec.WorkspaceVolumeUID {
			return ErrVolumeConflict
		}
		if next.Spec.Template != current.Spec.Template || next.Spec.TemplateUID != current.Spec.TemplateUID {
			return fmt.Errorf("write Sandbox %s changes its template reference: %w",
				client.ObjectKeyFromObject(current), ErrTemplateReferenceChanged)
		}
		if err := s.syncRuntimeAssignment(ctx, tx, current, next); err != nil {
			return err
		}
		same, err := sameRecord(next, current)
		if err != nil {
			return err
		}
		if same {
			*sandbox = *current
			return nil
		}
		if generational {
			next.Generation++
		}
		object, err := record(next)
		if err != nil {
			return err
		}
		identityName, identityUID := identityColumns(next)
		if err := tx.QueryRowContext(ctx, `UPDATE sandbox_record SET object = $2,
				acting_identity_name = NULLIF($3, ''), acting_identity_uid = NULLIF($4, '')::uuid,
				resource_version = GREATEST(nextval('sandbox_record_version'), resource_version + 1)
			WHERE uid = $1 RETURNING resource_version::text`, next.UID, object, identityName, identityUID).Scan(&next.ResourceVersion); err != nil {
			return err
		}
		*sandbox = *next
		return postgres.Notify(ctx, tx, Channel, key(next.Namespace, next.Name))
	})
}

// lockRead reads sandbox's record for update, with the transaction's time. It fails with ErrChanged unless the record
// is the incarnation and resource version sandbox was read at.
func lockRead(ctx context.Context, tx *sql.Tx, sandbox *sandboxapi.Sandbox) (*sandboxapi.Sandbox, time.Time, error) {
	name := client.ObjectKeyFromObject(sandbox)
	var object []byte
	var version, identityName, identityUID string
	var templateUID sql.NullString
	var now time.Time
	err := tx.QueryRowContext(ctx, `SELECT object, resource_version::text, template_uid::text, now(),
		COALESCE(acting_identity_name, ''), COALESCE(acting_identity_uid::text, '') FROM sandbox_record
		WHERE namespace = $1 AND name = $2 FOR UPDATE`, name.Namespace, name.Name).
		Scan(&object, &version, &templateUID, &now, &identityName, &identityUID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, now, apierrors.NewNotFound(sandboxResource, name.Name)
	}
	if err != nil {
		return nil, now, err
	}
	current, err := decode(object, version, templateUID.String, identityName, identityUID)
	if err != nil {
		return nil, now, err
	}
	if current.UID != sandbox.UID || current.ResourceVersion != sandbox.ResourceVersion {
		return nil, now, fmt.Errorf("Sandbox %s read as UID %s at version %s is recorded as UID %s at version %s: %w",
			name, sandbox.UID, sandbox.ResourceVersion, current.UID, current.ResourceVersion, ErrChanged)
	}
	return current, now, nil
}

func sameRecord(a, b *sandboxapi.Sandbox) (bool, error) {
	_, aUID := identityColumns(a)
	_, bUID := identityColumns(b)
	if aUID != bUID {
		return false, nil
	}
	first, err := record(a)
	if err != nil {
		return false, err
	}
	second, err := record(b)
	return bytes.Equal(first, second), err
}

func validateIdentityPin(sandbox *sandboxapi.Sandbox) error {
	ref := sandbox.Spec.Identity
	if ref == nil {
		return nil
	}
	uid, err := uuid.Parse(ref.UID)
	if ref.Name == "" || err != nil || uid == uuid.Nil || uid.String() != ref.UID {
		return errors.New("acting Identity requires a name and canonical nonzero UUID")
	}
	return nil
}

func identityColumns(sandbox *sandboxapi.Sandbox) (name, uid string) {
	if ref := sandbox.Spec.Identity; ref != nil && ref.UID != "" {
		return ref.Name, ref.UID
	}
	return "", ""
}
