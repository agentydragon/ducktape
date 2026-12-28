package rpc

import (
	"context"
	"errors"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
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
		child, err := s.selectedIdentity(ctx, "", request.GetExecutionIdentityUid())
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
		subject = &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{}}}
	} else if err := validateSubject(subject); err != nil {
		return nil, err
	}
	if pin := subject.GetIdentity().GetUid(); pin != "" && pin != identityUID.String() {
		return nil, status.Error(codes.InvalidArgument, "conflicting launcher Identity UIDs")
	}
	subject.GetIdentity().Uid = identityUID.String()

	name := environment.name + ".launcher"
	owner := &policypb.PolicyEnvironmentOwner{Uid: ownerUID.String()}
	set := &recordspb.PolicySet{Generation: 1, EnvironmentOwner: owner, Spec: spec}
	binding := &recordspb.PolicyBinding{
		Generation: 1, EnvironmentOwner: owner, Labels: map[string]string{resolution.IdentityUIDLabel: identityUID.String()},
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
	var operations []resourcepb.SessionAccess_Operation
	for _, grant := range grants {
		switch grant {
		case "session_read":
			operations = append(operations, resourcepb.SessionAccess_OPERATION_READ)
		case "session_control":
			operations = append(operations, resourcepb.SessionAccess_OPERATION_CONTROL)
		case "session_create":
			operations = append(operations, resourcepb.SessionAccess_OPERATION_CREATE)
		case "send_message":
			spec.Grants = []*resourcepb.Grant{{Permission: &resourcepb.Grant_SendMessage{SendMessage: &resourcepb.SandboxTargets{Sandboxes: []*resourcepb.SandboxTarget{{Uid: uid.String()}}}}}}
		default:
			return nil, status.Errorf(codes.InvalidArgument, "unknown launcher grant %q", grant)
		}
	}
	if len(operations) > 0 {
		slices.Sort(operations)
		spec.Grants = append(spec.Grants, &resourcepb.Grant{Permission: &resourcepb.Grant_Session{Session: &resourcepb.SessionAccess{Operations: slices.Compact(operations), TargetIdentity: target}}})
		if slices.Contains(operations, resourcepb.SessionAccess_OPERATION_CREATE) {
			spec.Grants = append(spec.Grants, &resourcepb.Grant{Permission: &resourcepb.Grant_Environment{Environment: &resourcepb.EnvironmentAccess{
				Operations: []resourcepb.EnvironmentAccess_Operation{resourcepb.EnvironmentAccess_OPERATION_BIND_SESSION, resourcepb.EnvironmentAccess_OPERATION_READ},
				Environments: []*resourcepb.EnvironmentSelector{{
					Sandbox: &resourcepb.SandboxTarget{Uid: uid.String()}, BoundIdentity: &resourcepb.BoundIdentitySelector{Uid: target.GetUid()},
				}},
			}}})
		}
	}
	if len(spec.GetGrants()) == 0 {
		return nil, status.Error(codes.InvalidArgument, "at least one launcher grant is required")
	}
	return spec, nil
}

func launcherOwned(record resolution.Ownership, ownerUID uuid.UUID) bool {
	owner := record.GetEnvironmentOwner()
	return owner.GetUid() == ownerUID.String() && !owner.GetControllerManaged()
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
