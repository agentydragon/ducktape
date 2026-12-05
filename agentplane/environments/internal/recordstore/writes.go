package recordstore

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/google/uuid"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apivalidation "k8s.io/apimachinery/pkg/api/validation"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

// Create, Update, UpdateStatus and Delete write rows the way the API server writes a custom resource with a status
// subresource: they take and return the same objects, check the same preconditions, validate against the Sandbox CRD
// and fail with the same Kubernetes errors, so code written against the API server writes Sandbox rows unchanged. Each
// write and its notice commit in one transaction.
//
// Deviation: a create takes its UID from an anchor, an object the API server creates under the same name, instead of
// assigning one.

var (
	sandboxResource = sandboxapi.GroupVersion.WithResource("sandboxes").GroupResource()
	sandboxKind     = sandboxapi.GroupVersion.WithKind(sandboxapi.SandboxKind).GroupKind()
	metadataPath    = field.NewPath("metadata")
)

// optimisticLockMessage is the API server's text for a write against an older resource version.
const optimisticLockMessage = "the object has been modified; please apply your changes to the latest version and try again"

// Create records a new Sandbox with generation 1, the creation time and no status, and sets sandbox to the record. It
// holds the name while it checks the name is free, validates the Sandbox, calls anchor for its UID and inserts the row,
// so Unrecorded never runs while a create of that name is under way.
func (s *Store) Create(ctx context.Context, sandbox *sandboxapi.Sandbox, anchor func(context.Context) (types.UID, error)) error {
	if sandbox.ResourceVersion != "" {
		return apierrors.NewBadRequest("resourceVersion should not be set on objects to be created")
	}
	return postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		name := types.NamespacedName{Namespace: sandbox.Namespace, Name: sandbox.Name}
		recorded, now, err := holdName(ctx, tx, name)
		if err != nil {
			return err
		}
		if recorded {
			return apierrors.NewAlreadyExists(sandboxResource, sandbox.Name)
		}
		created := sandbox.DeepCopy()
		created.UID = ""
		created.Generation = 1
		created.CreationTimestamp = metav1.NewTime(now).Rfc3339Copy()
		created.DeletionTimestamp = nil
		created.DeletionGracePeriodSeconds = nil
		created.Status = sandboxapi.SandboxStatus{}
		created.ManagedFields = nil
		errs := apivalidation.ValidateObjectMetaAccessor(created, true, apivalidation.NameIsDNSSubdomain, metadataPath)
		if err := s.validate(ctx, errs, created, nil); err != nil {
			return err
		}
		if created.UID, err = anchor(ctx); err != nil {
			return err
		}
		if _, err := uuid.Parse(string(created.UID)); err != nil {
			return fmt.Errorf("anchor of Sandbox %s has UID %q: %w", name, created.UID, err)
		}
		object, err := record(created)
		if err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `INSERT INTO sandbox_record (uid, namespace, name, object, resource_version)
			VALUES ($1, $2, $3, $4, nextval('sandbox_record_version'))
			ON CONFLICT DO NOTHING RETURNING resource_version::text`,
			created.UID, created.Namespace, created.Name, object).Scan(&created.ResourceVersion)
		if errors.Is(err, sql.ErrNoRows) {
			// The mirror writes rows without holding their names.
			return apierrors.NewAlreadyExists(sandboxResource, created.Name)
		}
		if err != nil {
			return err
		}
		*sandbox = *created
		return postgres.Notify(ctx, tx, Channel, key(created.Namespace, created.Name))
	})
}

// Unrecorded calls then if no Sandbox of that name is recorded, holding the name meanwhile so no create records one.
func (s *Store) Unrecorded(ctx context.Context, name types.NamespacedName, then func(context.Context) error) error {
	return postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		recorded, _, err := holdName(ctx, tx, name)
		if err != nil || recorded {
			return err
		}
		return then(ctx)
	})
}

