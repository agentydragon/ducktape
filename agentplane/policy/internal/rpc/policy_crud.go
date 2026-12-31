package rpc

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/action_service/approval"
	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/adminaccess/adminrule"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
	"github.com/agentydragon/ducktape/agentplane/policy/client/routeaccess/routerule"
	"github.com/agentydragon/ducktape/agentplane/policy/client/sessionaccess/sessionrule"
	"github.com/agentydragon/ducktape/agentplane/policy/grants"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"github.com/google/uuid"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"k8s.io/apimachinery/pkg/util/validation"
)

var errPolicyDatabaseRequired = status.Error(codes.Unimplemented, "PostgreSQL policy store is required")

func checkedPolicyName(name string) error {
	if len(validation.IsDNS1123Subdomain(name)) != 0 {
		return status.Error(codes.InvalidArgument, "policy name must be a DNS subdomain")
	}
	return nil
}

func (s *Service) policyCreateKey(ctx context.Context, key string) (identitystore.PolicyCreateKey, error) {
	if utf8.RuneCountInString(key) > maxIdempotencyKeyLength {
		return identitystore.PolicyCreateKey{}, status.Errorf(codes.InvalidArgument, "idempotency key must be 1 to %d characters", maxIdempotencyKeyLength)
	}
	caller, _, err := s.policyWriter(ctx)
	if err != nil {
		return identitystore.PolicyCreateKey{}, err
	}
	// Keep the Action Service's receipt namespace across the execution profile change.
	return identitystore.PolicyCreateKey{Caller: caller.SPIFFEID, Key: key}, nil
}

func (s *Service) readPolicy(ctx context.Context, kind identitystore.PolicyKind, name, key string) (identitystore.PolicyRecord, error) {
	if err := s.requireRecordReader(ctx); err != nil {
		return identitystore.PolicyRecord{}, err
	}
	if err := checkedPolicyName(name); err != nil {
		return identitystore.PolicyRecord{}, err
	}
	if s.policies == nil {
		return identitystore.PolicyRecord{}, errPolicyDatabaseRequired
	}
	if key == "" {
		return s.policies.Policy(ctx, kind, name)
	}
	created, err := s.policyCreateKey(ctx, key)
	if err != nil {
		return identitystore.PolicyRecord{}, err
	}
	return s.policies.PolicyCreatedBy(ctx, kind, name, created)
}

func (s *Service) GetPolicySet(ctx context.Context, request *policypb.GetPolicySetRequest) (*policypb.GetPolicySetResponse, error) {
	record, err := s.readPolicy(ctx, identitystore.Set, request.GetName(), request.GetCreateIdempotencyKey())
	if err != nil {
		return nil, policyError(ctx, err)
	}
	message, err := setMessage(record, s.namespace)
	return &policypb.GetPolicySetResponse{PolicySet: message}, policyError(ctx, err)
}

// ResolvePolicySetReferences returns only the identities needed to pin a binding's named PolicySets.
func (s *Service) ResolvePolicySetReferences(ctx context.Context, request *policypb.ResolvePolicySetReferencesRequest) (*policypb.ResolvePolicySetReferencesResponse, error) {
	if err := s.requireRecordReader(ctx); err != nil {
		return nil, err
	}
	names := request.GetNames()
	for _, name := range names {
		if err := checkedPolicyName(name); err != nil {
			return nil, err
		}
	}
	response := &policypb.ResolvePolicySetReferencesResponse{}
	if len(names) == 0 {
		return response, nil
	}
	references, err := s.policies.PolicySetReferences(ctx, names)
	if err != nil {
		return nil, policyError(ctx, err)
	}
	uids := make(map[string]string, len(references))
	for _, reference := range references {
		uids[reference.Name] = reference.UID.String()
	}
	response.PolicySetIdentities = make([]*policypb.PolicyResourceIdentity, 0, len(names))
	for _, name := range names {
		uid := uids[name]
		if uid == "" {
			return nil, status.Error(codes.NotFound, "policy record not found")
		}
		response.PolicySetIdentities = append(response.PolicySetIdentities, &policypb.PolicyResourceIdentity{
			Namespace: s.namespace, Name: name, Uid: uid,
		})
	}
	return response, nil
}

