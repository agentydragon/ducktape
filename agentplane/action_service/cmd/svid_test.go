package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/operator_action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/grpc/actionstatus"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpctool"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/delegationconfig"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyspec"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcstream"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
	"k8s.io/apimachinery/pkg/util/wait"
)

func TestIdentitySVIDCannotClaimSameNamedAccountRequest(t *testing.T) {
	policy := actionsPolicyForTest(t)
	owner := workloadauthtesting.NewWorkload(t, kube, policy, policyNamespace, "svid-"+uuid.NewString())
	other := workloadauthtesting.NewWorkload(t, kube, policy, policyNamespace, "svid-"+uuid.NewString())
	set := "test-identity-set-" + uuid.NewString()
	policy.SeedPolicies(t, &policypb.PolicySet{
		Identity: &policypb.PolicyResourceIdentity{Namespace: policyNamespace, Name: set},
		Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_AutoApprove{AutoApprove: &resourcepb.ActionPolicy{
			Evaluator: &resourcepb.ActionPolicy_ExactActions{ExactActions: &resourcepb.ActionPolicy_ExactMatch{}}, Actions: policyspec.Actions("test-group", "test-action"),
		}}}}},
	})
	for _, workload := range []workloadauthtesting.Workload{owner, other} {
		binding := &policypb.PolicyBinding{
			Identity: &policypb.PolicyResourceIdentity{Namespace: policyNamespace, Name: "test-identity-binding-" + uuid.NewString()},
			Spec: &resourcepb.PolicyBindingSpec{
				Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: workload.Identity.UID}}}, PolicySetRefs: policy.PolicySetRefs(t, set),
			},
		}
		policy.SeedPolicies(t, binding)
	}
	ca := transporttesting.NewCA(t)
	serving := ca.IssueWithUsage(t, peertls.ActionsURI, x509.ExtKeyUsageServerAuth)
	service := startConfigured(t, kube.Config, &catalog.Catalog{}, func(c *config, _ *deps) {
		c.settings.Rpc = spiffeListener("127.0.0.1:0", serving.CertFile, serving.KeyFile, serving.CAFile)
	})
	waitReady(t, service)
	_, err := service.Store.Submit(t.Context(), store.CallerPrincipal{
		Account: store.ServiceAccount(owner.Principal.Account), ServiceAccountUID: owner.Principal.ServiceAccountUID,
	}, store.ActionRequestInput{
		IdempotencyKey: "svid-own-request", Action: store.ActionIdentity{Group: "test-group", Name: "test-action"},
		Arguments: json.RawMessage(`{}`), Title: "owned request",
	}, store.Admission{RequestID: uuid.New()})
	if err != nil {
		t.Fatal(err)
	}
	// A valid projected-token caller is refused even while legacy listener mode settings remain.
	bearerCredentials, err := (&peertls.ClientTLS{CAFile: serving.CAFile, ServerURI: peertls.ActionsURI}).Credentials()
	if err != nil {
		t.Fatal(err)
	}
	bearerConn := dialService(t, service.address, bearerCredentials)
	bearerCtx, bearerCancel := context.WithTimeout(t.Context(), callDeadline)
	defer bearerCancel()
	bearerCtx = metadata.AppendToOutgoingContext(bearerCtx, "authorization", "Bearer "+readerToken)
	if _, err := action_servicepb.NewActionServiceClient(bearerConn).QueryActionRequests(bearerCtx, &action_servicepb.QueryActionRequestsRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("bearer call on the shared listener: %v", err)
	}
	for i, workload := range []workloadauthtesting.Workload{owner, other} {
		conn := dialServiceAs(t, service.address, ca, workload.URI)
		ctx, cancel := context.WithTimeout(t.Context(), callDeadline)
		defer cancel()
		actions := action_servicepb.NewActionServiceClient(conn)
		waitAdmitted(t, actions)
		response, err := actions.QueryActionRequests(ctx, &action_servicepb.QueryActionRequestsRequest{})
		if err != nil || len(response.GetActionRequests()) != 0 {
			t.Fatalf("Identity caller %s claimed a same-named ServiceAccount request: %v, %v", workload.Identity.Name, response, err)
		}
		if i == 0 {
			mixed := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+readerToken)
			if _, err := action_servicepb.NewActionServiceClient(conn).QueryActionRequests(mixed, &action_servicepb.QueryActionRequestsRequest{}); status.Code(err) != codes.Unauthenticated {
				t.Fatalf("SVID plus bearer was accepted: %v", err)
			}
			operatorWatch, err := operator_action_servicepb.NewOperatorActionServiceClient(conn).WatchMcpServers(ctx, &operator_action_servicepb.WatchMcpServersRequest{})
			if err == nil {
				_, err = operatorWatch.Recv()
			}
			if status.Code(err) != codes.Unauthenticated {
				t.Fatalf("SVID was accepted by an operator method: %v", err)
			}
			watch, err := action_servicepb.NewActionServiceClient(conn).WatchActionRequests(ctx, &action_servicepb.WatchActionRequestsRequest{})
			if err != nil {
				t.Fatal(err)
			}
			grpcstream.Opening(t, watch)
			workload.Revoke(t)
			_, err = action_servicepb.NewActionServiceClient(conn).QueryActionRequests(ctx, &action_servicepb.QueryActionRequestsRequest{})
			if status.Code(err) != codes.Unauthenticated {
				t.Fatalf("deleted Environment on existing TLS connection: %v", err)
			}
			if _, err := watch.Recv(); status.Code(err) != codes.Unauthenticated {
				t.Fatalf("deleted Environment on existing watch: %v", err)
			}
		}
	}
	// The native gRPC TLS server rejects these leaves before its ActionService
	// interceptor can inspect a request or a forged bearer.
	valid := ca.Issue(t, other.URI)
	for name, leaf := range map[string]peertls.Config{
		"forged":  transporttesting.NewCA(t).Issue(t, other.URI),
		"expired": ca.IssueWithValidity(t, other.URI, time.Now().Add(-time.Hour), time.Now().Add(-time.Minute), x509.ExtKeyUsageClientAuth),
	} {
		t.Run(name, func(t *testing.T) {
			security, err := valid.ClientTLSConfig(peertls.ActionsURI)
			if err != nil {
				t.Fatal(err)
			}
			pair, err := tls.LoadX509KeyPair(leaf.CertFile, leaf.KeyFile)
			if err != nil {
				t.Fatal(err)
			}
			security.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return &pair, nil }
			conn := dialService(t, service.address, credentials.NewTLS(security))
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			_, err = action_servicepb.NewActionServiceClient(conn).QueryActionRequests(
				metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+readerToken),
				&action_servicepb.QueryActionRequestsRequest{},
			)
			if status.Code(err) != codes.Unavailable {
				t.Fatalf("invalid leaf failed after transport admission: %v", err)
			}
		})
	}
}

