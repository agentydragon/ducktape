package rpc

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	"k8s.io/apimachinery/pkg/util/sets"
)

// errBindingNameTaken is a PolicyBinding create that met an object of its name: a generated name's collision, which
// a retry resolves, or for a keyed grant, the binding an earlier call may have created.
var errBindingNameTaken = status.Error(codes.Aborted, "PolicyBinding creation conflicted; try again")

// createPolicyBinding inserts binding as name, pinning its subject to the Identity identityUID.
func (s *Service) createPolicyBinding(ctx context.Context, name string, binding *recordspb.PolicyBinding, expiresAt *timestamppb.Timestamp, identityUID uuid.UUID) (record identitystore.PolicyRecord, err error) {
	if expiresAt != nil {
		if err := expiresAt.CheckValid(); err != nil {
			return record, status.Error(codes.InvalidArgument, "expires_at must be a valid timestamp")
		}
		binding.Spec.ExpiresAt = expiresAt
	}
	err = s.policies.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
		record, err = insertBinding(tx, name, binding, identityUID)
		return err
	})
	if errors.Is(err, identitystore.ErrPolicyExists) {
		return record, errBindingNameTaken
	}
	return record, policyError(ctx, err)
}

// generatedBindingName is a fresh name beginning with prefix.
func generatedBindingName(prefix string) string {
	suffix := uuid.NewString()[:13]
	prefix = strings.TrimRight(prefix, ".-")
	if len(prefix) > 253-len(suffix)-1 {
		prefix = strings.TrimRight(prefix[:253-len(suffix)-1], ".-")
	}
	return prefix + "-" + suffix
}

// insertBinding checks and pins the subject Identity in the same transaction that commits the grant.
func insertBinding(tx *identitystore.PolicyTx, name string, binding *recordspb.PolicyBinding, expected uuid.UUID) (identitystore.PolicyRecord, error) {
	if err := pinBinding(tx, binding.GetSpec(), false); err != nil {
		return identitystore.PolicyRecord{}, err
	}
	if err := omitBindingNames(binding.GetSpec()); err != nil {
		return identitystore.PolicyRecord{}, err
	}
	record := newRecord(identitystore.Binding, name, binding)
	if subject := binding.GetSpec().GetSubject().GetIdentity(); subject != nil {
		uid, err := parseRecordUID(subject.GetUid())
		if err != nil {
			return record, err
		}
		if expected != uuid.Nil && uid != expected {
			return record, identitystore.ErrChanged
		}
		record.IdentityUID = uuid.NullUUID{UUID: uid, Valid: true}
		record.IdentityOwned = ownedByIdentity(binding, uid)
	}
	return record, tx.Insert(&record)
}

// ownedByIdentity reports whether the identity-uid label names this Identity incarnation.
func ownedByIdentity(binding *recordspb.PolicyBinding, uid uuid.UUID) bool {
	return uid != uuid.Nil && binding.GetLabels()[resolution.IdentityUIDLabel] == uid.String()
}

// identityRefMatches requires the exact live UID and honors an additional legacy name.
func identityRefMatches(ref *resourcepb.IdentityRef, name, uid string) bool {
	return ref != nil && uid != "" && ref.GetUid() == uid && (ref.GetName() == "" || ref.GetName() == name)
}

func (s *Service) getBinding(ctx context.Context, name string) (identitystore.PolicyRecord, *recordspb.PolicyBinding, error) {
	record, err := s.policies.Policy(ctx, identitystore.Binding, name)
	if err != nil {
		return record, nil, policyError(ctx, err)
	}
	binding, err := storedAs[*recordspb.PolicyBinding](record)
	return record, binding, policyError(ctx, err)
}

// removeBinding deletes the revision of a binding that was read, and no later one.
func (s *Service) removeBinding(ctx context.Context, read identitystore.PolicyRecord) error {
	err := s.policies.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
		record, err := tx.Policy(identitystore.Binding, read.Name)
		if err != nil {
			return err
		}
		if record.UID != read.UID || record.Revision != read.Revision {
			return identitystore.ErrPolicyChanged
		}
		return tx.Delete(record)
	})
	return policyError(ctx, err)
}

// fluxKustomizationNameLabel marks a binding that Flux applied from Git.
const fluxKustomizationNameLabel = "kustomize.toolkit.fluxcd.io/name"