func (s *Service) GetPolicyBinding(ctx context.Context, request *policypb.GetPolicyBindingRequest) (*policypb.GetPolicyBindingResponse, error) {
	record, err := s.readPolicy(ctx, identitystore.Binding, request.GetName(), request.GetCreateIdempotencyKey())
	if err != nil {
		return nil, policyError(ctx, err)
	}
	message, err := PolicyBindingMessage(record, s.namespace)
	return &policypb.GetPolicyBindingResponse{Binding: message}, policyError(ctx, err)
}

func (s *Service) ListPolicyBindings(ctx context.Context, request *policypb.ListPolicyBindingsRequest) (*policypb.ListPolicyBindingsResponse, error) {
	if err := s.requireRecordReader(ctx); err != nil {
		return nil, err
	}
	uid, err := uuid.Parse(request.GetIdentityUid())
	if err != nil {
		return nil, status.Error(codes.Internal, "convert validated Identity UID")
	}
	limit := request.GetPageSize()
	if limit == 0 {
		limit = 50
	}
	records, err := s.policies.LiveIdentityBindings(ctx, uid, request.GetAfterName(), int32(limit+1))
	if err != nil {
		return nil, policyError(ctx, err)
	}
	response := &policypb.ListPolicyBindingsResponse{}
	if uint32(len(records)) > limit {
		records = records[:limit]
		response.NextAfterName = records[len(records)-1].Name
	}
	for _, record := range records {
		binding, err := PolicyBindingMessage(record, s.namespace)
		if err != nil {
			return nil, policyError(ctx, err)
		}
		response.Bindings = append(response.Bindings, binding)
	}
	return response, nil
}

func (s *Service) CreatePolicySet(ctx context.Context, request *policypb.CreatePolicySetRequest) (*policypb.CreatePolicySetResponse, error) {
	if err := s.requirePolicyWriter(ctx); err != nil {
		return nil, err
	}
	canonical := proto.CloneOf(request.GetSpec())
	if err := checkedPolicySet(request.GetName(), canonical); err != nil {
		return nil, err
	}
	stored := &recordspb.PolicySet{Generation: 1, Spec: canonical}
	// Hash the submitted grants before pinning references. For receipts from
	// before the digest change, recover by keyed Get; never reuse a mismatched key.
	record, err := createPolicy(ctx, s, identitystore.Set, request.GetName(), stored, canonical, request.GetIdempotencyKey())
	if err != nil {
		return nil, err
	}
	message, err := setMessage(record, s.namespace)
	return &policypb.CreatePolicySetResponse{PolicySet: message}, policyError(ctx, err)
}

func (s *Service) CreatePolicyBinding(ctx context.Context, request *policypb.CreatePolicyBindingRequest) (*policypb.CreatePolicyBindingResponse, error) {
	if err := s.requirePolicyWriter(ctx); err != nil {
		return nil, err
	}
	if err := checkedPolicyBinding(request.GetName(), request.GetSpec()); err != nil {
		return nil, err
	}
	stored := &recordspb.PolicyBinding{Generation: 1, Spec: proto.CloneOf(request.GetSpec())}
	record, err := createPolicy(ctx, s, identitystore.Binding, request.GetName(), stored, request.GetSpec(), request.GetIdempotencyKey())
	if err != nil {
		return nil, err
	}
	message, err := PolicyBindingMessage(record, s.namespace)
	return &policypb.CreatePolicyBindingResponse{Binding: message}, policyError(ctx, err)
}