// Update writes the Sandbox's metadata and spec over its record of the same resource version, keeps its status,
// and sets sandbox to the result. A spec change increments the generation. Removing the last finalizer of a
// Sandbox being deleted removes its row.
func (s *Store) Update(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	return s.update(ctx, sandbox, func(current *sandboxapi.Sandbox) *sandboxapi.Sandbox {
		updated := sandbox.DeepCopy()
		updated.Status = current.Status
		updated.ManagedFields = nil
		// As the API server, an update leaves the fields it owns as they are; a different UID is refused earlier.
		updated.UID = current.UID
		updated.Generation = current.Generation
		updated.CreationTimestamp = current.CreationTimestamp
		if current.DeletionTimestamp != nil {
			updated.DeletionTimestamp = current.DeletionTimestamp
		}
		if current.DeletionGracePeriodSeconds != nil && updated.DeletionGracePeriodSeconds == nil {
			updated.DeletionGracePeriodSeconds = current.DeletionGracePeriodSeconds
		}
		if !equality.Semantic.DeepEqual(updated.Spec, current.Spec) {
			updated.Generation++
		}
		return updated
	})
}

// UpdateStatus writes the Sandbox's status over its record of the same resource version, keeps everything else, and
// sets sandbox to the result.
func (s *Store) UpdateStatus(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	return s.update(ctx, sandbox, func(current *sandboxapi.Sandbox) *sandboxapi.Sandbox {
		updated := current.DeepCopy()
		updated.Status = *sandbox.Status.DeepCopy()
		return updated
	})
}

// Delete removes the named Sandbox's row, or, while it has finalizers, marks it deleted: it sets the deletion time,
// a zero grace period and the next generation. A Sandbox already marked stays as it is.
func (s *Store) Delete(ctx context.Context, name types.NamespacedName, preconditions metav1.Preconditions) error {
	return postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		current, now, err := lockRecord(ctx, tx, name)
		if err != nil {
			return err
		}
		if preconditions.UID != nil && *preconditions.UID != current.UID {
			return apierrors.NewConflict(sandboxResource, name.Name, fmt.Errorf(
				"Precondition failed: UID in precondition: %v, UID in object meta: %v", *preconditions.UID, current.UID))
		}
		if preconditions.ResourceVersion != nil && *preconditions.ResourceVersion != current.ResourceVersion {
			return apierrors.NewConflict(sandboxResource, name.Name, fmt.Errorf(
				"Precondition failed: ResourceVersion in precondition: %v, ResourceVersion in object meta: %v",
				*preconditions.ResourceVersion, current.ResourceVersion))
		}
		if len(current.Finalizers) == 0 {
			return removeRecord(ctx, tx, current)
		}
		if current.DeletionTimestamp != nil {
			return nil
		}
		marked := current.DeepCopy()
		deleted := metav1.NewTime(now).Rfc3339Copy()
		var noGracePeriod int64
		marked.DeletionTimestamp = &deleted
		marked.DeletionGracePeriodSeconds = &noGracePeriod
		marked.Generation++
		return writeRecord(ctx, tx, marked)
	})
}

// update locks the record sandbox names, checks sandbox's UID and resource version against it, and writes what next
// makes of it. A write that changes nothing keeps the record and its version.
func (s *Store) update(ctx context.Context, sandbox *sandboxapi.Sandbox, next func(current *sandboxapi.Sandbox) *sandboxapi.Sandbox) error {
	return postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		current, _, err := lockRecord(ctx, tx, types.NamespacedName{Namespace: sandbox.Namespace, Name: sandbox.Name})
		if err != nil {
			return err
		}
		if sandbox.ResourceVersion == "" {
			return apierrors.NewInvalid(sandboxKind, sandbox.Name, field.ErrorList{
				field.Invalid(metadataPath.Child("resourceVersion"), sandbox.ResourceVersion, "must be specified for an update"),
			})
		}
		if sandbox.UID != "" && sandbox.UID != current.UID {
			return apierrors.NewConflict(sandboxResource, sandbox.Name, fmt.Errorf(
				"Precondition failed: UID in precondition: %v, UID in object meta: %v", sandbox.UID, current.UID))
		}
		if sandbox.ResourceVersion != current.ResourceVersion {
			return apierrors.NewConflict(sandboxResource, sandbox.Name, errors.New(optimisticLockMessage))
		}
		updated := next(current)
		updated.ResourceVersion = current.ResourceVersion
		errs := apivalidation.ValidateObjectMetaAccessor(updated, true, apivalidation.NameIsDNSSubdomain, metadataPath)
		errs = append(errs, apivalidation.ValidateObjectMetaAccessorUpdate(updated, current, metadataPath)...)
		if err := s.validate(ctx, errs, updated, current); err != nil {
			return err
		}
		unchanged, err := sameRecord(updated, current)
		if err != nil {
			return err
		}
		switch {
		case unchanged:
			*sandbox = *current
			return nil
		case updated.DeletionTimestamp != nil && len(updated.Finalizers) == 0:
			err = removeRecord(ctx, tx, updated)
		default:
			err = writeRecord(ctx, tx, updated)
		}
		if err != nil {
			return err
		}
		*sandbox = *updated
		return nil
	})
}

