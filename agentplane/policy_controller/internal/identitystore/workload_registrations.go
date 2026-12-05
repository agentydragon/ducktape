package identitystore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
	"k8s.io/apimachinery/pkg/api/equality"
)

// RegistrationsChannel is notified when a registration row changes, so the provisioner issues
// without waiting for its sweep.
const RegistrationsChannel = "workload_registration_changes"

var (
	ErrRegistrationNotFound = errors.New("workload registration not found")
	ErrRegistrationChanged  = errors.New("workload registration changed")
	ErrRegistrationExists   = errors.New("workload registration already exists")
	ErrRegistrationFenced   = errors.New("workload registration authority is fenced")
)

type RegistrationAuthority struct {
	Phase          string
	Epoch          int64
	SourceRevision string
}

// RegistrationVersion fences both a record incarnation and all its spec/status writes.
type RegistrationVersion struct {
	UID      uuid.UUID
	Revision int64
}

type Registration struct {
	Version RegistrationVersion
	Record  *workloadapi.WorkloadCredential
}

// WorkloadRegistration performs an uncached read. A paused authority or a SQL error is never
// indistinguishable from NotFound. Serving code must not fall back to Kubernetes on these errors.
func (s *Store) WorkloadRegistration(ctx context.Context, namespace, name string) (Registration, error) {
	return s.WorkloadRegistrationAt(ctx, 0, namespace, name)
}

func (s *Store) WorkloadRegistrationAt(ctx context.Context, epoch int64, namespace, name string) (Registration, error) {
	var row Registration
	err := postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		if _, err := registrationAuthority(ctx, tx, "FOR SHARE", "postgres", epoch); err != nil {
			return err
		}
		var err error
		row, err = readRegistration(ctx, tx, namespace, name)
		return err
	})
	return row, err
}

func (s *Store) RegistrationAuthority(ctx context.Context) (RegistrationAuthority, error) {
	var state RegistrationAuthority
	err := s.db.QueryRowContext(ctx, `SELECT phase, epoch, source_revision FROM workload_registration_authority`).Scan(
		&state.Phase, &state.Epoch, &state.SourceRevision,
	)
	return state, err
}

func registrationAuthority(ctx context.Context, tx *sql.Tx, lock, phase string, epoch int64) (RegistrationAuthority, error) {
	var state RegistrationAuthority
	err := tx.QueryRowContext(ctx, `SELECT phase, epoch, source_revision FROM workload_registration_authority `+lock).Scan(
		&state.Phase, &state.Epoch, &state.SourceRevision,
	)
	if err != nil {
		return state, err
	}
	if state.Phase != phase || (epoch != 0 && state.Epoch != epoch) {
		return state, ErrRegistrationFenced
	}
	return state, nil
}

func readRegistration(ctx context.Context, tx *sql.Tx, namespace, name string) (Registration, error) {
	return scanRegistration(tx.QueryRowContext(ctx, `SELECT uid, revision, object FROM workload_registration
		WHERE namespace=$1 AND name=$2 AND NOT revoked`, namespace, name))
}

func scanRegistration(scanner scanner) (Registration, error) {
	var result Registration
	var object []byte
	err := scanner.Scan(&result.Version.UID, &result.Version.Revision, &object)
	if errors.Is(err, sql.ErrNoRows) {
		return result, ErrRegistrationNotFound
	}
	if err != nil {
		return result, err
	}
	result.Record = new(workloadapi.WorkloadCredential)
	return result, json.Unmarshal(object, result.Record)
}