// createPolicy pins the references of stored, then inserts it. spec is the request digested for
// a keyed create, before any pin changes stored.
func createPolicy(ctx context.Context, s *Service, kind identitystore.PolicyKind, name string, stored, spec proto.Message, key string) (record identitystore.PolicyRecord, err error) {
	if s.policies == nil {
		return record, errPolicyDatabaseRequired
	}
	keyed, err := keyedRequest(key, spec)
	if err != nil {
		return record, err
	}
	var createKey identitystore.PolicyCreateKey
	if keyed != nil {
		createKey, err = s.policyCreateKey(ctx, key)
		if err != nil {
			return record, err
		}
	}
	err = s.policies.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
		if keyed != nil {
			past, found, err := tx.CreatedByKey(kind, name, createKey, keyed.Digest)
			if found || err != nil {
				record = past
				return err
			}
		}
		if err := pinReferences(tx, stored, nil); err != nil {
			return err
		}
		record = newRecord(kind, name, stored)
		if err := recordPinnedSubject(&record); err != nil {
			return err
		}
		if err := tx.Insert(&record); err != nil {
			return err
		}
		if keyed != nil {
			return tx.RecordCreateKey(record, createKey, keyed.Digest)
		}
		return nil
	})
	return record, policyError(ctx, err)
}

func (s *Service) UpdatePolicySet(ctx context.Context, request *policypb.UpdatePolicySetRequest) (*policypb.UpdatePolicySetResponse, error) {
	if err := s.requirePolicyWriter(ctx); err != nil {
		return nil, err
	}
	name, err := s.recordName(ctx, identitystore.Set, request.GetName(), request.GetRecordUid())
	if err != nil {
		return nil, err
	}
	canonical := proto.CloneOf(request.GetSpec())
	if err := checkedPolicySet(name, canonical); err != nil {
		return nil, err
	}
	desired := &recordspb.PolicySet{Spec: canonical}
	record, err := updatePolicy(ctx, s, identitystore.Set, name, request.GetRecordUid(), desired, func(current *recordspb.PolicySet) (bool, error) {
		changed := !proto.Equal(current.GetSpec(), desired.GetSpec())
		current.Spec = desired.GetSpec()
		return changed, nil
	})
	if err != nil {
		return nil, err
	}
	message, err := setMessage(record, s.namespace)
	return &policypb.UpdatePolicySetResponse{PolicySet: message}, policyError(ctx, err)
}

func (s *Service) UpdatePolicyBinding(ctx context.Context, request *policypb.UpdatePolicyBindingRequest) (*policypb.UpdatePolicyBindingResponse, error) {
	if err := s.requirePolicyWriter(ctx); err != nil {
		return nil, err
	}
	name, err := s.recordName(ctx, identitystore.Binding, request.GetName(), request.GetRecordUid())
	if err != nil {
		return nil, err
	}
	if err := checkedPolicyBinding(name, request.GetSpec()); err != nil {
		return nil, err
	}
	desired := &recordspb.PolicyBinding{Spec: proto.CloneOf(request.GetSpec())}
	record, err := updatePolicy(ctx, s, identitystore.Binding, name, request.GetRecordUid(), desired, func(current *recordspb.PolicyBinding) (bool, error) {
		if current.GetLabels()[resolution.IdentityUIDLabel] != "" &&
			!proto.Equal(current.GetSpec().GetSubject(), desired.GetSpec().GetSubject()) {
			return false, status.Error(codes.FailedPrecondition, "an owned grant cannot change its subject")
		}
		changed := !proto.Equal(current.GetSpec(), desired.GetSpec())
		current.Spec = desired.GetSpec()
		return changed, nil
	})
	if err != nil {
		return nil, err
	}
	message, err := PolicyBindingMessage(record, s.namespace)
	return &policypb.UpdatePolicyBindingResponse{Binding: message}, policyError(ctx, err)
}

