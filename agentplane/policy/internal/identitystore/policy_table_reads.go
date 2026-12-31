package identitystore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
	"github.com/agentydragon/ducktape/agentplane/policy/grants"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/sqlcdb"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// tableReads reads records from the per-kind tables. A binding takes three queries, so run them in a snapshot
// transaction or in a policy transaction, which holds the lock every writer takes.
type tableReads struct {
	ctx context.Context
	q   *sqlcdb.Queries
}

// LiveIdentityBindings returns a page in binding-name order, with the current names of its pinned sets.
// Liveness, the binding rows and the set names are read in one snapshot.
func (s *Store) LiveIdentityBindings(ctx context.Context, uid uuid.UUID, afterName string, limit int32) (records []PolicyRecord, err error) {
	err = s.read(ctx, func(r tableReads) error {
		row, err := r.q.IdentityByUID(ctx, uid)
		if _, err := liveRecord(identityRow(row), err); err != nil {
			return err
		}
		rows, err := r.q.ListLiveIdentityBindings(ctx, uid, afterName, limit)
		if err != nil || len(rows) == 0 {
			return err
		}
		records, err = r.bindings(rows)
		if err != nil {
			return err
		}
		bindingUIDs := make([]uuid.UUID, len(rows))
		for i, row := range rows {
			bindingUIDs[i] = row.UID
		}
		names, err := r.q.BindingSetNames(ctx, bindingUIDs)
		if err != nil {
			return err
		}
		byUID := make(map[string]string, len(names))
		for _, name := range names {
			byUID[name.UID.String()] = name.Name
		}
		for _, record := range records {
			for _, ref := range record.Proto.(*recordspb.PolicyBinding).GetSpec().GetPolicySetRefs() {
				ref.Name = byUID[ref.GetUid()]
			}
		}
		return nil
	})
	return
}

func (r tableReads) byName(kind PolicyKind, name string) (PolicyRecord, error) {
	switch kind {
	case Set:
		row, err := r.q.PolicySetByName(r.ctx, name)
		return found(err, func() (PolicyRecord, error) { return setRecord(row) })
	case Credential:
		row, err := r.q.EgressCredentialByName(r.ctx, name)
		return found(err, func() (PolicyRecord, error) { return credentialRecord(row) })
	case Binding:
		row, err := r.q.PolicyBindingByName(r.ctx, name)
		return found(err, func() (PolicyRecord, error) { return r.binding(row) })
	}
	return PolicyRecord{}, fmt.Errorf("read %s %q: no table", kind, name)
}

func (r tableReads) byUID(kind PolicyKind, uid uuid.UUID) (PolicyRecord, error) {
	switch kind {
	case Set:
		row, err := r.q.PolicySetByUID(r.ctx, uid)
		return found(err, func() (PolicyRecord, error) { return setRecord(row) })
	case Credential:
		row, err := r.q.EgressCredentialByUID(r.ctx, uid)
		return found(err, func() (PolicyRecord, error) { return credentialRecord(row) })
	case Binding:
		row, err := r.q.PolicyBindingByUID(r.ctx, uid)
		return found(err, func() (PolicyRecord, error) { return r.binding(row) })
	}
	return PolicyRecord{}, fmt.Errorf("read %s %s: no table", kind, uid)
}

// all reads every record of kind, ordered by name.
func (r tableReads) all(kind PolicyKind) ([]PolicyRecord, error) {
	switch kind {
	case Set:
		rows, err := r.q.ListPolicySets(r.ctx)
		return each(rows, err, setRecord)
	case Credential:
		rows, err := r.q.ListEgressCredentials(r.ctx)
		return each(rows, err, credentialRecord)
	case Binding:
		rows, err := r.q.ListPolicyBindings(r.ctx)
		if err != nil {
			return nil, err
		}
		return r.bindings(rows)
	}
	return nil, fmt.Errorf("read %s: no table", kind)
}

func found(err error, read func() (PolicyRecord, error)) (PolicyRecord, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return PolicyRecord{}, ErrPolicyNotFound
	}
	if err != nil {
		return PolicyRecord{}, err
	}
	return read()
}

