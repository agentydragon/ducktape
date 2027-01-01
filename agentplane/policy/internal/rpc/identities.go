package rpc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/google/uuid"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/util/validation"
)

func identityMessage(record identitystore.Record, namespace string) *policypb.Identity {
	return &policypb.Identity{
		Identity: &policypb.PolicyResourceIdentity{Namespace: namespace, Name: record.Name, Uid: record.UID.String()},
		Spec:     &resourcepb.IdentitySpec{Description: record.Description, OidcLogin: record.OidcLogin},
		Revision: &record.Revision,
	}
}

// GetIdentityName looks up the exact live subject pinned by a credential.
func (s *Service) GetIdentityName(ctx context.Context, raw string) (string, bool, error) {
	uid, err := parseRecordUID(raw)
	if err != nil {
		return "", false, nil
	}
	record, err := s.policies.GetByUID(ctx, uid)
	if errors.Is(err, identitystore.ErrNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return record.Name, true, nil
}

// GetIdentityUID resolves an Identity name in the policy namespace.
func (s *Service) GetIdentityUID(ctx context.Context, name string) (string, bool, error) {
	record, err := s.policies.Get(ctx, name)
	if errors.Is(err, identitystore.ErrNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return record.UID.String(), true, nil
}

func unavailableIdentity(ctx context.Context, operation string, err error) error {
	if ctx.Err() != nil {
		return status.FromContextError(ctx.Err()).Err()
	}
	slog.ErrorContext(ctx, "PolicyService Identity "+operation+" failed", "error", err)
	return status.Error(codes.Unavailable, "Identity could not be "+operation)
}

func (s *Service) ResolveIdentityReference(ctx context.Context, request *policypb.ResolveIdentityReferenceRequest) (*policypb.ResolveIdentityReferenceResponse, error) {
	identity, err := s.lookupIdentity(ctx, request.GetName(), request.GetUid())
	if err != nil {
		return nil, err
	}
	return &policypb.ResolveIdentityReferenceResponse{Identity: &identitypb.Identity{Name: identity.Name, Uid: identity.UID.String()}}, nil
}

// GetIdentity reads the store itself, not a watch view, so it sees an Identity as soon as CreateIdentity returns.
func (s *Service) GetIdentity(ctx context.Context, request *policypb.GetIdentityRequest) (*policypb.GetIdentityResponse, error) {
	if err := s.requireRecordReader(ctx, policypb.PolicyService_GetIdentity_FullMethodName); err != nil {
		return nil, err
	}
	identity, err := s.lookupIdentity(ctx, request.GetName(), request.GetUid())
	if err != nil {
		return nil, err
	}
	return &policypb.GetIdentityResponse{Identity: identityMessage(identity, s.namespace)}, nil
}

func (s *Service) lookupIdentity(ctx context.Context, name, uid string) (identitystore.Record, error) {
	if (name == "") == (uid == "") {
		return identitystore.Record{}, status.Error(codes.InvalidArgument, "exactly one Identity name or UID is required")
	}
	return s.selectedIdentity(ctx, name, uid)
}

func (s *Service) DeleteIdentity(ctx context.Context, request *policypb.DeleteIdentityRequest) (*policypb.DeleteIdentityResponse, error) {
	if err := s.requirePolicyWriter(ctx); err != nil {
		return nil, err
	}
	if request.GetUid() == "" {
		return nil, status.Error(codes.InvalidArgument, "Identity UID is required")
	}
	if request.GetNamespace() != "" && request.GetNamespace() != s.namespace {
		return nil, status.Error(codes.NotFound, "Identity not found")
	}
	identity, err := s.selectedIdentity(ctx, request.GetName(), request.GetUid())
	if err != nil {
		return nil, err
	}
	if identity.UID.String() != request.GetUid() {
		return nil, status.Error(codes.Aborted, "Identity changed; refresh the identities view")
	}
	revision, err := s.policies.Delete(ctx, identity.Name, identity.UID, request.GetValidateOnly())
	var claimed *identitystore.ClaimedError
	var references *identitystore.PolicyReferencesError
	var workloadReferences *identitystore.WorkloadRegistrationReferencesError
	switch {
	case errors.As(err, &claimed):
		return nil, claimedRefusal(claimed)
	case errors.As(err, &workloadReferences):
		return nil, workloadReferencesError(workloadReferences.Names)
	case errors.As(err, &references):
		return nil, bindingReferencesError(references.Names)
	case errors.Is(err, identitystore.ErrNotFound):
		return nil, errIdentityNotFound
	case errors.Is(err, identitystore.ErrChanged):
		return nil, status.Error(codes.Aborted, "Identity changed; refresh the identities view")
	case err != nil:
		return nil, unavailableIdentity(ctx, "deleted", err)
	}
	if request.GetValidateOnly() {
		return &policypb.DeleteIdentityResponse{}, nil
	}
	return &policypb.DeleteIdentityResponse{Revision: &revision}, nil
}

// workloadRegistrationKind is the violation type naming a workload registration that blocks an
// Identity's deletion. The app's Identity page matches it (frontend/identities/client.ts).
const workloadRegistrationKind = "WorkloadCredential"

func workloadReferencesError(names []string) error {
	failure := &errdetails.PreconditionFailure{}
	for _, name := range names {
		failure.Violations = append(failure.Violations, &errdetails.PreconditionFailure_Violation{
			Type: workloadRegistrationKind, Subject: name, Description: "acts as this Identity",
		})
	}
	refusal, err := status.New(codes.FailedPrecondition, "Identity is named by WorkloadCredentials: "+strings.Join(names, ", ")).WithDetails(failure)
	if err != nil {
		return status.Errorf(codes.Internal, "Identity refusal could not be encoded: %v", err)
	}
	return refusal.Err()
}

func bindingReferencesError(names []string) error {
	failure := &errdetails.PreconditionFailure{}
	for _, name := range names {
		failure.Violations = append(failure.Violations, &errdetails.PreconditionFailure_Violation{
			Type: "PolicyBinding", Subject: name, Description: "names this Identity and is not owned by it",
		})
	}
	refusal, err := status.New(codes.FailedPrecondition, "Identity is named by PolicyBindings it does not own: "+strings.Join(names, ", ")).WithDetails(failure)
	if err != nil {
		return status.Errorf(codes.Internal, "Identity refusal could not be encoded: %v", err)
	}
	return refusal.Err()
}

func (s *Service) CreateIdentity(ctx context.Context, request *policypb.CreateIdentityRequest) (*policypb.CreateIdentityResponse, error) {
	_, delegated, err := s.policyWriter(ctx)
	if err != nil {
		return nil, err
	}
	if delegated && request.GetOidcLogin() != nil {
		return nil, status.Error(codes.PermissionDenied, "a delegated Action cannot attach an OIDC login")
	}
	if request.GetName() == "" || request.GetDescription() == "" {
		return nil, status.Error(codes.InvalidArgument, "Identity name and description are required")
	}
	if errs := validation.IsDNS1123Subdomain(request.GetName()); len(errs) > 0 {
		return nil, status.Error(codes.InvalidArgument, "Identity name must be a DNS subdomain: "+strings.Join(errs, "; "))
	}
	unkeyed := proto.CloneOf(request)
	unkeyed.IdempotencyKey = ""
	keyed, err := keyedRequest(request.GetIdempotencyKey(), unkeyed)
	if err != nil {
		return nil, err
	}
	identity, err := s.policies.Create(ctx, request.GetName(), request.GetDescription(), request.GetOidcLogin(), keyed)
	switch {
	case errors.Is(err, identitystore.ErrNameTaken):
		return nil, status.Error(codes.AlreadyExists, "an Identity of that name exists")
	case errors.Is(err, identitystore.ErrLoginTaken):
		return nil, status.Error(codes.AlreadyExists, err.Error())
	case errors.Is(err, identitystore.ErrKeyConflict):
		return nil, status.Error(codes.AlreadyExists, "this idempotency_key created another Identity request")
	case errors.Is(err, identitystore.ErrKeyDeleted):
		return nil, status.Error(codes.AlreadyExists, "this idempotency_key's Identity was deleted")
	case err != nil:
		return nil, unavailableIdentity(ctx, "created", err)
	}
	return &policypb.CreateIdentityResponse{Identity: identityMessage(identity, s.namespace)}, nil
}

var errIdentityNotFound = status.Error(codes.NotFound, "Identity not found")

// getIdentity reads the Identity of name; missing is the error when there is none.
func (s *Service) getIdentity(ctx context.Context, name string, missing error) (identitystore.Record, error) {
	identity, err := s.policies.Get(ctx, name)
	if errors.Is(err, identitystore.ErrNotFound) {
		return identitystore.Record{}, missing
	}
	if err != nil {
		if ctx.Err() != nil {
			return identitystore.Record{}, status.FromContextError(ctx.Err()).Err()
		}
		slog.ErrorContext(ctx, "PolicyService Identity read failed", "error", err)
		return identitystore.Record{}, status.Error(codes.Unavailable, "Identity is unavailable")
	}
	return identity, nil
}

// When a UID is supplied, resolve by UID and let a supplied name only confirm
// the incarnation it names; name-only requests keep the name path. Each
// mutation still checks the requested UID at the write.
func (s *Service) selectedIdentity(ctx context.Context, name, raw string) (identitystore.Record, error) {
	if raw == "" {
		if name == "" {
			return identitystore.Record{}, status.Error(codes.InvalidArgument, "exactly one Identity name or UID is required")
		}
		return s.getIdentity(ctx, name, errIdentityNotFound)
	}
	uid, err := parseRecordUID(raw)
	if err != nil {
		// An unparsable UID with a name is a stale incarnation, not a
		// malformed request: resolve by name and let the caller's UID
		// check refuse it.
		if name != "" {
			return s.getIdentity(ctx, name, errIdentityNotFound)
		}
		return identitystore.Record{}, err
	}
	record, err := s.policies.GetByUID(ctx, uid)
	if err != nil {
		// A UID that names no live Identity but a name that does is a stale
		// incarnation: return the named record and let the caller's UID
		// check refuse it, as a name-first lookup did.
		if name != "" && errors.Is(err, identitystore.ErrNotFound) {
			return s.getIdentity(ctx, name, errIdentityNotFound)
		}
		return identitystore.Record{}, policyError(ctx, err)
	}
	if name != "" && record.Name != name {
		return identitystore.Record{}, errIdentityNotFound
	}
	return record, nil
}

func (s *Service) GrantIdentityPolicyBinding(ctx context.Context, request *policypb.GrantIdentityPolicyBindingRequest) (*policypb.GrantIdentityPolicyBindingResponse, error) {
	if err := s.requirePolicyWriter(ctx); err != nil {
		return nil, err
	}
	if request.GetIdentityUid() == "" {
		return nil, status.Error(codes.InvalidArgument, "Identity UID is required")
	}
	if len(request.GetPolicySets()) == 0 {
		return nil, status.Error(codes.InvalidArgument, "at least one PolicySet is required")
	}
	identity, err := s.selectedIdentity(ctx, request.GetIdentityName(), request.GetIdentityUid())
	if err != nil {
		return nil, err
	}
	uid := identity.UID.String()
	if uid != request.GetIdentityUid() {
		return nil, status.Error(codes.NotFound, "Identity not found")
	}
	if err := s.requireKnownPolicySets(ctx, request.GetPolicySets()); err != nil {
		return nil, err
	}
	unkeyed := proto.CloneOf(request)
	unkeyed.IdempotencyKey = ""
	unkeyed.IdentityName = identity.Name
	keyed, err := keyedGrant(request.GetIdempotencyKey(), unkeyed)
	if err != nil {
		return nil, err
	}
	binding := &recordspb.PolicyBinding{
		Generation: 1,
		// DeleteIdentity removes this grant in the transaction that tombstones the Identity.
		Labels: map[string]string{resolution.IdentityUIDLabel: uid},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Name: identity.Name}}},
			PolicySetRefs: requestedSets(request.GetPolicySets()),
		},
		Grant: keyed,
	}
	name := generatedBindingName(identity.Name)
	if keyed != nil {
		name = keyedBindingName(identity, request.GetIdempotencyKey())
	}
	created, err := s.createPolicyBinding(ctx, name, binding, request.GetExpiresAt(), identity.UID)
	if err != nil {
		if keyed == nil || !errors.Is(err, errBindingNameTaken) {
			return nil, err
		}
		if created, err = s.retriedIdentityBinding(ctx, name, identity.UID, keyed); err != nil {
			return nil, err
		}
	}
	message, err := PolicyBindingMessage(created, s.namespace)
	if err != nil {
		slog.ErrorContext(ctx, "PolicyService created an invalid PolicyBinding", "error", err)
		return nil, status.Error(codes.Internal, "PolicyBinding response is invalid")
	}
	return &policypb.GrantIdentityPolicyBindingResponse{Binding: message}, nil
}

