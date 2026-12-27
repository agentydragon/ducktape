package identitystore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
)

// RegistrationsChannel wakes the provisioner and the exact owner's readers on each change.
const RegistrationsChannel = "workload_registration_changes"

// WorkloadRegistration performs an uncached read. A SQL error is never indistinguishable from
// registration.ErrNotFound.
func (s *Store) WorkloadRegistration(ctx context.Context, namespace, name string) (registration.Registration, error) {
	return decodeRegistration(sqlcdb.New(s.db).ReadRegistration(ctx, namespace, name))
}

func (s *Store) WorkloadRegistrationByUID(ctx context.Context, uid uuid.UUID) (registration.Registration, error) {
	return decodeRegistration(sqlcdb.New(s.db).RegistrationByUID(ctx, uid))
}

func (s *Store) WorkloadRegistrationByEnvironment(ctx context.Context, namespace, uid string) (registration.Registration, error) {
	return decodeRegistration(sqlcdb.New(s.db).RegistrationByEnvironment(ctx, namespace, &uid))
}

// WorkloadRegistrationByIssuedURI follows the immutable issuance record. Rotation
// leaves the old URI reserved; the resolver must still check the current credential ID.
func (s *Store) WorkloadRegistrationByIssuedURI(ctx context.Context, uri string) (registration.Registration, error) {
	return decodeRegistration(sqlcdb.New(s.db).RegistrationByIssuedURI(ctx, uri))
}

func decodeRegistration(row sqlcdb.WorkloadRegistration, err error) (registration.Registration, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return registration.Registration{}, registration.ErrNotFound
	}
	if err != nil {
		return registration.Registration{}, err
	}
	return recordOf(row)
}

// rememberRegistrationURI refuses a URI any registration was ever issued before.
func rememberRegistrationURI(ctx context.Context, tx *sql.Tx, record registration.Registration) error {
	uri, err := record.URI()
	if err != nil {
		return err
	}
	result, err := sqlcdb.New(tx).InsertIssue(ctx, uri, record.UID)
	if err != nil {
		return err
	}
	if result == 0 {
		return registration.ErrExists
	}
	return nil
}

// CreateWorkloadRegistration creates an unissued registration with a newly allocated UID, and
// returns it as stored. Owner and subject authorization belongs to the authenticated writer API,
// before using this store.
func (s *Store) CreateWorkloadRegistration(ctx context.Context, record registration.Registration) (registration.Registration, error) {
	if record.Status != (registration.Status{}) {
		return registration.Registration{}, errors.New("new workload registration must be unissued")
	}
	record.UID, record.Revision, record.Generation = uuid.New(), 1, 1
	columns, err := columnsOf(record)
	if err != nil {
		return registration.Registration{}, err
	}
	err = s.withRegistrationWriter(ctx, func(tx *sql.Tx) error {
		if err := requireRegistrationSubject(ctx, tx, record.Subject); err != nil {
			return err
		}
		result, err := sqlcdb.New(tx).InsertRegistration(ctx, columns.insert(record))
		if err != nil {
			return err
		}
		if result == 0 {
			return registration.ErrExists
		}
		return notifyRegistration(ctx, tx, record)
	})
	if err != nil {
		return registration.Registration{}, err
	}
	return record, nil
}

// UpdateWorkloadRegistration writes record's subject and binding. Once an accepted binding is left,
// it clears the acceptance and credential ID atomically, so returning to the old binding cannot
// revive its leaf.
func (s *Store) UpdateWorkloadRegistration(ctx context.Context, record registration.Registration) error {
	return s.changeRegistration(ctx, record, func(tx *sql.Tx, current *registration.Registration) error {
		bound := registration.IncarnationOf(record.Binding)
		rebound := registration.IncarnationOf(current.Binding) != bound
		if current.Subject != record.Subject && (!rebound || record.Binding == nil) {
			return errors.New("subject changes only with a new binding")
		}
		if from, to := registration.CallerPod(current.Binding), registration.CallerPod(record.Binding); from != nil && to != nil && *from != *to && !rebound {
			return errors.New("pod changes only with a new binding")
		}
		if current.Subject == record.Subject && registration.SameBinding(current.Binding, record.Binding) {
			return nil
		}
		if err := requireRegistrationSubject(ctx, tx, record.Subject); err != nil {
			return err
		}
		current.Subject, current.Binding = record.Subject, record.Binding
		current.Generation++
		if accepted := current.Status.Accepted; accepted != nil && accepted != bound {
			// The old Secret name remains a provisioning hint: it stops a rotated ownerless
			// Action box from reusing the stable Secret name used only for a first issuance.
			current.Status = registration.Status{SecretName: current.Status.SecretName}
		}
		return nil
	})
}

// ReportWorkloadRegistration writes only issuer status, fenced to the exact record revision it read.
func (s *Store) ReportWorkloadRegistration(ctx context.Context, record registration.Registration, status registration.Status) error {
	return s.changeRegistration(ctx, record, func(_ *sql.Tx, current *registration.Registration) error {
		if status.ObservedGeneration != current.Generation ||
			(status.Accepted != nil && status.Accepted != registration.IncarnationOf(current.Binding)) {
			return registration.ErrChanged
		}
		current.Status = status
		return nil
	})
}