// validate checks sandbox, created or else updated from old, against the Sandbox CRD's schema and rules, and fails
// with those errors and metadataErrs.
func (s *Store) validate(ctx context.Context, metadataErrs field.ErrorList, sandbox, old *sandboxapi.Sandbox) error {
	var schemaErrs field.ErrorList
	var err error
	// A nil *Sandbox would reach the validator as an old object.
	if old == nil {
		schemaErrs, err = s.sandboxes.Validate(ctx, sandbox, nil)
	} else {
		schemaErrs, err = s.sandboxes.Validate(ctx, sandbox, old)
	}
	if err != nil {
		return err
	}
	if errs := append(metadataErrs, schemaErrs...); len(errs) > 0 {
		return apierrors.NewInvalid(sandboxKind, sandbox.Name, errs)
	}
	return nil
}

// holdName takes the transaction's lock on the name and reports whether a Sandbox of that name is recorded, with the
// transaction's time.
func holdName(ctx context.Context, tx *sql.Tx, name types.NamespacedName) (bool, time.Time, error) {
	var recorded bool
	var now time.Time
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		"sandbox_record "+key(name.Namespace, name.Name)); err != nil {
		return false, now, err
	}
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM sandbox_record WHERE namespace = $1 AND name = $2), now()`,
		name.Namespace, name.Name).Scan(&recorded, &now)
	return recorded, now, err
}

// lockRecord reads the named record for update, with the transaction's time.
func lockRecord(ctx context.Context, tx *sql.Tx, name types.NamespacedName) (*sandboxapi.Sandbox, time.Time, error) {
	var object []byte
	var version string
	var now time.Time
	err := tx.QueryRowContext(ctx, `SELECT object, resource_version::text, now() FROM sandbox_record
		WHERE namespace = $1 AND name = $2 FOR UPDATE`, name.Namespace, name.Name).Scan(&object, &version, &now)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, now, apierrors.NewNotFound(sandboxResource, name.Name)
	}
	if err != nil {
		return nil, now, err
	}
	current, err := decode(object, version)
	return current, now, err
}

// writeRecord stores sandbox over its row under a newer resource version, which it sets on sandbox.
func writeRecord(ctx context.Context, tx *sql.Tx, sandbox *sandboxapi.Sandbox) error {
	object, err := record(sandbox)
	if err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, `UPDATE sandbox_record SET object = $2,
			resource_version = GREATEST(nextval('sandbox_record_version'), resource_version + 1), mirrored_at = now()
		WHERE uid = $1 RETURNING resource_version::text`, sandbox.UID, object).Scan(&sandbox.ResourceVersion); err != nil {
		return err
	}
	return postgres.Notify(ctx, tx, Channel, key(sandbox.Namespace, sandbox.Name))
}

func removeRecord(ctx context.Context, tx *sql.Tx, sandbox *sandboxapi.Sandbox) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM sandbox_record WHERE uid = $1`, sandbox.UID); err != nil {
		return err
	}
	return postgres.Notify(ctx, tx, Channel, key(sandbox.Namespace, sandbox.Name))
}

func sameRecord(a, b *sandboxapi.Sandbox) (bool, error) {
	first, err := record(a)
	if err != nil {
		return false, err
	}
	second, err := record(b)
	return bytes.Equal(first, second), err
}
