package rpc

import (
	"context"
	"errors"
	"slices"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
	"github.com/agentydragon/ducktape/agentplane/policy/client/sessionaccess/sessionrule"
	"github.com/agentydragon/ducktape/agentplane/policy/grants"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
	"k8s.io/apimachinery/pkg/util/validation"
)

var errPolicyDatabaseRequired = status.Error(codes.Unimplemented, "PostgreSQL policy store is required")

func checkedPolicyName(name string) error {
	if len(validation.IsDNS1123Subdomain(name)) != 0 {
		return status.Error(codes.InvalidArgument, "policy name must be a DNS subdomain")
	}
	return nil
}

func policyCreateKey(ctx context.Context, key string) (identitystore.PolicyCreateKey, error) {
	if utf8.RuneCountInString(key) > maxIdempotencyKeyLength {
		return identitystore.PolicyCreateKey{}, status.Errorf(codes.InvalidArgument, "idempotency key must be 1 to %d characters", maxIdempotencyKeyLength)
	}
	admitted, err := auth.Admitted(ctx)
	if err != nil {
		return identitystore.PolicyCreateKey{}, err
	}
	caller, ok := admitted.(auth.ServiceAdmission)
	if !ok {
		return identitystore.PolicyCreateKey{}, status.Error(codes.Unauthenticated, "service caller required")
	}
	return identitystore.PolicyCreateKey{Caller: caller.Caller.SPIFFEID, Key: key}, nil
}