// updatePolicy pins the references of desired against the stored record of name, then lets apply
// edit that record. apply reports whether the spec changed, which starts a new generation.
func updatePolicy[M storedPolicy](ctx context.Context, s *Service, kind identitystore.PolicyKind, name, recordUID string, desired M, apply func(M) (bool, error)) (record identitystore.PolicyRecord, err error) {
	if s.policies == nil {
		return record, errPolicyDatabaseRequired
	}
	expected, err := parseRecordUID(recordUID)
	if err != nil {
		return record, err
	}
	err = s.policies.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
		record, err = tx.Policy(kind, name)
		if err != nil {
			return err
		}
		if record.UID != expected {
			return identitystore.ErrPolicyChanged
		}
		current, err := storedAs[M](record)
		if err != nil {
			return err
		}
		if err := pinReferences(tx, desired, current); err != nil {
			return err
		}
		if set, ok := any(desired).(*recordspb.PolicySet); ok && hasAdminGrant(set.GetSpec()) {
			ineligible, err := tx.HasIneligibleAdminBinding(record.UID)
			if err != nil {
				return err
			}
			if ineligible {
				return status.Error(codes.FailedPrecondition, "a PolicySet with admin grants may be bound only to Identities with an OIDC login")
			}
		}
		changed, err := apply(current)
		if err != nil || !changed {
			return err
		}
		nextGeneration(current)
		if err := recordPinnedSubject(&record); err != nil {
			return err
		}
		return tx.Update(&record)
	})
	return record, policyError(ctx, err)
}

// pinReferences pins the references of desired, a new record or the replacement of previous.
func pinReferences(tx *identitystore.PolicyTx, desired, previous proto.Message) error {
	switch stored := desired.(type) {
	case *recordspb.PolicySet:
		old, editing := previous.(*recordspb.PolicySet)
		for _, rule := range stored.GetSpec().GetGrants() {
			if target := rule.GetSession().GetTargetIdentity(); target.GetName() != "" {
				uid, err := uuid.Parse(target.GetUid())
				if err != nil || uid == uuid.Nil {
					return status.Error(codes.InvalidArgument, "invalid session target Identity UID")
				}
				if _, err := tx.Identity(target.GetName(), uid); err != nil {
					return err
				}
				target.Name = ""
			}
		}
		if err := pinEnvironmentIdentities(tx, stored.GetSpec(), editing); err != nil {
			return err
		}
		err := tx.CheckPolicySetCredentials(stored.GetSpec(), old.GetSpec())
		if errors.Is(err, identitystore.ErrCredentialReference) {
			return status.Error(codes.FailedPrecondition, err.Error())
		}
		return err
	case *recordspb.PolicyBinding:
		_, editing := previous.(*recordspb.PolicyBinding)
		if err := pinBinding(tx, stored.GetSpec(), editing); err != nil {
			return err
		}
		return omitBindingNames(stored.GetSpec())
	}
	return nil
}

// Names are authoring inputs. Never infer an existing rule's Identity
// from a name after its original target has been replaced.
func pinEnvironmentIdentities(tx *identitystore.PolicyTx, spec *resourcepb.PolicySetSpec, editing bool) error {
	for _, rule := range spec.GetGrants() {
		for _, selector := range rule.GetEnvironment().GetEnvironments() {
			// A Environment target is pinned by UID alone; its name is authoring
			// residue, as with bound identities below.
			if target := selector.GetEnvironment(); target != nil {
				if target.GetUid() == "" {
					return status.Error(codes.FailedPrecondition, "supply the Environment UID explicitly")
				}
				target.Name = ""
			}
			b := selector.GetBoundIdentity()
			if b == nil || b.GetSelf() {
				continue
			}
			if editing && b.GetUid() == "" {
				return status.Error(codes.FailedPrecondition, "supply the bound Identity UID explicitly")
			}
			expected := uuid.Nil
			if b.GetUid() != "" {
				var err error
				expected, err = uuid.Parse(b.GetUid())
				if err != nil || expected == uuid.Nil {
					return status.Error(codes.InvalidArgument, "invalid bound Identity UID")
				}
			}
			if b.GetName() == "" {
				if err := tx.LockIdentityUID(expected); err != nil {
					return err
				}
				continue
			}
			uid, err := tx.Identity(b.GetName(), expected)
			if err != nil {
				return err
			}
			b.Name, b.Uid = "", uid.String()
		}
	}
	return nil
}

