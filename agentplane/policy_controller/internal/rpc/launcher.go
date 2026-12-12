package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"

	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
)

func (s *Service) PutSandboxLauncherGrant(ctx context.Context, request *policypb.PutSandboxLauncherGrantRequest) (*policypb.PutSandboxLauncherGrantResponse, error) {
	if s.policies == nil {
		return nil, errPolicyDatabaseRequired
	}
	if err := validSandboxName(request.GetSandboxName()); err != nil {
		return nil, err
	}
	ownerUID, err := uuid.Parse(request.GetSandboxUid())
	if err != nil || ownerUID == uuid.Nil {
		return nil, status.Error(codes.InvalidArgument, "sandbox_uid is required")
	}
	sandbox, err := s.sandbox(ctx, s.namespace, request.GetSandboxName(), ownerUID.String())
	if err != nil {
		return nil, err
	} else if sandbox.deleting {
		return nil, errSandboxNotFound
	}
	var target *policyapi.SessionIdentity
	for _, grant := range request.GetGrants() {
		if grant != "session_read" && grant != "session_control" && grant != "session_create" {
			continue
		}
		if request.GetSubject().GetIdentity() == nil || request.GetExecutionIdentityUid() == "" || sandbox.identity == "" {
			return nil, status.Error(codes.InvalidArgument, "Session grants require a launcher Identity and exact execution Identity")
		}
		child, err := s.getIdentity(ctx, sandbox.identity, errIdentityNotFound)
		if err != nil {
			return nil, err
		}
		if child.DeletionRequested != nil || child.UID != request.GetExecutionIdentityUid() {
			return nil, errIdentityNotFound
		}
		target = &policyapi.SessionIdentity{Name: sandbox.identity, UID: types.UID(child.UID)}
		break
	}
	spec, err := launcherPolicySpec(request.GetSandboxName(), ownerUID, target, request.GetGrants())
	if err != nil {
		return nil, err
	}
	var subject policyapi.Subject
	if err := decodeSpec(request.GetSubject(), &subject); err != nil {
		return nil, err
	}
	if err := validateSubject(subject); err != nil {
		return nil, err
	}
	var identityUID uuid.UUID
	if subject.Identity != nil {
		identityUID, err = uuid.Parse(request.GetIdentityUid())
		if err != nil || identityUID == uuid.Nil {
			return nil, status.Error(codes.InvalidArgument, "identity_uid is required for an Identity subject")
		}
		identity, err := s.getIdentity(ctx, subject.Identity.Name, errIdentityNotFound)
		if err != nil {
			return nil, err
		}
		if identity.UID != identityUID.String() || identity.DeletionRequested != nil {
			return nil, errIdentityNotFound
		}
	} else if request.GetIdentityUid() != "" {
		return nil, status.Error(codes.InvalidArgument, "identity_uid requires an Identity subject")
	}

	meta := newPolicyMeta(s.namespace, request.GetSandboxName()+".launcher")
	meta.OwnerReferences = []metav1.OwnerReference{{
		APIVersion: sandboxapi.GroupVersion.String(), Kind: sandboxapi.SandboxKind,
		Name: request.GetSandboxName(), UID: types.UID(ownerUID.String()),
	}}
	set := &policyapi.PolicySet{ObjectMeta: meta, Spec: spec}
	binding := &policyapi.PolicyBinding{ObjectMeta: *meta.DeepCopy(), Spec: policyapi.PolicyBindingSpec{
		Subject: subject, PolicySets: []string{meta.Name},
	}}
	if subject.Identity != nil {
		binding.Labels = map[string]string{policyapi.IdentityUIDLabel: identityUID.String()}
	}
	if err := s.storeLauncherGrant(ctx, set, binding, ownerUID, identityUID); err != nil {
		return nil, err
	}
	return &policypb.PutSandboxLauncherGrantResponse{}, nil
}