func encodeRegistration(record *workloadapi.WorkloadCredential) (uuid.UUID, []byte, error) {
	if record == nil || record.Namespace == "" || record.Name == "" || len(record.Name) > 200 || record.Generation < 1 {
		return uuid.Nil, nil, errors.New("invalid workload registration metadata")
	}
	uid, err := uuid.Parse(string(record.UID))
	if err != nil || uid == uuid.Nil {
		return uuid.Nil, nil, errors.New("invalid workload registration UID")
	}
	status := record.Status
	if status.URI != "" || status.CredentialID != "" {
		id := workloadid.ID{Namespace: record.Namespace, Name: record.Name, CredentialID: status.CredentialID}
		uri, err := id.URI()
		if err != nil || status.URI != uri {
			return uuid.Nil, nil, errors.New("workload registration status has an inconsistent credential ID and URI")
		}
	}
	// Only data used by registration/provisioning crosses the boundary; never store
	// managed fields, nor annotations such as kubectl's arbitrary last-applied object.
	object := record.DeepCopy()
	object.ResourceVersion = ""
	object.ManagedFields = nil
	object.Annotations = nil
	object.Finalizers = nil
	data, err := json.Marshal(object)
	return uid, data, err
}

func rememberRegistrationURI(ctx context.Context, tx *sql.Tx, uri string, uid uuid.UUID) error {
	if uri == "" {
		return nil
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO workload_registration_issued_uri (uri, registration_uid)
		VALUES ($1,$2) ON CONFLICT DO NOTHING`, uri, uid)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrRegistrationExists
	}
	return nil
}

func insertRegistration(ctx context.Context, tx *sql.Tx, record *workloadapi.WorkloadCredential) (RegistrationVersion, error) {
	uid, data, err := encodeRegistration(record)
	if err != nil {
		return RegistrationVersion{}, err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO workload_registration (namespace,name,uid,object,revoked)
		VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, record.Namespace, record.Name, uid, data, !record.DeletionTimestamp.IsZero())
	if err != nil {
		return RegistrationVersion{}, err
	}
	if n, err := result.RowsAffected(); err != nil {
		return RegistrationVersion{}, err
	} else if n == 0 {
		return RegistrationVersion{}, ErrRegistrationExists
	}
	if err := rememberRegistrationURI(ctx, tx, record.Status.URI, uid); err != nil {
		return RegistrationVersion{}, err
	}
	return RegistrationVersion{UID: uid, Revision: 1}, postgres.Notify(ctx, tx, RegistrationsChannel, "")
}

// ImportFrozenWorkloadRegistrations switches an empty store to one complete, consistent Kubernetes
// snapshot. Its caller must prove that the Kubernetes fence is in force, including for deletion and
// the status subresource. SourceRevision identifies that export; it is not itself the fence.
// No process calls this function on startup or watches Kubernetes to keep a second copy up to date.
func (s *Store) ImportFrozenWorkloadRegistrations(ctx context.Context, epoch int64, sourceRevision string, records []*workloadapi.WorkloadCredential) error {
	if epoch <= 0 || sourceRevision == "" {
		return ErrRegistrationFenced
	}
	return postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		if _, err := registrationAuthority(ctx, tx, "FOR UPDATE", "kubernetes", epoch); err != nil {
			return err
		}
		for i, record := range records {
			if record == nil {
				return fmt.Errorf("snapshot row %d: missing workload registration", i+1)
			}
			if _, err := insertRegistration(ctx, tx, record); err != nil {
				return fmt.Errorf("snapshot row %d: %w", i+1, err)
			}
			// If a workload left its accepted binding before the snapshot, remember its
			// URI but start with no acceptance. Restoring the spec cannot revive that leaf.
			if accepted := record.Status.AcceptedBinding; accepted != nil && !equality.Semantic.DeepEqual(accepted, record.Spec.Binding) && record.DeletionTimestamp.IsZero() {
				invalidated := record.DeepCopy()
				invalidateRegistration(invalidated)
				uid, data, err := encodeRegistration(invalidated)
				if err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `UPDATE workload_registration SET object=$2 WHERE uid=$1`, uid, data); err != nil {
					return err
				}
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE workload_registration_authority SET phase='postgres', epoch=epoch+1, source_revision=$1`, sourceRevision)
		return err
	})
}

