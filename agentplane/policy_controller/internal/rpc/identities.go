package rpc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"unicode/utf8"

	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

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
	if request.GetNamespace() == "" || request.GetName() == "" || request.GetUid() == "" {
		return nil, status.Error(codes.InvalidArgument, "Identity namespace, name, and UID are required")
	}
	if request.GetNamespace() != s.namespace {
		return nil, status.Error(codes.NotFound, "Identity not found")
	}
	identity, err := s.getIdentity(ctx, request.GetName(), errIdentityNotFound)
	if err != nil {
		return nil, err
	}
	if identity.UID != request.GetUid() {
		return nil, status.Error(codes.Aborted, "Identity changed; refresh the identities view")
	}
	if err := s.identities.protected(identity); err != nil {
		return nil, err
	}
	var bindings policyapi.PolicyBindingList
	if err := s.objects.List(ctx, &bindings, client.InNamespace(s.namespace)); err != nil {
		slog.ErrorContext(ctx, "PolicyService PolicyBinding read failed", "error", err)
		return nil, status.Error(codes.Unavailable, "PolicyBinding inventory is unavailable")
	}
	var referencing []string
	for _, binding := range bindings.Items {
		bound := binding.Spec.Subject.Identity
		if bound == nil || bound.Name != identity.Name || binding.OwnedByIdentity(types.UID(identity.UID)) {
			continue
		}
		referencing = append(referencing, binding.Name)
	}
	slices.Sort(referencing)
	// Match the resolver: name-only subjects follow the live Identity.
	var credentials []string
	for _, namespace := range s.workloadNamespaces {
		var list workloadapi.WorkloadCredentialList
		if err := s.objects.List(ctx, &list, client.InNamespace(namespace)); err != nil {
			slog.ErrorContext(ctx, "PolicyService WorkloadCredential read failed", "namespace", namespace, "error", err)
			return nil, status.Error(codes.Unavailable, "WorkloadCredential inventory is unavailable")
		}
		for _, credential := range list.Items {
			if subject := credential.Spec.Subject.Identity; subject != nil && subject.Name == identity.Name &&
				(subject.UID == "" || string(subject.UID) == identity.UID) {
				credentials = append(credentials, credential.Namespace+"/"+credential.Name)
			}
		}
	}
	slices.Sort(credentials)
	if len(referencing) > 0 || len(credentials) > 0 {
		failure := &errdetails.PreconditionFailure{}
		var named []string
		if len(referencing) > 0 {
			named = append(named, "PolicyBindings it does not own: "+strings.Join(referencing, ", "))
		}
		for _, name := range referencing {
			failure.Violations = append(failure.Violations, &errdetails.PreconditionFailure_Violation{
				Type: "PolicyBinding", Subject: name, Description: "names this Identity and is not owned by it",
			})
		}
		if len(credentials) > 0 {
			named = append(named, "WorkloadCredentials: "+strings.Join(credentials, ", "))
		}
		for _, name := range credentials {
			failure.Violations = append(failure.Violations, &errdetails.PreconditionFailure_Violation{
				Type: workloadapi.Kind, Subject: name, Description: "acts as this Identity",
			})
		}
		refusal, err := status.New(codes.FailedPrecondition, "Identity is named by "+strings.Join(named, "; and by ")).WithDetails(failure)
		if err != nil {
			return nil, status.Error(codes.Internal, "Identity refusal could not be encoded")
		}
		return nil, refusal.Err()
	}
	revision, err := s.identities.remove(ctx, identity, request.GetValidateOnly())
	if err != nil {
		return nil, err
	}
	if request.GetValidateOnly() {
		return &policypb.DeleteIdentityResponse{}, nil
	}
	// The Identity is gone for good; a failure here leaves bindings that no live Identity owns, which are inert
	// and which the sweeper removes.
	if err := s.deleteIdentityBindings(ctx, types.UID(identity.UID)); err != nil {
		slog.ErrorContext(ctx, "PolicyService could not delete the PolicyBindings of a deleted Identity; the sweeper retries", "error", err)
	}
	return &policypb.DeleteIdentityResponse{Revision: revision}, nil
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
	identity, err := s.identities.create(ctx, request.GetName(), request.GetDescription(), keyed)
	if err != nil {
		return nil, err
	}
	return &policypb.CreateIdentityResponse{Identity: identityMessage(identity, s.namespace)}, nil
}

// DeclareIdentity creates the Identity a declaration declares, or updates the description of one it already owns.
func (s *Service) DeclareIdentity(ctx context.Context, request *policypb.DeclareIdentityRequest) (*policypb.DeclareIdentityResponse, error) {
	identity, err := s.identities.declare(ctx, request.GetName(), request.GetDescription(), request.GetDeclaration())
	if err != nil {
		return nil, err
	}
	return &policypb.DeclareIdentityResponse{Identity: identityMessage(identity, s.namespace)}, nil
}

// WithdrawDeclaredIdentity deletes the Identity its declaration declared, and the PolicyBindings it owns. An Identity
// that is already absent is withdrawn.
func (s *Service) WithdrawDeclaredIdentity(ctx context.Context, request *policypb.WithdrawDeclaredIdentityRequest) (*policypb.WithdrawDeclaredIdentityResponse, error) {
	revision, err := s.identities.withdraw(ctx, request.GetName(), request.GetUid(), request.GetDeclaration())
	if err != nil {
		return nil, err
	}
	if revision != nil {
		// As in DeleteIdentity, a failure leaves bindings that the sweeper removes.
		if err := s.deleteIdentityBindings(ctx, types.UID(request.GetUid())); err != nil {
			slog.ErrorContext(ctx, "PolicyService could not delete the PolicyBindings of a withdrawn Identity; the sweeper retries", "error", err)
		}
	}
	return &policypb.WithdrawDeclaredIdentityResponse{Revision: revision}, nil
}