func (s *Service) readPolicy(ctx context.Context, kind identitystore.PolicyKind, name, key string) (identitystore.PolicyRecord, error) {
	if err := s.requireReader(ctx); err != nil {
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
	created, err := policyCreateKey(ctx, key)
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

func (s *Service) GetPolicyBinding(ctx context.Context, request *policypb.GetPolicyBindingRequest) (*policypb.GetPolicyBindingResponse, error) {
	record, err := s.readPolicy(ctx, identitystore.Binding, request.GetName(), request.GetCreateIdempotencyKey())
	if err != nil {
		return nil, policyError(ctx, err)
	}
	message, err := PolicyBindingMessage(record, s.namespace)
	return &policypb.GetPolicyBindingResponse{Binding: message}, policyError(ctx, err)
}

// canonicalPolicyRules translates the API discriminator before both validation
// and create idempotency hashing. Kubernetes and retained records use type.
func canonicalPolicyRules(spec *resourcepb.PolicySetSpec) (*resourcepb.PolicySetSpec, error) {
	legacy, err := grants.Legacy(spec)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	canonical := proto.CloneOf(legacy)
	for i, rule := range canonical.GetRules() {
		var tag string
		switch rule.GetKind() {
		case resourcepb.RuleKind_RULE_KIND_UNSPECIFIED:
			continue
		case resourcepb.RuleKind_RULE_KIND_EGRESS:
			tag = "egress"
		case resourcepb.RuleKind_RULE_KIND_ACTION_AUTO_APPROVE:
			tag = resolution.ActionAutoApproveRuleType
		case resourcepb.RuleKind_RULE_KIND_SESSION_INBOX_ACCESS:
			tag = "session_inbox_access"
		case resourcepb.RuleKind_RULE_KIND_SESSION_ACCESS:
			tag = sessionrule.RuleType
		case resourcepb.RuleKind_RULE_KIND_ENVIRONMENT:
			tag = "environment"
		case resourcepb.RuleKind_RULE_KIND_STORAGE_POOL:
			tag = resolution.StoragePoolRuleType
		case resourcepb.RuleKind_RULE_KIND_GIT_SMART_HTTP:
			tag = resources.GitSmartHTTPRuleType
		case resourcepb.RuleKind_RULE_KIND_GITHUB_API:
			tag = resources.GitHubAPIRuleType
		case resourcepb.RuleKind_RULE_KIND_POSTGRES:
			tag = resources.PostgresRuleType
		default:
			return nil, status.Errorf(codes.InvalidArgument, "rule %d: unknown kind %d", i, rule.GetKind())
		}
		if rule.Type != "" && rule.Type != tag {
			return nil, status.Errorf(codes.InvalidArgument, "rule %d: conflicting type and kind", i)
		}
		rule.Type = tag
		rule.Kind = resourcepb.RuleKind_RULE_KIND_UNSPECIFIED
	}
	return canonical, nil
}

func (s *Service) CreatePolicySet(ctx context.Context, request *policypb.CreatePolicySetRequest) (*policypb.CreatePolicySetResponse, error) {
	canonical, err := canonicalPolicyRules(request.GetSpec())
	if err != nil {
		return nil, err
	}
	if err := checkedPolicySet(request.GetName(), canonical); err != nil {
		return nil, err
	}
	stored := &recordspb.PolicySet{Generation: 1, Spec: canonical}
	record, err := createPolicy(ctx, s, identitystore.Set, request.GetName(), stored, canonical, request.GetIdempotencyKey())
	if err != nil {
		return nil, err
	}
	message, err := setMessage(record, s.namespace)
	return &policypb.CreatePolicySetResponse{PolicySet: message}, policyError(ctx, err)
}

func (s *Service) CreatePolicyBinding(ctx context.Context, request *policypb.CreatePolicyBindingRequest) (*policypb.CreatePolicyBindingResponse, error) {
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
		createKey, err = policyCreateKey(ctx, key)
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
	name, err := s.recordName(ctx, identitystore.Set, request.GetName(), request.GetRecordUid())
	if err != nil {
		return nil, err
	}
	canonical, err := canonicalPolicyRules(request.GetSpec())
	if err != nil {
		return nil, err
	}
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
	name, err := s.recordName(ctx, identitystore.Binding, request.GetName(), request.GetRecordUid())
	if err != nil {
		return nil, err
	}
	if err := checkedPolicyBinding(name, request.GetSpec()); err != nil {
		return nil, err
	}
	desired := &recordspb.PolicyBinding{Spec: proto.CloneOf(request.GetSpec())}
	record, err := updatePolicy(ctx, s, identitystore.Binding, name, request.GetRecordUid(), desired, func(current *recordspb.PolicyBinding) (bool, error) {
		if (resolution.HasOwner(current) || current.GetLabels()[resolution.IdentityUIDLabel] != "") &&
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
		for _, rule := range stored.GetSpec().GetRules() {
			if target := rule.GetTargetIdentity(); target.GetName() != "" {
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
		err := tx.PinPolicySetCredentials(stored.GetSpec(), old.GetSpec())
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
	for _, rule := range spec.GetRules() {
		for _, selector := range rule.GetEnvironments() {
			// A Sandbox target is pinned by UID alone; its name is authoring
			// residue, as with bound identities below.
			if sandbox := selector.GetSandbox(); sandbox != nil {
				if sandbox.GetUid() == "" {
					return status.Error(codes.FailedPrecondition, "supply the Sandbox UID explicitly")
				}
				sandbox.Name = ""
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
	if subject := spec.GetSubject().GetIdentity(); subject != nil {
		if editing && subject.GetUid() == "" {
			return status.Error(codes.FailedPrecondition, "supply the subject Identity UID explicitly")
		}
		expected := uuid.Nil
		if subject.GetUid() != "" {
			var err error
			expected, err = uuid.Parse(subject.GetUid())
			if err != nil || expected == uuid.Nil {
				return status.Error(codes.InvalidArgument, "invalid subject Identity UID")
			}
		}
		var uid uuid.UUID
		var err error
		if subject.GetName() == "" {
			uid = expected
			err = tx.LockIdentityUID(expected)
		} else {
			uid, err = tx.Identity(subject.GetName(), expected)
		}
		if err != nil {
			return err
		}
		subject.Uid = uid.String()
	}
	return pinSets(tx, identitystore.Set, spec.GetPolicySetRefs(), editing)
}

func pinSets(tx *identitystore.PolicyTx, kind identitystore.PolicyKind, refs []*resourcepb.SetReference, editing bool) error {
	requested := make(map[string]string, len(refs))
	for _, ref := range refs {
		name, want := ref.GetName(), ref.GetUid()
		if editing && want == "" {
			return status.Errorf(codes.FailedPrecondition, "supply %s UIDs explicitly", kind)
		}
		if name == "" {
			uid, err := parseRecordUID(want)
			if err != nil {
				return err
			}
			if _, err := tx.PolicyByUID(kind, uid); err != nil {
				return err
			}
			ref.Uid = uid.String()
			continue
		}
		if other, seen := requested[name]; seen && other != want {
			return status.Errorf(codes.InvalidArgument, "conflicting UIDs for set %q", name)
		}
		requested[name] = want
		set, err := tx.Policy(kind, name)
		if err != nil {
			return err
		}
		if want != "" && want != set.UID.String() {
			return identitystore.ErrPolicyChanged
		}
		ref.Name, ref.Uid = "", set.UID.String()
	}
	return nil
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
	if err := s.deletePolicy(ctx, identitystore.Set, request.GetName(), request.GetRecordUid()); err != nil {
		return nil, err
	}
	return &policypb.DeletePolicySetResponse{}, nil
}

func (s *Service) DeletePolicyBinding(ctx context.Context, request *policypb.DeletePolicyBindingRequest) (*policypb.DeletePolicyBindingResponse, error) {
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
		return "", identitystore.ErrPolicyChanged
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
		return tx.Delete(record)
	})
	return policyError(ctx, err)
}

func checkedPolicySet(name string, spec *resourcepb.PolicySetSpec) error {
	if err := checkedPolicyName(name); err != nil {
		return err
	}
	return validateRules(spec.GetRules())
}

func checkedPolicyBinding(name string, spec *resourcepb.PolicyBindingSpec) error {
	if err := checkedPolicyName(name); err != nil {
		return err
	}
	return validateBindingSpec(spec)
}

func validateBindingSpec(spec *resourcepb.PolicyBindingSpec) error {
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
	if identity := subject.GetIdentity(); identity != nil && (identity.GetName() != "" || identity.GetUid() != "") &&
		subject.GetNamespace() == "" && subject.GetName() == "" {
		return nil
	}
	return status.Error(codes.InvalidArgument, "PolicyBinding subject must name only an Identity")
}

// stringLists reports whether every list names only strings, as Action admission reads them.
func stringLists(lists map[string]*structpb.ListValue) bool {
	for _, list := range lists {
		for _, value := range list.GetValues() {
			if _, ok := value.GetKind().(*structpb.Value_StringValue); !ok {
				return false
			}
		}
	}
	return true
}

func validateRules(rules []*resourcepb.Rule) error {
	if len(rules) < 1 || len(rules) > 256 {
		return status.Error(codes.InvalidArgument, "a PolicySet needs 1 to 256 rules")
	}
	for _, rule := range rules {
		valid := false
		switch rule.Type {
		case resources.GitSmartHTTPRuleType, resources.GitHubAPIRuleType, resources.PostgresRuleType:
			_, err := resources.ParseRule(rule)
			valid = err == nil
		case "egress":
			valid = len(rule.Hosts) > 0 && len(rule.Hosts) <= 256 && !slices.Contains(rule.Hosts, "") &&
				(!slices.Contains(rule.Hosts, "*") || (!rule.ClusterInternal && rule.CredentialRef == nil))
		case resolution.ActionAutoApproveRuleType:
			valid = rule.Policy != nil && resolution.ValidExecutionProfileID(rule.Policy) && rule.Policy.Type != "" && len(rule.Policy.Actions) != 0 &&
				stringLists(rule.Policy.Actions) && stringLists(rule.Policy.Entities)
		case sessionrule.RuleType:
			_, err := sessionrule.ParseRule(rule)
			valid = err == nil
		case "session_inbox_access":
			valid = slices.Equal(rule.Operations, []string{"send_message"}) && rule.Targets != nil &&
				(rule.Targets.AllSandboxes || len(rule.Targets.Sandboxes) != 0 || len(rule.Targets.InboxTags) != 0)
			if rule.Targets != nil {
				for _, target := range rule.Targets.Sandboxes {
					valid = valid && resolution.EnvironmentTargetPinned(target)
				}
			}
		case resolution.StoragePoolRuleType:
			valid = resolution.StoragePoolRead(rule)
		case "environment":
			valid = len(rule.Operations) > 0 && len(rule.Environments) > 0 && len(rule.Environments) <= 256
			for _, operation := range rule.Operations {
				valid = valid && (operation == "read" || operation == "resume" || operation == "bind_session")
			}
			for _, target := range rule.Environments {
				valid = valid && (target.Sandbox != nil || target.BoundIdentity != nil)
				if bound := target.BoundIdentity; bound != nil {
					valid = valid && ((bound.Name != "" || bound.Uid != "") != bound.Self)
				}
				if target.Sandbox != nil {
					valid = valid && resolution.EnvironmentTargetPinned(target.Sandbox) && (!slices.Contains(rule.Operations, "bind_session") || target.BoundIdentity != nil)
				}
			}
		}
		if ref := rule.CredentialRef; ref != nil {
			if len(validation.IsDNS1123Subdomain(ref.Name)) != 0 {
				valid = false
			}
			if ref.Uid != "" && ref.Uid != resolution.UnresolvedCredentialUID {
				valid = valid && canonicaluuid.Valid(ref.Uid)
			}
		}
		if rule.TargetIdentity != nil && rule.Type != sessionrule.RuleType ||
			rule.GitSmartHttp != nil && rule.Type != resources.GitSmartHTTPRuleType ||
			rule.GithubApi != nil && rule.Type != resources.GitHubAPIRuleType ||
			rule.Postgres != nil && rule.Type != resources.PostgresRuleType {
			valid = false
		}
		if !valid {
			return status.Errorf(codes.InvalidArgument, "invalid %q policy rule", rule.Type)
		}
	}
	return nil
}