// CreateWorkloadRegistration creates an unissued registration with a newly allocated UID. Owner and
// subject authorization belongs to the authenticated writer API, before using this store.
func (s *Store) CreateWorkloadRegistration(ctx context.Context, epoch int64, record *workloadapi.WorkloadCredential) (RegistrationVersion, error) {
	var version RegistrationVersion
	if record == nil || record.Generation != 1 || !record.DeletionTimestamp.IsZero() ||
		!equality.Semantic.DeepEqual(record.Status, workloadapi.WorkloadCredentialStatus{}) {
		return version, errors.New("new workload registration must be unissued")
	}
	err := s.withRegistrationWriter(ctx, epoch, func(tx *sql.Tx) error {
		if err := requireRegistrationSubject(ctx, tx, record.Spec.Subject); err != nil {
			return err
		}
		var err error
		version, err = insertRegistration(ctx, tx, record)
		return err
	})
	return version, err
}

// UpdateWorkloadRegistration changes only spec. Once an accepted binding is left, clear its
// acceptance and credential ID atomically, so returning to the old binding cannot revive its leaf.
func (s *Store) UpdateWorkloadRegistration(ctx context.Context, epoch int64, namespace, name string, expected RegistrationVersion, spec workloadapi.WorkloadCredentialSpec) error {
	return s.changeRegistration(ctx, epoch, namespace, name, expected, func(tx *sql.Tx, record *workloadapi.WorkloadCredential) error {
		old := record.Spec
		bindingChanged := !equality.Semantic.DeepEqual(old.Binding, spec.Binding)
		if !equality.Semantic.DeepEqual(old.Subject, spec.Subject) && (!bindingChanged || spec.Binding == nil) {
			return errors.New("subject changes only with a new binding")
		}
		if old.Pod != nil && spec.Pod != nil && !equality.Semantic.DeepEqual(old.Pod, spec.Pod) && !bindingChanged {
			return errors.New("pod changes only with a new binding")
		}
		if equality.Semantic.DeepEqual(old, spec) {
			return nil
		}
		if err := requireRegistrationSubject(ctx, tx, spec.Subject); err != nil {
			return err
		}
		record.Spec = spec
		record.Generation++
		if accepted := record.Status.AcceptedBinding; accepted != nil && !equality.Semantic.DeepEqual(accepted, spec.Binding) {
			invalidateRegistration(record)
		}
		return nil
	})
}

// The old Secret name remains a provisioning hint: it stops a rotated ownerless
// Action box from reusing the stable Secret name used only for a first issuance.
func invalidateRegistration(record *workloadapi.WorkloadCredential) {
	record.Status = workloadapi.WorkloadCredentialStatus{SecretName: record.Status.SecretName}
}

// ReportWorkloadRegistration writes only issuer status, fenced to the exact record version it read.
func (s *Store) ReportWorkloadRegistration(ctx context.Context, epoch int64, namespace, name string, expected RegistrationVersion, status workloadapi.WorkloadCredentialStatus) error {
	return s.changeRegistration(ctx, epoch, namespace, name, expected, func(_ *sql.Tx, record *workloadapi.WorkloadCredential) error {
		if status.ObservedGeneration != record.Generation ||
			(status.AcceptedBinding != nil && !equality.Semantic.DeepEqual(record.Spec.Binding, status.AcceptedBinding)) {
			return ErrRegistrationChanged
		}
		record.Status = status
		return nil
	})
}

func (s *Store) withRegistrationWriter(ctx context.Context, epoch int64, fn func(*sql.Tx) error) error {
	if epoch <= 0 {
		return ErrRegistrationFenced
	}
	return postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		// Match Delete's lock order, so resolving a subject and registering it is atomic
		// with respect to the registration-guarded Identity delete.
		if _, err := tx.ExecContext(ctx, `SELECT revision FROM identity_revision FOR UPDATE`); err != nil {
			return err
		}
		if _, err := registrationAuthority(ctx, tx, "FOR SHARE", "postgres", epoch); err != nil {
			return err
		}
		return fn(tx)
	})
}