var errIdentityNotFound = status.Error(codes.NotFound, "Identity not found")

// getIdentity reads the Identity of name; missing is the error when there is none.
func (s *Service) getIdentity(ctx context.Context, name string, missing error) (identityRecord, error) {
	identity, found, err := s.identities.get(ctx, name)
	if err != nil {
		if ctx.Err() != nil {
			return identityRecord{}, status.FromContextError(ctx.Err()).Err()
		}
		slog.ErrorContext(ctx, "PolicyService Identity read failed", "error", err)
		return identityRecord{}, status.Error(codes.Unavailable, "Identity is unavailable")
	}
	if !found {
		return identityRecord{}, missing
	}
	return identity, nil
}

func (s *Service) GrantIdentityPolicyBinding(ctx context.Context, request *policypb.GrantIdentityPolicyBindingRequest) (*policypb.GrantIdentityPolicyBindingResponse, error) {
	if request.GetIdentityName() == "" || request.GetIdentityUid() == "" {
		return nil, status.Error(codes.InvalidArgument, "Identity name and UID are required")
	}
	if len(request.GetPolicySets()) == 0 {
		return nil, status.Error(codes.InvalidArgument, "at least one PolicySet is required")
	}
	identity, err := s.getIdentity(ctx, request.GetIdentityName(), errIdentityNotFound)
	if err != nil {
		return nil, err
	}
	if identity.UID != request.GetIdentityUid() || identity.DeletionRequested != nil {
		return nil, status.Error(codes.NotFound, "Identity not found")
	}
	if err := s.requireKnownPolicySets(ctx, request.GetPolicySets()); err != nil {
		return nil, err
	}
	unkeyed := proto.CloneOf(request)
	unkeyed.IdempotencyKey = ""
	record, err := idempotencyRecord(request.GetIdempotencyKey(), unkeyed)
	if err != nil {
		return nil, err
	}
	binding := &policyapi.PolicyBinding{
		TypeMeta: metav1.TypeMeta{APIVersion: policyapi.SchemeGroupVersion.String(), Kind: "PolicyBinding"},
		ObjectMeta: metav1.ObjectMeta{
			Namespace: s.namespace, GenerateName: identity.Name + "-", Annotations: record,
			// Owned by the Identity incarnation: DeleteIdentity does not count owned bindings and deletes them
			// itself, and the sweeper removes any it missed; a same-named successor inherits nothing.
			Labels: map[string]string{policyapi.IdentityUIDLabel: identity.UID},
		},
		Spec: policyapi.PolicyBindingSpec{
			Subject:    policyapi.Subject{Identity: &policyapi.IdentityRef{Name: identity.Name}},
			PolicySets: slices.Clone(request.GetPolicySets()),
		},
	}
	if record != nil {
		binding.GenerateName, binding.Name = "", keyedBindingName(identity, request.GetIdempotencyKey())
	}
	if err := s.createPolicyBinding(ctx, binding, request.GetExpiresAt()); err != nil {
		if record == nil || !errors.Is(err, errBindingNameTaken) {
			return nil, err
		}
		if binding, err = s.retriedIdentityBinding(ctx, binding.Name, types.UID(identity.UID), record); err != nil {
			return nil, err
		}
	}
	message, err := bindingMessage(binding)
	if err != nil {
		slog.ErrorContext(ctx, "PolicyService created an invalid PolicyBinding", "error", err)
		return nil, status.Error(codes.Internal, "PolicyBinding response is invalid")
	}
	return &policypb.GrantIdentityPolicyBindingResponse{Binding: message}, nil
}

// keyedBindingName is the one name a grant keyed by key on identity takes, so that a retry meets the binding the
// first call created. It derives from the Identity's UID as well, so a same-named successor's grants never collide
// with a predecessor's that garbage collection has yet to remove.
func keyedBindingName(identity identityRecord, key string) string {
	sum := sha256.Sum256([]byte(identity.UID + "\x00" + key))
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
	binding := &policyapi.PolicyBinding{}
	if err := s.objects.Get(ctx, types.NamespacedName{Namespace: s.namespace, Name: name}, binding); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, status.Error(codes.Aborted, "PolicyBinding changed; try again")
		}
		slog.ErrorContext(ctx, "PolicyService PolicyBinding read failed", "error", err)
		return nil, status.Error(codes.Unavailable, "PolicyBinding is unavailable")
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
func keyedRequest(key string, unkeyed proto.Message) (*identityKeyed, error) {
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
	return &identityKeyed{Key: key, Digest: hex.EncodeToString(digest[:])}, nil
}

// annotations is the Kubernetes form of the record; nil for no key.
func (k *identityKeyed) annotations() map[string]string {
	if k == nil {
		return nil
	}
	return map[string]string{idempotencyKeyAnnotation: k.Key, requestDigestAnnotation: k.Digest}
}

// idempotencyRecord is the annotations recording a request keyed by key whose other fields are unkeyed, or nil without a key.
func idempotencyRecord(key string, unkeyed proto.Message) (map[string]string, error) {
	keyed, err := keyedRequest(key, unkeyed)
	return keyed.annotations(), err
}

func recorded(annotations, record map[string]string) bool {
	return annotations[idempotencyKeyAnnotation] == record[idempotencyKeyAnnotation] &&
		annotations[requestDigestAnnotation] == record[requestDigestAnnotation]
}
