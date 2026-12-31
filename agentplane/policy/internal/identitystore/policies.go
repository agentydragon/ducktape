package identitystore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
	"github.com/agentydragon/ducktape/agentplane/policy/grants"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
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
	Kind     PolicyKind
	Name     string
	UID      uuid.UUID
	Revision int64
	// Proto is the `records.proto` message of Kind.
	Proto         proto.Message
	IdentityUID   uuid.NullUUID
	IdentityOwned bool
}

// PolicySetReference is the metadata needed to pin a named PolicySet without reading its spec.
type PolicySetReference struct {
	Name string
	UID  uuid.UUID
}

// checkKnownFields refuses a record with a field this binary does not know, on both read and write. A
// record that still carries a retired owner must not read as an unowned grant.
func (p PolicyRecord) checkKnownFields() error {
	if len(p.Proto.ProtoReflect().GetUnknown()) != 0 {
		return fmt.Errorf("%s %q carries a retired or unknown field", p.Kind, p.Name)
	}
	return nil
}

// recordMessage is an empty `records.proto` message of kind.
func recordMessage(kind PolicyKind) (proto.Message, error) {
	switch kind {
	case Binding:
		return &recordspb.PolicyBinding{}, nil
	case Set:
		return &recordspb.PolicySet{}, nil
	case Credential:
		return &recordspb.EgressCredential{}, nil
	default:
		return nil, fmt.Errorf("%s has no record message", kind)
	}
}

// storedProto encodes the record's message of its kind.
func (p PolicyRecord) storedProto() ([]byte, error) {
	want, err := recordMessage(p.Kind)
	if err != nil {
		return nil, fmt.Errorf("store %s %q: %w", p.Kind, p.Name, err)
	}
	if p.Proto == nil || p.Proto.ProtoReflect().Descriptor() != want.ProtoReflect().Descriptor() {
		return nil, fmt.Errorf("store %s %q: record proto is %T", p.Kind, p.Name, p.Proto)
	}
	if err := p.checkKnownFields(); err != nil {
		return nil, err
	}
	return proto.Marshal(p.Proto)
}

func ownerID(id uuid.NullUUID) *uuid.UUID {
	if !id.Valid {
		return nil
	}
	return &id.UUID
}

// objectRecord reads a policy_object row. Only migrations 50, 51 and 53 read policy_object.
func objectRecord(row sqlcdb.PolicyObjectsRow) (PolicyRecord, error) {
	p := PolicyRecord{Kind: PolicyKind(row.Kind), Name: row.Name, UID: row.UID, Revision: row.Revision, IdentityOwned: row.IdentityOwned}
	if row.IdentityUID != nil {
		p.IdentityUID = uuid.NullUUID{UUID: *row.IdentityUID, Valid: true}
	}
	var err error
	if p.Proto, err = recordMessage(p.Kind); err != nil {
		return PolicyRecord{}, fmt.Errorf("read %s %q: %w", p.Kind, p.Name, err)
	}
	if row.Record == nil {
		return PolicyRecord{}, fmt.Errorf("read %s %q: no stored record", p.Kind, p.Name)
	}
	if err := proto.Unmarshal(row.Record, p.Proto); err != nil {
		return PolicyRecord{}, fmt.Errorf("read %s %q: %w", p.Kind, p.Name, err)
	}
	if binding, ok := p.Proto.(*recordspb.PolicyBinding); ok {
		if err := grants.CheckBinding(binding.GetSpec()); err != nil {
			return PolicyRecord{}, fmt.Errorf("read PolicyBinding %q: %w", p.Name, err)
		}
	}
	if err := p.checkBindingIdentityUID(); err != nil {
		return PolicyRecord{}, err
	}
	if set, ok := p.Proto.(*recordspb.PolicySet); ok {
		if err := checkSetSpec(p.Name, set.GetSpec()); err != nil {
			return PolicyRecord{}, err
		}
	}
	if err := p.checkKnownFields(); err != nil {
		return PolicyRecord{}, err
	}
	return p, nil
}

