package rpc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/environments/reference"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	"github.com/google/uuid"

	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
)

// errBindingNameTaken is a PolicyBinding create that met an object of its name: a generated name's collision, which
// a retry resolves, or for a keyed grant, the binding an earlier call may have created.
var errBindingNameTaken = status.Error(codes.Aborted, "PolicyBinding creation conflicted; try again")

func (s *Service) createPolicyBinding(ctx context.Context, binding *policyapi.PolicyBinding, expiresAt *timestamppb.Timestamp, identityUID uuid.UUID) error {
	if expiresAt != nil {
		if err := expiresAt.CheckValid(); err != nil {
			return status.Error(codes.InvalidArgument, "expires_at must be a valid timestamp")
		}
		converted := metav1.NewTime(expiresAt.AsTime().UTC())
		binding.Spec.ExpiresAt = &converted
	}
	err := s.policies.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
		return insertBinding(tx, binding, identityUID)
	})
	if errors.Is(err, identitystore.ErrPolicyExists) {
		return errBindingNameTaken
	}
	return policyError(ctx, err)
}

// insertBinding checks and pins the subject Identity in the same transaction that commits the grant.
func insertBinding(tx *identitystore.PolicyTx, binding *policyapi.PolicyBinding, expected uuid.UUID) error {
	name := binding.Name
	if name == "" {
		suffix := uuid.NewString()[:13]
		prefix := strings.TrimRight(binding.GenerateName, ".-")
		if len(prefix) > 253-len(suffix)-1 {
			prefix = strings.TrimRight(prefix[:253-len(suffix)-1], ".-")
		}
		name = prefix + "-" + suffix
	}
	meta := newPolicyMeta(binding.Namespace, name)
	binding.Name, binding.UID, binding.Generation = meta.Name, meta.UID, meta.Generation
	binding.CreationTimestamp = meta.CreationTimestamp
	if err := pinBinding(tx, &binding.Spec, nil); err != nil {
		return err
	}
	if err := omitGeneratedNames(&binding.Spec); err != nil {
		return err
	}
	record, err := recordObject(binding, identitystore.Binding)
	if err != nil {
		return err
	}
	if binding.Spec.Subject.Identity != nil {
		uid, err := parseRecordUID(binding.Spec.Subject.Identity.UID)
		if err != nil {
			return err
		}
		if expected != uuid.Nil && uid != expected {
			return identitystore.ErrChanged
		}
		record.IdentityUID = uuid.NullUUID{UUID: uid, Valid: true}
		record.IdentityOwned = binding.OwnedByIdentity(types.UID(uid.String()))
	}
	if err := tx.Insert(&record); err != nil {
		return err
	}
	return record.Decode(binding)
}

func (s *Service) getBinding(ctx context.Context, name string) (*policyapi.PolicyBinding, error) {
	binding := &policyapi.PolicyBinding{}
	record, err := s.policies.Policy(ctx, identitystore.Binding, name)
	if err != nil {
		return nil, policyError(ctx, err)
	}
	return binding, policyError(ctx, record.Decode(binding))
}

func (s *Service) removeBinding(ctx context.Context, binding *policyapi.PolicyBinding) error {
	err := s.policies.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
		record, err := tx.Policy(identitystore.Binding, binding.Name)
		if err != nil {
			return err
		}
		if record.UID.String() != string(binding.UID) || binding.ResourceVersion != fmt.Sprint(record.Revision) {
			return identitystore.ErrPolicyChanged
		}
		return tx.Delete(record)
	})
	return policyError(ctx, err)
}

