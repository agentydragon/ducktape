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
	"k8s.io/apimachinery/pkg/types"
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

// registrationSubjectColumns maps a name-following registration to a NULL pin.
func registrationSubjectColumns(subject workloadapi.Subject) (string, uuid.NullUUID, error) {
	if subject.Identity == nil || subject.Identity.Name == "" {
		return "", uuid.NullUUID{}, errors.New("registration must name an Identity")
	}
	name := subject.Identity.Name
	if subject.Identity.UID == "" {
		return name, uuid.NullUUID{}, nil
	}
	pin, err := uuid.Parse(string(subject.Identity.UID))
	if err != nil || pin.String() != string(subject.Identity.UID) {
		return "", uuid.NullUUID{}, errors.New("invalid workload registration subject UID")
	}
	return name, uuid.NullUUID{UUID: pin, Valid: true}, nil
}

func insertRegistration(ctx context.Context, tx *sql.Tx, record *workloadapi.WorkloadCredential) (RegistrationVersion, error) {
	uid, data, err := encodeRegistration(record)
	if err != nil {
		return RegistrationVersion{}, err
	}
	subjectName, subjectUID, err := registrationSubjectColumns(record.Spec.Subject)
	if err != nil {
		return RegistrationVersion{}, err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO workload_registration
		(namespace,name,uid,object,revoked,subject_identity_name,subject_identity_uid)
		VALUES ($1,$2,$3,$4,false,$5,$6) ON CONFLICT DO NOTHING`,
		record.Namespace, record.Name, uid, data, subjectName, subjectUID)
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

// PinStandingIdentity narrows a legacy subject to the live incarnation without
// replacing its issued credential. The caller has checked declaration ownership
// at expected. The revision check and live Identity lock fence both objects.
func (s *Store) PinStandingIdentity(ctx context.Context, epoch int64, namespace, name string, expected RegistrationVersion, uid string) error {
	return s.changeRegistration(ctx, epoch, namespace, name, expected, func(tx *sql.Tx, record *workloadapi.WorkloadCredential) error {
		subject := record.Spec.Subject.Identity
		if subject == nil || subject.UID != "" || uid == "" || record.Spec.Binding != nil || record.Spec.Pod != nil || record.Status.AcceptedBinding != nil {
			return ErrRegistrationChanged
		}
		subject.UID = types.UID(uid)
		if err := requireRegistrationSubject(ctx, tx, record.Spec.Subject); err != nil {
			return err
		}
		record.Generation++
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
		subjectName, subjectUID, err := registrationSubjectColumns(current.Record.Spec.Subject)
		if err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `UPDATE workload_registration
			SET object=$3, subject_identity_name=$4, subject_identity_uid=$5, revision=revision+1
			WHERE uid=$1 AND revision=$2 AND NOT revoked`, uid, expected.Revision, object, subjectName, subjectUID)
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
	names, err := postgres.QueryColumn[string](ctx, tx, `SELECT namespace || '/' || name FROM workload_registration
		WHERE NOT revoked AND subject_identity_name = $1
		AND (subject_identity_uid IS NULL OR subject_identity_uid = $2)
		ORDER BY namespace, name`, name, uid)
	if err != nil {
		return err
	}
	if len(names) != 0 {
		return &WorkloadRegistrationReferencesError{Names: names}
	}
	return nil
}

// WithPostgresWorkloadAuthority fences one Kubernetes provisioning mutation to the authority epoch
// it read. The callback must not read or write the registration store.
func (s *Store) WithPostgresWorkloadAuthority(ctx context.Context, epoch int64, operation func() error) error {
	if epoch <= 0 {
		return ErrRegistrationFenced
	}
	return postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		if _, err := registrationAuthority(ctx, tx, "FOR SHARE", "postgres", epoch); err != nil {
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
