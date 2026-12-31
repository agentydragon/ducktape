package rpc

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/operator_action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/grpcgate"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func requestIDs(requests []*action_servicepb.ActionRequest) []string {
	ids := make([]string, len(requests))
	for i, request := range requests {
		ids[i] = request.GetId()
	}
	return slices.Sorted(slices.Values(ids))
}

func idsOf(requests ...store.ActionRequest) []string {
	ids := make([]string, len(requests))
	for i, request := range requests {
		ids[i] = request.ID.String()
	}
	return slices.Sorted(slices.Values(ids))
}

func TestEachPrincipalReadsTheRequestsItMayAndEachSeesTheSameReceipt(t *testing.T) {
	s := serve(t)
	own := s.decide(t, s.submit(t, s.caller, "test-own"), store.VerdictAllow)
	others := s.decide(t, s.submit(t, s.otherCaller, "test-others"), store.VerdictDeny)
	for name, tc := range map[string]struct {
		token string
		want  []string
	}{
		"the owner":        {callerCertificate, idsOf(own)},
		"another caller":   {otherCertificate, idsOf(others)},
		"a service reader": {readerCertificate, idsOf(own, others)},
		"an operator":      {s.operatorToken, idsOf(own, others)},
	} {
		listed, err := s.client.QueryActionRequests(as(t, tc.token), &action_servicepb.QueryActionRequestsRequest{})
		if err != nil || !slices.Equal(requestIDs(listed.GetActionRequests()), tc.want) {
			t.Errorf("%s lists %v, %v; want %v", name, requestIDs(listed.GetActionRequests()), err, tc.want)
		}
		history, err := s.client.QueryActionRequests(as(t, tc.token), &action_servicepb.QueryActionRequestsRequest{
			Order: action_servicepb.QueryActionRequestsRequest_ORDER_LEFT_PENDING.Enum(),
		})
		if err != nil || !slices.Equal(requestIDs(history.GetActionRequests()), tc.want) {
			t.Errorf("%s's history is %v, %v; want %v", name, requestIDs(history.GetActionRequests()), err, tc.want)
		}
	}

	var receipts []*action_servicepb.ActionRequest
	for _, token := range []string{callerCertificate, readerCertificate, s.operatorToken} {
		got, err := s.client.GetActionRequest(as(t, token), &action_servicepb.GetActionRequestRequest{RequestId: own.ID.String()})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.client.ListActionRequestEvents(as(t, token), &action_servicepb.ListActionRequestEventsRequest{RequestId: own.ID.String()}); err != nil {
			t.Error(err)
		}
		receipts = append(receipts, got.GetActionRequest())
	}
	for _, receipt := range receipts[1:] {
		if !proto.Equal(receipt, receipts[0]) {
			t.Errorf("readers see different receipts:\n%v\n%v", receipts[0], receipt)
		}
	}
	_, err := s.client.GetActionRequest(as(t, otherCertificate), &action_servicepb.GetActionRequestRequest{RequestId: own.ID.String()})
	wantCode(t, "another caller's receipt", err, codes.NotFound)
	_, err = s.client.ListActionRequestEvents(as(t, otherCertificate), &action_servicepb.ListActionRequestEventsRequest{RequestId: own.ID.String()})
	wantCode(t, "another caller's events", err, codes.NotFound)
}

// presenting is a call context that sends each value as an `authorization` header.
func presenting(t *testing.T, values ...string) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), callDeadline)
	t.Cleanup(cancel)
	for _, value := range values {
		ctx = metadata.AppendToOutgoingContext(ctx, "authorization", value)
	}
	return ctx
}