// An Identity-subject SVID caller is admitted while a PolicyBinding names its Identity, is decided by those bindings,
// and owns what it submits as that Identity.
func TestSVIDIdentityCallerActsByItsIdentityBindings(t *testing.T) {
	policyFixture := actionsPolicyForTest(t)
	bound := workloadauthtesting.NewWorkload(t, kube, policyFixture, policyNamespace, "identity-"+uuid.NewString())
	unbound := workloadauthtesting.NewWorkload(t, kube, policyFixture, policyNamespace, "identity-"+uuid.NewString())
	set := "test-identity-set-" + uuid.NewString()
	policyFixture.SeedPolicies(
		t,
		&policypb.PolicySet{
			Identity: &policypb.PolicyResourceIdentity{Namespace: policyNamespace, Name: set},
			Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_AutoApprove{AutoApprove: &resourcepb.ActionPolicy{
				Evaluator: &resourcepb.ActionPolicy_ExactActions{ExactActions: &resourcepb.ActionPolicy_ExactMatch{}}, Actions: policyspec.Actions("test-mcp", "test_echo"),
			}}}}},
		},
	)
	policyFixture.SeedPolicies(
		t,
		&policypb.PolicyBinding{
			Identity: &policypb.PolicyResourceIdentity{Namespace: policyNamespace, Name: "test-identity-binding-" + uuid.NewString()},
			Spec: &resourcepb.PolicyBindingSpec{
				Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: bound.Identity.UID}}}, PolicySetRefs: policyFixture.PolicySetRefs(t, set),
			},
		},
	)
	groups := newCatalog(t, `{"test-mcp": `+mcpGroup(echoUpstream(t, new(atomic.Bool)))+`}`)
	ca := transporttesting.NewCA(t)
	serving := ca.IssueWithUsage(t, peertls.ActionsURI, x509.ExtKeyUsageServerAuth)
	service := startConfigured(t, kube.Config, groups, func(c *config, _ *deps) {
		c.settings.PolicyService = policyServiceSettings(policyFixture.Peer())
		c.settings.ConnectionDelegationService = new(peertls.MCPEdgeURI)
		c.settings.SessionDelegationService = new(peertls.CentralSamplerURI)
		c.settings.Rpc = spiffeListener("127.0.0.1:0", serving.CertFile, serving.KeyFile, serving.CAFile)
	})
	waitReady(t, service)
	awaitMCPHealth(t, groups, "test-mcp", func(h *action_servicepb.McpHealth) bool {
		return h.GetState() == action_servicepb.McpLifecycle_MCP_LIFECYCLE_AVAILABLE
	})
	// A ServiceAccount's request, which no Identity reads.
	if _, err := service.Store.Submit(t.Context(), store.CallerPrincipal{
		Account: store.ServiceAccount{Namespace: policyNamespace, Name: "test-identity-neighbour"}, ServiceAccountUID: "test-neighbour-uid",
	}, store.ActionRequestInput{
		IdempotencyKey: "test-neighbour", Action: store.ActionIdentity{Group: "test-mcp", Name: "test_echo"},
		Arguments: json.RawMessage(`{}`), Title: "test neighbour request",
	}, store.Admission{RequestID: uuid.New()}); err != nil {
		t.Fatal(err)
	}
	connect := func(workload workloadauthtesting.Workload) action_servicepb.ActionServiceClient {
		return action_servicepb.NewActionServiceClient(dialServiceAs(t, service.address, ca, workload.URI))
	}
	ctx, cancel := context.WithTimeout(t.Context(), callDeadline)
	defer cancel()

	if _, err := connect(unbound).QueryActionRequests(ctx, &action_servicepb.QueryActionRequestsRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Errorf("an Identity no binding names: %v, want UNAUTHENTICATED", err)
	}

	caller := connect(bound)
	waitAdmitted(t, caller)
	if err := wait.PollUntilContextTimeout(ctx, 20*time.Millisecond, callDeadline, true, func(ctx context.Context) (bool, error) {
		policy, err := caller.GetActionPolicy(ctx, &action_servicepb.GetActionPolicyRequest{})
		return len(policy.GetActionPolicy().GetAutoApproveIf()) == 1, err
	}); err != nil {
		t.Fatalf("the bound Identity's rule never arrived: %v", err)
	}
	submitted, err := caller.SubmitActionRequest(ctx, &action_servicepb.SubmitActionRequestRequest{
		IdempotencyKey: "test-identity-submit", Action: &action_servicepb.ActionIdentity{Group: "test-mcp", Name: "test_echo"},
		Arguments: &structpb.Struct{}, Title: "test identity request",
	})
	if err != nil {
		t.Fatalf("the bound Identity's submission: %v", err)
	}
	receipt := submitted.GetActionRequest()
	wantCaller := &identitypb.Identity{Name: bound.Subject.Identity.Name, Uid: bound.Subject.Identity.UID}
	if !proto.Equal(receipt.GetCallerIdentity(), wantCaller) || receipt.GetCaller() != nil ||
		receipt.GetDecision().GetPolicy() == nil || receipt.GetState() == action_servicepb.ActionState_ACTION_STATE_DECISION_PENDING {
		t.Errorf("the receipt %v, want one an Identity binding allowed for %v", receipt, wantCaller)
	}
	if receipt.GetDelegatingActor() != nil || receipt.GetProvenance() != nil {
		t.Fatalf("direct Identity call acquired delegated attribution: %v", receipt)
	}
	listed, err := caller.QueryActionRequests(ctx, &action_servicepb.QueryActionRequestsRequest{})
	if err != nil || len(listed.GetActionRequests()) != 1 || listed.GetActionRequests()[0].GetId() != receipt.GetId() {
		t.Errorf("the Identity lists %v, %v; want its own request alone", listed, err)
	}
	policy, err := caller.GetActionPolicy(ctx, &action_servicepb.GetActionPolicyRequest{})
	if err != nil || !proto.Equal(policy.GetActionPolicy().GetIdentity(), wantCaller) || len(policy.GetActionPolicy().GetAutoApproveIf()) != 1 {
		t.Errorf("the Identity's own policy: %v, %v", policy, err)
	}
	edgeClient := action_servicepb.NewActionServiceClient(dialServiceAs(t, service.address, ca, peertls.MCPEdgeURI))
	for _, subject := range []*identitypb.Identity{wantCaller, {Name: unbound.Identity.Name, Uid: string(unbound.Identity.UID)}, {Name: wantCaller.Name, Uid: uuid.NewString()}} {
		envelope := &delegationpb.Delegation{EffectiveCaller: &delegationpb.Delegation_Identity{Identity: subject}, Provenance: &delegationpb.Delegation_Connection{Connection: &delegationpb.ConnectionProvenance{ConnectionId: uuid.NewString(), GrantId: uuid.NewString()}}}
		encoded, err := auth.MarshalDelegation(envelope)
		if err != nil {
			t.Fatal(err)
		}
		delegated := metadata.AppendToOutgoingContext(ctx, auth.DelegationMetadataKey, string(encoded))
		result, err := edgeClient.SubmitActionRequest(delegated, &action_servicepb.SubmitActionRequestRequest{IdempotencyKey: uuid.NewString(), Action: &action_servicepb.ActionIdentity{Group: "test-mcp", Name: "test_echo"}, Arguments: &structpb.Struct{}, Title: "delegated service request"})
		if proto.Equal(subject, wantCaller) {
			if err != nil || !proto.Equal(result.GetActionRequest().GetCallerIdentity(), wantCaller) || result.GetActionRequest().GetCaller() != nil {
				t.Fatalf("service actor effective caller=%v,%v", result, err)
			}
			receipt := result.GetActionRequest()
			if receipt.GetDelegatingActor().GetServiceSpiffeId() != peertls.MCPEdgeURI || !proto.Equal(receipt.GetConnectionProvenance(), envelope.GetConnection()) || receipt.GetSessionProvenance() != nil {
				t.Fatalf("service receipt lost actor or Connection provenance: %v", receipt)
			}
			// A read through another Connection of the same Identity returns the original admission,
			// rather than attributing the receipt to the current reader's metadata.
			readEnvelope := proto.CloneOf(envelope)
			readEnvelope.GetConnection().ConnectionId = uuid.NewString()
			readEnvelope.GetConnection().GrantId = uuid.NewString()
			readProof, err := auth.MarshalDelegation(readEnvelope)
			if err != nil {
				t.Fatal(err)
			}
			readCtx := metadata.AppendToOutgoingContext(ctx, auth.DelegationMetadataKey, string(readProof))
			read, err := edgeClient.GetActionRequest(readCtx, &action_servicepb.GetActionRequestRequest{RequestId: receipt.GetId()})
			if err != nil || !proto.Equal(read.GetActionRequest().GetDelegatingActor(), receipt.GetDelegatingActor()) || !proto.Equal(read.GetActionRequest().GetConnectionProvenance(), envelope.GetConnection()) {
				t.Fatalf("recovered service receipt lost its original admission: %v, %v", read, err)
			}
			queried, err := edgeClient.QueryActionRequests(readCtx, &action_servicepb.QueryActionRequestsRequest{IdempotencyKey: proto.String(receipt.GetIdempotencyKey())})
			if err != nil || len(queried.GetActionRequests()) != 1 || queried.GetActionRequests()[0].GetId() != receipt.GetId() {
				t.Fatalf("the Connection's Identity finds %v, %v by key; want its receipt alone", queried, err)
			}
		} else if status.Code(err) != codes.Unauthenticated && status.Code(err) != codes.PermissionDenied {
			t.Fatalf("service actor admitted ungranted/stale Identity: %v", err)
		}
	}

	samplerConn := dialServiceAs(t, service.address, ca, peertls.CentralSamplerURI)
	sampler := action_servicepb.NewActionServiceClient(samplerConn)
	watch, err := sampler.WatchActionGroups(ctx, &action_servicepb.WatchActionGroupsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	first, err := watch.Recv()
	if err != nil || first.GetUpsert() == nil {
		t.Fatalf("sampler groups = %v, %v; want an opening upsert", first, err)
	}
	profiles, err := sampler.WatchExecutionProfiles(ctx, &action_servicepb.WatchExecutionProfilesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if frame, err := profiles.Recv(); err != nil || frame.GetSnapshot() == nil {
		t.Fatalf("sampler profiles = %v, %v", frame, err)
	}
	other, err := edgeClient.WatchActionGroups(ctx, &action_servicepb.WatchActionGroupsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Recv(); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("edge catalog watch = %v", err)
	}
	sessionID := uuid.NewString()
	sessionEnvelope := &delegationpb.Delegation{
		EffectiveCaller: &delegationpb.Delegation_Identity{Identity: wantCaller},
		Provenance:      &delegationpb.Delegation_Session{Session: &delegationpb.SessionProvenance{SessionId: sessionID}},
	}
	sessionBytes, err := auth.MarshalDelegation(sessionEnvelope)
	if err != nil {
		t.Fatal(err)
	}
	sessionCtx := metadata.AppendToOutgoingContext(ctx, auth.DelegationMetadataKey, string(sessionBytes))
	if groups, err := sampler.ListActionGroups(sessionCtx, &action_servicepb.ListActionGroupsRequest{}); err != nil || len(groups.GetActionGroups()) == 0 {
		t.Fatalf("Session-delegated catalog read: groups=%v err=%v", groups, err)
	}
	sessionSubmitted, err := sampler.SubmitActionRequest(sessionCtx, &action_servicepb.SubmitActionRequestRequest{
		IdempotencyKey: "test-sampler-session-submit", Action: &action_servicepb.ActionIdentity{Group: "test-mcp", Name: "test_echo"},
		Arguments: &structpb.Struct{}, Title: "sampler Session request",
	})
	if err != nil {
		t.Fatalf("Session-delegated submit: %v", err)
	}
	sessionReceipt := sessionSubmitted.GetActionRequest()
	if !proto.Equal(sessionReceipt.GetCallerIdentity(), wantCaller) || sessionReceipt.GetCaller() != nil ||
		sessionReceipt.GetDelegatingActor().GetServiceSpiffeId() != peertls.CentralSamplerURI ||
		!proto.Equal(sessionReceipt.GetSessionProvenance(), sessionEnvelope.GetSession()) || sessionReceipt.GetConnectionProvenance() != nil {
		t.Fatalf("sampler receipt lost effective caller or typed attribution: %v", sessionReceipt)
	}
	queriedBySampler, err := sampler.QueryActionRequests(sessionCtx, &action_servicepb.QueryActionRequestsRequest{IdempotencyKey: proto.String("test-sampler-session-submit")})
	if err != nil || len(queriedBySampler.GetActionRequests()) != 1 || queriedBySampler.GetActionRequests()[0].GetId() != sessionReceipt.GetId() {
		t.Fatalf("Session-delegated query by key: %v, %v; want the Session receipt alone", queriedBySampler, err)
	}
	if _, err := sampler.GetActionRequest(sessionCtx, &action_servicepb.GetActionRequestRequest{RequestId: sessionReceipt.GetId()}); err != nil {
		t.Fatalf("Session-delegated receipt read: %v", err)
	}
	watchCtx, stopWatch := context.WithCancel(sessionCtx)
	defer stopWatch()
	sessionWatch, err := sampler.WatchActionRequest(watchCtx, &action_servicepb.WatchActionRequestRequest{RequestId: sessionReceipt.GetId()})
	if err != nil {
		t.Fatalf("Session-delegated terminal watch: %v", err)
	}
	watched, err := sessionWatch.Recv()
	if err != nil || !proto.Equal(watched.GetActionRequest().GetSessionProvenance(), sessionEnvelope.GetSession()) {
		t.Fatalf("Session-delegated watch lost receipt attribution: frame=%v err=%v", watched, err)
	}

	connectionEnvelope := &delegationpb.Delegation{
		EffectiveCaller: &delegationpb.Delegation_Identity{Identity: wantCaller},
		Provenance: &delegationpb.Delegation_Connection{Connection: &delegationpb.ConnectionProvenance{
			ConnectionId: uuid.NewString(), GrantId: uuid.NewString(),
		}},
	}
	connectionBytes, err := auth.MarshalDelegation(connectionEnvelope)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sampler.ListActionGroups(metadata.AppendToOutgoingContext(ctx, auth.DelegationMetadataKey, string(connectionBytes)), &action_servicepb.ListActionGroupsRequest{}); err == nil {
		t.Fatal("Central Sampler used Connection provenance")
	}
	actionEnvelope := &delegationpb.Delegation{
		EffectiveCaller: &delegationpb.Delegation_Identity{Identity: wantCaller},
		Provenance: &delegationpb.Delegation_Action{Action: &delegationpb.ActionProvenance{
			RequestId: uuid.NewString(), ExecutionId: uuid.NewString(),
		}},
	}
	actionBytes, err := auth.MarshalDelegation(actionEnvelope)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sampler.ListActionGroups(metadata.AppendToOutgoingContext(ctx, auth.DelegationMetadataKey, string(actionBytes)), &action_servicepb.ListActionGroupsRequest{}); err == nil {
		t.Fatal("Central Sampler used Action provenance")
	}
	if _, err := sampler.ListActionGroups(ctx, &action_servicepb.ListActionGroupsRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("Central Sampler acquired direct service-reader access: %v", err)
	}
	for name, call := range map[string]func() error{
		"cancel without a delegated Identity": func() error {
			_, err := sampler.CancelActionRequest(ctx, &action_servicepb.CancelActionRequestRequest{RequestId: sessionReceipt.GetId()})
			return err
		},
		"policy watch": func() error {
			stream, err := sampler.WatchActionPolicy(sessionCtx, &action_servicepb.WatchActionPolicyRequest{})
			if err == nil {
				_, err = stream.Recv()
			}
			return err
		},
		"mixed bearer and service certificate": func() error {
			mixed := metadata.AppendToOutgoingContext(sessionCtx, "authorization", "Bearer "+readerToken)
			_, err := sampler.ListActionGroups(mixed, &action_servicepb.ListActionGroupsRequest{})
			return err
		},
		"malformed envelope": func() error {
			malformed := metadata.AppendToOutgoingContext(ctx, auth.DelegationMetadataKey, string([]byte{0xff}))
			_, err := sampler.ListActionGroups(malformed, &action_servicepb.ListActionGroupsRequest{})
			return err
		},
		"MCP edge Session provenance": func() error {
			_, err := edgeClient.ListActionGroups(sessionCtx, &action_servicepb.ListActionGroupsRequest{})
			return err
		},
		"operator method": func() error {
			stream, err := operator_action_servicepb.NewOperatorActionServiceClient(samplerConn).WatchMcpServers(sessionCtx, &operator_action_servicepb.WatchMcpServersRequest{})
			if err == nil {
				_, err = stream.Recv()
			}
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			if err := call(); err == nil {
				t.Fatal("cross-profile or out-of-scope call was admitted")
			}
		})
	}
	bound.Revoke(t)
	if _, err := caller.QueryActionRequests(ctx, &action_servicepb.QueryActionRequestsRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("revoked workload still read Actions with a live Identity and policy binding: %v", err)
	}
}