func (s *Store) changeRegistration(ctx context.Context, epoch int64, namespace, name string, expected RegistrationVersion, change func(*sql.Tx, *workloadapi.WorkloadCredential) error) error {
	return s.withRegistrationWriter(ctx, epoch, func(tx *sql.Tx) error {
		current, err := readRegistration(ctx, tx, namespace, name)
		if err != nil {
			return err
		}
		if current.Version != expected {
			return ErrRegistrationChanged
		}
		old := current.Record.DeepCopy()
		if err := change(tx, current.Record); err != nil {
			return err
		}
		if equality.Semantic.DeepEqual(old, current.Record) {
			return nil
		}
		uid, object, err := encodeRegistration(current.Record)
		if err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `UPDATE workload_registration SET object=$3, revision=revision+1
			WHERE uid=$1 AND revision=$2 AND NOT revoked`, uid, expected.Revision, object)
		if err := checkRegistrationWrite(result, err); err != nil {
			return err
		}
		if old.Status.URI != current.Record.Status.URI {
			if err := rememberRegistrationURI(ctx, tx, current.Record.Status.URI, uid); err != nil {
				return err
			}
		}
		return postgres.Notify(ctx, tx, RegistrationsChannel, "")
	})
}

func (s *Store) RevokeWorkloadRegistration(ctx context.Context, epoch int64, expected RegistrationVersion) error {
	return s.withRegistrationWriter(ctx, epoch, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE workload_registration SET revoked=true, revision=revision+1
			WHERE uid=$1 AND revision=$2 AND NOT revoked`, expected.UID, expected.Revision)
		if err := checkRegistrationWrite(result, err); err != nil {
			return err
		}
		return postgres.Notify(ctx, tx, RegistrationsChannel, "")
	})
}

// StartPostgresWorkloadRegistrations makes PostgreSQL authoritative with no imported records: the
// existing native registrations are abandoned, and their workloads must request new ones. It is
// idempotent, and refuses a store that already holds registrations from another authority path.
func (s *Store) StartPostgresWorkloadRegistrations(ctx context.Context) error {
	return postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		var phase string
		if err := tx.QueryRowContext(ctx, `SELECT phase FROM workload_registration_authority FOR UPDATE`).Scan(&phase); err != nil {
			return err
		}
		switch phase {
		case "postgres":
			return nil
		case "kubernetes":
		default:
			return ErrRegistrationFenced
		}
		var rows int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM workload_registration`).Scan(&rows); err != nil {
			return err
		}
		if rows != 0 {
			return fmt.Errorf("a Kubernetes-authoritative registration store already holds %d rows", rows)
		}
		_, err := tx.ExecContext(ctx, `UPDATE workload_registration_authority SET phase='postgres', epoch=epoch+1, source_revision=''`)
		return err
	})
}

// SubscribeRegistrations wakes after a registration row changed in any replica, or the LISTEN
// connection was re-established.
func (s *Store) SubscribeRegistrations() (<-chan struct{}, func(), error) {
	if s.changes == nil {
		return nil, nil, errors.New("registration store is not listening")
	}
	return s.changes.Subscribe(RegistrationsChannel)
}

func checkRegistrationWrite(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != 1 {
		return ErrRegistrationChanged
	}
	return err
}

// FreezeWorkloadRegistrations closes admissions and writes before exporting current rows for a
// reverse migration. It waits for in-flight DB transactions. This stage does not switch back to
// Kubernetes: an old CRD inventory may still contain revoked or replaced registrations.
func (s *Store) FreezeWorkloadRegistrations(ctx context.Context, epoch int64) ([]Registration, error) {
	if epoch <= 0 {
		return nil, ErrRegistrationFenced
	}
	var active []Registration
	err := postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		if _, err := registrationAuthority(ctx, tx, "FOR UPDATE", "postgres", epoch); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT uid, revision, object FROM workload_registration WHERE NOT revoked ORDER BY namespace,name`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			row, err := scanRegistration(rows)
			if err != nil {
				return err
			}
			active = append(active, row)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE workload_registration_authority SET phase='frozen', epoch=epoch+1`)
		return err
	})
	if err != nil {
		return nil, err
	}
	return active, nil
}

