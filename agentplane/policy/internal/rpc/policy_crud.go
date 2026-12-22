package rpc

import (
	"context"
	"errors"
	"slices"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	"github.com/agentydragon/ducktape/agentplane/policy/resolution"
	"github.com/agentydragon/ducktape/agentplane/policy/sessionaccess/sessionrule"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/proto/resourceproto"
	"github.com/google/uuid"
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
	message, err := setRecordMessage(record, s.namespace)
	return &policypb.GetPolicySetResponse{PolicySet: message}, policyError(ctx, err)
}

func (s *Service) GetPolicyBinding(ctx context.Context, request *policypb.GetPolicyBindingRequest) (*policypb.GetPolicyBindingResponse, error) {
	record, err := s.readPolicy(ctx, identitystore.Binding, request.GetName(), request.GetCreateIdempotencyKey())
	if err != nil {
		return nil, policyError(ctx, err)
	}
	message, err := bindingRecordMessage(record, s.namespace)
	return &policypb.GetPolicyBindingResponse{Binding: message}, policyError(ctx, err)
}

func setRecordMessage(record identitystore.PolicyRecord, namespace string) (*policypb.PolicySet, error) {
	var set policyapi.PolicySet
	if err := DecodePolicy(record, namespace, &set); err != nil {
		return nil, err
	}
	return policySetMessage(&set)
}

func bindingRecordMessage(record identitystore.PolicyRecord, namespace string) (*policypb.PolicyBinding, error) {
	var binding policyapi.PolicyBinding
	if err := DecodePolicy(record, namespace, &binding); err != nil {
		return nil, err
	}
	return bindingMessageWithRecord(record, &binding)
}

// canonicalPolicyRules translates the API discriminator before both validation
// and create idempotency hashing. Kubernetes and retained records use type.
func canonicalPolicyRules(spec *resourcepb.PolicySetSpec) (*resourcepb.PolicySetSpec, error) {
	canonical := proto.CloneOf(spec)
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
	object, err := s.policySetSpec(request.GetName(), canonical)
	if err != nil {
		return nil, err
	}
	record, err := createPolicy(ctx, s, identitystore.Set, object, canonical, request.GetIdempotencyKey())
	if err != nil {
		return nil, err
	}
	message, err := setRecordMessage(record, s.namespace)
	return &policypb.CreatePolicySetResponse{PolicySet: message}, policyError(ctx, err)
}

func (s *Service) CreatePolicyBinding(ctx context.Context, request *policypb.CreatePolicyBindingRequest) (*policypb.CreatePolicyBindingResponse, error) {
	object, err := s.policyBindingSpec(request.GetName(), request.GetSpec())
	if err != nil {
		return nil, err
	}
	record, err := createPolicy(ctx, s, identitystore.Binding, object, request.GetSpec(), request.GetIdempotencyKey())
	if err != nil {
		return nil, err
	}
	message, err := bindingRecordMessage(record, s.namespace)
	return &policypb.CreatePolicyBindingResponse{Binding: message}, policyError(ctx, err)
}

func createPolicy[O policyObject](ctx context.Context, s *Service, kind identitystore.PolicyKind, desired O, spec proto.Message, key string) (record identitystore.PolicyRecord, err error) {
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
			past, found, err := tx.CreatedByKey(kind, desired.GetName(), createKey, keyed.Digest)
			if found || err != nil {
				record = past
				return err
			}
		}
		if err := pinReferences(tx, desired, nil); err != nil {
			return err
		}
		record, err = recordObject(desired, kind)
		if err != nil {
			return err
		}
		if err := recordPinnedSubject(&record, desired); err != nil {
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
	desired, err := s.policySetSpec(name, canonical)
	if err != nil {
		return nil, err
	}
	record, err := updatePolicy(ctx, s, identitystore.Set, request.GetRecordUid(), desired, func(current *policyapi.PolicySet) (bool, error) {
		actual, err := resourceproto.Encode(current.Spec, &resourcepb.PolicySetSpec{})
		if err != nil {
			return false, err
		}
		effective, err := resourceproto.Encode(desired.Spec, &resourcepb.PolicySetSpec{})
		if err != nil {
			return false, err
		}
		current.Spec = desired.Spec
		return !proto.Equal(actual, effective), nil
	})
	if err != nil {
		return nil, err
	}
	message, err := setRecordMessage(record, s.namespace)
	return &policypb.UpdatePolicySetResponse{PolicySet: message}, policyError(ctx, err)
}