func TestServiceReaderAdmissionIsReadOnlyAndNotAnOperator(t *testing.T) {
	ca := transporttesting.NewCA(t)
	serving := ca.Issue(t, peertls.ActionsURI)
	service := startConfigured(t, kube.Config, &catalog.Catalog{}, func(c *config, _ *deps) {
		c.settings.ServiceReaders = []string{peertls.GitHubObserverURI}
		c.settings.Rpc = spiffeListener("127.0.0.1:0", serving.CertFile, serving.KeyFile, serving.CAFile)
	})
	waitReady(t, service)
	for _, actor := range []string{peertls.GitHubObserverURI, peertls.MCPEdgeURI} {
		t.Run(actor, func(t *testing.T) {
			conn := dialServiceAs(t, service.address, ca, actor)
			client := action_servicepb.NewActionServiceClient(conn)
			ctx, cancel := context.WithTimeout(t.Context(), callDeadline)
			defer cancel()
			_, err := client.QueryActionRequests(ctx, &action_servicepb.QueryActionRequestsRequest{})
			if actor == peertls.GitHubObserverURI {
				if err != nil {
					t.Fatal(err)
				}
			} else if status.Code(err) != codes.Unauthenticated {
				t.Fatalf("unlisted service read: %v", err)
			}
			if _, err := client.SubmitActionRequest(ctx, &action_servicepb.SubmitActionRequestRequest{}); status.Code(err) != codes.PermissionDenied && status.Code(err) != codes.Unauthenticated {
				t.Fatalf("service mutated: %v", err)
			}
			mixed := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+readerToken)
			if _, err := client.QueryActionRequests(mixed, &action_servicepb.QueryActionRequestsRequest{}); status.Code(err) != codes.Unauthenticated {
				t.Fatalf("bearer fallback: %v", err)
			}
			operatorWatch, err := operator_action_servicepb.NewOperatorActionServiceClient(conn).WatchMcpServers(ctx, &operator_action_servicepb.WatchMcpServersRequest{})
			if err == nil {
				_, err = operatorWatch.Recv()
			}
			if status.Code(err) != codes.Unauthenticated {
				t.Fatalf("service acquired operator grant: %v", err)
			}
		})
	}
}