// ResumeWorkloadRegistrations aborts a reversal while Kubernetes is still fenced. It opens only
// PostgreSQL, with a new epoch; no stale writer lease or Kubernetes snapshot can be replayed.
func (s *Store) ResumeWorkloadRegistrations(ctx context.Context, epoch int64) error {
	if epoch <= 0 {
		return ErrRegistrationFenced
	}
	return postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		if _, err := registrationAuthority(ctx, tx, "FOR UPDATE", "frozen", epoch); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE workload_registration_authority SET phase='postgres', epoch=epoch+1`)
		return err
	})
}

func requireRegistrationSubject(ctx context.Context, tx *sql.Tx, subject workloadapi.Subject) error {
	if subject.Identity == nil || subject.Identity.Name == "" {
		return errors.New("registration must name an Identity")
	}
	row, err := lock(ctx, tx, subject.Identity.Name)
	if err != nil {
		return err
	}
	if subject.Identity.UID != "" && row.UID.String() != string(subject.Identity.UID) {
		return ErrChanged
	}
	return nil
}

// WorkloadRegistrationReferencesError preserves the deletion guard and its structured response.
type WorkloadRegistrationReferencesError struct{ Names []string }

func (e *WorkloadRegistrationReferencesError) Error() string {
	return fmt.Sprintf("Identity is named by workload registrations %v", e.Names)
}

func refuseRegistrationReferences(ctx context.Context, tx *sql.Tx, name string, uid uuid.UUID) error {
	var phase string
	if err := tx.QueryRowContext(ctx, `SELECT phase FROM workload_registration_authority FOR SHARE`).Scan(&phase); err != nil {
		return err
	}
	switch phase {
	case "kubernetes":
		return nil // The service owns the native guard in this phase.
	case "postgres", "frozen":
		// PostgreSQL owns the registration references even while workload admission is paused.
	default:
		return ErrRegistrationFenced
	}
	rows, err := tx.QueryContext(ctx, `SELECT namespace || '/' || name FROM workload_registration
		WHERE NOT revoked AND object #>> '{spec,subject,identity,name}' = $1
		AND COALESCE(object #>> '{spec,subject,identity,uid}', '') IN ('', $2)
		ORDER BY namespace, name`, name, uid.String())
	if err != nil {
		return err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(names) != 0 {
		return &WorkloadRegistrationReferencesError{Names: names}
	}
	return nil
}

// WithNativeWorkloadAuthority lets a PolicyService replica finish one native operation before a
// cutover commits. It does not fence direct Kubernetes callers; admission must do that.
func (s *Store) WithNativeWorkloadAuthority(ctx context.Context, epoch int64, operation func() error) error {
	return s.withWorkloadAuthority(ctx, "kubernetes", epoch, operation)
}

// WithPostgresWorkloadAuthority fences one Kubernetes provisioning mutation against a
// concurrent database freeze. The callback must not read or write the registration store.
func (s *Store) WithPostgresWorkloadAuthority(ctx context.Context, epoch int64, operation func() error) error {
	return s.withWorkloadAuthority(ctx, "postgres", epoch, operation)
}

func (s *Store) withWorkloadAuthority(ctx context.Context, phase string, epoch int64, operation func() error) error {
	if epoch <= 0 {
		return ErrRegistrationFenced
	}
	return postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		if _, err := registrationAuthority(ctx, tx, "FOR SHARE", phase, epoch); err != nil {
			return err
		}
		return operation()
	})
}

// WorkloadRegistrationInventory is an uncached view for issuance and cleanup in one namespace.
// It uses the same authority epoch as the issuer's point reads and CAS writes.
func (s *Store) WorkloadRegistrationInventory(ctx context.Context, epoch int64, namespace string) ([]Registration, error) {
	var result []Registration
	err := postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		if _, err := registrationAuthority(ctx, tx, "FOR SHARE", "postgres", epoch); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT uid, revision, object FROM workload_registration
			WHERE namespace=$1 AND NOT revoked ORDER BY name`, namespace)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			row, err := scanRegistration(rows)
			if err != nil {
				return err
			}
			result = append(result, row)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
