package identitystore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
)

const PoliciesChannel = "policy_changes"

type PolicyKind string

const (
	Binding    PolicyKind = "PolicyBinding"
	Set        PolicyKind = "PolicySet"
	Grant      PolicyKind = "ServiceAccountGrant"
	RoleSet    PolicyKind = "KubernetesRoleSet"
	Credential PolicyKind = "EgressCredential"
)

var (
	ErrPolicyNotFound = errors.New("policy record not found")
	ErrPolicyChanged  = errors.New("policy record changed")
	ErrPolicyExists   = errors.New("policy record already exists")
)

// PolicyRecord holds the policy data and ownership independent of Kubernetes resource versions.
type PolicyRecord struct {
	Kind          PolicyKind
	Name          string
	UID           uuid.UUID
	Revision      int64
	Object        json.RawMessage
	IdentityUID   uuid.NullUUID
	IdentityOwned bool
}

func (p PolicyRecord) Decode(out interface{ SetResourceVersion(string) }) error {
	if err := json.Unmarshal(p.Object, out); err != nil {
		return fmt.Errorf("decode %s %q: %w", p.Kind, p.Name, err)
	}
	out.SetResourceVersion(strconv.FormatInt(p.Revision, 10))
	return nil
}

const policyColumns = `kind, name, uid, revision, object, identity_uid, identity_owned`

func scanPolicy(row scanner) (PolicyRecord, error) {
	var p PolicyRecord
	err := row.Scan(&p.Kind, &p.Name, &p.UID, &p.Revision, &p.Object, &p.IdentityUID, &p.IdentityOwned)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrPolicyNotFound
	}
	return p, err
}

func (s *Store) Policy(ctx context.Context, kind PolicyKind, name string) (PolicyRecord, error) {
	return scanPolicy(s.db.QueryRowContext(ctx, `SELECT `+policyColumns+` FROM policy_object WHERE kind = $1 AND name = $2`, kind, name))
}

// ReferencedSet reads an exact incarnation. Never bind a newly created set
// to an old reference, even when the old name is available again.
func (s *Store) ReferencedSet(ctx context.Context, kind PolicyKind, pin string) (PolicyRecord, error) {
	uid, err := uuid.Parse(pin)
	if err != nil || uid == uuid.Nil {
		return PolicyRecord{}, ErrPolicyNotFound
	}
	return scanPolicy(s.db.QueryRowContext(ctx, `SELECT `+policyColumns+` FROM policy_object WHERE kind = $1 AND uid = $2`, kind, uid))
}

func (s *Store) Policies(ctx context.Context, kind PolicyKind) ([]PolicyRecord, error) {
	return policies(ctx, s.db, kind)
}

type policyQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func policies(ctx context.Context, db policyQueryer, kind PolicyKind) ([]PolicyRecord, error) {
	rows, err := db.QueryContext(ctx, `SELECT `+policyColumns+` FROM policy_object WHERE kind = $1 ORDER BY name`, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PolicyRecord
	for rows.Next() {
		p, err := scanPolicy(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// BindingCatalog reads the revision, bindings and sets as one snapshot, without blocking writers.
func (s *Store) BindingCatalog(ctx context.Context) (revision int64, bindings, sets []PolicyRecord, err error) {
	err = postgres.Transaction(ctx, s.db, postgres.SnapshotOptions(), func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT revision FROM policy_revision`).Scan(&revision); err != nil {
			return err
		}
		bindings, err = policies(ctx, tx, Binding)
		if err != nil {
			return err
		}
		sets, err = policies(ctx, tx, Set)
		return err
	})
	return
}

// PolicyBindingExpiryOverdue reports the maximum age past the deadline among stored bindings.
func (s *Store) PolicyBindingExpiryOverdue(ctx context.Context) (float64, error) {
	var seconds float64
	err := s.db.QueryRowContext(ctx, `SELECT GREATEST(0, MAX(EXTRACT(EPOCH FROM
		statement_timestamp() - binding_expires_at)))
		FROM policy_object WHERE kind = 'PolicyBinding'`).Scan(&seconds)
	return seconds, err
}

func (s *Store) SubscribePolicies() (<-chan struct{}, func(), error) {
	if s.changes == nil {
		return nil, nil, errors.New("policy store is not listening")
	}
	return s.changes.Subscribe(PoliciesChannel)
}

// PolicyTransaction serializes policy changes with Identity creation and deletion. Taking the
// Identity revision row first keeps the lock order shared with Store.Delete.
func (s *Store) PolicyTransaction(ctx context.Context, f func(*PolicyTx) error) error {
	err := postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `SELECT revision FROM identity_revision FOR UPDATE`); err != nil {
			return err
		}
		p := &PolicyTx{ctx: ctx, tx: tx}
		if err := f(p); err != nil {
			return err
		}
		if p.revision == 0 {
			return nil
		}
		return postgres.Notify(ctx, tx, PoliciesChannel, "")
	})
	return err
}

type PolicyTx struct {
	ctx      context.Context
	tx       *sql.Tx
	revision int64
}

func (p *PolicyTx) nextRevision() (int64, error) {
	if p.revision != 0 {
		return p.revision, nil
	}
	err := p.tx.QueryRowContext(p.ctx, `UPDATE policy_revision SET revision = revision + 1 RETURNING revision`).Scan(&p.revision)
	return p.revision, err
}

func (p *PolicyTx) Policy(kind PolicyKind, name string) (PolicyRecord, error) {
	return scanPolicy(p.tx.QueryRowContext(p.ctx, `SELECT `+policyColumns+` FROM policy_object WHERE kind = $1 AND name = $2`, kind, name))
}

// PolicyByUID reads an exact reference under the policy writer lock.
func (p *PolicyTx) PolicyByUID(kind PolicyKind, uid uuid.UUID) (PolicyRecord, error) {
	return scanPolicy(p.tx.QueryRowContext(p.ctx, `SELECT `+policyColumns+` FROM policy_object WHERE kind = $1 AND uid = $2`, kind, uid))
}

// Identity resolves a live Identity name while the transaction prevents its deletion. An
// expected UID pins a previously observed incarnation.
func (p *PolicyTx) Identity(name string, expected uuid.UUID) (uuid.UUID, error) {
	record, err := lock(p.ctx, p.tx, name)
	if err != nil {
		return uuid.Nil, err
	}
	if expected != uuid.Nil && record.UID != expected {
		return uuid.Nil, ErrChanged
	}
	return record.UID, nil
}

// LockIdentityUID checks the exact live Identity in the policy write transaction.
func (p *PolicyTx) LockIdentityUID(uid uuid.UUID) error {
	_, err := liveRecord(p.tx.QueryRowContext(p.ctx, `SELECT `+recordColumns+` FROM identity WHERE uid = $1 AND deleted_at IS NULL FOR UPDATE`, uid))
	return err
}

// bindingExpiry reads the fields needed on a write without asking PostgreSQL to decode arbitrary strings.
func (p PolicyRecord) bindingExpiry() (*time.Time, error) {
	if p.Kind != Binding {
		return nil, nil
	}
	var binding struct {
		Spec struct {
			ExpiresAt *time.Time `json:"expiresAt"`
		} `json:"spec"`
		Status struct {
			Conditions []struct {
				Type string `json:"type"`
			} `json:"conditions"`
		} `json:"status"`
	}
	if err := json.Unmarshal(p.Object, &binding); err != nil {
		return nil, fmt.Errorf("project binding %q: %w", p.Name, err)
	}
	for _, condition := range binding.Status.Conditions {
		switch condition.Type {
		case "EgressReady", "ActionsReady":
			return nil, fmt.Errorf("binding %q has retired condition %q", p.Name, condition.Type)
		}
	}
	return binding.Spec.ExpiresAt, nil
}

// Insert puts a new record of this name. The caller chooses its UID so it can also be in the
// stored object representation.
func (p *PolicyTx) Insert(record *PolicyRecord) error {
	expires, err := record.bindingExpiry()
	if err != nil {
		return err
	}
	revision, err := p.nextRevision()
	if err != nil {
		return err
	}
	result, err := p.tx.ExecContext(p.ctx, `INSERT INTO policy_object (`+policyColumns+`,binding_expires_at,binding_projection_supplied)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,true) ON CONFLICT DO NOTHING`,
		record.Kind, record.Name, record.UID, revision, record.Object, record.IdentityUID,
		record.IdentityOwned, expires)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return ErrPolicyExists
	}
	record.Revision = revision
	return err
}

func (p *PolicyTx) Update(record *PolicyRecord) error {
	expires, err := record.bindingExpiry()
	if err != nil {
		return err
	}
	revision, err := p.nextRevision()
	if err != nil {
		return err
	}
	result, err := p.tx.ExecContext(p.ctx, `UPDATE policy_object SET revision=$4, object=$5, identity_uid=$6,
		identity_owned=$7, binding_expires_at=$8, binding_projection_supplied=true WHERE kind=$1 AND name=$2 AND uid=$3`,
		record.Kind, record.Name, record.UID, revision, record.Object, record.IdentityUID,
		record.IdentityOwned, expires)
	if err := expectPolicyWrite(result, err); err != nil {
		return err
	}
	record.Revision = revision
	return nil
}

func (p *PolicyTx) Delete(record PolicyRecord) error {
	if _, err := p.nextRevision(); err != nil {
		return err
	}
	result, err := p.tx.ExecContext(p.ctx, `DELETE FROM policy_object WHERE kind=$1 AND name=$2 AND uid=$3`, record.Kind, record.Name, record.UID)
	return expectPolicyWrite(result, err)
}

func expectPolicyWrite(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != 1 {
		return ErrPolicyChanged
	}
	return err
}

func (s *Store) PolicyRevision(ctx context.Context) (int64, error) {
	var revision int64
	err := s.db.QueryRowContext(ctx, `SELECT revision FROM policy_revision`).Scan(&revision)
	return revision, err
}

type PolicyCreateKey struct {
	Caller, Key string
}

// PolicyCreatedBy reads only the still-live UID created by this caller's exact key.
func (s *Store) PolicyCreatedBy(ctx context.Context, kind PolicyKind, name string, key PolicyCreateKey) (PolicyRecord, error) {
	return scanPolicy(s.db.QueryRowContext(ctx, `SELECT `+policyColumns+` FROM policy_object
		WHERE uid = (SELECT record_uid FROM policy_create_key WHERE kind = $1 AND name = $2 AND caller = $3 AND key = $4)`,
		kind, name, key.Caller, key.Key))
}

// CreatedByKey returns the exact record a keyed request created. The key survives
// deletion, so a retry cannot create again or return a same-named successor.
func (p *PolicyTx) CreatedByKey(kind PolicyKind, name string, key PolicyCreateKey, digest string) (PolicyRecord, bool, error) {
	var uid uuid.UUID
	var previousDigest string
	err := p.tx.QueryRowContext(p.ctx, `SELECT digest, record_uid FROM policy_create_key
		WHERE kind = $1 AND name = $2 AND caller = $3 AND key = $4`, kind, name, key.Caller, key.Key).Scan(&previousDigest, &uid)
	if errors.Is(err, sql.ErrNoRows) {
		return PolicyRecord{}, false, nil
	}
	if err != nil {
		return PolicyRecord{}, false, err
	}
	if previousDigest != digest {
		return PolicyRecord{}, false, ErrPolicyExists
	}
	record, err := p.Policy(kind, name)
	if errors.Is(err, ErrPolicyNotFound) || (err == nil && record.UID != uid) {
		return PolicyRecord{}, false, ErrPolicyExists
	}
	return record, err == nil, err
}

func (p *PolicyTx) RecordCreateKey(record PolicyRecord, key PolicyCreateKey, digest string) error {
	_, err := p.tx.ExecContext(p.ctx, `INSERT INTO policy_create_key (kind, name, caller, key, digest, record_uid)
		VALUES ($1, $2, $3, $4, $5, $6)`, record.Kind, record.Name, key.Caller, key.Key, digest, record.UID)
	return err
}

// PolicyReferencesError lists active external bindings that prevent an Identity's deletion.
type PolicyReferencesError struct{ Names []string }

func (e *PolicyReferencesError) Error() string {
	return fmt.Sprintf("Identity is referenced by PolicyBindings %v", e.Names)
}

func (p *PolicyTx) deleteIdentityBindings(uid uuid.UUID, validateOnly bool) error {
	names, err := postgres.QueryColumn[string](p.ctx, p.tx, `SELECT name FROM policy_object WHERE identity_uid = $1 AND NOT identity_owned ORDER BY name`, uid)
	if err != nil {
		return err
	}
	if len(names) != 0 {
		return &PolicyReferencesError{Names: names}
	}
	if validateOnly {
		return nil
	}
	result, err := p.tx.ExecContext(p.ctx, `DELETE FROM policy_object WHERE identity_uid = $1 AND identity_owned`, uid)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n == 0 {
		return err
	}
	if _, err := p.nextRevision(); err != nil {
		return err
	}
	return postgres.Notify(p.ctx, p.tx, PoliciesChannel, "")
}