func (s *Service) RevokeSandboxPolicyBinding(ctx context.Context, request *policypb.RevokeSandboxPolicyBindingRequest) (*policypb.RevokeSandboxPolicyBindingResponse, error) {
	if request.GetEnvironmentUid() == "" {
		return nil, status.Error(codes.InvalidArgument, "Environment UID is required")
	}
	target := &identitypb.EnvironmentTarget{Namespace: s.namespace, Uid: request.GetEnvironmentUid()}
	if request.GetBindingUid() == "" {
		return nil, status.Error(codes.InvalidArgument, "PolicyBinding UID is required")
	}
	// API-only controllers cannot verify Sandbox ownership, even for a known binding.
	if s.environments == nil {
		return nil, errSandboxEvidenceUnavailable
	}
	name, err := s.recordName(ctx, identitystore.Binding, request.GetBindingName(), request.GetBindingUid())
	if err != nil {
		return nil, err
	}
	binding, err := s.getBinding(ctx, name)
	if err != nil {
		return nil, err
	}
	if string(binding.UID) != request.GetBindingUid() {
		return nil, status.Error(codes.Aborted, "PolicyBinding changed; refresh the Sandbox policy view")
	}
	if _, fromFlux := binding.Labels[policyapi.FluxKustomizationNameLabel]; fromFlux {
		return nil, status.Error(codes.Aborted, "PolicyBinding is managed by Flux")
	}
	// Only the legacy operator grant for this Sandbox incarnation: its one non-controller Sandbox owner reference.
	ownedBySandbox := false
	for _, owner := range binding.OwnerReferences {
		if owner.Kind != reference.SandboxKind {
			continue
		}
		if owner.Controller != nil && *owner.Controller {
			return nil, status.Error(codes.Aborted, "PolicyBinding is owned by the Sandbox controller")
		}
		if owner.APIVersion != reference.SandboxAPIVersion || (target.Name != "" && owner.Name != target.Name) || string(owner.UID) != target.Uid {
			return nil, status.Error(codes.Aborted, "PolicyBinding belongs to another Sandbox incarnation")
		}
		target.Name = owner.Name
		ownedBySandbox = true
	}
	if !ownedBySandbox {
		return nil, status.Error(codes.Aborted, "PolicyBinding is not this Sandbox's grant")
	}
	if err := validSandboxName(target.Name); err != nil {
		return nil, err
	}
	identity, err := s.sandboxIdentity(ctx, target)
	if err != nil {
		return nil, err
	}
	if !revocableSubject(binding.Spec.Subject.Identity, identity) {
		return nil, status.Error(codes.Aborted, "PolicyBinding belongs to another Identity")
	}
	if binding.UID == "" || binding.ResourceVersion == "" {
		return nil, status.Error(codes.Aborted, "PolicyBinding identity is unavailable; refresh the Sandbox policy view")
	}
	if err := s.removeBinding(ctx, binding); err != nil {
		return nil, err
	}
	return &policypb.RevokeSandboxPolicyBindingResponse{}, nil
}

// Old grants without a subject pin must remain revocable by name after
// ownership checks. Never use this fallback for authorization.
func revocableSubject(ref *policyapi.IdentityRef, identity identitystore.Record) bool {
	if ref != nil && ref.UID == "" {
		return ref.Name != "" && ref.Name == identity.Name
	}
	return ref.Matches(identity.Name, identity.UID.String())
}

func validSandboxName(name string) error {
	if !reference.IsValidSandboxName(name) {
		return status.Error(codes.InvalidArgument, "invalid Sandbox name")
	}
	return nil
}

// sandboxIdentity is the live Identity the exact Sandbox incarnation acts as: the one its
// spec.identity names. An operator grant on a Sandbox binds that Identity.
func (s *Service) sandboxIdentity(ctx context.Context, target *identitypb.EnvironmentTarget) (identitystore.Record, error) {
	sandbox, err := s.sandbox(ctx, target.GetUid())
	if err != nil {
		return identitystore.Record{}, err
	}
	if sandbox.name != target.GetName() {
		return identitystore.Record{}, errSandboxNotFound
	}
	if sandbox.deleting {
		return identitystore.Record{}, errSandboxNotFound
	}
	if sandbox.identity == "" {
		return identitystore.Record{}, status.Error(codes.FailedPrecondition, "Sandbox acts as no Identity")
	}
	return s.getIdentity(ctx, sandbox.identity, status.Error(codes.FailedPrecondition, "the Sandbox's Identity does not exist"))
}

func (s *Service) requireKnownPolicySets(ctx context.Context, names []string) error {
	list, err := s.listSets(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "PolicyService PolicySet read failed", "error", err)
		return status.Error(codes.Unavailable, "PolicySet inventory is unavailable")
	}
	known := sets.New[string]()
	for _, set := range list {
		known.Insert(set.Name)
	}
	missing, seen := sets.New[string](), sets.New[string]()
	for _, name := range names {
		if name == "" {
			return status.Error(codes.InvalidArgument, "PolicySet names must not be empty")
		}
		if seen.Has(name) {
			return status.Error(codes.InvalidArgument, "PolicySet names must be unique")
		}
		seen.Insert(name)
		if !known.Has(name) {
			missing.Insert(name)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return status.Error(codes.InvalidArgument, "unknown PolicySets: "+strings.Join(sets.List(missing), ", "))
}

// Generated grants can omit names only after admission has verified the pins.
// A set deleted between request validation and insertion cannot be granted.
func omitGeneratedNames(spec *policyapi.PolicyBindingSpec) error {
	if subject := spec.Subject.Identity; subject != nil {
		if _, err := parseRecordUID(subject.UID); err != nil {
			return err
		}
		subject.Name = ""
	}
	for i, ref := range spec.PolicySetRefs {
		if _, err := parseRecordUID(ref.UID); err != nil {
			return identitystore.ErrPolicyNotFound
		}
		spec.PolicySetRefs[i].Name = ""
	}
	return nil
}