func TestABearerTheServiceDoesNotAcceptIsRefusedWithoutSayingWhy(t *testing.T) {
	s := serve(t)
	otherAudience, err := kube.WorkloadToken(t.Context(), callerAccount, "test-other-audience")
	if err != nil {
		t.Fatal(err)
	}
	var refusals []string
	for name, ctx := range map[string]context.Context{
		"valid Kubernetes bearer":             as(t, validKubernetesToken),
		"no bearer":                           presenting(t),
		"a token for another audience":        as(t, otherAudience),
		"two bearers":                         presenting(t, "Bearer "+validKubernetesToken, "Bearer "+validKubernetesToken),
		"another scheme":                      presenting(t, "Basic "+validKubernetesToken),
		"an unknown token":                    as(t, "test-token-unknown"),
		"an expired operator token":           as(t, s.issuer.Token(t, map[string]any{"exp": time.Now().Add(-time.Hour).Unix()})),
		"another issuer's token":              as(t, s.issuer.Token(t, map[string]any{"iss": "https://test-other-issuer.example/"})),
		"an operator token for another party": as(t, s.issuer.Token(t, map[string]any{"azp": "test-other-party"})),
	} {
		_, err := s.client.QueryActionRequests(ctx, &action_servicepb.QueryActionRequestsRequest{})
		wantCode(t, name, err, codes.Unauthenticated)
		refusals = append(refusals, status.Convert(err).Message())
	}
	if refusals = slices.Compact(slices.Sorted(slices.Values(refusals))); len(refusals) != 1 {
		t.Errorf("the refusals say why: %q", refusals)
	}
}

func TestWorkloadSVIDRequiresItsLiveCredentialAndIdentityBinding(t *testing.T) {
	s := serve(t)
	read := func(certificate string) error {
		_, err := s.client.QueryActionRequests(as(t, certificate), &action_servicepb.QueryActionRequestsRequest{})
		return err
	}
	for _, certificate := range []string{callerCertificate, otherCertificate} {
		if err := read(certificate); err != nil {
			t.Fatal(err)
		}
	}
	s.removeCallerBinding(t)
	wantCode(t, "Identity without a binding", read(callerCertificate), codes.Unauthenticated)
	s.revokeCertificate(t, otherCertificate)
	wantCode(t, "revoked workload credential", read(otherCertificate), codes.Unauthenticated)
	if _, err := s.client.QueryActionRequests(as(t, s.operatorToken), &action_servicepb.QueryActionRequestsRequest{}); err != nil {
		t.Fatal(err)
	}
}

func TestADrainingServiceRefusesEveryCall(t *testing.T) {
	s := serve(t)
	request := s.submit(t, s.caller, "test-pending")
	s.gate.Drain()
	for _, token := range []string{callerCertificate, readerCertificate, s.operatorToken} {
		_, err := s.client.QueryActionRequests(as(t, token), &action_servicepb.QueryActionRequestsRequest{})
		wantCode(t, "a read while draining", err, codes.Unavailable)
	}
	_, err := s.cancel(t, callerCertificate, request)
	wantCode(t, "a cancellation while draining", err, codes.Unavailable)
	_, err = s.decideAs(t, s.operatorToken, decision(request, allow))
	wantCode(t, "a Decision while draining", err, codes.Unavailable)
}

func connectionContext(t *testing.T, ctx context.Context, certificate string, envelope *delegationpb.Delegation) context.Context {
	t.Helper()
	encoded, err := auth.MarshalDelegation(envelope)
	if err != nil {
		t.Fatal(err)
	}
	ctx = grpcmethods.Caller(ctx, certificate)
	return metadata.AppendToOutgoingContext(ctx, auth.DelegationMetadataKey, string(encoded))
}

