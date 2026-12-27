package rpc

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	kubernetespb "github.com/agentydragon/ducktape/agentplane/proto/kubernetes"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func (s *Service) PutSandboxLauncherGrant(ctx context.Context, request *policypb.PutSandboxLauncherGrantRequest) (*policypb.PutSandboxLauncherGrantResponse, error) {
	if s.policies == nil {
		return nil, errPolicyDatabaseRequired
	}
	ownerUID, err := uuid.Parse(request.GetEnvironmentUid())
	if err != nil || ownerUID == uuid.Nil {
		return nil, status.Error(codes.InvalidArgument, "environment_uid is required")
	}
	environment, err := s.environment(ctx, ownerUID.String())
	if err != nil {
		return nil, err
	} else if environment.deleting {
		return nil, errEnvironmentNotFound
	}
	if err := validEnvironmentName(environment.name); err != nil {
		return nil, err
	}
	var target *resourcepb.SessionIdentity
	for _, grant := range request.GetGrants() {
		if grant != "session_read" && grant != "session_control" && grant != "session_create" {
			continue
		}
		if request.GetExecutionIdentityUid() == "" || (environment.identity == "" && environment.identityUID == "") {
			return nil, status.Error(codes.InvalidArgument, "Session grants require a launcher Identity and exact execution Identity")
		}
		child, err := s.mutationIdentity(ctx, "", request.GetExecutionIdentityUid())
		if err != nil {
			return nil, err
		}
		if child.UID.String() != request.GetExecutionIdentityUid() || !environment.matchesIdentity(child.Name, child.UID.String()) {
			return nil, errIdentityNotFound
		}
		target = &resourcepb.SessionIdentity{Uid: child.UID.String()}
		break
	}
	spec, err := launcherPolicySpec(ownerUID, target, request.GetGrants())
	if err != nil {
		return nil, err
	}
	identityUID, err := uuid.Parse(request.GetIdentityUid())
	if err != nil || identityUID == uuid.Nil {
		return nil, status.Error(codes.InvalidArgument, "identity_uid is required for an Identity subject")
	}
	// The transaction pins the live launcher by UID and checks any legacy
	// name before comparing a retry or inserting the binding.
	subject := proto.CloneOf(request.GetSubject())
	if subject == nil {
		subject = &resourcepb.Subject{Identity: &resourcepb.IdentityRef{}}
	} else if err := validateSubject(subject); err != nil {
		return nil, err
	}
	if pin := subject.Identity.GetUid(); pin != "" && pin != identityUID.String() {
		return nil, status.Error(codes.InvalidArgument, "conflicting launcher Identity UIDs")
	}
	subject.Identity.Uid = identityUID.String()

	name := environment.name + ".launcher"
	owners := []*kubernetespb.OwnerReference{{
		ApiVersion: reference.EnvironmentAPIVersion, Kind: reference.SandboxKind, Name: environment.name, Uid: ownerUID.String(),
	}}
	set := &recordspb.PolicySet{Generation: 1, OwnerReferences: owners, Spec: spec}
	binding := &recordspb.PolicyBinding{
		Generation: 1, OwnerReferences: owners, Labels: map[string]string{resolution.IdentityUIDLabel: identityUID.String()},
		Spec: &resourcepb.PolicyBindingSpec{Subject: subject, PolicySetRefs: []*resourcepb.SetReference{{Name: name}}},
	}
	if err := s.storeLauncherGrant(ctx, name, set, binding, ownerUID, identityUID); err != nil {
		return nil, err
	}
	return &policypb.PutSandboxLauncherGrantResponse{}, nil
}