func (s *Service) UpdatePolicyBinding(ctx context.Context, request *policypb.UpdatePolicyBindingRequest) (*policypb.UpdatePolicyBindingResponse, error) {
	name, err := s.recordName(ctx, identitystore.Binding, request.GetName(), request.GetRecordUid())
	if err != nil {
		return nil, err
	}
	desired, err := s.policyBindingSpec(name, request.GetSpec())
	if err != nil {
		return nil, err
	}
	record, err := updatePolicy(ctx, s, identitystore.Binding, request.GetRecordUid(), desired, func(current *policyapi.PolicyBinding) (bool, error) {
		actual, err := resourceproto.Encode(current.Spec, &resourcepb.PolicyBindingSpec{})
		if err != nil {
			return false, err
		}
		requested, err := resourceproto.Encode(desired.Spec, &resourcepb.PolicyBindingSpec{})
		if err != nil {
			return false, err
		}
		if (len(current.OwnerReferences) != 0 || current.Labels[resolution.IdentityUIDLabel] != "") && !proto.Equal(actual.GetSubject(), requested.GetSubject()) {
			return false, status.Error(codes.FailedPrecondition, "an owned grant cannot change its subject")
		}
		current.Spec = desired.Spec
		return !proto.Equal(actual, requested), nil
	})
	if err != nil {
		return nil, err
	}
	message, err := bindingRecordMessage(record, s.namespace)
	return &policypb.UpdatePolicyBindingResponse{Binding: message}, policyError(ctx, err)
}

func updatePolicy[T any, O interface {
	*T
	policyObject
}](ctx context.Context, s *Service, kind identitystore.PolicyKind, recordUID string, desired O, apply func(O) (bool, error)) (record identitystore.PolicyRecord, err error) {
	if s.policies == nil {
		return record, errPolicyDatabaseRequired
	}
	expected, err := parseRecordUID(recordUID)
	if err != nil {
		return record, err
	}
	err = s.policies.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
		current := O(new(T))
		record, err = tx.Policy(kind, desired.GetName())
		if err != nil {
			return err
		}
		if record.UID != expected {
			return identitystore.ErrPolicyChanged
		}
		if err := DecodePolicy(record, s.namespace, current); err != nil {
			return err
		}
		if err := pinReferences(tx, desired, current); err != nil {
			return err
		}
		changed, err := apply(current)
		if err != nil || !changed {
			return err
		}
		current.SetGeneration(current.GetGeneration() + 1)
		edited, err := recordObject(current, kind)
		if err != nil {
			return err
		}
		record.Object, record.Proto = edited.Object, edited.Proto
		if err := recordPinnedSubject(&record, current); err != nil {
			return err
		}
		return tx.Update(&record)
	})
	return record, policyError(ctx, err)
}

func pinReferences(tx *identitystore.PolicyTx, desired, previous any) error {
	switch obj := desired.(type) {
	case *policyapi.PolicySet:
		var before *policyapi.PolicySetSpec
		if old, ok := previous.(*policyapi.PolicySet); ok {
			before = &old.Spec
		}
		for _, rule := range obj.Spec.Rules {
			if target := rule.TargetIdentity; target != nil && target.Name != "" {
				uid, err := uuid.Parse(string(target.UID))
				if err != nil || uid == uuid.Nil {
					return status.Error(codes.InvalidArgument, "invalid session target Identity UID")
				}
				if _, err := tx.Identity(target.Name, uid); err != nil {
					return err
				}
				target.Name = ""
			}
		}
		if err := pinEnvironmentIdentities(tx, &obj.Spec, before); err != nil {
			return err
		}
		err := tx.PinPolicySetCredentials(&obj.Spec, before)
		if errors.Is(err, identitystore.ErrCredentialReference) {
			return status.Error(codes.FailedPrecondition, err.Error())
		}
		return err
	case *policyapi.PolicyBinding:
		var before *policyapi.PolicyBindingSpec
		if old, ok := previous.(*policyapi.PolicyBinding); ok {
			before = &old.Spec
		}
		if err := pinBinding(tx, &obj.Spec, before); err != nil {
			return err
		}
		return omitBindingNames(&obj.Spec)
	}
	return nil
}

// Names are authoring inputs. Never infer an existing rule's Identity
// from a name after its original target has been replaced.
func pinEnvironmentIdentities(tx *identitystore.PolicyTx, spec, previous *policyapi.PolicySetSpec) error {
	for _, rule := range spec.Rules {
		for _, selector := range rule.Environments {
			b := selector.BoundIdentity
			if b == nil || b.Self {
				continue
			}
			if previous != nil && b.UID == "" {
				return status.Error(codes.FailedPrecondition, "supply the bound Identity UID explicitly")
			}
			expected := uuid.Nil
			if b.UID != "" {
				var err error
				expected, err = uuid.Parse(b.UID)
				if err != nil || expected == uuid.Nil {
					return status.Error(codes.InvalidArgument, "invalid bound Identity UID")
				}
			}
			if b.Name == "" {
				if err := tx.LockIdentityUID(expected); err != nil {
					return err
				}
				continue
			}
			uid, err := tx.Identity(b.Name, expected)
			if err != nil {
				return err
			}
			b.Name, b.UID = "", uid.String()
		}
	}
	return nil
}