func TestDelegatedWithdrawalRacesDispatchClaim(t *testing.T) {
	s := serveWithGateOptions(t, func(options *grpcgate.Options, namespace policyNamespace) {
		const method = action_servicepb.ActionService_CancelActionRequest_FullMethodName
		rule, err := auth.Services(nil)
		if err != nil {
			t.Fatal(err)
		}
		options.SessionDelegation, err = auth.Methods{method: rule}.WithServiceDelegation(
			[]string{method}, []auth.ServiceDelegator{{SPIFFEID: peertls.CentralSamplerURI}}, namespace.identities.View())
		if err != nil {
			t.Fatal(err)
		}
	})
	asIdentity := func(owner store.IdentityPrincipal) context.Context {
		return connectionContext(t, t.Context(), samplerCertificate, &delegationpb.Delegation{
			EffectiveCaller: &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{Uid: owner.Identity.UID}},
			Provenance:      &delegationpb.Delegation_Session{Session: &delegationpb.SessionProvenance{SessionId: uuid.NewString()}},
		})
	}
	for _, claimFirst := range []bool{true, false} {
		name := "withdrawal first"
		if claimFirst {
			name = "claim first"
		}
		t.Run(name, func(t *testing.T) {
			request := s.decide(t, s.submit(t, s.caller, name), store.VerdictAllow)
			input := &action_servicepb.CancelActionRequestRequest{RequestId: request.ID.String()}
			_, err := s.client.CancelActionRequest(asIdentity(s.otherCaller), input)
			wantCode(t, "different delegated Identity", err, codes.NotFound)

			// Queue both transactions on the same request row in a known order.
			tx, err := s.db.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err := tx.ExecContext(t.Context(), "SELECT 1 FROM action_request WHERE id = $1 FOR UPDATE", request.ID); err != nil {
				t.Fatal(err)
			}
			claimed := make(chan bool, 1)
			claim := func() {
				c, err := s.store.ClaimExecution(t.Context(), request.ID, "test-executor", time.Minute, func(store.ActionIdentity) bool { return true })
				if err != nil {
					t.Error(err)
				}
				claimed <- c != nil
			}
			ctx := asIdentity(s.caller)
			outcomes := make(chan action_servicepb.CancellationOutcome, 1)
			withdraw := func() {
				reply, err := s.client.CancelActionRequest(ctx, input)
				if err != nil {
					t.Error(err)
				}
				outcomes <- reply.GetOutcome()
			}
			queue := []func(){withdraw, claim}
			if claimFirst {
				slices.Reverse(queue)
			}
			for i, start := range queue {
				go start()
				eventually.Eventually(t, "request row lock waiters", func() bool {
					return postgres.Count(t, s.db, "SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'") >= i+1
				})
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			want, retry := action_servicepb.CancellationOutcome_CANCELLATION_OUTCOME_CANCELLED, action_servicepb.CancellationOutcome_CANCELLATION_OUTCOME_ALREADY_CANCELLED
			if claimFirst {
				want = action_servicepb.CancellationOutcome_CANCELLATION_OUTCOME_TOO_LATE
				retry = want
			}
			if got, outcome := <-claimed, <-outcomes; got != claimFirst || outcome != want {
				t.Fatalf("claimed=%t, withdrawal=%v, want %t and %v", got, outcome, claimFirst, want)
			}
			again, err := s.client.CancelActionRequest(ctx, input)
			if err != nil || again.GetOutcome() != retry {
				t.Fatalf("retry: %v, %v; want %v", again, err, retry)
			}
		})
	}
}