func (s *Service) RevokeSandboxPolicyBinding(ctx context.Context, request *policypb.RevokeSandboxPolicyBindingRequest) (*policypb.RevokeSandboxPolicyBindingResponse, error) {
	if request.GetEnvironmentUid() == "" {
		return nil, status.Error(codes.InvalidArgument, "Environment UID is required")
	}
	uid := request.GetEnvironmentUid()
	if request.GetBindingUid() == "" {
		return nil, status.Error(codes.InvalidArgument, "PolicyBinding UID is required")
	}
	// API-only controllers cannot verify Sandbox ownership, even for a known binding.
	if s.environments == nil {
		return nil, errEnvironmentEvidenceUnavailable
	}
	name, err := s.recordName(ctx, identitystore.Binding, request.GetBindingName(), request.GetBindingUid())
	if err != nil {
		return nil, err
	}
	record, binding, err := s.getBinding(ctx, name)
	if err != nil {
		return nil, err
	}
	if record.UID.String() != request.GetBindingUid() {
		return nil, status.Error(codes.Aborted, "PolicyBinding changed; refresh the Sandbox policy view")
	}
	if _, fromFlux := binding.GetLabels()[fluxKustomizationNameLabel]; fromFlux {
		return nil, status.Error(codes.Aborted, "PolicyBinding is managed by Flux")
	}
	legacyName, err := operatorGrantOwner(binding, uid)
	if err != nil {
		return nil, err
	}
	identity, err := s.environmentIdentity(ctx, uid, legacyName)
	if err != nil {
		return nil, err
	}
	if !identityRefMatches(binding.GetSpec().GetSubject().GetIdentity(), identity.Name, identity.UID.String()) {
		return nil, status.Error(codes.Aborted, "PolicyBinding belongs to another Identity")
	}
	if err := s.removeBinding(ctx, record); err != nil {
		return nil, err
	}
	return &policypb.RevokeSandboxPolicyBindingResponse{}, nil
}

// operatorGrantOwner checks the exact Environment and returns the additional
// name pin carried by legacy grants. Controller grants are never revocable here.
func operatorGrantOwner(binding *recordspb.PolicyBinding, uid string) (string, error) {
	if owner := binding.GetEnvironmentOwner(); owner != nil {
		if owner.GetControllerManaged() || owner.GetUid() != uid {
			return "", status.Error(codes.Aborted, "PolicyBinding is not this Sandbox's operator grant")
		}
		return "", nil
	}
	var name string
	for _, owner := range binding.GetOwnerReferences() {
		if owner.GetKind() != reference.SandboxKind {
			continue
		}
		if owner.GetController() {
			return "", status.Error(codes.Aborted, "PolicyBinding is owned by the Sandbox controller")
		}
		if owner.GetApiVersion() != reference.EnvironmentAPIVersion || (name != "" && owner.GetName() != name) || owner.GetUid() != uid {
			return "", status.Error(codes.Aborted, "PolicyBinding belongs to another Sandbox incarnation")
		}
		name = owner.GetName()
		if err := validEnvironmentName(name); err != nil {
			return "", err
		}
	}
	if name == "" {
		return "", status.Error(codes.Aborted, "PolicyBinding is not this Sandbox's grant")
	}
	return name, nil
}

func validEnvironmentName(name string) error {
	if !reference.IsValidEnvironmentName(name) {
		return status.Error(codes.InvalidArgument, "invalid Sandbox name")
	}
	return nil
}

// environmentIdentity is the live Identity the exact Sandbox incarnation acts as: the one its
// spec.identity names. An operator grant on a Sandbox binds that Identity.
func (s *Service) environmentIdentity(ctx context.Context, uid, legacyName string) (identitystore.Record, error) {
	environment, err := s.environment(ctx, uid)
	if err != nil {
		return identitystore.Record{}, err
	}
	if legacyName != "" && environment.name != legacyName {
		return identitystore.Record{}, errEnvironmentNotFound
	}
	if environment.deleting {
		return identitystore.Record{}, errEnvironmentNotFound
	}
	if environment.identityUID != "" {
		identity, err := s.mutationIdentity(ctx, "", environment.identityUID)
		if err != nil {
			return identitystore.Record{}, err
		}
		if !environment.matchesIdentity(identity.Name, identity.UID.String()) {
			return identitystore.Record{}, errIdentityNotFound
		}
		return identity, nil
	}
	if environment.identity == "" {
		return identitystore.Record{}, status.Error(codes.FailedPrecondition, "Sandbox acts as no Identity")
	}
	return s.getIdentity(ctx, environment.identity, status.Error(codes.FailedPrecondition, "the Sandbox's Identity does not exist"))
}

func (s *Service) requireKnownPolicySets(ctx context.Context, names []string) error {
	records, err := s.policies.Policies(ctx, identitystore.Set)
	if err != nil {
		slog.ErrorContext(ctx, "PolicyService PolicySet read failed", "error", err)
		return status.Error(codes.Unavailable, "PolicySet inventory is unavailable")
	}
	known := sets.New[string]()
	for _, record := range records {
		known.Insert(record.Name)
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

// Bindings can omit names only after admission has verified the pins.
// A set deleted between request validation and insertion cannot be granted.
func omitBindingNames(spec *resourcepb.PolicyBindingSpec) error {
	if subject := spec.GetSubject().GetIdentity(); subject != nil {
		if _, err := parseRecordUID(subject.GetUid()); err != nil {
			return err
		}
		subject.Name = ""
	}
	for _, ref := range spec.GetPolicySetRefs() {
		if _, err := parseRecordUID(ref.GetUid()); err != nil {
			return identitystore.ErrPolicyNotFound
		}
		ref.Name = ""
	}
	return nil
}