// newWorkloadCaller creates a live Identity SVID workload and an empty PolicyBinding grant. Create it before the
// service starts: the service follows Identities through PolicyService and a test cannot wait on that view.
func newWorkloadCaller(t *testing.T) workloadauthtesting.Workload {
	t.Helper()
	workload := workloadauthtesting.NewWorkload(t, kube, actionsPolicyForTest(t), policyNamespace, "caller-"+uuid.NewString())
	set := "caller-set-" + uuid.NewString()
	policyFixture := actionsPolicyForTest(t)
	policyFixture.SeedPolicies(
		t,
		&policypb.PolicySet{Identity: &policypb.PolicyResourceIdentity{Namespace: policyNamespace, Name: set}, Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_AutoApprove{AutoApprove: &resourcepb.ActionPolicy{Evaluator: &resourcepb.ActionPolicy_ExactActions{ExactActions: &resourcepb.ActionPolicy_ExactMatch{}}, Actions: policyspec.Actions("fixture-unused", "none")}}}}}},
	)
	policyFixture.SeedPolicies(
		t,
		&policypb.PolicyBinding{Identity: &policypb.PolicyResourceIdentity{Namespace: policyNamespace, Name: "caller-binding-" + uuid.NewString()}, Spec: &resourcepb.PolicyBindingSpec{Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: workload.Identity.UID}}}, PolicySetRefs: policyFixture.PolicySetRefs(t, set)}},
	)
	return workload
}

