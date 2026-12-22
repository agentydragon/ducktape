package rpc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"
	"unicode/utf8"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	"github.com/agentydragon/ducktape/agentplane/policy/resolution"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
)

func identityMessage(record identitystore.Record, namespace string) *policypb.Identity {
	return &policypb.Identity{
		Identity: &policypb.PolicyResourceIdentity{Namespace: namespace, Name: record.Name, Uid: record.UID.String()},
		Spec:     &resourcepb.IdentitySpec{Description: record.Description},
		Revision: &record.Revision,
	}
}

// GetIdentityUID resolves a live Identity for workload credentials.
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

// GetIdentity reads the store itself, not a watch view, so it sees an Identity as soon as CreateIdentity returns.
func (s *Service) GetIdentity(ctx context.Context, request *policypb.GetIdentityRequest) (*policypb.GetIdentityResponse, error) {
	if err := s.requireReader(ctx); err != nil {
		return nil, err
	}
	if request.GetName() == "" {
		return nil, status.Error(codes.InvalidArgument, "Identity name is required")
	}
	identity, err := s.getIdentity(ctx, request.GetName(), errIdentityNotFound)
	if err != nil {
		return nil, err
	}
	return &policypb.GetIdentityResponse{Identity: identityMessage(identity, s.namespace)}, nil
}

func (s *Service) DeleteIdentity(ctx context.Context, request *policypb.DeleteIdentityRequest) (*policypb.DeleteIdentityResponse, error) {
	if request.GetUid() == "" {
		return nil, status.Error(codes.InvalidArgument, "Identity UID is required")
	}
	if request.GetNamespace() != "" && request.GetNamespace() != s.namespace {
		return nil, status.Error(codes.NotFound, "Identity not found")
	}
	identity, err := s.mutationIdentity(ctx, request.GetName(), request.GetUid())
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
// Identity's deletion. The app's Identity page matches it (app/frontend/identities/client.ts).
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
		return status.Error(codes.Internal, "Identity refusal could not be encoded")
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
		return status.Error(codes.Internal, "Identity refusal could not be encoded")
	}
	return refusal.Err()
}