// requestedSets leaves resolution to the writer transaction.
func requestedSets(names []string) []*resourcepb.SetReference {
	refs := make([]*resourcepb.SetReference, len(names))
	for i, name := range names {
		refs[i] = &resourcepb.SetReference{Name: name}
	}
	return refs
}

func (s *Service) RevokeIdentityPolicyBinding(ctx context.Context, request *policypb.RevokeIdentityPolicyBindingRequest) (*policypb.RevokeIdentityPolicyBindingResponse, error) {
	if err := s.requirePolicyWriter(ctx); err != nil {
		return nil, err
	}
	if request.GetIdentityUid() == "" || request.GetBindingUid() == "" {
		return nil, status.Error(codes.InvalidArgument, "Identity and PolicyBinding UIDs are required")
	}
	identity, err := s.selectedIdentity(ctx, request.GetIdentityName(), request.GetIdentityUid())
	if err != nil {
		return nil, err
	}
	uid := identity.UID.String()
	if uid != request.GetIdentityUid() {
		return nil, status.Error(codes.NotFound, "Identity not found")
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
		return nil, status.Error(codes.Aborted, "PolicyBinding changed; refresh the Identity view")
	}
	if !ownedByIdentity(binding, identity.UID) || !identityRefMatches(binding.GetSpec().GetSubject().GetIdentity(), uid) {
		return nil, status.Error(codes.Aborted, "PolicyBinding is not owned by this Identity")
	}
	if err := s.removeBinding(ctx, record); err != nil {
		return nil, err
	}
	return &policypb.RevokeIdentityPolicyBindingResponse{}, nil
}

