package identitystore

import (
	"fmt"

	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/sqlcdb"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// writeTable writes record to its kind's table, the shape that replaces policy_object, after the policy_object
// write that gave it its revision.
func (p *PolicyTx) writeTable(record PolicyRecord) error {
	switch stored := record.Proto.(type) {
	case *recordspb.PolicySet:
		spec, err := proto.Marshal(stored.GetSpec())
		if err != nil {
			return err
		}
		return p.q.UpsertPolicySet(p.ctx, sqlcdb.UpsertPolicySetParams{
			UID: record.UID, Name: record.Name, Revision: record.Revision, Generation: stored.GetGeneration(), Spec: spec,
		})
	case *recordspb.EgressCredential:
		spec, err := proto.Marshal(stored.GetSpec())
		if err != nil {
			return err
		}
		return p.q.UpsertEgressCredential(p.ctx, sqlcdb.UpsertEgressCredentialParams{
			UID: record.UID, Name: record.Name, Revision: record.Revision, Generation: stored.GetGeneration(), Spec: spec,
		})
	case *recordspb.PolicyBinding:
		return p.writeBindingTables(record, stored)
	}
	return fmt.Errorf("store %s %q: record proto is %T", record.Kind, record.Name, record.Proto)
}

func (p *PolicyTx) writeBindingTables(record PolicyRecord, binding *recordspb.PolicyBinding) error {
	spec := binding.GetSpec()
	row := sqlcdb.UpsertPolicyBindingParams{
		UID: record.UID, Name: record.Name, Revision: record.Revision, Generation: binding.GetGeneration(),
		IdentityUID: ownerID(record.IdentityUID), AllIdentities: spec.GetSubject().GetAllIdentities(),
		IdentityOwned: record.IdentityOwned,
	}
	if expires := spec.GetExpiresAt(); expires != nil {
		row.ExpiresAt = new(expires.AsTime())
	}
	if grant := binding.GetGrant(); grant != nil {
		row.GrantIdempotencyKey, row.GrantRequestDigest = new(grant.GetIdempotencyKey()), new(grant.GetRequestDigest())
	}
	if err := p.q.UpsertPolicyBinding(p.ctx, row); err != nil {
		return err
	}
	if err := p.q.ClearPolicyBindingSets(p.ctx, record.UID); err != nil {
		return err
	}
	for i, ref := range spec.GetPolicySetRefs() {
		uid, err := uuid.Parse(ref.GetUid())
		if err != nil {
			return fmt.Errorf("store PolicyBinding %q set reference %d: %w", record.Name, i, err)
		}
		if err := p.q.InsertPolicyBindingSet(p.ctx, record.UID, int32(i), uid); err != nil {
			return err
		}
	}
	if err := p.q.ClearPolicyBindingConditions(p.ctx, record.UID); err != nil {
		return err
	}
	for _, condition := range binding.GetStatus().GetConditions() {
		if condition.GetLastTransitionTime() == nil {
			return fmt.Errorf("store PolicyBinding %q condition %q: no transition time", record.Name, condition.GetType())
		}
		if err := p.q.InsertPolicyBindingCondition(p.ctx, sqlcdb.InsertPolicyBindingConditionParams{
			BindingUID: record.UID, Type: condition.GetType(), Status: condition.GetStatus(), Reason: []byte(condition.GetReason()),
			Message: []byte(condition.GetMessage()), ObservedGeneration: condition.GetObservedGeneration(),
			LastTransitionTime: condition.GetLastTransitionTime().AsTime(),
		}); err != nil {
			return err
		}
	}
	return nil
}

// deleteTable removes a record from its kind's table. A binding's references and conditions go with it.
func (p *PolicyTx) deleteTable(record PolicyRecord) error {
	switch record.Kind {
	case Set:
		return p.q.DeletePolicySet(p.ctx, record.UID)
	case Credential:
		return p.q.DeleteEgressCredential(p.ctx, record.UID)
	case Binding:
		return p.q.DeletePolicyBinding(p.ctx, record.UID)
	}
	return fmt.Errorf("delete %s %q: no table", record.Kind, record.Name)
}

// truncateToMicroseconds keeps a binding's times at the precision PostgreSQL stores, so that both shapes hold
// the same instant.
func truncateToMicroseconds(record PolicyRecord) {
	binding, ok := record.Proto.(*recordspb.PolicyBinding)
	if !ok {
		return
	}
	truncate := func(t *timestamppb.Timestamp) {
		if t != nil {
			t.Nanos -= t.Nanos % 1000
		}
	}
	truncate(binding.GetSpec().GetExpiresAt())
	for _, condition := range binding.GetStatus().GetConditions() {
		truncate(condition.GetLastTransitionTime())
	}
}