// objectPolicies reads policy_object's records of kind.
func objectPolicies(ctx context.Context, db sqlcdb.DBTX, kind PolicyKind) ([]PolicyRecord, error) {
	rows, err := sqlcdb.New(db).PolicyObjects(ctx, string(kind))
	if err != nil {
		return nil, err
	}
	var out []PolicyRecord
	for _, row := range rows {
		p, err := objectRecord(row)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// checkBindingIdentityUID keeps the indexed SQL subject UID in step with the typed binding spec.
// The column is null for an allIdentities subject; a direct Identity subject must carry the same
// UID in both places.
func (p PolicyRecord) checkBindingIdentityUID() error {
	binding, ok := p.Proto.(*recordspb.PolicyBinding)
	if p.Kind != Binding || !ok {
		return nil
	}
	identity := binding.GetSpec().GetSubject().GetIdentity()
	if identity != nil {
		if !p.IdentityUID.Valid || identity.GetUid() != p.IdentityUID.UUID.String() {
			return fmt.Errorf("read PolicyBinding %q: typed subject Identity UID does not match identity_uid", p.Name)
		}
		return nil
	}
	if p.IdentityUID.Valid {
		return fmt.Errorf("read PolicyBinding %q: identity_uid is set for a non-Identity subject", p.Name)
	}
	return nil
}

func (s *Store) Policy(ctx context.Context, kind PolicyKind, name string) (record PolicyRecord, err error) {
	err = s.read(ctx, func(r tableReads) error {
		record, err = r.byName(kind, name)
		return err
	})
	return
}

// PolicySetReferences resolves names with one metadata-only query.
func (s *Store) PolicySetReferences(ctx context.Context, names []string) ([]PolicySetReference, error) {
	rows, err := sqlcdb.New(s.db).PolicySetIdentitiesByNames(ctx, names)
	if err != nil {
		return nil, err
	}
	references := make([]PolicySetReference, 0, len(rows))
	for _, row := range rows {
		references = append(references, PolicySetReference{Name: row.Name, UID: row.UID})
	}
	return references, nil
}

// ReferencedSet reads an exact incarnation. Never bind a newly created set
// to an old reference, even when the old name is available again.
func (s *Store) ReferencedSet(ctx context.Context, kind PolicyKind, pin string) (record PolicyRecord, err error) {
	uid, err := uuid.Parse(pin)
	if err != nil || uid == uuid.Nil {
		return PolicyRecord{}, ErrPolicyNotFound
	}
	err = s.read(ctx, func(r tableReads) error {
		record, err = r.byUID(kind, uid)
		return err
	})
	return
}

func (s *Store) Policies(ctx context.Context, kind PolicyKind) (records []PolicyRecord, err error) {
	err = s.read(ctx, func(r tableReads) error {
		records, err = r.all(kind)
		return err
	})
	return
}

// BindingCatalog reads the revision, bindings and sets as one snapshot, without blocking writers.
func (s *Store) BindingCatalog(ctx context.Context) (revision int64, bindings, sets []PolicyRecord, err error) {
	err = s.read(ctx, func(r tableReads) error {
		revision, err = r.q.PolicyRevision(ctx)
		if err != nil {
			return err
		}
		bindings, err = r.all(Binding)
		if err != nil {
			return err
		}
		sets, err = r.all(Set)
		return err
	})
	return
}

// read runs f on one snapshot of the tables, without blocking writers.
func (s *Store) read(ctx context.Context, f func(tableReads) error) error {
	return postgres.ReadTransaction(ctx, s.db, postgres.SnapshotOptions(), func(tx *sql.Tx) error {
		return f(tableReads{ctx: ctx, q: sqlcdb.New(tx)})
	})
}

// PolicyBindingExpiryOverdue reports the maximum age past the deadline among stored bindings.
func (s *Store) PolicyBindingExpiryOverdue(ctx context.Context) (float64, error) {
	return sqlcdb.New(s.db).ExpiryLag(ctx)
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
	return postgres.Transaction(ctx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error { return policyTransaction(ctx, tx, f) })
}

// policyTransaction runs f in tx under the policy lock, and announces a change to the watches once tx commits.
func policyTransaction(ctx context.Context, tx *sql.Tx, f func(*PolicyTx) error) error {
	p := newPolicyTx(ctx, tx)
	if err := p.q.LockIdentityRevision(ctx); err != nil {
		return err
	}
	if err := f(p); err != nil {
		return err
	}
	if p.revision == 0 {
		return nil
	}
	return postgres.Notify(ctx, tx, PoliciesChannel, "")
}

func newPolicyTx(ctx context.Context, tx *sql.Tx) *PolicyTx {
	return &PolicyTx{ctx: ctx, tx: tx, q: sqlcdb.New(tx)}
}

type PolicyTx struct {
	q        *sqlcdb.Queries
	ctx      context.Context
	tx       *sql.Tx
	revision int64
}

func (p *PolicyTx) nextRevision() (int64, error) {
	if p.revision != 0 {
		return p.revision, nil
	}
	value, err := p.q.AdvancePolicy(p.ctx)
	p.revision = value
	return p.revision, err
}

func (p *PolicyTx) Policy(kind PolicyKind, name string) (PolicyRecord, error) {
	return p.reads().byName(kind, name)
}

// PolicyByUID reads an exact reference under the policy writer lock.
func (p *PolicyTx) PolicyByUID(kind PolicyKind, uid uuid.UUID) (PolicyRecord, error) {
	return p.reads().byUID(kind, uid)
}

// reads reads the tables under the policy lock, which every writer takes.
func (p *PolicyTx) reads() tableReads { return tableReads{ctx: p.ctx, q: p.q} }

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
	row, err := p.q.LockIdentityByUID(p.ctx, uid)
	_, err = liveRecord(Record(row), err)
	return err
}

// checkBinding refuses a binding that is not pinned by UID or that carries a retired reader's
// condition, and returns its expiry for the binding_expires_at column.
func (p PolicyRecord) checkBinding() (*time.Time, error) {
	binding, ok := p.Proto.(*recordspb.PolicyBinding)
	if p.Kind != Binding || !ok {
		return nil, nil
	}
	spec := binding.GetSpec()
	if err := grants.CheckBinding(spec); err != nil {
		return nil, fmt.Errorf("binding %q: %w", p.Name, err)
	}
	if len(spec.GetPolicySetRefs()) == 0 {
		return nil, fmt.Errorf("binding %q pins no policy set", p.Name)
	}
	for i, ref := range spec.GetPolicySetRefs() {
		if !uidPin(ref.GetName(), ref.GetUid()) {
			return nil, fmt.Errorf("binding %q set reference %d is not a canonical UID-only pin", p.Name, i)
		}
	}
	subject := spec.GetSubject()
	if subject.GetAllIdentities() {
		if !resolution.AllIdentities(subject) || p.IdentityUID.Valid || p.IdentityOwned || binding.GetLabels()[resolution.IdentityUIDLabel] != "" {
			return nil, fmt.Errorf("binding %q must have only the allIdentities subject and no owner", p.Name)
		}
	} else if identity := subject.GetIdentity(); !p.IdentityUID.Valid {
		return nil, fmt.Errorf("binding %q needs an Identity or allIdentities subject", p.Name)
	} else if !uidPin(identity.GetName(), identity.GetUid()) || identity.GetUid() != p.IdentityUID.UUID.String() {
		return nil, fmt.Errorf("binding %q subject is not pinned to Identity %s", p.Name, p.IdentityUID.UUID)
	}
	for _, condition := range binding.GetStatus().GetConditions() {
		switch condition.GetType() {
		case "EgressReady", "ActionsReady":
			return nil, fmt.Errorf("binding %q has retired condition %q", p.Name, condition.GetType())
		}
	}
	if expires := spec.GetExpiresAt(); expires != nil {
		return new(expires.AsTime()), nil
	}
	return nil, nil
}

func uidPin(name, uid string) bool {
	return name == "" && canonicaluuid.Valid(uid)
}

// Insert puts a new record of this name under the UID that the caller chose.
func (p *PolicyTx) Insert(record *PolicyRecord) error {
	return p.write(record, true)
}

func (p *PolicyTx) Update(record *PolicyRecord) error {
	return p.write(record, false)
}

func (p *PolicyTx) write(record *PolicyRecord, insert bool) error {
	expires, err := record.checkBinding()
	if err != nil {
		return err
	}
	truncateToMicroseconds(*record)
	stored, err := record.storedProto()
	if err != nil {
		return err
	}
	revision, err := p.nextRevision()
	if err != nil {
		return err
	}
	written := *record
	written.Revision = revision
	if err := p.writeTable(written, insert); err != nil {
		return err
	}
	// CLEANUP(added 2026-12-31): stop writing policy_object once no replica of the release before this one serves
	//   (its compatibility cut): those check policy_object's rows on every write. Nothing reads it, and a replica
	//   of the release after this one leaves it stale, so these writes check nothing.
	params := sqlcdb.InsertPolicyParams{
		Kind: string(record.Kind), Name: record.Name, UID: record.UID, Revision: revision,
		IdentityUID:   ownerID(record.IdentityUID),
		IdentityOwned: record.IdentityOwned, BindingExpiresAt: expires, Record: stored,
	}
	if insert {
		err = p.q.InsertPolicy(p.ctx, params)
	} else {
		err = p.q.UpdatePolicy(p.ctx, sqlcdb.UpdatePolicyParams(params))
	}
	if err != nil {
		return err
	}
	record.Revision = revision
	return nil
}

func (p *PolicyTx) Delete(record PolicyRecord) error {
	if _, err := p.nextRevision(); err != nil {
		return err
	}
	if err := expectPolicyWrite(p.deleteTable(record)); err != nil {
		return err
	}
	return p.q.DeletePolicy(p.ctx, string(record.Kind), record.Name, record.UID)
}

func expectPolicyWrite(result int64, err error) error {
	if err != nil {
		return err
	}
	if result != 1 {
		return ErrPolicyChanged
	}
	return err
}

func (s *Store) PolicyRevision(ctx context.Context) (int64, error) {
	return sqlcdb.New(s.db).PolicyRevision(ctx)
}

type PolicyCreateKey struct {
	Caller, Key string
}

// PolicyCreatedBy reads only the still-live UID created by this caller's exact key.
func (s *Store) PolicyCreatedBy(ctx context.Context, kind PolicyKind, name string, key PolicyCreateKey) (record PolicyRecord, err error) {
	err = s.read(ctx, func(r tableReads) error {
		created, err := r.q.PolicyKey(ctx, sqlcdb.PolicyKeyParams{Kind: string(kind), Name: name, Caller: key.Caller, Key: key.Key})
		if errors.Is(err, sql.ErrNoRows) {
			return ErrPolicyNotFound
		}
		if err != nil {
			return err
		}
		record, err = r.byUID(kind, created.RecordUID)
		return err
	})
	return
}

// CreatedByKey returns the exact record a keyed request created. The key survives
// deletion, so a retry cannot create again or return a same-named successor.
func (p *PolicyTx) CreatedByKey(kind PolicyKind, name string, key PolicyCreateKey, digest string) (PolicyRecord, bool, error) {
	var uid uuid.UUID
	var previousDigest string
	policyKeyRow, err := p.q.PolicyKey(p.ctx, sqlcdb.PolicyKeyParams{
		Kind:   string(kind),
		Name:   name,
		Caller: key.Caller,
		Key:    key.Key,
	})
	previousDigest, uid = policyKeyRow.Digest, policyKeyRow.RecordUID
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
	return p.q.InsertPolicyKey(p.ctx, sqlcdb.InsertPolicyKeyParams{
		Kind:      string(record.Kind),
		Name:      record.Name,
		Caller:    key.Caller,
		Key:       key.Key,
		Digest:    digest,
		RecordUID: record.UID,
	})
}

// BindingsNamingSet returns the names of the PolicyBindings that reference the PolicySet uid. Under the policy
// lock no binding can start naming it before the transaction ends.
func (p *PolicyTx) BindingsNamingSet(uid uuid.UUID) ([]string, error) {
	return p.q.BindingsNamingSet(p.ctx, uid)
}

// PolicyReferencesError lists active external bindings that prevent an Identity's deletion.
type PolicyReferencesError struct{ Names []string }

func (e *PolicyReferencesError) Error() string {
	return fmt.Sprintf("Identity is referenced by PolicyBindings %v", e.Names)
}

func (p *PolicyTx) deleteIdentityBindings(uid uuid.UUID, validateOnly bool) error {
	names, err := p.q.UnownedIdentityBindings(p.ctx, &uid)
	if err != nil {
		return err
	}
	if len(names) != 0 {
		return &PolicyReferencesError{Names: names}
	}
	if validateOnly {
		return nil
	}
	if err := p.q.DeleteOwned(p.ctx, &uid); err != nil {
		return err
	}
	deleted, err := p.q.DeleteOwnedPolicyBindings(p.ctx, &uid)
	if err != nil || deleted == 0 {
		return err
	}
	if _, err := p.nextRevision(); err != nil {
		return err
	}
	return postgres.Notify(p.ctx, p.tx, PoliciesChannel, "")
}