// keyedBindingName is the one name a grant keyed by key on identity takes, so that a retry meets the binding the
// first call created. It derives from the Identity's UID as well, so a same-named successor's grants never collide
// with a predecessor's that garbage collection has yet to remove.
func keyedBindingName(identity identitystore.Record, key string) string {
	sum := sha256.Sum256([]byte(identity.UID.String() + "\x00" + key))
	suffix := "-" + hex.EncodeToString(sum[:8])
	prefix := identity.Name
	if limit := validation.DNS1123SubdomainMaxLength - len(suffix); len(prefix) > limit {
		prefix = strings.TrimRight(prefix[:limit], ".-")
	}
	return prefix + suffix
}

// retriedIdentityBinding is the binding of name that an earlier grant keyed as keyed created on the Identity
// incarnation owner.
func (s *Service) retriedIdentityBinding(ctx context.Context, name string, owner uuid.UUID, keyed *recordspb.KeyedRequest) (identitystore.PolicyRecord, error) {
	record, binding, err := s.getBinding(ctx, name)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return record, status.Error(codes.Aborted, "PolicyBinding changed; try again")
		}
		return record, err
	}
	if !ownedByIdentity(binding, owner) || !proto.Equal(binding.GetGrant(), keyed) {
		return record, status.Error(codes.AlreadyExists, "this idempotency_key granted the Identity another request")
	}
	return record, nil
}

