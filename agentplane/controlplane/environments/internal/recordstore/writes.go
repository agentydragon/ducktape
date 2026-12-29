package recordstore

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// An Environment's record goes through Create, any number of WriteSpec and WriteStatus calls, RequestDeletion and, once its
// teardown ended, Remove. Every write but Create takes the Environment as its caller read it, and applies only while the
// record is still that incarnation at that revision. A write that changes the row takes the next
// revision and notifies Channel in its transaction. Callers validate the content. The store requires an exact acting
// Identity on create and spec writes.

var (
	// ErrNameTaken: an Environment of that name is recorded, a deleting one included.
	ErrNameTaken = errors.New("an Environment of that name is recorded")
	// ErrChanged: another incarnation holds the name, or a later write changed the record since the caller read it.
	ErrChanged = errors.New("the recorded Environment changed since it was read")
	// ErrTemplateReferenceChanged: a write tried to change the template a recorded Environment is pinned to.
	ErrTemplateReferenceChanged = errors.New("the recorded Environment template reference is immutable")
	// ErrBackendChanged: a write tried to change the backend choice an Environment was created with.
	ErrBackendChanged = errors.New("the recorded Environment's backend choice is immutable")
	// ErrRuntimeAssignmentChanged: a write would overwrite a newer or conflicting assignment generation.
	ErrRuntimeAssignmentChanged = errors.New("the recorded Runtime assignment changed since it was read")
	// ErrNotDeleting: nobody requested the Environment's deletion, so its record stays.
	ErrNotDeleting = errors.New("the Environment's deletion was not requested")
)

// Create records a new Environment with environment's name, labels, annotations and spec, under a new UID, with generation 1,
// the creation time and no status, and sets environment to the record. It resolves the template name once in the insert
// transaction; a name with no current template stays unresolved.
func (s *Store) Create(ctx context.Context, environment *environmentapi.Environment) error {
	return s.create(ctx, environment, false, nil)
}

func (s *Store) create(ctx context.Context, environment *environmentapi.Environment, independent bool, receipt *sqlcdb.ProjectCreateReceiptParams) error {
	if err := validateIdentityPin(environment); err != nil {
		return err
	}
	return s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		now, err := q.Now(ctx)
		if err != nil {
			return err
		}
		created := &environmentapi.Environment{
			Namespace: environment.Namespace, Name: environment.Name, UID: types.UID(uuid.NewString()), Generation: 1,
			CreationTimestamp: metav1.NewTime(now).Rfc3339Copy(),
			Preset:            environment.Preset, Labels: environment.Labels, Annotations: environment.Annotations,
			Spec: *environment.Spec.DeepCopy(),
		}
		var templateUID string
		var backendProto []byte
		if backend := created.Spec.Backend; backend != nil {
			if backendProto, err = proto.Marshal(backend.Message()); err != nil {
				return err
			}
		}
		identityName, identityUID := identityColumns(created)
		insertEnvironmentRow, err := q.InsertSandbox(ctx, sqlcdb.InsertSandboxParams{
			UID:          string(created.UID),
			Namespace:    created.Namespace,
			Name:         created.Name,
			TemplateName: created.Spec.Template,
			IdentityName: identityName,
			IdentityUID:  identityUID,
			BackendProto: backendProto,
		})
		created.Revision, templateUID = insertEnvironmentRow.ResourceVersion, insertEnvironmentRow.TemplateUID
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("create Environment %s/%s: %w", created.Namespace, created.Name, ErrNameTaken)
		}
		if err != nil {
			return err
		}
		created.Spec.TemplateUID = templateUID
		if err := attachVolumes(ctx, q, created, independent); err != nil {
			return err
		}
		if err := projectCurrent(ctx, q, created); err != nil {
			return err
		}
		if receipt != nil {
			receipt.EnvironmentUID = string(created.UID)
			if err := q.ProjectCreateReceipt(ctx, *receipt); err != nil {
				return err
			}
		}
		*environment = *created
		return postgres.Notify(ctx, tx, Channel, key(created.Namespace, created.Name))
	})
}

// WriteSpec writes environment's spec over its record; a changed spec takes the next generation.
func (s *Store) WriteSpec(ctx context.Context, environment *environmentapi.Environment) error {
	return s.writeSpec(ctx, environment, nil)
}

func (s *Store) writeSpec(ctx context.Context, environment *environmentapi.Environment, debit func(context.Context, *sql.Tx) error) error {
	if err := validateIdentityPin(environment); err != nil {
		return err
	}
	spec := environment.Spec.DeepCopy()
	return s.write(ctx, environment, true, debit, func(next *environmentapi.Environment, _ time.Time) { next.Spec = *spec })
}

// WriteStatus writes environment's status over its record.
func (s *Store) WriteStatus(ctx context.Context, environment *environmentapi.Environment) error {
	status := environment.Status.DeepCopy()
	return s.write(ctx, environment, false, nil, func(next *environmentapi.Environment, _ time.Time) { next.Status = *status })
}

// RequestDeletion marks the Environment deleted at the database's time, with the next generation. Its record stays until
// Remove. An Environment already marked stays as it is.
func (s *Store) RequestDeletion(ctx context.Context, environment *environmentapi.Environment) error {
	return s.write(ctx, environment, true, nil, func(next *environmentapi.Environment, now time.Time) {
		if next.DeletionTimestamp == nil {
			deleted := metav1.NewTime(now).Rfc3339Copy()
			next.DeletionTimestamp = &deleted
		}
	})
}