func TestConnectionDelegationUsesAnExactIdentityAndRechecksItOnActionStreams(t *testing.T) {
	s := serveWithGateOptions(t, func(options *grpcgate.Options, namespace policyNamespace) {
		identityUIDs := namespace.identities.View()
		var err error
		methods := []string{
			action_servicepb.ActionService_SubmitActionRequest_FullMethodName,
			action_servicepb.ActionService_QueryActionRequests_FullMethodName,
			action_servicepb.ActionService_WatchActionPolicy_FullMethodName,
		}
		rules := make(auth.Methods, len(methods))
		for _, method := range methods {
			rules[method], err = auth.Services(nil)
			if err != nil {
				t.Fatal(err)
			}
		}
		options.ConnectionDelegation, err = rules.WithServiceDelegation(methods, []auth.ServiceDelegator{{
			SPIFFEID: peertls.MCPEdgeURI, ConnectionProvenance: true,
		}}, identityUIDs)
		if err != nil {
			t.Fatal(err)
		}
		sessionMethods := []string{
			action_servicepb.ActionService_ListActionGroups_FullMethodName,
			action_servicepb.ActionService_SubmitActionRequest_FullMethodName,
			action_servicepb.ActionService_QueryActionRequests_FullMethodName,
			action_servicepb.ActionService_GetActionRequest_FullMethodName,
			action_servicepb.ActionService_WatchActionRequest_FullMethodName,
		}
		sessionRules := make(auth.Methods, len(sessionMethods))
		for _, method := range sessionMethods {
			sessionRules[method], err = auth.Services(nil)
			if err != nil {
				t.Fatal(err)
			}
		}
		options.SessionDelegation, err = sessionRules.WithServiceDelegation(sessionMethods,
			[]auth.ServiceDelegator{{SPIFFEID: peertls.CentralSamplerURI}}, identityUIDs)
		if err != nil {
			t.Fatal(err)
		}
	})
	namespace := s.namespace
	identity := namespace.identities.CreateIdentityAndWait(t, "connection-subject")
	connectionID, grantID := uuid.NewString(), uuid.NewString()
	connectionEnvelope := func(subject *identitypb.Identity) *delegationpb.Delegation {
		return &delegationpb.Delegation{
			EffectiveCaller: &delegationpb.Delegation_Identity{Identity: subject},
			Provenance: &delegationpb.Delegation_Connection{Connection: &delegationpb.ConnectionProvenance{
				ConnectionId: connectionID, GrantId: grantID,
			}},
		}
	}
	identityRef := &identitypb.Identity{Name: identity.Name, Uid: identity.UID}
	delegated := func(subject *identitypb.Identity) context.Context {
		return connectionContext(t, t.Context(), edgeCertificate, connectionEnvelope(subject))
	}
	request := envelope(t, "connection-identity-submit", "test-group", "test-action", map[string]any{"target": "test-target"})
	if _, err := s.client.SubmitActionRequest(delegated(identityRef), request); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("an Identity with no PolicyBinding was admitted through the delegating actor: %v", err)
	}

	// The method allowlist is exact; the shared auth contract rejects legacy ServiceAccount callers.
	_, err := s.client.GetActionPolicy(delegated(identityRef), &action_servicepb.GetActionPolicyRequest{})
	wantCode(t, "an Action method without Connection delegation", err, codes.Unauthenticated)

	set := namespace.policySet(t, "connection-subject-set", exactActions("other-group", "not-this-action"))
	namespace.identities.GrantIdentityPolicy(t, identity, set.GetIdentity().GetName())

	eventually.Eventually(t, "Identity PolicyBinding", func() bool {
		admitted, _ := s.index.AdmitsIdentity(identity)
		return admitted
	})
	submitted, err := s.client.SubmitActionRequest(delegated(identityRef), request)
	if err != nil {
		t.Fatal(err)
	}
	if submitted.GetActionRequest().GetCallerIdentity().GetUid() != identity.UID || submitted.GetActionRequest().GetCaller() != nil {
		t.Fatalf("Action request was attributed to an SA instead of the effective Identity: %v", submitted.GetActionRequest())
	}
	receipt := submitted.GetActionRequest()
	if receipt.GetDelegatingActor().GetServiceSpiffeId() != peertls.MCPEdgeURI {
		t.Fatalf("receipt lost its service actor: %v", receipt)
	}
	wantProvenance := connectionEnvelope(identityRef).GetConnection()
	if !proto.Equal(receipt.GetConnectionProvenance(), wantProvenance) || receipt.GetSessionProvenance() != nil {
		t.Fatalf("receipt lost the admitting Connection provenance: %v", receipt)
	}
	listed, err := s.client.QueryActionRequests(delegated(identityRef), &action_servicepb.QueryActionRequestsRequest{})
	if err != nil || len(listed.GetActionRequests()) != 1 {
		t.Fatalf("Identity could not read its own request: response=%v err=%v", listed, err)
	}
	if !proto.Equal(listed.GetActionRequests()[0].GetDelegatingActor(), receipt.GetDelegatingActor()) || !proto.Equal(listed.GetActionRequests()[0].GetConnectionProvenance(), wantProvenance) {
		t.Fatalf("listing did not retain the admitting actor and provenance: %v", listed)
	}
	_, err = s.client.QueryActionRequests(as(t, edgeCertificate), &action_servicepb.QueryActionRequestsRequest{})
	wantCode(t, "delegator has no direct grant", err, codes.Unauthenticated)
	_, err = s.client.SubmitActionRequest(metadata.AppendToOutgoingContext(delegated(identityRef), "authorization", "Bearer "+validKubernetesToken), request)
	wantCode(t, "delegation plus Kubernetes bearer", err, codes.Unauthenticated)

	streamContext, cancel := context.WithTimeout(delegated(identityRef), 12*time.Second)
	defer cancel()
	stream, err := s.client.WatchActionPolicy(streamContext, &action_servicepb.WatchActionPolicyRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatalf("initial Identity policy frame: %v", err)
	}
	successor := namespace.identities.ReplaceIdentityAndWait(t, identity)
	// The stream's periodic recheck races the policy index, which follows the delete and the create as two events.
	// Both denials are real outcomes of the same revocation: until the index has the successor, the old Identity is
	// gone (Unauthenticated); once it has, its UID differs from the stream's (PermissionDenied). A stream that kept
	// authorizing would end only with DeadlineExceeded.
	_, err = stream.Recv()
	if code := status.Code(err); code != codes.Unauthenticated && code != codes.PermissionDenied {
		t.Fatalf("an open Action stream after same-name Identity replacement ended with %v, want Unauthenticated or PermissionDenied", err)
	}

	// A separately admitted sampler watch also rechecks its exact Session-profile Identity.
	namespace.identities.GrantIdentityPolicy(t, successor, set.GetIdentity().GetName())

	eventually.Eventually(t, "replacement Identity PolicyBinding", func() bool {
		admitted, _ := s.index.AdmitsIdentity(successor)
		return admitted
	})
	samplerCA := transporttesting.NewCA(t)
	samplerLeaf := samplerCA.Issue(t, peertls.CentralSamplerURI)
	sessionEnvelope := &delegationpb.Delegation{
		EffectiveCaller: &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{Name: successor.Name, Uid: successor.UID}},
		Provenance:      &delegationpb.Delegation_Session{Session: &delegationpb.SessionProvenance{SessionId: uuid.NewString()}},
	}
	encoded, err := auth.MarshalDelegation(sessionEnvelope)
	if err != nil {
		t.Fatal(err)
	}
	sessionCtx := transporttesting.PeerContext(t, t.Context(), samplerLeaf)
	sessionCtx = metadata.NewIncomingContext(sessionCtx, metadata.Pairs(auth.DelegationMetadataKey, string(encoded)))
	var admittedSession context.Context
	err = s.gate.StreamInterceptor(nil, contextStream{ctx: sessionCtx}, &grpc.StreamServerInfo{FullMethod: action_servicepb.ActionService_WatchActionRequest_FullMethodName}, func(_ any, stream grpc.ServerStream) error {
		admittedSession = stream.Context()
		return nil
	})
	if err != nil {
		t.Fatalf("admit Session watch: %v", err)
	}
	if err := s.gate.Recheck(admittedSession); err != nil {
		t.Fatalf("Session watch failed before Identity replacement: %v", err)
	}
	namespace.identities.ReplaceIdentityAndWait(t, successor)
	if err := s.gate.Recheck(admittedSession); err == nil {
		t.Fatal("Session watch still admitted after same-name Identity replacement")
	}
}