func (s *Service) CreateIdentity(ctx context.Context, request *policypb.CreateIdentityRequest) (*policypb.CreateIdentityResponse, error) {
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
	identity, err := s.policies.Create(ctx, request.GetName(), request.GetDescription(), keyed)
	switch {
	case errors.Is(err, identitystore.ErrNameTaken):
		return nil, status.Error(codes.AlreadyExists, "an Identity of that name exists")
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

// Named requests retain their existing stale-name errors. Each mutation still
// checks the requested UID at the write, including after a name is reused.
func (s *Service) mutationIdentity(ctx context.Context, name, raw string) (identitystore.Record, error) {
	if name != "" {
		return s.getIdentity(ctx, name, errIdentityNotFound)
	}
	uid, err := parseRecordUID(raw)
	if err != nil {
		return identitystore.Record{}, err
	}
	record, err := s.policies.GetByUID(ctx, uid)
	return record, policyError(ctx, err)
}

func (s *Service) GrantIdentityPolicyBinding(ctx context.Context, request *policypb.GrantIdentityPolicyBindingRequest) (*policypb.GrantIdentityPolicyBindingResponse, error) {
	if request.GetIdentityUid() == "" {
		return nil, status.Error(codes.InvalidArgument, "Identity UID is required")
	}
	if len(request.GetPolicySets()) == 0 {
		return nil, status.Error(codes.InvalidArgument, "at least one PolicySet is required")
	}
	identity, err := s.mutationIdentity(ctx, request.GetIdentityName(), request.GetIdentityUid())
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
	record, err := idempotencyRecord(request.GetIdempotencyKey(), unkeyed)
	if err != nil {
		return nil, err
	}
	binding := &policyapi.PolicyBinding{
		TypeMeta: metav1.TypeMeta{APIVersion: policyapi.SchemeGroupVersion.String(), Kind: "PolicyBinding"},
		ObjectMeta: metav1.ObjectMeta{
			Namespace: s.namespace, GenerateName: identity.Name + "-", Annotations: record,
			// DeleteIdentity removes this grant in the transaction that tombstones the Identity.
			Labels: map[string]string{resolution.IdentityUIDLabel: uid},
		},
		Spec: policyapi.PolicyBindingSpec{
			Subject:       policyapi.Subject{Identity: &policyapi.IdentityRef{Name: identity.Name}},
			PolicySetRefs: policyapi.RequestedSets(request.GetPolicySets()),
		},
	}
	if record != nil {
		binding.GenerateName, binding.Name = "", keyedBindingName(identity, request.GetIdempotencyKey())
	}
	if err := s.createPolicyBinding(ctx, binding, request.GetExpiresAt(), identity.UID); err != nil {
		if record == nil || !errors.Is(err, errBindingNameTaken) {
			return nil, err
		}
		if binding, err = s.retriedIdentityBinding(ctx, binding.Name, types.UID(uid), record); err != nil {
			return nil, err
		}
	}
	message, err := bindingMessageWithIdentityUID(binding, uid)
	if err != nil {
		slog.ErrorContext(ctx, "PolicyService created an invalid PolicyBinding", "error", err)
		return nil, status.Error(codes.Internal, "PolicyBinding response is invalid")
	}
	return &policypb.GrantIdentityPolicyBindingResponse{Binding: message}, nil
}

func (s *Service) RevokeIdentityPolicyBinding(ctx context.Context, request *policypb.RevokeIdentityPolicyBindingRequest) (*policypb.RevokeIdentityPolicyBindingResponse, error) {
	if request.GetIdentityUid() == "" || request.GetBindingUid() == "" {
		return nil, status.Error(codes.InvalidArgument, "Identity and PolicyBinding UIDs are required")
	}
	identity, err := s.mutationIdentity(ctx, request.GetIdentityName(), request.GetIdentityUid())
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
	binding, err := s.getBinding(ctx, name)
	if err != nil {
		return nil, err
	}
	if string(binding.UID) != request.GetBindingUid() || binding.ResourceVersion == "" {
		return nil, status.Error(codes.Aborted, "PolicyBinding changed; refresh the Identity view")
	}
	if _, managed := binding.Labels[policyapi.FluxKustomizationNameLabel]; managed {
		return nil, status.Error(codes.Aborted, "PolicyBinding is managed by Flux")
	}
	if binding.Labels[resolution.IdentityUIDLabel] != uid || !binding.Spec.Subject.Identity.Matches(identity.Name, identity.UID.String()) || len(binding.OwnerReferences) != 0 {
		return nil, status.Error(codes.Aborted, "PolicyBinding is not owned by this Identity")
	}
	if err := s.removeBinding(ctx, binding); err != nil {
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

// retriedIdentityBinding is the binding of name that an earlier grant carrying record created on the Identity
// incarnation owner, while it is not being deleted.
func (s *Service) retriedIdentityBinding(ctx context.Context, name string, owner types.UID, record map[string]string) (*policyapi.PolicyBinding, error) {
	binding, err := s.getBinding(ctx, name)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return nil, status.Error(codes.Aborted, "PolicyBinding changed; try again")
		}
		return nil, err
	}
	if !binding.OwnedByIdentity(owner) || !recorded(binding.Annotations, record) {
		return nil, status.Error(codes.AlreadyExists, "this idempotency_key granted the Identity another request")
	}
	if !binding.DeletionTimestamp.IsZero() {
		return nil, status.Error(codes.AlreadyExists, "this idempotency_key's PolicyBinding is being deleted")
	}
	return binding, nil
}

// idempotencyKeyAnnotation and requestDigestAnnotation are PolicyService's record, on a PolicyBinding or a Kubernetes
// Identity that a keyed request created, of its idempotency_key and a digest of the rest of the request. In the
// database store the Identity's `idempotency_key` is a unique key and `request_digest` a column beside it.
const (
	idempotencyKeyAnnotation = "agentplane.allegedly.works/idempotency-key"
	requestDigestAnnotation  = "agentplane.allegedly.works/request-digest"
	maxIdempotencyKeyLength  = 200
)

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
		return nil, status.Error(codes.Internal, "request could not be digested")
	}
	digest := sha256.Sum256(encoded)
	return &identitystore.Keyed{Key: key, Digest: hex.EncodeToString(digest[:])}, nil
}

// idempotencyRecord records a keyed request in the binding annotations.
func idempotencyRecord(key string, unkeyed proto.Message) (map[string]string, error) {
	keyed, err := keyedRequest(key, unkeyed)
	if err != nil || keyed == nil {
		return nil, err
	}
	return map[string]string{idempotencyKeyAnnotation: keyed.Key, requestDigestAnnotation: keyed.Digest}, nil
}

func recorded(annotations, record map[string]string) bool {
	return annotations[idempotencyKeyAnnotation] == record[idempotencyKeyAnnotation] &&
		annotations[requestDigestAnnotation] == record[requestDigestAnnotation]
}