// Resolve authoring names only on creation. Edits must supply explicit
// pins; never infer the target of an old permission from a current name.
func pinBinding(tx *identitystore.PolicyTx, spec *resourcepb.PolicyBindingSpec, editing bool) error {
	hasLogin := false
	if subject := spec.GetSubject().GetIdentity(); subject != nil {
		if editing && subject.GetUid() == "" {
			return status.Error(codes.FailedPrecondition, "supply the subject Identity UID explicitly")
		}
		uid := uuid.Nil
		if subject.GetUid() != "" {
			var err error
			uid, err = uuid.Parse(subject.GetUid())
			if err != nil || uid == uuid.Nil {
				return status.Error(codes.InvalidArgument, "invalid subject Identity UID")
			}
		}
		var err error
		if subject.GetName() != "" {
			uid, err = tx.Identity(subject.GetName(), uid)
			if err != nil {
				return err
			}
		}
		hasLogin, err = tx.HasOIDCLogin(uid)
		if err != nil {
			return err
		}
		subject.Uid = uid.String()
	}
	return pinBindingSets(tx, spec.GetPolicySetRefs(), editing, hasLogin)
}

func pinBindingSets(tx *identitystore.PolicyTx, refs []*resourcepb.SetReference, editing, hasLogin bool) error {
	requested := make(map[string]string, len(refs))
	for _, ref := range refs {
		name, want := ref.GetName(), ref.GetUid()
		if editing && want == "" {
			return status.Error(codes.FailedPrecondition, "supply PolicySet UIDs explicitly")
		}
		var set identitystore.PolicyRecord
		var err error
		if name == "" {
			uid, err := parseRecordUID(want)
			if err != nil {
				return err
			}
			set, err = tx.PolicyByUID(identitystore.Set, uid)
			if err != nil {
				return err
			}
		} else {
			if other, seen := requested[name]; seen && other != want {
				return status.Errorf(codes.InvalidArgument, "conflicting UIDs for set %q", name)
			}
			requested[name] = want
			set, err = tx.Policy(identitystore.Set, name)
			if err != nil {
				return err
			}
			if want != "" && want != set.UID.String() {
				return identitystore.ErrPolicyChanged
			}
		}
		policySet, err := storedAs[*recordspb.PolicySet](set)
		if err != nil {
			return err
		}
		if !hasLogin && hasAdminGrant(policySet.GetSpec()) {
			return status.Error(codes.FailedPrecondition, "admin grants require an Identity subject with an OIDC login")
		}
		ref.Name, ref.Uid = "", set.UID.String()
	}
	return nil
}

func hasAdminGrant(spec *resourcepb.PolicySetSpec) bool {
	return slices.ContainsFunc(spec.GetGrants(), adminrule.Matches)
}

// recordPinnedSubject keeps the row's subject Identity column in step with its binding.
func recordPinnedSubject(record *identitystore.PolicyRecord) error {
	binding, ok := record.Proto.(*recordspb.PolicyBinding)
	subject := binding.GetSpec().GetSubject().GetIdentity()
	if !ok || subject == nil {
		record.IdentityUID = uuid.NullUUID{}
		return nil
	}
	uid, err := parseRecordUID(subject.GetUid())
	if err != nil {
		return err
	}
	record.IdentityUID = uuid.NullUUID{UUID: uid, Valid: true}
	return nil
}

func (s *Service) DeletePolicySet(ctx context.Context, request *policypb.DeletePolicySetRequest) (*policypb.DeletePolicySetResponse, error) {
	if err := s.requirePolicyWriter(ctx); err != nil {
		return nil, err
	}
	if err := s.deletePolicy(ctx, identitystore.Set, request.GetName(), request.GetRecordUid()); err != nil {
		return nil, err
	}
	return &policypb.DeletePolicySetResponse{}, nil
}

func (s *Service) DeletePolicyBinding(ctx context.Context, request *policypb.DeletePolicyBindingRequest) (*policypb.DeletePolicyBindingResponse, error) {
	if err := s.requirePolicyWriter(ctx); err != nil {
		return nil, err
	}
	if err := s.deletePolicy(ctx, identitystore.Binding, request.GetName(), request.GetRecordUid()); err != nil {
		return nil, err
	}
	return &policypb.DeletePolicyBindingResponse{}, nil
}