// The executor of an Action this service offers over its own API calls as the request's caller, its own certificate
// with Action provenance, or as itself, which reads every request; either only on the granted method.
func TestTheServicesOwnActionsReadAsTheRequestsCallerOrEveryRequest(t *testing.T) {
	s := serveWithGateOptions(t, func(options *grpcgate.Options, namespace policyNamespace) {
		methods := []string{
			action_servicepb.ActionService_QueryActionRequests_FullMethodName,
			action_servicepb.ActionService_ListActionRequestEvents_FullMethodName,
			action_servicepb.ActionService_CancelActionRequest_FullMethodName,
		}
		rules := make(auth.Methods, len(methods))
		rule, err := auth.Services(nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, method := range methods {
			rules[method] = rule
		}
		options.ActionDelegation, err = rules.WithServiceDelegation(methods,
			[]auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}}, namespace.identities.View())
		if err != nil {
			t.Fatal(err)
		}
	})
	owned := s.submit(t, s.caller, "test-owned")
	others := s.submit(t, s.otherCaller, "test-others")
	caller := &identitypb.Identity{Uid: s.caller.Identity.UID}
	action := &delegationpb.Delegation_Action{Action: &delegationpb.ActionProvenance{
		RequestId: uuid.NewString(), ExecutionId: uuid.NewString(),
	}}
	delegated := func(certificate string, provenance *delegationpb.Delegation) context.Context {
		return connectionContext(t, t.Context(), certificate, provenance)
	}
	asAction := &delegationpb.Delegation{EffectiveCaller: &delegationpb.Delegation_Identity{Identity: caller}, Provenance: action}

	queried, err := s.client.QueryActionRequests(delegated(actionsCertificate, asAction), &action_servicepb.QueryActionRequestsRequest{})
	if err != nil || !slices.Equal(orderedIDs(queried.GetActionRequests()), []string{owned.ID.String()}) {
		t.Fatalf("the caller's query through its Action: %v, %v; want its own request alone", queried, err)
	}
	_, err = s.client.GetActionRequest(delegated(actionsCertificate, asAction), &action_servicepb.GetActionRequestRequest{RequestId: owned.ID.String()})
	wantCode(t, "an Action method the service did not grant itself", err, codes.Unauthenticated)
	asConnection := &delegationpb.Delegation{
		EffectiveCaller: &delegationpb.Delegation_Identity{Identity: caller},
		Provenance:      &delegationpb.Delegation_Connection{Connection: &delegationpb.ConnectionProvenance{ConnectionId: uuid.NewString(), GrantId: uuid.NewString()}},
	}
	_, err = s.client.QueryActionRequests(delegated(actionsCertificate, asConnection), &action_servicepb.QueryActionRequestsRequest{})
	wantCode(t, "the service's own certificate with Connection provenance", err, codes.PermissionDenied)

	policy := s.namespace.identities
	const adminName = "test-actions-admin"
	operator, err := policy.Policy().CreateIdentity(t.Context(), &policypb.CreateIdentityRequest{
		Name: adminName, Description: "test Actions admin",
		OidcLogin: &resourcepb.OidcLogin{Issuer: "https://login.test.example", Subject: "test-actions-admin"},
	})
	if err != nil {
		t.Fatal(err)
	}
	adminUID := operator.GetIdentity().GetIdentity().GetUid()
	admin := auth.Identity{Name: adminName, UID: adminUID}
	manager := policy.Manager()
	adminSet, err := manager.CreatePolicySet(t.Context(), &policypb.CreatePolicySetRequest{
		Name: "fixture-actions-admin",
		Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{
			Permission: &resourcepb.Grant_Admin{Admin: &resourcepb.AdminAccess{Services: []resourcepb.AdminAccess_Service{resourcepb.AdminAccess_SERVICE_ACTIONS}}},
		}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	binding, err := manager.CreatePolicyBinding(t.Context(), &policypb.CreatePolicyBindingRequest{
		Name: "fixture-actions-admin",
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: adminUID}}},
			PolicySetRefs: []*resourcepb.SetReference{{Uid: adminSet.GetPolicySet().GetIdentity().GetUid()}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	eventually.Eventually(t, "Actions admin grant", func() bool { return s.index.ActionAdmin(admin) })
	asAdmin := delegated(actionsCertificate, &delegationpb.Delegation{
		EffectiveCaller: &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{Uid: adminUID}},
		Provenance:      action,
	})
	all, err := s.client.QueryActionRequests(asAdmin, &action_servicepb.QueryActionRequestsRequest{})
	if err != nil || !slices.Equal(requestIDs(all.GetActionRequests()), idsOf(owned, others)) {
		t.Fatalf("administrator query = %v, %v", all, err)
	}
	if _, err := s.client.ListActionRequestEvents(asAdmin, &action_servicepb.ListActionRequestEventsRequest{RequestId: others.ID.String()}); err != nil {
		t.Fatalf("administrator event read: %v", err)
	}
	_, err = s.client.CancelActionRequest(asAdmin, &action_servicepb.CancelActionRequestRequest{RequestId: others.ID.String()})
	wantCode(t, "administrator cannot cancel someone else's request", err, codes.NotFound)
	if _, err := manager.DeletePolicyBinding(t.Context(), &policypb.DeletePolicyBindingRequest{
		RecordUid: binding.GetBinding().GetIdentity().GetUid(),
	}); err != nil {
		t.Fatal(err)
	}
	eventually.Eventually(t, "withdrawn Actions admin grant", func() bool { return !s.index.ActionAdmin(admin) })
	_, err = s.client.QueryActionRequests(asAdmin, &action_servicepb.QueryActionRequestsRequest{})
	wantCode(t, "administrator who lost its only binding", err, codes.Unauthenticated)

	// An Action Service profile runs the Action as the service itself, which reads every request.
	queried, err = s.client.QueryActionRequests(as(t, actionsCertificate), &action_servicepb.QueryActionRequestsRequest{})
	if want := []string{others.ID.String(), owned.ID.String()}; err != nil || !slices.Equal(orderedIDs(queried.GetActionRequests()), want) {
		t.Fatalf("the service's own query as itself: %v, %v; want every request, %v", queried, err, want)
	}
	_, err = s.client.GetActionRequest(as(t, actionsCertificate), &action_servicepb.GetActionRequestRequest{RequestId: owned.ID.String()})
	wantCode(t, "the service's own certificate as itself on a method it offers no Action for", err, codes.Unauthenticated)

	// Its executor reflects this API to build the Actions it offers; reflection reads no request.
	api := protoreflect.FullName(action_servicepb.ActionService_ServiceDesc.ServiceName)
	if _, err := discovery.Files(as(t, actionsCertificate), s.connections, api); err != nil {
		t.Errorf("the service's own reflection: %v", err)
	}
	if _, err := discovery.Files(as(t, edgeCertificate), s.connections, api); status.Code(err) != codes.Unauthenticated {
		t.Errorf("reflection by a service that reads nothing: %v, want UNAUTHENTICATED", err)
	}
}