func each[Row any](rows []Row, err error, read func(Row) (PolicyRecord, error)) ([]PolicyRecord, error) {
	if err != nil {
		return nil, err
	}
	records := make([]PolicyRecord, 0, len(rows))
	for _, row := range rows {
		record, err := read(row)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, nil
}

func setRecord(row sqlcdb.PolicySet) (PolicyRecord, error) {
	set := &recordspb.PolicySet{Generation: row.Generation, Spec: &resourcepb.PolicySetSpec{}}
	if err := proto.Unmarshal(row.Spec, set.Spec); err != nil {
		return PolicyRecord{}, fmt.Errorf("read PolicySet %q: %w", row.Name, err)
	}
	if err := checkSetSpec(row.Name, set.Spec); err != nil {
		return PolicyRecord{}, err
	}
	return PolicyRecord{Kind: Set, Name: row.Name, UID: row.UID, Revision: row.Revision, Proto: set}, nil
}

// checkSetSpec refuses a PolicySet whose grants this binary cannot enforce as written.
func checkSetSpec(name string, spec *resourcepb.PolicySetSpec) error {
	if len(spec.GetGrants()) == 0 || len(spec.ProtoReflect().GetUnknown()) != 0 {
		return fmt.Errorf("read PolicySet %q: invalid grant encoding", name)
	}
	for _, grant := range spec.GetGrants() {
		if err := grants.Check(grant); err != nil {
			return fmt.Errorf("read PolicySet %q: %w", name, err)
		}
	}
	return nil
}

func credentialRecord(row sqlcdb.EgressCredential) (PolicyRecord, error) {
	credential := &recordspb.EgressCredential{Generation: row.Generation, Spec: &policypb.EgressCredentialSpec{}}
	if err := proto.Unmarshal(row.Spec, credential.Spec); err != nil {
		return PolicyRecord{}, fmt.Errorf("read EgressCredential %q: %w", row.Name, err)
	}
	return PolicyRecord{Kind: Credential, Name: row.Name, UID: row.UID, Revision: row.Revision, Proto: credential}, nil
}

func (r tableReads) binding(row sqlcdb.PolicyBinding) (PolicyRecord, error) {
	records, err := r.bindings([]sqlcdb.PolicyBinding{row})
	if err != nil {
		return PolicyRecord{}, err
	}
	return records[0], nil
}

// bindings reads binding rows with their PolicySet references and conditions.
func (r tableReads) bindings(rows []sqlcdb.PolicyBinding) ([]PolicyRecord, error) {
	uids := make([]uuid.UUID, len(rows))
	for i, row := range rows {
		uids[i] = row.UID
	}
	setRows, err := r.q.PolicyBindingSets(r.ctx, uids)
	if err != nil {
		return nil, err
	}
	sets := map[uuid.UUID][]*resourcepb.SetReference{}
	for _, set := range setRows {
		sets[set.BindingUID] = append(sets[set.BindingUID], &resourcepb.SetReference{Uid: set.SetUID.String()})
	}
	conditionRows, err := r.q.PolicyBindingConditions(r.ctx, uids)
	if err != nil {
		return nil, err
	}
	conditions := map[uuid.UUID][]*resourcepb.Condition{}
	for _, c := range conditionRows {
		conditions[c.BindingUID] = append(conditions[c.BindingUID], &resourcepb.Condition{
			Type: c.Type, Status: c.Status, Reason: string(c.Reason), Message: string(c.Message),
			ObservedGeneration: c.ObservedGeneration, LastTransitionTime: timestamppb.New(c.LastTransitionTime),
		})
	}
	return each(rows, nil, func(row sqlcdb.PolicyBinding) (PolicyRecord, error) {
		return bindingRecord(row, sets[row.UID], conditions[row.UID])
	})
}

func bindingRecord(row sqlcdb.PolicyBinding, sets []*resourcepb.SetReference, conditions []*resourcepb.Condition) (PolicyRecord, error) {
	binding := &recordspb.PolicyBinding{Generation: row.Generation, Spec: &resourcepb.PolicyBindingSpec{PolicySetRefs: sets}}
	record := PolicyRecord{Kind: Binding, Name: row.Name, UID: row.UID, Revision: row.Revision, Proto: binding, IdentityOwned: row.IdentityOwned}
	if row.AllIdentities {
		binding.Spec.Subject = &resourcepb.Subject{Selector: &resourcepb.Subject_AllIdentities{AllIdentities: true}}
	} else {
		record.IdentityUID = uuid.NullUUID{UUID: *row.IdentityUID, Valid: true}
		binding.Spec.Subject = &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: row.IdentityUID.String()}}}
	}
	if row.IdentityOwned {
		binding.Labels = map[string]string{resolution.IdentityUIDLabel: row.IdentityUID.String()}
	}
	if row.ExpiresAt != nil {
		binding.Spec.ExpiresAt = timestamppb.New(*row.ExpiresAt)
	}
	if row.GrantIdempotencyKey != nil {
		binding.Grant = &recordspb.KeyedRequest{IdempotencyKey: *row.GrantIdempotencyKey, RequestDigest: *row.GrantRequestDigest}
	}
	if len(conditions) != 0 {
		binding.Status = &resourcepb.Status{Conditions: conditions}
	}
	if err := grants.CheckBinding(binding.Spec); err != nil {
		return PolicyRecord{}, fmt.Errorf("read PolicyBinding %q: %w", row.Name, err)
	}
	return record, nil
}