func parseRecordUID(raw string) (uuid.UUID, error) {
	uid, err := uuid.Parse(raw)
	if err != nil || uid == uuid.Nil {
		return uuid.Nil, status.Error(codes.InvalidArgument, "record_uid must be a nonzero UUID")
	}
	return uid, nil
}

// recordName resolves a record by UID. A supplied name only confirms the
// incarnation the UID names; the transaction then rechecks the UID before
// changing the record.
func (s *Service) recordName(ctx context.Context, kind identitystore.PolicyKind, name, raw string) (string, error) {
	if s.policies == nil {
		return "", errPolicyDatabaseRequired
	}
	if _, err := parseRecordUID(raw); err != nil {
		// An unparsable UID with a name is a stale incarnation: return
		// the name and let the transaction's UID check refuse it.
		if name != "" {
			return name, nil
		}
		return "", err
	}
	record, err := s.policies.ReferencedSet(ctx, kind, raw)
	if err != nil {
		// A UID that names no record but a name that does is a stale
		// incarnation, not a missing record: return the name and let the
		// transaction's UID check refuse with ErrPolicyChanged.
		if name != "" && errors.Is(err, identitystore.ErrPolicyNotFound) {
			if _, nameErr := s.policies.Policy(ctx, kind, name); nameErr == nil {
				return name, nil
			}
		}
		return "", policyError(ctx, err)
	}
	if name != "" && record.Name != name {
		return "", policyError(ctx, identitystore.ErrPolicyChanged)
	}
	return record.Name, nil
}

func (s *Service) deletePolicy(ctx context.Context, kind identitystore.PolicyKind, name, recordUID string) error {
	if s.policies == nil {
		return errPolicyDatabaseRequired
	}
	name, err := s.recordName(ctx, kind, name, recordUID)
	if err != nil {
		return err
	}
	if err := checkedPolicyName(name); err != nil {
		return err
	}
	expected, err := parseRecordUID(recordUID)
	if err != nil {
		return err
	}
	err = s.policies.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
		record, err := tx.Policy(kind, name)
		if err != nil {
			return err
		}
		if record.UID != expected {
			return identitystore.ErrPolicyChanged
		}
		if kind == identitystore.Set {
			names, err := tx.BindingsNamingSet(record.UID)
			if err != nil {
				return err
			}
			if len(names) != 0 {
				return setReferencesError(names)
			}
		}
		return tx.Delete(record)
	})
	return policyError(ctx, err)
}

// setReferencesError refuses to delete a PolicySet that bindings still grant, naming them. The Crossplane provider
// retries the delete, so a declared set goes once its bindings do.
func setReferencesError(names []string) error {
	failure := &errdetails.PreconditionFailure{}
	for _, name := range names {
		failure.Violations = append(failure.Violations, &errdetails.PreconditionFailure_Violation{
			Type: "PolicyBinding", Subject: name, Description: "grants this PolicySet",
		})
	}
	refusal, err := status.New(codes.FailedPrecondition, "PolicySet is granted by PolicyBindings: "+strings.Join(names, ", ")).WithDetails(failure)
	if err != nil {
		return status.Errorf(codes.Internal, "PolicySet refusal could not be encoded: %v", err)
	}
	return refusal.Err()
}

func checkedPolicySet(name string, spec *resourcepb.PolicySetSpec) error {
	if err := checkedPolicyName(name); err != nil {
		return err
	}
	if spec == nil || len(spec.ProtoReflect().GetUnknown()) != 0 {
		return status.Error(codes.InvalidArgument, "unknown policy set fields")
	}
	return validateRules(spec.GetGrants())
}

func checkedPolicyBinding(name string, spec *resourcepb.PolicyBindingSpec) error {
	if err := checkedPolicyName(name); err != nil {
		return err
	}
	return validateBindingSpec(spec)
}