// A service certificate proves the app transport actor. Only the separately verified
// operator token grants operator authority; a Kubernetes bearer never substitutes for it.
func TestServiceActorMustAlsoProveOperatorOIDC(t *testing.T) {
	s := serveWithGateOptions(t, func(options *grpcgate.Options, _ policyNamespace) {
		options.OperatorServices = []string{peertls.AppURI}
	})
	ca := transporttesting.NewCA(t)
	for _, tc := range []struct {
		name, actor, token string
		allowed            bool
	}{
		{"app and operator", peertls.AppURI, s.operatorToken, true},
		{"app alone", peertls.AppURI, "", false},
		{"app and Kubernetes bearer", peertls.AppURI, validKubernetesToken, false},
		{"ungranted actor with operator", peertls.GitHubObserverURI, s.operatorToken, false},
		{"expired operator", peertls.AppURI, s.issuer.Token(t, map[string]any{"exp": time.Now().Add(-time.Hour).Unix()}), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := ca.Issue(t, tc.actor)
			ctx := transporttesting.PeerContext(t, t.Context(), files)
			if tc.token != "" {
				ctx = metadata.NewIncomingContext(ctx, metadata.Pairs("authorization", "Bearer "+tc.token))
			}
			_, err := s.gate.UnaryInterceptor(ctx, nil, &grpc.UnaryServerInfo{FullMethod: operator_action_servicepb.OperatorActionService_DecideActionRequest_FullMethodName}, func(ctx context.Context, _ any) (any, error) {
				if _, ok := grpcgate.Admitted(ctx).Principal.(store.OperatorPrincipal); !ok {
					t.Fatalf("operator proof = %#v", grpcgate.Admitted(ctx).Principal)
				}
				return nil, nil
			})
			if tc.allowed {
				if err != nil {
					t.Fatal(err)
				}
			} else if status.Code(err) != codes.Unauthenticated {
				t.Fatalf("unproved operator: %v", err)
			}
		})
	}
}

type contextStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s contextStream) Context() context.Context { return s.ctx }