// launcherPolicySpec retains the former Kubernetes launcher admission boundary. The Actions
// service selects grants for its caller, but it cannot supply a broader rule or a different target.
func launcherPolicySpec(name string, uid uuid.UUID, target *policyapi.SessionIdentity, grants []string) (policyapi.PolicySetSpec, error) {
	var spec policyapi.PolicySetSpec
	var operations []string
	var actions policyapi.ActionNames
	for _, grant := range grants {
		switch grant {
		case "session_read", "session_control", "session_create":
			operations = append(operations, strings.TrimPrefix(grant, "session_"))
		case "send_message":
			spec.Rules = []policyapi.Rule{{
				Type: "session_inbox_access", Operations: []string{"send_message"},
				Targets: &policyapi.SandboxTargets{Sandboxes: []policyapi.SandboxTarget{{Name: name, UID: types.UID(uid.String())}}},
			}}
		case "create_session", "submit_input", "interrupt_turn", "change_model", "change_reasoning_effort",
			"get_session", "list_sessions", "read_turns", "wait_for_turn":
			if !slices.Contains(actions, grant) {
				actions = append(actions, grant)
			}
		default:
			return policyapi.PolicySetSpec{}, status.Errorf(codes.InvalidArgument, "unknown launcher grant %q", grant)
		}
	}
	if len(operations) > 0 {
		slices.Sort(operations)
		spec.Rules = append(spec.Rules, policyapi.Rule{Type: "session_access", Operations: slices.Compact(operations), TargetIdentity: target})
		if slices.Contains(operations, "create") {
			spec.Rules = append(spec.Rules, policyapi.Rule{Type: "environment", Operations: []string{"bind_session"}, Environments: []policyapi.EnvironmentSelector{{Sandbox: &policyapi.SandboxTarget{Name: name, UID: types.UID(uid.String())}, BoundIdentity: &policyapi.BoundIdentitySelector{Name: target.Name}}}})
		}
	}
	if len(actions) != 0 {
		slices.Sort(actions)
		schema, err := json.Marshal(map[string]any{
			"type": "object", "required": []string{"sandbox"},
			"properties": map[string]any{"sandbox": map[string]any{
				"const": map[string]string{"name": name, "uid": uid.String()},
			}},
		})
		if err != nil {
			return policyapi.PolicySetSpec{}, err
		}
		spec.Rules = append(spec.Rules, policyapi.Rule{Type: "action_auto_approve", Policy: &policyapi.ActionPolicy{
			Type: "argument_schema", Actions: map[string]policyapi.ActionNames{"orchestration_v1": actions},
			Schema: &runtime.RawExtension{Raw: schema},
		}})
	}
	if len(spec.Rules) == 0 {
		return policyapi.PolicySetSpec{}, status.Error(codes.InvalidArgument, "at least one launcher grant is required")
	}
	return spec, nil
}

func launcherOwned(object metav1.Object, ownerUID uuid.UUID) bool {
	return slices.ContainsFunc(object.GetOwnerReferences(), func(ref metav1.OwnerReference) bool {
		return ref.Kind == sandboxapi.SandboxKind && ref.APIVersion == sandboxapi.GroupVersion.String() && string(ref.UID) == ownerUID.String()
	})
}

func (s *Service) storeLauncherGrant(ctx context.Context, set *policyapi.PolicySet, binding *policyapi.PolicyBinding, ownerUID, identityUID uuid.UUID) error {
	err := s.policies.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
		record, err := tx.Policy(identitystore.Set, set.Name)
		switch {
		case errors.Is(err, identitystore.ErrPolicyNotFound):
			record, err := recordObject(set, identitystore.Set)
			if err != nil {
				return err
			}
			if err := tx.Insert(&record); err != nil {
				return err
			}
		case err != nil:
			return err
		default:
			var stored policyapi.PolicySet
			if err := record.Decode(&stored); err != nil {
				return err
			}
			// Older sets preserve the caller's action order. Normalize their lists before
			// comparing the specs, including the exact target in the JSON schema.
			for _, rule := range stored.Spec.Rules {
				if rule.Policy != nil {
					slices.Sort(rule.Policy.Actions["orchestration_v1"])
				}
			}
			existing, err := policySetMessage(&stored)
			if err != nil {
				return err
			}
			desired, err := policySetMessage(set)
			if err != nil {
				return err
			}
			if !launcherOwned(&stored, ownerUID) || !proto.Equal(existing.Spec, desired.Spec) {
				return identitystore.ErrPolicyExists
			}
		}
		record, err = tx.Policy(identitystore.Binding, binding.Name)
		switch {
		case errors.Is(err, identitystore.ErrPolicyNotFound):
			return insertBinding(tx, binding, identityUID)
		case err != nil:
			return err
		default:
			var stored policyapi.PolicyBinding
			if err := record.Decode(&stored); err != nil {
				return err
			}
			if err := pinBinding(tx, &binding.Spec, nil); err != nil {
				return err
			}
			// Normalize legacy grants for comparison only. Never replace a stored pin.
			if stored.Spec.PolicySetUIDs == nil {
				stored.Spec.PolicySetUIDs = binding.Spec.PolicySetUIDs
			}
			if subject := stored.Spec.Subject.Identity; subject != nil && subject.UID == "" && record.IdentityUID.Valid {
				subject.UID = record.IdentityUID.UUID.String()
			}
			pin := uuid.NullUUID{UUID: identityUID, Valid: identityUID != uuid.Nil}
			if !launcherOwned(&stored, ownerUID) || record.IdentityUID != pin || !reflect.DeepEqual(stored.Spec, binding.Spec) {
				return identitystore.ErrPolicyExists
			}
			return nil
		}
	})
	return policyError(ctx, err)
}