// launcherPolicySpec retains the former Kubernetes launcher admission boundary. The Actions
// service selects grants for its caller, but it cannot supply a broader rule or a different target.
func launcherPolicySpec(uid uuid.UUID, target *resourcepb.SessionIdentity, grants []string) (*resourcepb.PolicySetSpec, error) {
	spec := &resourcepb.PolicySetSpec{}
	var operations []string
	for _, grant := range grants {
		switch grant {
		case "session_read", "session_control", "session_create":
			operations = append(operations, strings.TrimPrefix(grant, "session_"))
		case "send_message":
			spec.Rules = []*resourcepb.Rule{{
				Type: "session_inbox_access", Operations: []string{"send_message"},
				Targets: &resourcepb.SandboxTargets{Sandboxes: []*resourcepb.SandboxTarget{{Uid: uid.String()}}},
			}}
		default:
			return nil, status.Errorf(codes.InvalidArgument, "unknown launcher grant %q", grant)
		}
	}
	if len(operations) > 0 {
		slices.Sort(operations)
		spec.Rules = append(spec.Rules, &resourcepb.Rule{Type: "session_access", Operations: slices.Compact(operations), TargetIdentity: target})
		if slices.Contains(operations, "create") {
			spec.Rules = append(spec.Rules, &resourcepb.Rule{
				Type: "environment", Operations: []string{"bind_session", "read"},
				Environments: []*resourcepb.EnvironmentSelector{{
					Sandbox: &resourcepb.SandboxTarget{Uid: uid.String()}, BoundIdentity: &resourcepb.BoundIdentitySelector{Uid: target.GetUid()},
				}},
			})
		}
	}
	if len(spec.GetRules()) == 0 {
		return nil, status.Error(codes.InvalidArgument, "at least one launcher grant is required")
	}
	return spec, nil
}

func launcherOwned(record resolution.Ownership, ownerUID uuid.UUID) bool {
	if owner := record.GetEnvironmentOwner(); owner != nil {
		return !owner.GetControllerManaged() && owner.GetUid() == ownerUID.String()
	}
	return slices.ContainsFunc(record.GetOwnerReferences(), func(ref *kubernetespb.OwnerReference) bool {
		return ref.GetKind() == reference.SandboxKind && ref.GetApiVersion() == reference.EnvironmentAPIVersion && ref.GetUid() == ownerUID.String()
	})
}

func (s *Service) storeLauncherGrant(ctx context.Context, name string, set *recordspb.PolicySet, binding *recordspb.PolicyBinding, ownerUID, identityUID uuid.UUID) error {
	err := s.policies.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
		record, err := tx.Policy(identitystore.Set, name)
		switch {
		case errors.Is(err, identitystore.ErrPolicyNotFound):
			record := newRecord(identitystore.Set, name, set)
			if err := tx.Insert(&record); err != nil {
				return err
			}
		case err != nil:
			return err
		default:
			stored, err := storedAs[*recordspb.PolicySet](record)
			if err != nil {
				return err
			}
			if !launcherOwned(stored, ownerUID) || !proto.Equal(stored.GetSpec(), set.GetSpec()) {
				return identitystore.ErrPolicyExists
			}
		}
		record, err = tx.Policy(identitystore.Binding, name)
		switch {
		case errors.Is(err, identitystore.ErrPolicyNotFound):
			_, err := insertBinding(tx, name, binding, identityUID)
			return err
		case err != nil:
			return err
		default:
			stored, err := storedAs[*recordspb.PolicyBinding](record)
			if err != nil {
				return err
			}
			if err := pinBinding(tx, binding.GetSpec(), false); err != nil {
				return err
			}
			pin := uuid.NullUUID{UUID: identityUID, Valid: true}
			if !launcherOwned(stored, ownerUID) || record.IdentityUID != pin || !sameLauncherBinding(stored.GetSpec(), binding.GetSpec()) {
				return identitystore.ErrPolicyExists
			}
			return nil
		}
	})
	return policyError(ctx, err)
}

// Normalize only the request. Stored bindings must already be UID-only.
func sameLauncherBinding(stored, requested *resourcepb.PolicyBindingSpec) bool {
	pinned := proto.CloneOf(requested)
	return omitBindingNames(pinned) == nil && proto.Equal(stored, pinned)
}