func (s *Store) withRegistrationWriter(ctx context.Context, fn func(*sql.Tx) error) error {
	return postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		// Match Delete's lock order, so resolving a subject and registering it is atomic
		// with respect to the registration-guarded Identity delete.
		if err := sqlcdb.New(tx).LockIdentityRevision(ctx); err != nil {
			return err
		}
		return fn(tx)
	})
}

// changeRegistration applies change to the registration expected names, if it is still that
// revision. Neither change touches the holder.
func (s *Store) changeRegistration(ctx context.Context, expected registration.Registration, change func(*sql.Tx, *registration.Registration) error) error {
	return s.withRegistrationWriter(ctx, func(tx *sql.Tx) error {
		current, err := decodeRegistration(sqlcdb.New(tx).RegistrationByUID(ctx, expected.UID))
		if err != nil {
			return err
		}
		if current.Revision != expected.Revision {
			return registration.ErrChanged
		}
		old := current
		if err := change(tx, &current); err != nil {
			return err
		}
		if reflect.DeepEqual(old, current) {
			return nil
		}
		columns, err := columnsOf(current)
		if err != nil {
			return err
		}
		result, err := sqlcdb.New(tx).UpdateRegistration(ctx, columns.update(current.UID, current.Revision))
		if err := checkRegistrationWrite(result, err); err != nil {
			return err
		}
		if id := current.Status.CredentialID; id != "" && id != old.Status.CredentialID {
			if err := rememberRegistrationURI(ctx, tx, current); err != nil {
				return err
			}
		}
		return notifyRegistration(ctx, tx, current)
	})
}

func (s *Store) RevokeWorkloadRegistration(ctx context.Context, record registration.Registration) error {
	return s.withRegistrationWriter(ctx, func(tx *sql.Tx) error {
		result, err := sqlcdb.New(tx).RevokeRegistration(ctx, record.UID, record.Revision)
		if err := checkRegistrationWrite(result, err); err != nil {
			return err
		}
		return notifyRegistration(ctx, tx, record)
	})
}

func notifyRegistration(ctx context.Context, tx *sql.Tx, record registration.Registration) error {
	// Keep waking name-keyed readers through a mixed-version rollout.
	if err := postgres.Notify(ctx, tx, RegistrationsChannel, record.Namespace+"/"+record.Name); err != nil {
		return err
	}
	if env, ok := record.Holder.(registration.Environment); ok {
		return postgres.Notify(ctx, tx, RegistrationsChannel, "environment:"+string(env.UID))
	}
	return nil
}

// SubscribeRegistrations wakes after a registration row changed in any replica, or the LISTEN
// connection was re-established.
func (s *Store) SubscribeRegistrations() (<-chan struct{}, func(), error) {
	if s.changes == nil {
		return nil, nil, errors.New("registration store is not listening")
	}
	return s.changes.Subscribe(RegistrationsChannel)
}

// SubscribeRegistration follows the Environment across registration replacement.
// Legacy writers send only the name key or an empty notification.
func (s *Store) SubscribeRegistration(environmentUID, namespace, name string) (<-chan struct{}, func(), error) {
	if s.changes == nil {
		return nil, nil, errors.New("registration store is not listening")
	}
	return s.changes.SubscribeKey(RegistrationsChannel, "environment:"+environmentUID, namespace+"/"+name, "")
}

func checkRegistrationWrite(result int64, err error) error {
	if err != nil {
		return err
	}
	if result != 1 {
		return registration.ErrChanged
	}
	return err
}

func requireRegistrationSubject(ctx context.Context, tx *sql.Tx, subject registration.Identity) error {
	if subject.Name == "" || subject.UID == "" {
		return errors.New("registration must pin an Identity")
	}
	uid, err := canonicaluuid.ParseCanonical(string(subject.UID))
	if err != nil {
		return errors.New("invalid workload registration subject UID")
	}
	row, err := sqlcdb.New(tx).LockIdentityByUID(ctx, uid)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if row.Name != subject.Name {
		return ErrChanged
	}
	return nil
}

// WorkloadRegistrationReferencesError preserves the deletion guard and its structured response.
type WorkloadRegistrationReferencesError struct{ Names []string }

func (e *WorkloadRegistrationReferencesError) Error() string {
	return fmt.Sprintf("Identity is named by workload registrations %v", e.Names)
}

func refuseRegistrationReferences(ctx context.Context, tx *sql.Tx, uid uuid.UUID) error {
	names, err := sqlcdb.New(tx).RegistrationNames(ctx, &uid)
	if err != nil {
		return err
	}
	if len(names) != 0 {
		return &WorkloadRegistrationReferencesError{Names: names}
	}
	return nil
}

// WorkloadRegistrationInventory is an uncached view for issuance and cleanup in one namespace.
func (s *Store) WorkloadRegistrationInventory(ctx context.Context, namespace string) ([]registration.Registration, error) {
	rows, err := sqlcdb.New(s.db).Registrations(ctx, namespace)
	if err != nil {
		return nil, err
	}
	result := make([]registration.Registration, 0, len(rows))
	for _, saved := range rows {
		record, err := recordOf(saved)
		if err != nil {
			return nil, err
		}
		result = append(result, record)
	}
	return result, nil
}
