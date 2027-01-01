package rpc

import (
	"context"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestPolicyAdminActionAdmission(t *testing.T) {
	ctx := t.Context()
	actions, provider := peertls.ActionsURI, peertls.CrossplaneProviderAgentplaneURI
	services := []string{actions, provider}
	store := openListeningStore(t, integrationDatabase.Clone(t))
	service, err := New(policyNS, nil, nil, testDirectMethods(services, services, services...), nil, store)
	if err != nil {
		t.Fatal(err)
	}
	methods, err := service.Methods()
	if err != nil {
		t.Fatal(err)
	}
	methods, err = methods.WithServiceDelegation(auth.ActionMethods(&policypb.PolicyService_ServiceDesc),
		[]auth.ServiceDelegator{{SPIFFEID: actions}}, service)
	if err != nil {
		t.Fatal(err)
	}
	server := grpcmethods.ServeTLS(t, peertls.PolicyControllerURI, methods, func(server *grpc.Server) {
		policypb.RegisterPolicyServiceServer(server, service)
	}, services...)
	direct := policypb.NewPolicyServiceClient(grpcmethods.AsCaller(server, provider))
	action := policypb.NewPolicyServiceClient(grpcmethods.AsCaller(server, actions))
	login, err := direct.CreateIdentity(ctx, testOperatorIdentityRequest())
	if err != nil {
		t.Fatal(err)
	}
	plain, err := direct.CreateIdentity(ctx, &policypb.CreateIdentityRequest{Name: "test-plain", Description: "test plain Identity"})
	if err != nil {
		t.Fatal(err)
	}
	delegation := func(identity *policypb.Identity) *delegationpb.Delegation {
		return &delegationpb.Delegation{
			EffectiveCaller: &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{Uid: identity.GetIdentity().GetUid()}},
			Provenance:      &delegationpb.Delegation_Action{Action: &delegationpb.ActionProvenance{RequestId: uuid.NewString(), ExecutionId: uuid.NewString()}},
		}
	}
	withDelegation := func(envelope *delegationpb.Delegation) context.Context {
		t.Helper()
		wire, err := auth.MarshalDelegation(envelope)
		if err != nil {
			t.Fatal(err)
		}
		return metadata.AppendToOutgoingContext(ctx, auth.DelegationMetadataKey, string(wire))
	}
	asLogin := withDelegation(delegation(login.GetIdentity()))
	asPlain := withDelegation(delegation(plain.GetIdentity()))
	create := &policypb.CreatePolicySetRequest{
		Name: "test-action-policy", Spec: egressPolicySpec("test-permitted.example"), IdempotencyKey: "test-action-key",
	}
	_, err = action.CreatePolicySet(asPlain, create)
	wantCode(t, "plain Identity cannot inherit the actor's write role", err, codes.PermissionDenied)
	_, err = action.CreatePolicySet(asLogin, create)
	wantCode(t, "OIDC login alone confers no write role", err, codes.PermissionDenied)

	admin, err := direct.CreatePolicySet(ctx, &policypb.CreatePolicySetRequest{
		Name: "test-admin", Spec: adminPolicySpec(resourcepb.AdminAccess_SERVICE_EGRESS),
	})
	if err != nil {
		t.Fatal(err)
	}
	adminUID := admin.GetPolicySet().GetIdentity().GetUid()
	spec := &resourcepb.PolicyBindingSpec{
		Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: login.GetIdentity().GetIdentity().GetUid()}}},
		PolicySetRefs: []*resourcepb.SetReference{{Uid: adminUID}},
	}
	binding, err := direct.CreatePolicyBinding(ctx, &policypb.CreatePolicyBindingRequest{Name: "test-admin-binding", Spec: spec})
	if err != nil {
		t.Fatal(err)
	}
	_, err = action.CreatePolicySet(asLogin, create)
	wantCode(t, "an Egress admin grant cannot authorize a PolicyService write", err, codes.PermissionDenied)
	// Simulate a malformed stored grant without going through the API's grant validation.
	if err := store.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
		set, err := tx.Policy(identitystore.Set, "test-admin")
		if err != nil {
			return err
		}
		set.Proto = &recordspb.PolicySet{Generation: 2, Spec: adminPolicySpec(
			resourcepb.AdminAccess_SERVICE_POLICY, resourcepb.AdminAccess_SERVICE_POLICY,
		)}
		return tx.Update(&set)
	}); err != nil {
		t.Fatal(err)
	}
	_, err = action.CreatePolicySet(asLogin, create)
	wantCode(t, "malformed stored grant fails closed with an internal error", err, codes.Internal)
	if _, err := direct.UpdatePolicySet(ctx, &policypb.UpdatePolicySetRequest{
		RecordUid: adminUID, Spec: adminPolicySpec(resourcepb.AdminAccess_SERVICE_POLICY),
	}); err != nil {
		t.Fatal(err)
	}

	session := delegation(login.GetIdentity())
	session.Provenance = &delegationpb.Delegation_Session{Session: &delegationpb.SessionProvenance{SessionId: uuid.NewString()}}
	_, err = action.CreatePolicySet(withDelegation(session), create)
	wantCode(t, "Session provenance cannot exercise the admin grant", err, codes.PermissionDenied)
	_, err = direct.CreatePolicySet(asLogin, create)
	wantCode(t, "a different service SVID cannot delegate PolicyService admin", err, codes.PermissionDenied)
	_, err = action.CreateIdentity(asLogin, &policypb.CreateIdentityRequest{
		Name: "test-delegated-login", Description: "test delegated login",
		OidcLogin: &resourcepb.OidcLogin{Issuer: "https://test-issuer.example/", Subject: "test-other-subject"},
	})
	wantCode(t, "delegation cannot attach an OIDC login", err, codes.PermissionDenied)
	watch, err := action.WatchIdentities(asLogin, &policypb.WatchIdentitiesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = watch.Recv()
	wantCode(t, "admin cannot delegate a service-only watch", err, codes.PermissionDenied)

	created, err := action.CreatePolicySet(ctx, create)
	if err != nil {
		t.Fatalf("direct Actions write: %v", err)
	}
	key := &policypb.GetPolicySetRequest{Name: create.GetName(), CreateIdempotencyKey: create.GetIdempotencyKey()}
	receipt, err := action.GetPolicySet(asLogin, key)
	if err != nil {
		t.Fatalf("read existing Action receipt under delegation: %v", err)
	}
	if receipt.GetPolicySet().GetIdentity().GetUid() != created.GetPolicySet().GetIdentity().GetUid() {
		t.Fatal("delegation resolved a different receipt")
	}
	_, err = action.GetPolicySet(asPlain, key)
	wantCode(t, "plain Identity cannot claim an Action create receipt", err, codes.PermissionDenied)
	if _, err := action.GetPolicySet(asPlain, &policypb.GetPolicySetRequest{Name: create.GetName()}); err != nil {
		t.Fatalf("plain Identity reads without a writer grant: %v", err)
	}
	create.Name = "test-created-by-delegation"
	if _, err := action.CreatePolicySet(asLogin, create); err != nil {
		t.Fatalf("delegated Admin write: %v", err)
	}

	spec.ExpiresAt = timestamppb.New(time.Now().Add(-time.Hour))
	if _, err := direct.UpdatePolicyBinding(ctx, &policypb.UpdatePolicyBindingRequest{
		RecordUid: binding.GetBinding().GetIdentity().GetUid(), Spec: spec,
	}); err != nil {
		t.Fatal(err)
	}
	_, err = action.CreatePolicySet(asLogin, create)
	wantCode(t, "an expired binding stops granting writes immediately", err, codes.PermissionDenied)
}