const maxIdempotencyKeyLength = 200

// keyedRequest is the idempotency record of a request keyed by key whose other fields are unkeyed, or nil without a key.
func keyedRequest(key string, unkeyed proto.Message) (*identitystore.Keyed, error) {
	if key == "" {
		return nil, nil
	}
	if utf8.RuneCountInString(key) > maxIdempotencyKeyLength {
		return nil, status.Errorf(codes.InvalidArgument, "idempotency_key must be 1 to %d characters", maxIdempotencyKeyLength)
	}
	// Deterministic marshalling is stable for one schema. A field added later is absent until set, so it leaves the
	// digest of a request that does not set it unchanged.
	encoded, err := proto.MarshalOptions{Deterministic: true}.Marshal(unkeyed)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "request could not be digested: %v", err)
	}
	digest := sha256.Sum256(encoded)
	return &identitystore.Keyed{Key: key, Digest: hex.EncodeToString(digest[:])}, nil
}

// keyedGrant is the record of a grant keyed by key whose other fields are unkeyed, or nil without a key.
func keyedGrant(key string, unkeyed proto.Message) (*recordspb.KeyedRequest, error) {
	keyed, err := keyedRequest(key, unkeyed)
	if err != nil || keyed == nil {
		return nil, err
	}
	return &recordspb.KeyedRequest{IdempotencyKey: keyed.Key, RequestDigest: keyed.Digest}, nil
}
