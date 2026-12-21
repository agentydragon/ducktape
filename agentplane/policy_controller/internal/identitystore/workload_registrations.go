package identitystore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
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
		if _, err := registrationAuthority(ctx, tx, "postgres", epoch); err != nil {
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
	authorityRow, err := sqlcdb.New(s.db).Authority(ctx)
	state.Phase, state.Epoch, state.SourceRevision = authorityRow.Phase, authorityRow.Epoch, authorityRow.SourceRevision
	return state, err
}

func registrationAuthority(ctx context.Context, tx *sql.Tx, phase string, epoch int64) (RegistrationAuthority, error) {
	var state RegistrationAuthority
	lockAuthorityRow, err := sqlcdb.New(tx).LockAuthority(ctx)
	state.Phase, state.Epoch, state.SourceRevision = lockAuthorityRow.Phase, lockAuthorityRow.Epoch, lockAuthorityRow.SourceRevision
	if err != nil {
		return state, err
	}
	if state.Phase != phase || (epoch != 0 && state.Epoch != epoch) {
		return state, ErrRegistrationFenced
	}
	return state, nil
}

func readRegistration(ctx context.Context, tx *sql.Tx, namespace, name string) (Registration, error) {
	return decodeRegistration(sqlcdb.New(tx).ReadRegistration(ctx, sqlcdb.ReadRegistrationParams{
		Namespace: namespace,
		Name:      name,
	}))
}

func decodeRegistration(row sqlcdb.ReadRegistrationRow, err error) (Registration, error) {
	var result Registration
	result.Version.UID, result.Version.Revision = row.UID, row.Revision
	object := row.Object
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
	result, err := sqlcdb.New(tx).InsertIssue(ctx, sqlcdb.InsertIssueParams{
		URI:             uri,
		RegistrationUID: uid,
	})
	if err != nil {
		return err
	}
	if result == 0 {
		return ErrRegistrationExists
	}
	return nil
}

// registrationSubjectColumns projects a pinned Identity subject into the indexed columns.
func registrationSubjectColumns(subject workloadapi.Subject) (string, uuid.UUID, error) {
	if subject.Identity == nil || subject.Identity.Name == "" {
		return "", uuid.Nil, errors.New("registration must name an Identity")
	}
	name := subject.Identity.Name
	if subject.Identity.UID == "" {
		return "", uuid.Nil, errors.New("registration must pin an Identity UID")
	}
	pin, err := canonicaluuid.ParseCanonical(string(subject.Identity.UID))
	if err != nil {
		return "", uuid.Nil, errors.New("invalid workload registration subject UID")
	}
	return name, pin, nil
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
	result, err := sqlcdb.New(tx).InsertRegistration(ctx, sqlcdb.InsertRegistrationParams{
		Namespace:           record.Namespace,
		Name:                record.Name,
		UID:                 uid,
		Object:              data,
		SubjectIdentityName: subjectName,
		SubjectIdentityUID:  &subjectUID,
	})
	if err != nil {
		return RegistrationVersion{}, err
	}
	if result == 0 {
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
		if err := sqlcdb.New(tx).LockIdentityRevision(ctx); err != nil {
			return err
		}
		if _, err := registrationAuthority(ctx, tx, "postgres", epoch); err != nil {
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
		result, err := sqlcdb.New(tx).UpdateRegistration(ctx, sqlcdb.UpdateRegistrationParams{
			UID:                 uid,
			Revision:            expected.Revision,
			Object:              object,
			SubjectIdentityName: subjectName,
			SubjectIdentityUID:  &subjectUID,
		})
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
		result, err := sqlcdb.New(tx).RevokeRegistration(ctx, sqlcdb.RevokeRegistrationParams{
			UID:      expected.UID,
			Revision: expected.Revision,
		})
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
		phase, err := sqlcdb.New(tx).LockPhase(ctx)
		if err != nil {
			return err
		}
		switch phase {
		case "postgres":
			return nil
		case "kubernetes":
		default:
			return ErrRegistrationFenced
		}
		var rows int64
		rows, err = sqlcdb.New(tx).CountRegistrations(ctx)
		if err != nil {
			return err
		}
		if rows != 0 {
			return fmt.Errorf("a Kubernetes-authoritative registration store already holds %d rows", rows)
		}
		return sqlcdb.New(tx).ActivateAuthority(ctx)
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

func checkRegistrationWrite(result int64, err error) error {
	if err != nil {
		return err
	}
	if result != 1 {
		return ErrRegistrationChanged
	}
	return err
}

func requireRegistrationSubject(ctx context.Context, tx *sql.Tx, subject workloadapi.Subject) error {
	name, uid, err := registrationSubjectColumns(subject)
	if err != nil {
		return err
	}
	row, err := lock(ctx, tx, name)
	if err != nil {
		return err
	}
	if row.UID != uid {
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
	names, err := sqlcdb.New(tx).RegistrationNames(ctx, sqlcdb.RegistrationNamesParams{
		SubjectIdentityName: name,
		SubjectIdentityUID:  &uid,
	})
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
		if _, err := registrationAuthority(ctx, tx, "postgres", epoch); err != nil {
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
		if _, err := registrationAuthority(ctx, tx, "postgres", epoch); err != nil {
			return err
		}
		rows, err := sqlcdb.New(tx).Registrations(ctx, namespace)
		if err != nil {
			return err
		}

		for _, saved := range rows {
			row, err := decodeRegistration(sqlcdb.ReadRegistrationRow(saved), nil)
			if err != nil {
				return err
			}
			result = append(result, row)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