// Resolve authoring names only on creation. Edits must supply explicit
// pins; never infer the target of an old permission from a current name.
func pinBinding(tx *identitystore.PolicyTx, spec, previous *policyapi.PolicyBindingSpec) error {
	if previous != nil {
		if identity := spec.Subject.Identity; identity != nil && identity.UID == "" {
			return status.Error(codes.FailedPrecondition, "supply the subject Identity UID explicitly")
		}
	}
	if subject := spec.Subject.Identity; subject != nil {
		expected := uuid.Nil
		if subject.UID != "" {
			var err error
			expected, err = uuid.Parse(subject.UID)
			if err != nil || expected == uuid.Nil {
				return status.Error(codes.InvalidArgument, "invalid subject Identity UID")
			}
		}
		var uid uuid.UUID
		var err error
		if subject.Name == "" {
			uid = expected
			err = tx.LockIdentityUID(expected)
		} else {
			uid, err = tx.Identity(subject.Name, expected)
		}
		if err != nil {
			return err
		}
		subject.UID = uid.String()
	}
	return pinSets(tx, identitystore.Set, spec.PolicySetRefs, previous != nil)
}

func pinSets(tx *identitystore.PolicyTx, kind identitystore.PolicyKind, refs []policyapi.SetReference, editing bool) error {
	requested := make(map[string]string, len(refs))
	for i, ref := range refs {
		name, want := ref.Name, ref.UID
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
			refs[i].UID = uid.String()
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
		refs[i] = policyapi.SetReference{UID: set.UID.String()}
	}
	return nil
}

func recordPinnedSubject(record *identitystore.PolicyRecord, object any) error {
	binding, ok := object.(*policyapi.PolicyBinding)
	if !ok || binding.Spec.Subject.Identity == nil {
		record.IdentityUID = uuid.NullUUID{}
		return nil
	}
	uid, err := parseRecordUID(binding.Spec.Subject.Identity.UID)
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

// recordName resolves omitted names by kind and UID. The transaction then
// rechecks the UID before changing the record, just as for a named request.
func (s *Service) recordName(ctx context.Context, kind identitystore.PolicyKind, name, raw string) (string, error) {
	if name != "" {
		return name, nil
	}
	if s.policies == nil {
		return "", errPolicyDatabaseRequired
	}
	if _, err := parseRecordUID(raw); err != nil {
		return "", err
	}
	record, err := s.policies.ReferencedSet(ctx, kind, raw)
	return record.Name, policyError(ctx, err)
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

func (s *Service) policySetSpec(name string, wire *resourcepb.PolicySetSpec) (*policyapi.PolicySet, error) {
	if err := checkedPolicyName(name); err != nil {
		return nil, err
	}
	if err := validateRules(wire.GetRules()); err != nil {
		return nil, err
	}
	var spec policyapi.PolicySetSpec
	if err := decodeSpec(wire, &spec); err != nil {
		return nil, err
	}
	return &policyapi.PolicySet{ObjectMeta: newPolicyMeta(s.namespace, name), Spec: spec}, nil
}

func (s *Service) policyBindingSpec(name string, wire *resourcepb.PolicyBindingSpec) (*policyapi.PolicyBinding, error) {
	if err := checkedPolicyName(name); err != nil {
		return nil, err
	}
	var spec policyapi.PolicyBindingSpec
	if err := decodeSpec(wire, &spec); err != nil {
		return nil, err
	}
	if err := validateBindingSpec(spec); err != nil {
		return nil, err
	}
	return &policyapi.PolicyBinding{ObjectMeta: newPolicyMeta(s.namespace, name), Spec: spec}, nil
}

func validateBindingSpec(spec policyapi.PolicyBindingSpec) error {
	if err := validateSubject(spec.Subject); err != nil {
		return err
	}
	if len(spec.PolicySetRefs) == 0 || slices.ContainsFunc(spec.PolicySetRefs, func(ref policyapi.SetReference) bool { return ref.Name == "" && ref.UID == "" }) {
		return status.Error(codes.InvalidArgument, "each PolicyBinding requires PolicySets identified by UID or name")
	}
	return nil
}

func validateSubject(subject policyapi.Subject) error {
	if subject.Identity != nil && (subject.Identity.Name != "" || subject.Identity.UID != "") && subject.Namespace == "" && subject.Name == "" {
		return nil
	}
	return status.Error(codes.InvalidArgument, "PolicyBinding subject must name only an Identity")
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
			valid = rule.Policy != nil && resolution.ValidExecutionProfileID(rule.Policy) && rule.Policy.Type != "" && len(rule.Policy.Actions) != 0
		case sessionrule.RuleType:
			_, err := sessionrule.ParseRule(rule)
			valid = err == nil
		case "session_inbox_access":
			valid = slices.Equal(rule.Operations, []string{"send_message"}) && rule.Targets != nil &&
				(rule.Targets.AllSandboxes || len(rule.Targets.Sandboxes) != 0 || len(rule.Targets.InboxTags) != 0)
			if rule.Targets != nil {
				for _, target := range rule.Targets.Sandboxes {
					valid = valid && resolution.SandboxTargetPinned(target)
				}
			}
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
					valid = valid && resolution.SandboxTargetPinned(target.Sandbox) && (!slices.Contains(rule.Operations, "bind_session") || target.BoundIdentity != nil)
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