// connectAs connects to the service with workload's Identity SVID.
func (r running) connectAs(t *testing.T, workload workloadauthtesting.Workload) action_servicepb.ActionServiceClient {
	t.Helper()
	return action_servicepb.NewActionServiceClient(dialServiceAs(t, r.address, r.ca, workload.URI))
}

func pendingActionForTools(t *testing.T) (running, workloadauthtesting.Workload, workloadauthtesting.Workload, uuid.UUID) {
	t.Helper()
	owner, other := newWorkloadCaller(t), newWorkloadCaller(t)
	service := startConfigured(t, kube.Config, &catalog.Catalog{}, func(c *config, _ *deps) {
		c.settings.ConnectionDelegationService = new(peertls.MCPEdgeURI)
		c.settings.SessionDelegationService = new(peertls.CentralSamplerURI)
		c.settings.ServiceDelegation = &delegationconfig.ServiceDelegation{
			Actors: []*delegationconfig.ServiceDelegator{{SpiffeId: new(peertls.ActionsURI)}},
		}
	})
	waitReady(t, service)
	for _, w := range []workloadauthtesting.Workload{owner, other} {
		waitAdmitted(t, service.connectAs(t, w))
	}
	id := uuid.New()
	_, err := service.Store.Submit(t.Context(), store.IdentityPrincipal{Identity: store.Identity(owner.Identity)}, store.ActionRequestInput{
		IdempotencyKey: "pending", Action: store.ActionIdentity{Group: "test-group", Name: "test-action"},
		Arguments: json.RawMessage(`{}`), Title: "pending",
	}, store.Admission{RequestID: id})
	if err != nil {
		t.Fatal(err)
	}
	return service, owner, other, id
}