// Remove deletes the record of an Environment whose deletion was requested, once its teardown ended.
func (s *Store) Remove(ctx context.Context, environment *environmentapi.Environment) error {
	return s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		current, _, err := s.lockRead(ctx, q, environment)
		if err != nil {
			return err
		}
		if current.DeletionTimestamp == nil {
			return fmt.Errorf("remove Environment %s/%s: %w", current.Namespace, current.Name, ErrNotDeleting)
		}
		if err := q.DeleteSandbox(ctx, string(current.UID)); err != nil {
			return err
		}
		return postgres.Notify(ctx, tx, Channel, key(current.Namespace, current.Name))
	})
}

// write stores what change makes of environment's record, unless that is the same record, and sets environment to the result.
// It preserves the exact persisted template name and UID pair. With generational, a changed record takes the next
// generation, as a spec change or deletion does.
func (s *Store) write(
	ctx context.Context, environment *environmentapi.Environment, generational bool, debit func(context.Context, *sql.Tx) error, change func(next *environmentapi.Environment, now time.Time),
) error {
	return s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		// Lock the caller before the Environment, matching rolling-upgrade writers.
		// A failed version check rolls the debit back before policy is retried.
		if debit != nil {
			if err := debit(ctx, tx); err != nil {
				return err
			}
		}
		current, now, err := s.lockRead(ctx, q, environment)
		if err != nil {
			return err
		}
		next := current.DeepCopy()
		change(next, now)
		// Close Runtime admission in the same transaction as a stop or deletion.
		if a := next.Status.RuntimeAssignment; a != nil && a.IncarnationUID != "" && a.Admission != environmentapi.RuntimeDraining && (next.DeletionTimestamp != nil || !next.Spec.Running) {
			a.Admission = environmentapi.RuntimeDraining
			a.Generation++
		}
		if next.Spec.ScopeRuntimeState != current.Spec.ScopeRuntimeState || next.Spec.HarnessStoreUID != current.Spec.HarnessStoreUID || next.Spec.WorkspaceVolumeUID != current.Spec.WorkspaceVolumeUID {
			return ErrVolumeConflict
		}
		if next.Spec.Template != current.Spec.Template || next.Spec.TemplateUID != current.Spec.TemplateUID {
			return fmt.Errorf("write Environment %s changes its template reference: %w",
				current.Key(), ErrTemplateReferenceChanged)
		}
		if !equality.Semantic.DeepEqual(next.Spec.Backend, current.Spec.Backend) {
			return fmt.Errorf("write Environment %s: %w", current.Key(), ErrBackendChanged)
		}
		if err := s.syncRuntimeAssignment(ctx, q, current, next); err != nil {
			return err
		}
		same, err := sameRecord(next, current)
		if err != nil {
			return err
		}
		if same {
			*environment = *current
			return nil
		}
		if generational {
			next.Generation++
		}
		identityName, identityUID := identityColumns(next)
		next.Revision, err = q.UpdateSandbox(ctx, identityName, identityUID, string(next.UID))
		if err != nil {
			return err
		}
		if err := ReplaceFields(ctx, tx, next); err != nil {
			return err
		}
		*environment = *next
		return postgres.Notify(ctx, tx, Channel, key(next.Namespace, next.Name))
	})
}

// lockRead reads environment's record for update, with the transaction's time. It fails with ErrChanged unless the record
// is the incarnation and resource version environment was read at.
func (s *Store) lockRead(ctx context.Context, q *sqlcdb.Queries, environment *environmentapi.Environment) (*environmentapi.Environment, time.Time, error) {
	name := environment.Key()
	now, err := q.LockSandbox(ctx, name.Namespace, name.Name)

	if errors.Is(err, sql.ErrNoRows) {
		return nil, now, ErrNotFound
	}
	if err != nil {
		return nil, now, err
	}
	current, err := readEnvironment(ctx, q, name)
	if err != nil {
		return nil, now, err
	}
	if current.UID != environment.UID || current.Revision != environment.Revision {
		return nil, now, fmt.Errorf("Environment %s read as UID %s at version %s is recorded as UID %s at version %s: %w",
			name, environment.UID, environment.Revision, current.UID, current.Revision, ErrChanged)
	}
	var columns runtimeAssignmentColumns
	if err := scanExistingRuntimeAssignment(ctx, q, string(current.UID), &columns); err != nil {
		return nil, now, err
	}
	current.Status.RuntimeAssignment, err = columns.value()
	if err != nil {
		return nil, now, err
	}
	return current, now, nil
}

func sameRecord(a, b *environmentapi.Environment) (bool, error) {
	_, aUID := identityColumns(a)
	_, bUID := identityColumns(b)
	if aUID != bUID {
		return false, nil
	}
	// An assignment-only change must advance the revision and notify watchers.
	if equal, err := runtimeAssignmentsEqual(a.Status.RuntimeAssignment, b.Status.RuntimeAssignment); err != nil || !equal {
		return false, err
	}
	first, err := record(a)
	if err != nil {
		return false, err
	}
	second, err := record(b)
	return bytes.Equal(first, second), err
}

func validateIdentityPin(environment *environmentapi.Environment) error {
	ref := environment.Spec.Identity
	if ref == nil {
		return nil
	}
	uid, err := uuid.Parse(ref.UID)
	if ref.Name == "" || err != nil || uid == uuid.Nil || uid.String() != ref.UID {
		return errors.New("acting Identity requires a name and canonical nonzero UUID")
	}
	return nil
}

func identityColumns(environment *environmentapi.Environment) (name, uid string) {
	if ref := environment.Spec.Identity; ref != nil && ref.UID != "" {
		return ref.Name, ref.UID
	}
	return "", ""
}