func validateBindingSpec(spec *resourcepb.PolicyBindingSpec) error {
	if err := grants.CheckBinding(spec); err != nil {
		return status.Error(codes.InvalidArgument, err.Error())
	}
	// Only the policy-manager CRUD methods accept a grant to all Identities.
	if !resolution.AllIdentities(spec.GetSubject()) {
		if err := validateSubject(spec.GetSubject()); err != nil {
			return err
		}
	}
	if expires := spec.GetExpiresAt(); expires != nil && expires.CheckValid() != nil {
		return status.Error(codes.InvalidArgument, "expires_at must be a valid timestamp")
	}
	refs := spec.GetPolicySetRefs()
	if len(refs) == 0 || slices.ContainsFunc(refs, func(ref *resourcepb.SetReference) bool { return ref.GetName() == "" && ref.GetUid() == "" }) {
		return status.Error(codes.InvalidArgument, "each PolicyBinding requires PolicySets identified by UID or name")
	}
	return nil
}

func validateSubject(subject *resourcepb.Subject) error {
	if identity := subject.GetIdentity(); identity.GetName() != "" || identity.GetUid() != "" {
		return nil
	}
	return status.Error(codes.InvalidArgument, "PolicyBinding subject must name only an Identity")
}

func validateRules(rules []*resourcepb.Grant) error {
	if len(rules) < 1 || len(rules) > 256 {
		return status.Error(codes.InvalidArgument, "a PolicySet needs 1 to 256 grants")
	}
	for i, rule := range rules {
		valid := false
		if err := grants.Check(rule); err != nil {
			return status.Errorf(codes.InvalidArgument, "grants[%d]: %v", i, err)
		}
		switch p := rule.GetPermission().(type) {
		case *resourcepb.Grant_Http, *resourcepb.Grant_Git, *resourcepb.Grant_Github, *resourcepb.Grant_Postgres:
			if _, err := resources.ParseRule(rule); err != nil {
				return status.Errorf(codes.InvalidArgument, "grants[%d]: %v", i, err)
			}
			valid = true
		case *resourcepb.Grant_AutoApprove:
			policy := p.AutoApprove
			if _, err := approval.Compile(policy, time.Second); err != nil {
				return status.Errorf(codes.InvalidArgument, "grants[%d].autoApprove: %v", i, err)
			}
			valid = true
		case *resourcepb.Grant_Session:
			if _, err := sessionrule.ParseRule(rule); err != nil {
				return status.Errorf(codes.InvalidArgument, "grants[%d].session: %v", i, err)
			}
			valid = true
		case *resourcepb.Grant_ReadStoragePoolInventory:
			valid = p.ReadStoragePoolInventory != nil
		case *resourcepb.Grant_LlmRoute:
			if _, err := routerule.ParseRule(rule); err != nil {
				return status.Errorf(codes.InvalidArgument, "grants[%d].llm_route: %v", i, err)
			}
			valid = true
		case *resourcepb.Grant_Admin:
			if _, err := adminrule.ParseRule(rule); err != nil {
				return status.Errorf(codes.InvalidArgument, "grants[%d].admin: %v", i, err)
			}
			valid = true
		case *resourcepb.Grant_Environment:
			if err := resolution.CheckEnvironment(p.Environment, true); err != nil {
				return status.Errorf(codes.InvalidArgument, "grants[%d].environment: %v", i, err)
			}
			// CLEANUP(added 2026-12-31): Drop this write gate after staging runs the
			// Environments and Dispatcher readers for both operations and the
			// installed Crossplane PolicySet CRD accepts them.
			for _, operation := range p.Environment.GetOperations() {
				if operation == resourcepb.EnvironmentAccess_OPERATION_CREATE || operation == resourcepb.EnvironmentAccess_OPERATION_DELETE {
					return status.Errorf(codes.InvalidArgument, "grants[%d].environment: %s is not enabled for PolicySet writes", i, operation)
				}
			}
			valid = true

		}
		if ref := grants.Credential(rule); ref != nil {
			valid = valid && canonicaluuid.Valid(ref.Uid)
		}
		if !valid {
			return status.Errorf(codes.InvalidArgument, "grants[%d]: invalid %T", i, rule.GetPermission())
		}
	}
	return nil
}