func (service running) reflectedTools(t *testing.T, actor string) []*rpctool.Tool {
	t.Helper()
	conn := dialServiceAs(t, service.address, service.ca, actor)
	tools, err := rpctool.NewCatalog([]rpctool.Peer{{
		Group: "test-actions", Service: "agentplane.action_service.ActionService", Conn: conn,
		RefreshInterval: time.Minute, RefreshTimeout: callDeadline, RequestTimeout: callDeadline,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := tools.Refresh(t.Context(), "test-actions"); err != nil {
		t.Fatal(err)
	}
	return tools.Tools()
}

func TestReflectedActionReads(t *testing.T) {
	service, owner, other, id := pendingActionForTools(t)
	for _, actor := range []string{peertls.CentralSamplerURI, peertls.MCPEdgeURI, peertls.ActionsURI} {
		t.Run(actor, func(t *testing.T) {
			tools := service.reflectedTools(t, actor)
			findRead := func(name string) *rpctool.Tool {
				t.Helper()
				for _, tool := range tools {
					if tool.Name == name && tool.Read {
						return tool
					}
				}
				t.Fatalf("missing read tool %s", name)
				return nil
			}
			call := func(ctx context.Context, name, args string) any {
				t.Helper()
				value, err := findRead(name).Call(ctx, json.RawMessage(args))
				if err != nil {
					t.Fatalf("%s: expected a reply, got %v", name, err)
				}
				return value
			}
			wantFailure := func(ctx context.Context, name, args, code string) {
				t.Helper()
				value := call(ctx, name, args)
				reply, ok := value.(actionstatus.Result)
				if !ok || reply.RPCError.Code != code {
					t.Fatalf("%s: %v, want confirmed %s", name, value, code)
				}
			}
			read := func(ctx context.Context, name, args string, out proto.Message) {
				t.Helper()
				value := call(ctx, name, args)
				raw, ok := value.(json.RawMessage)
				if !ok {
					t.Fatalf("%s: unexpected reply %v", name, value)
				}
				if err := protojson.Unmarshal(raw, out); err != nil {
					t.Fatal(err)
				}
			}
			as := func(w workloadauthtesting.Workload) context.Context {
				t.Helper()
				d := &delegationpb.Delegation{EffectiveCaller: &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{Uid: w.Identity.UID}}}
				switch actor {
				case peertls.ActionsURI:
					d.Provenance = &delegationpb.Delegation_Action{Action: &delegationpb.ActionProvenance{RequestId: uuid.NewString(), ExecutionId: uuid.NewString()}}
				case peertls.CentralSamplerURI:
					d.Provenance = &delegationpb.Delegation_Session{Session: &delegationpb.SessionProvenance{SessionId: uuid.NewString()}}
				case peertls.MCPEdgeURI:
					d.Provenance = &delegationpb.Delegation_Connection{Connection: &delegationpb.ConnectionProvenance{ConnectionId: uuid.NewString(), GrantId: uuid.NewString()}}
				}
				raw, err := auth.MarshalDelegation(d)
				if err != nil {
					t.Fatal(err)
				}
				return metadata.AppendToOutgoingContext(t.Context(), auth.DelegationMetadataKey, string(raw))
			}
			policy := new(action_servicepb.GetActionPolicyResponse)
			if actor == peertls.ActionsURI {
				for _, name := range []string{"GetActionPolicy", "QueryActionRequests"} {
					if _, err := findRead(name).Call(t.Context(), json.RawMessage(`{}`)); status.Code(err) != codes.Unauthenticated {
						t.Fatalf("%s with the bare Actions certificate: %v, want Unauthenticated", name, err)
					}
				}
			}
			read(as(owner), "GetActionPolicy", "{}", policy)
			if policy.GetActionPolicy().GetIdentity().GetUid() != owner.Identity.UID {
				t.Fatalf("owner policy: %v", policy)
			}
			events := new(action_servicepb.ListActionRequestEventsResponse)
			page := `{"request_id":"` + id.String() + `","limit":1,"after_sequence":"0"}`
			read(as(owner), "ListActionRequestEvents", page, events)
			if len(events.Events) != 1 || events.Events[0].Sequence != 1 {
				t.Fatalf("first page: %v", events)
			}
			wantFailure(as(other), "ListActionRequestEvents", page, "NOT_FOUND")
		})
	}
}
