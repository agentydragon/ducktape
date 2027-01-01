package rpc

import (
	"context"
	"crypto/tls"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/issuer"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/workloadprovisioner"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcstream"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type serviceState struct {
	policies     *identitystore.Store
	environments *testEnvironments
}

type policyClients map[string]policypb.PolicyServiceClient

type identitySeed struct {
	auth.Identity
	Description string
}

func fixture(t *testing.T, objects ...any) (policyClients, *serviceState) {
	return fixtureWithWriters(t, []string{peertls.AppURI}, objects...)
}

// newTestService seeds PolicyService's database and the Environments served by testEnvironments.
func newTestService(t *testing.T, readers, writers []string, objects ...any) (*Service, auth.Methods, *serviceState) {
	t.Helper()
	return newTestServiceWithRoles(t, readers, writers, nil, objects...)
}

func newTestServiceWithRoles(t *testing.T, readers, writers []string, claimOwners map[string]ClaimOwnerKind, objects ...any) (*Service, auth.Methods, *serviceState) {
	t.Helper()
	store := openListeningStore(t, integrationDatabase.Clone(t))
	// Create Identities first so standing bindings and registrations can pin the UID.
	seeded := map[string]types.UID{}
	for _, value := range objects {
		if identity, ok := value.(*identitySeed); ok {
			row, err := store.Create(t.Context(), identity.Name, identity.Description, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			identity.UID = row.UID.String()
			seeded[identity.Name] = types.UID(identity.UID)
		}
	}
	environments := newTestEnvironments()
	for _, value := range objects {
		switch object := value.(type) {
		case *identitySeed:
			// Identities are seeded in PostgreSQL, not represented as Kubernetes objects.
		case *environmentRecord:
			environments.record(object)
		case *registration.Registration:
			if ref := &object.Subject; ref.UID == types.UID("uid-"+ref.Name) && seeded[ref.Name] != "" {
				ref.UID = seeded[ref.Name]
			}
			seedRegistration(t, store, object)
		case bindingSeed:
			seedPolicy(t, store, object.record(t, store))
		case *identitystore.PolicyRecord:
			seedPolicy(t, store, object)
		default:
			t.Fatalf("unsupported fixture seed %T", value)
		}
	}
	service, err := New(policyNS, []string{policyNS, "fake-workloads"}, environments, testDirectMethods(readers, writers), claimOwners, store)
	if err != nil {
		t.Fatal(err)
	}
	methods, err := service.Methods()
	if err != nil {
		t.Fatal(err)
	}
	return service, methods, &serviceState{policies: store, environments: environments}
}

func testDirectMethods(readers, writers []string, managers ...string) DirectServiceMethods {
	grants := make(DirectServiceMethods)
	for _, reader := range readers {
		grants[reader] = append(grants[reader], readerServiceMethods...)
		if reader == peertls.ActionsURI {
			grants[reader] = append(grants[reader], policypb.PolicyService_GetIdentity_FullMethodName)
		} else {
			grants[reader] = append(grants[reader], recordReadMethods...)
		}
		if IsEgressCredentialWatcher(reader) {
			grants[reader] = append(grants[reader], policypb.PolicyService_WatchEgressCredentials_FullMethodName)
		}
		if OwnsBindingConditions(reader) {
			grants[reader] = append(grants[reader], policypb.PolicyService_ReportPolicyBindingCondition_FullMethodName)
		}
	}
	for _, writer := range writers {
		grants[writer] = append(grants[writer], writerServiceMethods...)
	}
	for _, manager := range managers {
		grants[manager] = append(grants[manager], policyMutationMethods...)
		grants[manager] = append(grants[manager], policypb.PolicyService_GetEgressCredential_FullMethodName)
	}
	return grants
}

func TestPolicyRecordReadsUseTheExactDirectGrant(t *testing.T) {
	const caller = peertls.SystemTestRuntimeProxyReaderURI
	service, _, _ := newTestService(t, nil, nil)
	service.directServiceMethods = DirectServiceMethods{
		caller:             {policypb.PolicyService_GetIdentity_FullMethodName},
		peertls.ActionsURI: {policypb.PolicyService_ResolveIdentityReference_FullMethodName},
	}
	methods, err := service.Methods()
	if err != nil {
		t.Fatal(err)
	}
	if !methods.AllowsService(policypb.PolicyService_ResolveIdentityReference_FullMethodName, peertls.ActionsURI) {
		t.Fatal("explicit Identity reference grant did not admit Actions")
	}
	if methods.AllowsService(policypb.PolicyService_ResolveIdentityReference_FullMethodName, caller) {
		t.Fatal("GetIdentity implicitly admitted the caller to the Identity reference lookup")
	}
	server := grpcmethods.ServeTLS(t, peertls.PolicyControllerURI, methods, func(server *grpc.Server) {
		policypb.RegisterPolicyServiceServer(server, service)
	}, caller, peertls.ActionsURI)
	client := policypb.NewPolicyServiceClient(grpcmethods.AsCaller(server, caller))
	if _, err := client.GetIdentity(t.Context(), &policypb.GetIdentityRequest{Name: "test-absent"}); status.Code(err) != codes.NotFound {
		t.Fatalf("granted read did not reach storage: %v", err)
	}
	if _, err := client.ListPolicySetNames(t.Context(), &policypb.ListPolicySetNamesRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("ungranted read: %v", err)
	}
	action := policypb.NewPolicyServiceClient(grpcmethods.AsCaller(server, peertls.ActionsURI))
	if _, err := action.GetIdentity(t.Context(), &policypb.GetIdentityRequest{Name: "test-absent"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("an Action Service certificate alone was admitted: %v", err)
	}
}

// testStandingHolder holds a registration for a standing workload declaration no test declares.
var testStandingHolder = registration.Standing{DeclarationUID: "test-other-declaration-uid"}

// seedRegistration stores record as PolicyService's writers leave it: created unissued, then given its issuer
// status, if any. It sets record to what is stored.
func seedRegistration(t *testing.T, store *identitystore.Store, record *registration.Registration) {
	t.Helper()
	ctx := t.Context()
	issued := record.Status
	created := *record
	created.Status = registration.Status{}
	stored, err := store.CreateWorkloadRegistration(ctx, created)
	if err != nil {
		t.Fatalf("seed registration %s/%s: %v", record.Namespace, record.Name, err)
	}
	if issued != (registration.Status{}) {
		issued.ObservedGeneration = stored.Generation
		if err := store.ReportWorkloadRegistration(ctx, stored, issued); err != nil {
			t.Fatalf("seed registration status %s/%s: %v", record.Namespace, record.Name, err)
		}
		if stored, err = store.WorkloadRegistration(ctx, record.Namespace, record.Name); err != nil {
			t.Fatal(err)
		}
	}
	*record = stored
}

// registrationURI is the URI of record's issued credential.
func registrationURI(t *testing.T, record registration.Registration) string {
	t.Helper()
	uri, err := record.URI()
	if err != nil {
		t.Fatal(err)
	}
	return uri
}

// liveRegistration reports whether namespace/name has a live registration.
func liveRegistration(t *testing.T, store *identitystore.Store, namespace, name string) bool {
	t.Helper()
	_, err := store.WorkloadRegistration(t.Context(), namespace, name)
	if errors.Is(err, registration.ErrNotFound) {
		return false
	}
	if err != nil {
		t.Fatal(err)
	}
	return true
}

func fixtureWithWriters(t *testing.T, writers []string, objects ...any) (policyClients, *serviceState) {
	t.Helper()
	service, methods, state := newTestService(t, []string{peertls.AppURI}, writers, objects...)
	connection := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.PolicyControllerURI, methods, func(server *grpc.Server) {
		policypb.RegisterPolicyServiceServer(server, service)
	}, peertls.AppURI, peertls.GitHubObserverURI)
	clients := policyClients{}
	for name, uri := range map[string]string{"app": peertls.AppURI, "unlisted": peertls.GitHubObserverURI} {
		clients[name] = policypb.NewPolicyServiceClient(grpcmethods.AsCaller(connection, uri))
	}
	return clients, state
}

func TestPolicyServicePeerTLSUsesSeparateReadAndWriteAllowlists(t *testing.T) {
	service, methods, _ := newTestService(t, []string{peertls.AppURI}, []string{peertls.EgressProxyURI}, policySet("base"))

	for _, method := range grpcmethods.Of(policypb.PolicyService_ServiceDesc) {
		ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs("authorization", "Bearer test-token"))
		if _, err := methods.AdmitContext(ctx, method.Name, time.Second); status.Code(err) != codes.Unauthenticated {
			t.Errorf("bearer admission for %s: %v", method.Name, err)
		}
	}

	ca := transporttesting.NewCA(t)
	serverSVID := ca.Issue(t, peertls.PolicyControllerURI)
	serverCredentials, err := listener.ServerCredentialsWithServices(&listenerconfig.Listener{
		Tls:    &listenerconfig.TLS{CertFile: new(serverSVID.CertFile), KeyFile: new(serverSVID.KeyFile)},
		Spiffe: &listenerconfig.SpiffeAuth{CaFile: new(ca.RootFile)},
	}, peertls.PolicyControllerURI)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(append(methods.ServerOptions(time.Second), grpc.Creds(serverCredentials))...)
	policypb.RegisterPolicyServiceServer(server, service)
	address := grpcserver.Serve(t, server)

	dial := func(t *testing.T, tlsConfig *tls.Config) policypb.PolicyServiceClient {
		t.Helper()
		connection := grpcserver.NewClient(t, address, grpc.WithNoProxy(), grpc.WithTransportCredentials(credentials.NewTLS(tlsConfig)))
		return policypb.NewPolicyServiceClient(connection)
	}
	clientTLS := func(serviceID string) *tls.Config {
		clientSVID := ca.Issue(t, serviceID)
		config, err := clientSVID.ClientTLSConfig(peertls.PolicyControllerURI)
		if err != nil {
			t.Fatal(err)
		}
		return config
	}
	readerClient := dial(t, clientTLS(peertls.AppURI))
	names, err := readerClient.ListPolicySetNames(context.Background(), &policypb.ListPolicySetNamesRequest{})
	if err != nil || !slices.Equal(names.GetNames(), []string{"base"}) {
		t.Fatalf("allowlisted service reader: names=%v, error=%v", names.GetNames(), err)
	}
	if _, err := readerClient.ResolvePolicySetReferences(context.Background(), &policypb.ResolvePolicySetReferencesRequest{Names: []string{"base"}}); err != nil {
		t.Fatalf("allowlisted service reader could not resolve PolicySet metadata: %v", err)
	}
	if _, err := readerClient.CreateIdentity(context.Background(), &policypb.CreateIdentityRequest{Name: "service-created", Description: "test"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("read-only service caller created an Identity: %v", err)
	}

	writerClient := dial(t, clientTLS(peertls.EgressProxyURI))
	if _, err := writerClient.CreateIdentity(context.Background(), &policypb.CreateIdentityRequest{Name: "service-created", Description: "test"}); err != nil {
		t.Fatalf("allowlisted service writer: %v", err)
	}
	if _, err := writerClient.ListPolicySetNames(context.Background(), &policypb.ListPolicySetNamesRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("write-only service caller read PolicySets: %v", err)
	}
	if _, err := writerClient.ResolvePolicySetReferences(context.Background(), &policypb.ResolvePolicySetReferencesRequest{Names: []string{"base"}}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("write-only service caller resolved PolicySet metadata: %v", err)
	}

	wrongClient := dial(t, clientTLS(peertls.GitHubObserverURI))
	if _, err := wrongClient.ListPolicySetNames(context.Background(), &policypb.ListPolicySetNamesRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("unlisted service caller read PolicySets: %v", err)
	}
	if _, err := wrongClient.ResolvePolicySetReferences(context.Background(), &policypb.ResolvePolicySetReferencesRequest{Names: []string{"base"}}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("unlisted service caller resolved PolicySet metadata: %v", err)
	}
	if _, err := readerClient.ListPolicySetNames(tokenContext(t, "app"), &policypb.ListPolicySetNamesRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("service certificate was combined with a bearer: %v", err)
	}
	if _, err := readerClient.ResolvePolicySetReferences(tokenContext(t, "app"), &policypb.ResolvePolicySetReferencesRequest{Names: []string{"base"}}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("service certificate was combined with a bearer for PolicySet resolution: %v", err)
	}

	bearerTLS, err := (peertls.ClientTLS{CAFile: ca.RootFile, ServerURI: peertls.PolicyControllerURI}).TLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	bearerClient := dial(t, bearerTLS)
	if _, err := bearerClient.ListPolicySetNames(tokenContext(t, "app"), &policypb.ListPolicySetNamesRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("bearer read over TLS: %v", err)
	}
	if _, err := bearerClient.ResolvePolicySetReferences(tokenContext(t, "app"), &policypb.ResolvePolicySetReferencesRequest{Names: []string{"base"}}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("bearer PolicySet resolution over TLS: %v", err)
	}

	untrustedCA := transporttesting.NewCA(t)
	untrustedSVID := untrustedCA.Issue(t, peertls.ActionsURI)
	untrustedTLS, err := untrustedSVID.ClientTLSConfig(peertls.PolicyControllerURI)
	if err != nil {
		t.Fatal(err)
	}
	untrustedClient := dial(t, untrustedTLS)
	if _, err := untrustedClient.ListPolicySetNames(context.Background(), &policypb.ListPolicySetNamesRequest{}); err == nil {
		t.Fatal("service certificate from an untrusted CA was admitted")
	}
	if _, err := untrustedClient.ResolvePolicySetReferences(context.Background(), &policypb.ResolvePolicySetReferencesRequest{Names: []string{"base"}}); err == nil {
		t.Fatal("untrusted service certificate resolved PolicySet metadata")
	}
}

func TestNewPolicyMethodsHaveNarrowServiceAdmission(t *testing.T) {
	// All identities in this test are allowed the existing reads and writes. That must not
	// widen the new method scopes.
	ids := []string{
		peertls.AppURI, peertls.CrossplaneProviderAgentplaneURI, peertls.ActionsURI,
		peertls.EgressProxyURI, peertls.EnvironmentControllerURI, peertls.ControlPlaneObserverURI, peertls.SessionsURI,
	}
	service, _, _ := newTestService(t, ids, ids)
	for _, manager := range []string{peertls.CrossplaneProviderAgentplaneURI, peertls.AppURI} {
		service.directServiceMethods[manager] = append(service.directServiceMethods[manager], policyMutationMethods...)
		service.directServiceMethods[manager] = append(service.directServiceMethods[manager], policypb.PolicyService_GetEgressCredential_FullMethodName)
	}
	if err := service.ConfigureWorkloadWriters(WorkloadWriterNamespaces{Environments: []string{"policies"}, Actions: []string{"fake-workloads"}}); err != nil {
		t.Fatal(err)
	}
	methods, err := service.Methods()
	if err != nil {
		t.Fatal(err)
	}
	ca := transporttesting.NewCA(t)
	for _, id := range ids {
		files := ca.Issue(t, id)
		ctx := transporttesting.PeerContext(t, t.Context(), files)
		for _, name := range []string{policypb.PolicyService_EnsureWorkloadRegistration_FullMethodName} {
			_, err := methods.AdmitContext(ctx, name, time.Second)
			if (err == nil) != (id == peertls.EnvironmentControllerURI || id == peertls.ControlPlaneObserverURI || id == peertls.ActionsURI) {
				t.Errorf("%s admission of %s: %v", name, id, err)
			}
		}
		for _, method := range []struct {
			name    string
			allowed []string
		}{
			{policypb.PolicyService_RevokeWorkloadRegistration_FullMethodName, []string{peertls.EnvironmentControllerURI, peertls.ControlPlaneObserverURI}},
			{policypb.PolicyService_RevokeActionBoxWorkloadRegistration_FullMethodName, []string{peertls.ActionsURI}},
		} {
			_, err := methods.AdmitContext(ctx, method.name, time.Second)
			if (err == nil) != slices.Contains(method.allowed, id) {
				t.Errorf("%s admission of %s: %v", method.name, id, err)
			}
		}
		for _, method := range policyMutationMethods {
			_, err := methods.AdmitContext(ctx, method, time.Second)
			if (err == nil) != (id == peertls.CrossplaneProviderAgentplaneURI || id == peertls.AppURI) {
				t.Errorf("%s admission of %s: %v", method, id, err)
			}
		}
		if _, err := methods.AdmitContext(ctx, policypb.PolicyService_WatchEgressCredentials_FullMethodName, time.Second); (err == nil) != (id == peertls.EgressProxyURI) {
			t.Errorf("credential definition watch admission of %s: %v", id, err)
		}
		if _, err := methods.AdmitContext(ctx, policypb.PolicyService_GetEgressCredential_FullMethodName, time.Second); (err == nil) != (id == peertls.CrossplaneProviderAgentplaneURI || id == peertls.AppURI) {
			t.Errorf("credential definition get admission of %s: %v", id, err)
		}
		canReport := id == peertls.EnvironmentControllerURI || id == peertls.ControlPlaneObserverURI || id == peertls.SessionsURI
		if _, err := methods.AdmitContext(ctx, policypb.PolicyService_ReportPolicyBindingCondition_FullMethodName, time.Second); (err == nil) != canReport {
			t.Errorf("condition report admission of %s: %v", id, err)
		}
	}
}

func tokenContext(t *testing.T, token string) context.Context {
	t.Helper()
	return metadata.NewOutgoingContext(testContext(t), metadata.Pairs("authorization", "Bearer "+token))
}

// Build a binding only after the database assigns the subject's UID.
type bindingSeed struct {
	name     string
	identity *identitySeed
	sets     []string
}

func binding(name string, identity *identitySeed, sets ...string) bindingSeed {
	return bindingSeed{name: name, identity: identity, sets: sets}
}

func (b bindingSeed) record(t *testing.T, store *identitystore.Store) *identitystore.PolicyRecord {
	t.Helper()
	subject := &resourcepb.Subject{Selector: &resourcepb.Subject_AllIdentities{AllIdentities: true}}
	if b.identity != nil {
		subject.Selector = &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: b.identity.UID}}
	}
	return &identitystore.PolicyRecord{Kind: identitystore.Binding, Name: b.name, UID: uuid.New(), Proto: &recordspb.PolicyBinding{
		Generation: 1,
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       subject,
			PolicySetRefs: fixtureSets(t, store, b.sets...),
		},
	}}
}

func storedBinding(record *identitystore.PolicyRecord) *recordspb.PolicyBinding {
	return record.Proto.(*recordspb.PolicyBinding)
}

func policySet(name string) *identitystore.PolicyRecord {
	return &identitystore.PolicyRecord{Kind: identitystore.Set, Name: name, UID: uuid.New(), Proto: &recordspb.PolicySet{
		Generation: 1, Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{exactActions(nil, "inspect", "write")}},
	}}
}

func TestRejectInvalidApprovalSchema(t *testing.T) {
	grant := exactActions(nil, "write")
	grant.GetAutoApprove().Evaluator = &resourcepb.ActionPolicy_ArgumentSchema{ArgumentSchema: &structpb.Struct{Fields: map[string]*structpb.Value{"type": structpb.NewStringValue("invalid")}}}
	err := checkedPolicySet("schema", &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{grant}})
	if status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "grants[0].autoApprove") {
		t.Fatalf("invalid schema: %v", err)
	}
}

// exactActions auto-approves the named actions of group for the execution profile.
func exactActions(profile *string, actions ...string) *resourcepb.Grant {
	return &resourcepb.Grant{Permission: &resourcepb.Grant_AutoApprove{AutoApprove: &resourcepb.ActionPolicy{
		Evaluator: &resourcepb.ActionPolicy_ExactActions{ExactActions: &resourcepb.ActionPolicy_ExactMatch{}}, Actions: map[string]*resourcepb.ActionNames{"group": {Names: actions}}, ExecutionProfileId: profile,
	}}}
}

func TestPolicyWritesAreDeniedToCallersOutsideTheWriterAllowlist(t *testing.T) {
	for name, tc := range map[string]struct {
		writers []string
		caller  string
	}{
		"a caller the allowlist does not name": {[]string{peertls.AppURI}, "unlisted"},
		"an empty allowlist":                   {nil, "app"},
	} {
		t.Run(name, func(t *testing.T) {
			api, _ := fixtureWithWriters(
				t, tc.writers,
				testIdentity("agent-worker"), policySet("base"),
			)
			grant := &policypb.GrantIdentityPolicyBindingRequest{IdentityName: "agent-worker", IdentityUid: "uid-agent-worker", PolicySets: []string{"base"}}
			if _, err := api[tc.caller].GrantIdentityPolicyBinding(testContext(t), grant); status.Code(err) != codes.PermissionDenied {
				t.Fatalf("grant: %v", err)
			}
		})
	}
}

func TestGrantDiagnosticsIdentifyInvalidPermissionWithoutValues(t *testing.T) {
	credential := &resourcepb.CredentialRef{Uid: "00000000-0000-4000-8000-000000000001"}
	git := &resourcepb.Grant{Permission: &resourcepb.Grant_Git{Git: &resourcepb.GitAccess{
		CredentialRef: credential,
		Repository:    &resourcepb.GitSmartHTTPRule{RepositoryUrl: "https://example.org/private"},
	}}}
	github := &resourcepb.Grant{Permission: &resourcepb.Grant_Github{Github: &resourcepb.GitHubAccess{
		CredentialRef: credential,
		Repository:    &resourcepb.GitHubAPIRule{CredentialPrincipalId: "private-id"},
	}}}
	postgres := &resourcepb.Grant{Permission: &resourcepb.Grant_Postgres{Postgres: &resourcepb.PostgresAccess{
		CredentialRef: credential,
		Endpoint: &resourcepb.PostgresRule{
			Host: "db.example.org", Port: 5432, Username: "reader", Databases: []string{"private-db", "private-db"},
		},
	}}}
	session := &resourcepb.Grant{Permission: &resourcepb.Grant_Session{Session: &resourcepb.SessionAccess{
		TargetIdentity: &resourcepb.SessionIdentity{Uid: "private-id"},
		Operations:     []resourcepb.SessionAccess_Operation{resourcepb.SessionAccess_OPERATION_READ},
	}}}
	missing := exactActions(nil, "private-action")
	missing.GetAutoApprove().Evaluator = nil
	mixed := exactActions(nil, "private-action")
	mixed.GetAutoApprove().ProtoReflect().SetUnknown([]byte{0x0a, 0x01, 0x78}) // retired type field
	empty := exactActions(nil, "change")
	empty.GetAutoApprove().Actions["group"].Names = nil
	badService := exactActions(nil, "ha_call_service")
	badService.GetAutoApprove().Evaluator = &resourcepb.ActionPolicy_HomeAssistantEntityControl{HomeAssistantEntityControl: &resourcepb.ActionPolicy_EntityControl{Entities: map[string]*resourcepb.EntityServices{"light.office": {Services: []string{"light.turn_on"}}}}}
	badAction := exactActions(nil, "private-action")
	badAction.GetAutoApprove().Actions["group"].Names[0] = "not.an.action"
	for _, tc := range []struct {
		grant *resourcepb.Grant
		want  string
	}{
		{&resourcepb.Grant{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{strings.Repeat("a", 257)}}}}, "grants[1]: a host is longer than 256 characters"},
		{&resourcepb.Grant{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{"example.org"}, Methods: []string{"BAD METHOD"}}}}, "grants[1]: method must be an HTTP token"},
		{git, "grants[1]: Git policy needs a repository path and at least one operation"},
		{github, "grants[1]: invalid GitHub credential principal ID"},
		{postgres, "grants[1]: duplicate postgres database"},
		{session, "grants[1].session: target Identity UID must be a valid UUID"},
		{missing, "grants[1].autoApprove: missing auto-approval evaluator"},
		{mixed, "grants[1]: unrecognized grant constraint"},
		{exactActions(new("private*profile"), "change"), "grants[1].autoApprove: executionProfileId: invalid profile ID"},
		{empty, "grants[1].autoApprove: actions: group lists no actions"},
		{badService, "grants[1].autoApprove: invalid Home Assistant service name"},
		{badAction, "grants[1].autoApprove: actions: invalid action name"},
		{&resourcepb.Grant{}, "grants[1]: missing permission"},
	} {
		spec := &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{exactActions(nil, "change"), tc.grant}}
		err := checkedPolicySet("grant-validation", spec)
		if status.Code(err) != codes.InvalidArgument || status.Convert(err).Message() != tc.want {
			t.Errorf("got %v, want InvalidArgument: %s", err, tc.want)
		}
	}
}

func TestBindingRejectsUnknownConstraints(t *testing.T) {
	spec := &resourcepb.PolicyBindingSpec{
		Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: uuid.NewString()}}},
		PolicySetRefs: []*resourcepb.SetReference{{Uid: uuid.NewString()}},
	}
	if err := validateBindingSpec(spec); err != nil {
		t.Fatal(err)
	}
	for _, field := range []proto.Message{spec, spec.Subject, spec.Subject.GetIdentity(), spec.PolicySetRefs[0]} {
		field.ProtoReflect().SetUnknown([]byte{0x78, 1})
		if err := validateBindingSpec(spec); status.Code(err) != codes.InvalidArgument {
			t.Errorf("unknown field in %T: %v", field, err)
		}
		field.ProtoReflect().SetUnknown(nil)
	}
}

func TestAutoApprovalProfileSelectorSurvivesCRUDValidation(t *testing.T) {
	for _, check := range []struct {
		id   *string
		want codes.Code
	}{
		{nil, codes.OK},
		{new("caller"), codes.OK},
		{new(""), codes.InvalidArgument},
		{new("*"), codes.InvalidArgument},
	} {
		spec := &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{exactActions(check.id, "change")}}
		if err := checkedPolicySet("profile-validation", spec); status.Code(err) != check.want {
			t.Errorf("profile selector %v: got %v, want %s", check.id, err, check.want)
		}
	}
}

func TestBindingWatchScopeAndChanges(t *testing.T) {
	alice, bob := testIdentity("alice"), testIdentity("bob")
	api, state := fixture(t, alice, bob, binding("one", alice, "base"), binding("foreign", bob, "private"))
	stream, err := api["app"].WatchPolicyBindings(testContext(t), &policypb.WatchPolicyBindingsRequest{Selector: &policypb.WatchPolicyBindingsRequest_IdentityUid{IdentityUid: alice.UID}})
	if err != nil {
		t.Fatal(err)
	}
	if got := grpcstream.Opening(t, stream); len(got) != 1 || got[0].GetIdentity().GetNamespace() != "policies" || got[0].GetIdentity().GetName() != "one" {
		t.Fatalf("opening = %v", got)
	}
	row, err := state.policies.Policy(t.Context(), identitystore.Binding, "one")
	if err != nil {
		t.Fatal(err)
	}
	removePolicy(t, state.policies, identitystore.Binding, "one")
	frame, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if frame.GetRemoved().GetUid() != row.UID.String() {
		t.Fatalf("removed = %v", frame)
	}
	denied, err := api["unlisted"].WatchPolicyBindings(testContext(t), &policypb.WatchPolicyBindingsRequest{Selector: &policypb.WatchPolicyBindingsRequest_IdentityUid{IdentityUid: bob.UID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = denied.Recv(); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("cross-subject read: %v", err)
	}
}

func TestSetWatchFollowsPolicySetRemoval(t *testing.T) {
	api, state := fixture(t, policySet("base"))
	stream, err := api["app"].WatchPolicySets(testContext(t), &policypb.WatchPolicySetsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got := grpcstream.Opening(t, stream); len(got) != 1 || got[0].GetIdentity().GetNamespace() != "policies" || got[0].GetIdentity().GetName() != "base" {
		t.Fatalf("opening = %v", got)
	}
	row, err := state.policies.Policy(t.Context(), identitystore.Set, "base")
	if err != nil {
		t.Fatal(err)
	}
	removePolicy(t, state.policies, identitystore.Set, "base")
	frame, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if frame.GetRemoved().GetUid() != row.UID.String() {
		t.Fatalf("removed = %v", frame)
	}
}

func TestBindingChangesReachEveryOpenStream(t *testing.T) {
	alice := testIdentity("alice")
	api, state := fixture(t, alice, binding("first", alice, "base"))
	request := &policypb.WatchPolicyBindingsRequest{Selector: &policypb.WatchPolicyBindingsRequest_IdentityUid{IdentityUid: alice.UID}}
	var streams []grpc.ServerStreamingClient[policypb.WatchPolicyBindingsResponse]
	for range 3 {
		stream, err := api["app"].WatchPolicyBindings(testContext(t), request)
		if err != nil {
			t.Fatal(err)
		}
		if opening := grpcstream.Opening(t, stream); len(opening) != 1 {
			t.Fatalf("opening = %v, want the one binding", opening)
		}
		streams = append(streams, stream)
	}
	for _, name := range []string{"second", "third"} {
		seedPolicy(t, state.policies, binding(name, alice, "base").record(t, state.policies))
		for _, stream := range streams {
			if frame, err := stream.Recv(); err != nil || frame.GetUpsert().GetIdentity().GetName() != name {
				t.Fatalf("upsert of %s = %v, %v", name, frame, err)
			}
		}
	}
}

func TestListPolicySetNamesReturnsOneSortedCallerVisibleSnapshot(t *testing.T) {
	alice := testIdentity("alice")
	api, _ := fixture(t, alice, policySet("zeta"), policySet("base"), policySet("alpha"), binding("one", alice, "base"))

	response, err := api["app"].ListPolicySetNames(testContext(t), &policypb.ListPolicySetNamesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"alpha", "base", "zeta"}; !slices.Equal(response.GetNames(), want) {
		t.Errorf("names = %v, want %v", response.GetNames(), want)
	}
}

func TestResolvePolicySetReferencesReturnsRequestedMetadataInOrder(t *testing.T) {
	api, _ := fixture(t, policySet("zeta"), policySet("alpha"))
	sets := map[string]string{}
	for _, name := range []string{"zeta", "alpha"} {
		got, err := api["app"].GetPolicySet(testContext(t), &policypb.GetPolicySetRequest{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		sets[name] = got.GetPolicySet().GetIdentity().GetUid()
	}

	response, err := api["app"].ResolvePolicySetReferences(testContext(t), &policypb.ResolvePolicySetReferencesRequest{
		Names: []string{"zeta", "alpha", "zeta"},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantNames := []string{"zeta", "alpha", "zeta"}
	identities := response.GetPolicySetIdentities()
	if len(identities) != len(wantNames) {
		t.Fatalf("resolved references = %v, want %d items", identities, len(wantNames))
	}
	for i, name := range wantNames {
		if identities[i].GetNamespace() != policyNS || identities[i].GetName() != name || identities[i].GetUid() != sets[name] {
			t.Errorf("reference %d = %v, want %s/%s UID %s", i, identities[i], policyNS, name, sets[name])
		}
	}

	if _, err := api["app"].ResolvePolicySetReferences(testContext(t), &policypb.ResolvePolicySetReferencesRequest{
		Names: []string{"alpha", "missing"},
	}); status.Code(err) != codes.NotFound {
		t.Fatalf("missing member of batch returned %v, want NotFound", err)
	}
	if _, err := api["app"].ResolvePolicySetReferences(testContext(t), &policypb.ResolvePolicySetReferencesRequest{
		Names: []string{"alpha", ""},
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("invalid member of batch returned %v, want InvalidArgument", err)
	}
}

func testIdentity(name string) *identitySeed {
	return &identitySeed{Identity: auth.Identity{Name: name, UID: "uid-" + name}, Description: "Fake agent " + name}
}

func identityCredential(namespace, name string, identity *identitySeed) *registration.Registration {
	return &registration.Registration{
		Namespace: namespace, Name: name, Holder: testStandingHolder,
		Subject: registration.Identity{Name: identity.Name, UID: types.UID(identity.UID)},
	}
}

func TestBindingMessagePreservesTheTypedIdentitySubject(t *testing.T) {
	uid := uuid.New()
	record := identitystore.PolicyRecord{
		Kind: identitystore.Binding, Name: "agent-grant", UID: uuid.New(), IdentityUID: uuid.NullUUID{UUID: uid, Valid: true},
		Proto: &recordspb.PolicyBinding{Spec: &resourcepb.PolicyBindingSpec{
			Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: uid.String()}}},
		}},
	}
	message, err := PolicyBindingMessage(record, policyNS)
	if err != nil {
		t.Fatal(err)
	}
	if got := message.GetSpec().GetSubject().GetIdentity().GetUid(); got != uid.String() {
		t.Fatalf("typed subject UID = %q, want %q", got, uid)
	}
}

func TestBindingWatchesSelectByIdentity(t *testing.T) {
	identity := testIdentity("fake-agent")
	otherIdentity := testIdentity("other-agent")
	secondBinding := binding("second-other", otherIdentity, "base")
	api, _ := fixture(t, identity, otherIdentity,
		binding("names-agent", identity, "base"), binding("names-other", otherIdentity, "base"),
		secondBinding, binding("everyone", nil, "base"))
	byUID := &policypb.WatchPolicyBindingsRequest{Selector: &policypb.WatchPolicyBindingsRequest_IdentityUid{IdentityUid: identity.UID}}
	otherUID := &policypb.WatchPolicyBindingsRequest{Selector: &policypb.WatchPolicyBindingsRequest_IdentityUid{IdentityUid: otherIdentity.UID}}
	absentUID := &policypb.WatchPolicyBindingsRequest{Selector: &policypb.WatchPolicyBindingsRequest_IdentityUid{IdentityUid: uuid.NewString()}}
	every := &policypb.WatchPolicyBindingsRequest{Selector: &policypb.WatchPolicyBindingsRequest_EveryIdentity{EveryIdentity: true}}
	for _, tc := range []struct {
		request *policypb.WatchPolicyBindingsRequest
		want    []string
	}{
		{byUID, []string{"names-agent"}},
		{otherUID, []string{"names-other", "second-other"}},
		{absentUID, nil},
		{every, []string{"everyone", "names-agent", "names-other", "second-other"}},
	} {
		got := bindingWatchSnapshot(t, api["app"], tc.request)
		var names []string
		for _, item := range got {
			name := item.GetIdentity().GetName()
			names = append(names, name)
			wantUID := map[string]string{
				"names-agent":  identity.UID,
				"names-other":  otherIdentity.UID,
				"second-other": otherIdentity.UID,
			}[name]
			if gotUID := item.GetSpec().GetSubject().GetIdentity().GetUid(); gotUID != wantUID {
				t.Errorf("%s typed subject Identity UID = %q, want %q", name, gotUID, wantUID)
			}
			if gotAll := item.GetSpec().GetSubject().GetAllIdentities(); gotAll != (name == "everyone") {
				t.Errorf("%s allIdentities = %t, want %t", name, gotAll, name == "everyone")
			}
		}
		if !reflect.DeepEqual(names, tc.want) {
			t.Errorf("%v snapshot = %v, want %v", tc.request, names, tc.want)
		}
	}
	for _, tc := range []struct {
		caller  string
		request *policypb.WatchPolicyBindingsRequest
		want    codes.Code
	}{
		{"unlisted", byUID, codes.PermissionDenied},
		{"unlisted", every, codes.PermissionDenied},
		{"app", &policypb.WatchPolicyBindingsRequest{Selector: &policypb.WatchPolicyBindingsRequest_EveryIdentity{}}, codes.InvalidArgument},
		{"app", &policypb.WatchPolicyBindingsRequest{Selector: &policypb.WatchPolicyBindingsRequest_IdentityUid{}}, codes.InvalidArgument},
		{"app", &policypb.WatchPolicyBindingsRequest{Selector: &policypb.WatchPolicyBindingsRequest_IdentityUid{IdentityUid: "fake-agent"}}, codes.InvalidArgument},
		{"app", &policypb.WatchPolicyBindingsRequest{}, codes.InvalidArgument},
	} {
		refused, err := api[tc.caller].WatchPolicyBindings(testContext(t), tc.request)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := refused.Recv(); status.Code(err) != tc.want {
			t.Errorf("%s watching %v: %v, want %v", tc.caller, tc.request, err, tc.want)
		}
	}
}

func bindingWatchSnapshot(t *testing.T, client policypb.PolicyServiceClient, request *policypb.WatchPolicyBindingsRequest) []*policypb.PolicyBinding {
	t.Helper()
	stream, err := client.WatchPolicyBindings(testContext(t), request)
	if err != nil {
		t.Fatal(err)
	}
	return grpcstream.Opening(t, stream)
}

func TestDeleteIdentityIgnoresCredentialsActingAsAnotherIdentity(t *testing.T) {
	identity := testIdentity("unreferenced-identity")
	other := testIdentity("other-identity")
	api, state := fixture(t, identity, other, identityCredential("fake-workloads", "other-agent", other))
	if _, err := api["app"].DeleteIdentity(testContext(t), &policypb.DeleteIdentityRequest{Namespace: "policies", Name: identity.Name, Uid: string(identity.UID)}); err != nil {
		t.Fatal(err)
	}
	if _, err := state.policies.Get(t.Context(), identity.Name); !errors.Is(err, identitystore.ErrNotFound) {
		t.Fatalf("deleted Identity remains: %v", err)
	}
}

func TestDeleteIdentityRefusesWhileAWorkloadCredentialActsAsIt(t *testing.T) {
	credentialed := testIdentity("credentialed-identity")
	both := testIdentity("doubly-referenced-identity")
	api, state := fixture(
		t, credentialed, both,
		identityCredential("fake-workloads", "standing-agent", credentialed),
		identityCredential("policies", "environment-agent", credentialed),
		identityCredential("fake-workloads", "standing-agent-2", both),
		binding("standing-grant", both, "base"),
	)
	for _, tc := range []struct {
		identity *identitySeed
		want     []string
	}{
		{credentialed, []string{"WorkloadCredential/fake-workloads/standing-agent", "WorkloadCredential/policies/environment-agent"}},
		{both, []string{"WorkloadCredential/fake-workloads/standing-agent-2"}},
	} {
		_, err := api["app"].DeleteIdentity(testContext(t), &policypb.DeleteIdentityRequest{Namespace: "policies", Name: tc.identity.Name, Uid: string(tc.identity.UID)})
		if status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("%s: %v, want FailedPrecondition", tc.identity.Name, err)
		}
		if got := refusalViolations(err); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s refusal names %v, want %v", tc.identity.Name, got, tc.want)
		}
	}
	for _, identity := range []*identitySeed{credentialed, both} {
		if _, err := state.policies.Get(t.Context(), identity.Name); err != nil {
			t.Fatalf("refused delete removed %s: %v", identity.Name, err)
		}
	}
}

func TestWorkloadRegistrationRequiresIdentityUID(t *testing.T) {
	identity := testIdentity("credentialed-identity")
	api, state := fixture(t, identity)
	credential := identityCredential("fake-workloads", "standing-agent", identity)
	credential.Subject.UID = ""
	if _, err := state.policies.CreateWorkloadRegistration(t.Context(), *credential); err == nil {
		t.Fatal("created a name-only workload registration")
	}
	if _, err := api["app"].DeleteIdentity(testContext(t), &policypb.DeleteIdentityRequest{
		Namespace: "policies", Name: identity.Name, Uid: string(identity.UID),
	}); err != nil {
		t.Fatalf("rejected registration still blocked Identity deletion: %v", err)
	}
}

func TestDeleteIdentityValidateOnlyChecksWithoutDeleting(t *testing.T) {
	unreferenced := testIdentity("unreferenced-identity")
	credentialed := testIdentity("credentialed-identity")
	api, state := fixture(t, unreferenced, credentialed, identityCredential("fake-workloads", "standing-agent", credentialed))
	for _, tc := range []struct {
		identity *identitySeed
		want     []string
	}{
		{unreferenced, nil},
		{credentialed, []string{"WorkloadCredential/fake-workloads/standing-agent"}},
	} {
		_, err := api["app"].DeleteIdentity(testContext(t), &policypb.DeleteIdentityRequest{
			Namespace: "policies", Name: tc.identity.Name, Uid: string(tc.identity.UID), ValidateOnly: true,
		})
		if tc.want == nil && err != nil {
			t.Errorf("%s: validate-only refused: %v", tc.identity.Name, err)
		}
		if tc.want != nil && (status.Code(err) != codes.FailedPrecondition || !reflect.DeepEqual(refusalViolations(err), tc.want)) {
			t.Errorf("%s: validate-only = %v naming %v, want FailedPrecondition naming %v", tc.identity.Name, err, refusalViolations(err), tc.want)
		}
	}
	for _, identity := range []*identitySeed{unreferenced, credentialed} {
		if _, err := state.policies.Get(t.Context(), identity.Name); err != nil {
			t.Fatalf("validate-only removed %s: %v", identity.Name, err)
		}
	}
}

func TestGrantIdentityPolicyBindingPinsCompleteSetListInRequestOrder(t *testing.T) {
	identity := testIdentity("test-grantee")
	api, state := fixture(t, identity, policySet("test-a"), policySet("test-b"))
	request := &policypb.GrantIdentityPolicyBindingRequest{IdentityUid: string(identity.UID)}
	for _, names := range [][]string{{"test-a", "test-missing"}, {"test-b", "test-b"}, {"test-a", ""}} {
		request.PolicySets = names
		if _, err := api["app"].GrantIdentityPolicyBinding(testContext(t), request); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("grant %q: %v, want InvalidArgument", names, err)
		}
	}
	if grants := identityGrants(t, state, identity); len(grants) != 0 {
		t.Fatalf("rejected requests left grants %v", grants)
	}
	request.PolicySets = []string{"test-b", "test-a"}
	response, err := api["app"].GrantIdentityPolicyBinding(testContext(t), request)
	if err != nil {
		t.Fatal(err)
	}
	refs := response.GetBinding().GetSpec().GetPolicySetRefs()
	if len(refs) != len(request.PolicySets) {
		t.Fatalf("got %v, want one pin per requested set", refs)
	}
	for i, name := range request.PolicySets {
		set, err := state.policies.Policy(t.Context(), identitystore.Set, name)
		if err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(refs[i], &resourcepb.SetReference{Uid: set.UID.String()}) {
			t.Errorf("pin %d: got %v, want UID of %s", i, refs[i], name)
		}
	}
}

func TestGrantIdentityPolicyBindingRefusesAnotherIncarnationAndUnknownSets(t *testing.T) {
	identity := testIdentity("launch-a")
	api, _ := fixture(t, identity, policySet("base"))
	for name, request := range map[string]*policypb.GrantIdentityPolicyBindingRequest{
		"stale UID":   {IdentityName: "launch-a", IdentityUid: "uid-previous", PolicySets: []string{"base"}},
		"missing":     {IdentityName: "launch-z", IdentityUid: "uid-launch-z", PolicySets: []string{"base"}},
		"unknown set": {IdentityName: "launch-a", IdentityUid: string(identity.UID), PolicySets: []string{"nope"}},
		"no sets":     {IdentityName: "launch-a", IdentityUid: string(identity.UID)},
	} {
		if _, err := api["app"].GrantIdentityPolicyBinding(testContext(t), request); err == nil {
			t.Errorf("%s: granted", name)
		}
	}
}

func TestRevokeIdentityPolicyBindingChecksIncarnations(t *testing.T) {
	identity := testIdentity("launch-a")
	api, _ := fixture(t, identity, policySet("base"))
	grant, err := api["app"].GrantIdentityPolicyBinding(testContext(t), &policypb.GrantIdentityPolicyBindingRequest{
		IdentityName: identity.Name, IdentityUid: string(identity.UID), PolicySets: []string{"base"},
	})
	if err != nil {
		t.Fatal(err)
	}
	request := &policypb.RevokeIdentityPolicyBindingRequest{
		IdentityName: identity.Name, IdentityUid: string(identity.UID), BindingName: grant.Binding.Identity.Name, BindingUid: grant.Binding.Identity.Uid,
	}
	request.IdentityUid = "previous"
	if _, err := api["app"].RevokeIdentityPolicyBinding(testContext(t), request); status.Code(err) != codes.NotFound {
		t.Fatalf("stale identity: %v", err)
	}
	request.IdentityUid = string(identity.UID)
	request.BindingUid = "previous"
	if _, err := api["app"].RevokeIdentityPolicyBinding(testContext(t), request); status.Code(err) != codes.Aborted {
		t.Fatalf("stale binding: %v", err)
	}
	request.BindingUid = grant.Binding.Identity.Uid
	request.BindingName, request.IdentityName = "", ""
	if _, err := api["app"].RevokeIdentityPolicyBinding(testContext(t), request); err != nil {
		t.Fatal(err)
	}
	if _, err := api["app"].RevokeIdentityPolicyBinding(testContext(t), request); status.Code(err) != codes.NotFound {
		t.Fatalf("already deleted: %v", err)
	}
}

type bindingFrames struct {
	grpc.ServerStream
	frames []*policypb.WatchPolicyBindingsResponse
}

func (s *bindingFrames) Send(frame *policypb.WatchPolicyBindingsResponse) error {
	s.frames = append(s.frames, frame)
	return nil
}

func TestPolicyWatchRevalidatesServiceCertificateBeforeEachFrame(t *testing.T) {
	ca := transporttesting.NewCA(t)
	files := ca.Issue(t, peertls.AppURI)
	ctx := transporttesting.PeerContext(t, t.Context(), files)
	rule, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		t.Fatal(err)
	}
	methods := auth.Methods{policypb.PolicyService_WatchPolicyBindings_FullMethodName: rule}
	ctx, err = methods.AdmitContext(ctx, policypb.PolicyService_WatchPolicyBindings_FullMethodName, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	stream := &bindingFrames{}
	frame := &policypb.WatchPolicyBindingsResponse{}
	if err := send(ctx, 5*time.Second, stream, frame); err != nil {
		t.Fatal(err)
	}
	remote, ok := peer.FromContext(ctx)
	if !ok {
		t.Fatal("peer context missing after admission")
	}
	remote.AuthInfo.(credentials.TLSInfo).State.PeerCertificates[0].NotAfter = time.Now().Add(-time.Minute)
	if err := send(ctx, 5*time.Second, stream, frame); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expired watch: %v", err)
	}
	if len(stream.frames) != 1 {
		t.Fatalf("sent %d frames", len(stream.frames))
	}
}

// Characters, not bytes; proto3 already refuses a string that is not UTF-8.
func TestIdempotencyKeyMustBeAtMostTwoHundredCharacters(t *testing.T) {
	identity := testIdentity("launch-a")
	api, _ := fixture(t, identity, policySet("base"))
	tooLong := strings.Repeat("é", 201)
	if _, err := api["app"].CreateIdentity(testContext(t), &policypb.CreateIdentityRequest{Name: "launch-b", Description: "x", IdempotencyKey: tooLong}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("create with 201 characters: %v", err)
	}
	if _, err := api["app"].GrantIdentityPolicyBinding(testContext(t), &policypb.GrantIdentityPolicyBindingRequest{
		IdentityName: "launch-a", IdentityUid: string(identity.UID), PolicySets: []string{"base"}, IdempotencyKey: tooLong,
	}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("grant with 201 characters: %v", err)
	}
	if _, err := api["app"].CreateIdentity(testContext(t), &policypb.CreateIdentityRequest{Name: "launch-b", Description: "x", IdempotencyKey: strings.Repeat("é", 200)}); err != nil {
		t.Errorf("create with 200 characters: %v", err)
	}
}

func identityGrants(t *testing.T, state *serviceState, identity *identitySeed) []string {
	t.Helper()
	items, err := state.policies.Policies(t.Context(), identitystore.Binding)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, item := range items {
		if item.IdentityUID.Valid && item.IdentityUID.UUID.String() == string(identity.UID) {
			names = append(names, item.Name)
		}
	}
	return names
}

func TestGrantIdentityPolicyBindingIdempotencyKeyAnswersRetriesWithTheFirstBinding(t *testing.T) {
	identity := testIdentity("launch-a")
	api, state := fixture(t, identity, policySet("base"), policySet("extra"))
	keyed := &policypb.GrantIdentityPolicyBindingRequest{IdentityName: "launch-a", IdentityUid: string(identity.UID), PolicySets: []string{"base"}, IdempotencyKey: "test-grant"}
	first, err := api["app"].GrantIdentityPolicyBinding(testContext(t), keyed)
	if err != nil {
		t.Fatal(err)
	}
	keyed.IdentityName = ""
	retried, err := api["app"].GrantIdentityPolicyBinding(testContext(t), keyed)
	if err != nil {
		t.Fatalf("identical retry: %v", err)
	}
	if !proto.Equal(retried.GetBinding(), first.GetBinding()) {
		t.Fatalf("retry = %v, want the first call's %v", retried.GetBinding(), first.GetBinding())
	}
	if grants := identityGrants(t, state, identity); !slices.Equal(grants, []string{first.GetBinding().GetIdentity().GetName()}) {
		t.Fatalf("Identity grants = %v, want only the first call's", grants)
	}
	conflicting := proto.CloneOf(keyed)
	conflicting.PolicySets = []string{"extra"}
	if _, err := api["app"].GrantIdentityPolicyBinding(testContext(t), conflicting); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("the key for other PolicySets: %v, want AlreadyExists", err)
	}
}

func TestGrantIdentityPolicyBindingWithoutAKeyCreatesABindingPerCall(t *testing.T) {
	identity := testIdentity("launch-a")
	api, state := fixture(t, identity, policySet("base"))
	request := &policypb.GrantIdentityPolicyBindingRequest{IdentityName: "launch-a", IdentityUid: string(identity.UID), PolicySets: []string{"base"}}
	for range 2 {
		if _, err := api["app"].GrantIdentityPolicyBinding(testContext(t), request); err != nil {
			t.Fatal(err)
		}
	}
	if grants := identityGrants(t, state, identity); len(grants) != 2 {
		t.Fatalf("Identity grants = %v, want two", grants)
	}
}

func TestWorkloadWritersUseLiveOwnerAndFenceActionRevocation(t *testing.T) {
	subject := &identitySeed{Name: "agent", Description: "test"}
	const oldUID = "00000000-0000-0000-0000-000000000011"
	const newUID = "00000000-0000-0000-0000-000000000012"
	const environmentUID = "00000000-0000-0000-0000-000000000013"
	const boxCredential = "0123456789abcdef0123456789abcdef"
	environment := &environmentRecord{namespace: "policies", name: "agent", uid: environmentUID, identity: "agent"}
	service, _, state := newTestService(t, nil, nil, subject, environment)
	subjectIdentity := registration.Identity{Name: subject.Name, UID: types.UID(subject.UID)}
	standing := &registration.Registration{Namespace: "policies", Name: "standing", Holder: testStandingHolder, Subject: subjectIdentity}
	seedRegistration(t, state.policies, standing)
	box := &registration.Registration{
		Namespace: "fake-workloads", Name: "agent-box", Holder: registration.ActionBox{Caller: subjectIdentity}, Subject: subjectIdentity,
		Binding: registration.Pod{Name: "agent-box", UID: "box-pod"}, Status: registration.Status{CredentialID: boxCredential},
	}
	seedRegistration(t, state.policies, box)
	if err := service.ConfigureWorkloadWriters(WorkloadWriterNamespaces{Environments: []string{"policies"}, Actions: []string{"fake-workloads"}, Standing: []string{"policies"}}); err != nil {
		t.Fatal(err)
	}
	rules, err := service.Methods()
	if err != nil {
		t.Fatal(err)
	}
	peers := []string{peertls.ActionsURI, peertls.EnvironmentControllerURI, peertls.EgressProxyURI, peertls.CrossplaneProviderAgentplaneURI}
	conn := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.PolicyControllerURI, rules, func(server *grpc.Server) {
		policypb.RegisterPolicyServiceServer(server, service)
	}, peers...)
	forCaller := func(id string) policypb.PolicyServiceClient {
		return policypb.NewPolicyServiceClient(grpcmethods.AsCaller(conn, id))
	}
	ctx := testContext(t)
	provisioner := forCaller(peertls.EnvironmentControllerURI)
	boxes := forCaller(peertls.ActionsURI)
	proxy := forCaller(peertls.EgressProxyURI)
	standingWriter := forCaller(peertls.CrossplaneProviderAgentplaneURI)
	identity := &identitypb.Identity{Name: subject.Name, Uid: subject.UID}
	spec := &policypb.EnsureWorkloadRegistrationRequest{Owner: &policypb.WorkloadRegistrationOwner{
		Namespace: environment.namespace, Name: environment.name, EnvironmentUid: oldUID, Subject: &identitypb.Identity{Uid: identity.Uid},
	}}
	_, err = provisioner.EnsureWorkloadRegistration(ctx, spec)
	wantCode(t, "replaced Environment cannot register", err, codes.NotFound)
	spec.Owner.EnvironmentUid = environmentUID
	environment.identityUID = oldUID
	state.environments.record(environment)
	_, err = provisioner.EnsureWorkloadRegistration(ctx, spec)
	wantCode(t, "replaced acting Identity with same name", err, codes.FailedPrecondition)
	environment.identityUID = subject.UID
	state.environments.record(environment)
	_, err = boxes.EnsureWorkloadRegistration(ctx, spec)
	wantCode(t, "Actions cannot write Environment namespace", err, codes.PermissionDenied)
	_, err = proxy.EnsureWorkloadRegistration(ctx, spec)
	wantCode(t, "proxy is not a workload writer", err, codes.PermissionDenied)
	if response, err := provisioner.EnsureWorkloadRegistration(ctx, spec); err != nil || response.GetPending() == nil {
		t.Fatalf("register existing Environment = %v, %v", response, err)
	}
	// An old pass must not unbind or revoke an in-place successor.
	inspect := &policypb.InspectWorkloadRegistrationRequest{Owner: spec.Owner}
	seen, err := provisioner.InspectWorkloadRegistration(ctx, inspect)
	if err != nil || seen.GetResourceVersion() == "" {
		t.Fatalf("inspect registration: %v %v", seen, err)
	}
	bind := proto.CloneOf(spec)
	bind.ExpectedRecordUid, bind.ExpectedResourceVersion = seen.RecordUid, seen.ResourceVersion
	bind.PodName = environment.name
	bind.Binding = &policypb.EnsureWorkloadRegistrationRequest_PodUid{PodUid: newUID}
	if _, err := provisioner.EnsureWorkloadRegistration(ctx, bind); err != nil {
		t.Fatal(err)
	}
	stale := proto.CloneOf(spec)
	stale.ExpectedRecordUid, stale.ExpectedResourceVersion = seen.RecordUid, seen.ResourceVersion
	if _, err := provisioner.EnsureWorkloadRegistration(ctx, stale); err != nil {
		t.Fatal(err)
	}
	_, err = provisioner.RevokeWorkloadRegistration(ctx, &policypb.RevokeWorkloadRegistrationRequest{Owner: spec.Owner, RecordUid: seen.RecordUid, ExpectedResourceVersion: seen.ResourceVersion})
	wantCode(t, "stale Environment revoke", err, codes.Aborted)
	if current, err := provisioner.InspectWorkloadRegistration(ctx, inspect); err != nil || current.GetRequestedPodUid() != newUID {
		t.Fatalf("lost new binding: %v %v", current, err)
	}
	// A deleting Environment's Environment Runtime runs once more to seal its Sessions, so its
	// controller still registers until teardown.
	state.environments.requestDeletion(environment)
	if response, err := provisioner.EnsureWorkloadRegistration(ctx, spec); err != nil || response.GetPending() == nil {
		t.Fatalf("register deleting Environment = %v, %v", response, err)
	}

	fresh := &policypb.WorkloadRegistrationOwner{Namespace: box.Namespace, Name: "fresh-box", Subject: &identitypb.Identity{Uid: subject.UID}}
	if _, err := boxes.EnsureWorkloadRegistration(ctx, &policypb.EnsureWorkloadRegistrationRequest{Owner: fresh}); err != nil {
		t.Fatal(err)
	}
	createdBox, err := state.policies.WorkloadRegistration(ctx, fresh.Namespace, fresh.Name)
	if err != nil || createdBox.Subject != subjectIdentity || createdBox.Holder != (registration.ActionBox{Caller: subjectIdentity}) {
		t.Fatalf("UID-only box lost authenticated subject: %+v, %v", createdBox, err)
	}
	fresh.Subject.Name = "foreign"
	_, err = boxes.EnsureWorkloadRegistration(ctx, &policypb.EnsureWorkloadRegistrationRequest{Owner: fresh})
	wantCode(t, "mismatched box subject", err, codes.FailedPrecondition)
	boxOwner := &policypb.WorkloadRegistrationOwner{Namespace: box.Namespace, Name: box.Name, Subject: identity}
	revoke := &policypb.RevokeActionBoxWorkloadRegistrationRequest{Owner: boxOwner, RecordUid: oldUID, PodUid: "box-pod", CredentialId: boxCredential}
	if _, err := boxes.RevokeActionBoxWorkloadRegistration(ctx, revoke); status.Code(err) != codes.Aborted {
		t.Fatalf("stale registration revoke = %v, want Aborted", err)
	}
	if !liveRegistration(t, state.policies, box.Namespace, box.Name) {
		t.Fatal("old revoke revoked the successor")
	}
	revoke.RecordUid = box.UID.String()
	revoke.Owner.Subject = &identitypb.Identity{Uid: subject.UID}
	wrongCaller := proto.CloneOf(revoke)
	wrongCaller.Owner.Subject.Uid = oldUID
	_, err = boxes.RevokeActionBoxWorkloadRegistration(ctx, wrongCaller)
	wantCode(t, "wrong box caller", err, codes.Aborted)
	wrongCaller.Owner.Subject = &identitypb.Identity{Uid: subject.UID, Name: "foreign"}
	_, err = boxes.RevokeActionBoxWorkloadRegistration(ctx, wrongCaller)
	wantCode(t, "wrong box caller name", err, codes.Aborted)
	wrongPod := proto.CloneOf(revoke)
	wrongPod.PodUid = "different-pod"
	if _, err := boxes.RevokeActionBoxWorkloadRegistration(ctx, wrongPod); status.Code(err) != codes.Aborted {
		t.Fatalf("wrong Pod revoke = %v, want Aborted", err)
	}
	wrongCredential := proto.CloneOf(revoke)
	wrongCredential.CredentialId = "different-credential"
	if _, err := boxes.RevokeActionBoxWorkloadRegistration(ctx, wrongCredential); status.Code(err) != codes.Aborted {
		t.Fatalf("wrong credential revoke = %v, want Aborted", err)
	}
	if !liveRegistration(t, state.policies, box.Namespace, box.Name) {
		t.Fatal("mismatched revoke revoked the box")
	}
	if _, err := boxes.RevokeActionBoxWorkloadRegistration(ctx, revoke); err != nil {
		t.Fatal(err)
	}
	if liveRegistration(t, state.policies, box.Namespace, box.Name) {
		t.Fatal("current revoke did not revoke the box")
	}

	standingRequest := &policypb.EnsureStandingWorkloadRegistrationRequest{
		Owner:        &policypb.StandingWorkloadRegistration{Namespace: standing.Namespace, Name: standing.Name, DeclarationUid: environmentUID},
		IdentityName: subject.Name,
	}
	_, err = provisioner.EnsureStandingWorkloadRegistration(ctx, standingRequest)
	wantCode(t, "Environment writer cannot claim a standing record", err, codes.PermissionDenied)
	_, err = standingWriter.EnsureStandingWorkloadRegistration(ctx, standingRequest)
	wantCode(t, "standing writer must provide the Identity UID", err, codes.InvalidArgument)
	standingRequest.IdentityUid = subject.UID
	_, err = standingWriter.EnsureStandingWorkloadRegistration(ctx, standingRequest)
	wantCode(t, "cannot implicitly adopt an undeclared registration", err, codes.AlreadyExists)
	standingRequest.Owner.Name = "new-standing"
	standingRequest.IdentityUid = oldUID
	_, err = standingWriter.EnsureStandingWorkloadRegistration(ctx, standingRequest)
	wantCode(t, "standing writer cannot pin a replaced Identity", err, codes.FailedPrecondition)
	standingRequest.IdentityUid = subject.UID
	standingRequest.IdentityName = "foreign"
	_, err = standingWriter.EnsureStandingWorkloadRegistration(ctx, standingRequest)
	wantCode(t, "mismatched standing Identity name", err, codes.FailedPrecondition)
	operatorRequest := testOperatorIdentityRequest()
	operator, err := state.policies.Create(ctx, operatorRequest.GetName(), operatorRequest.GetDescription(), operatorRequest.GetOidcLogin(), nil)
	if err != nil {
		t.Fatal(err)
	}
	standingRequest.IdentityName = ""
	standingRequest.IdentityUid = operator.UID.String()
	_, err = standingWriter.EnsureStandingWorkloadRegistration(ctx, standingRequest)
	wantCode(t, "Identity with an OIDC login cannot hold a standing credential", err, codes.FailedPrecondition)
	standingRequest.IdentityUid = subject.UID
	if _, err := standingWriter.EnsureStandingWorkloadRegistration(ctx, standingRequest); err != nil {
		t.Fatal(err)
	}
	newStanding, err := state.policies.WorkloadRegistration(ctx, standing.Namespace, "new-standing")
	if err != nil {
		t.Fatal(err)
	}
	if newStanding.Subject != subjectIdentity || newStanding.Binding != nil || newStanding.Holder != (registration.Standing{DeclarationUID: environmentUID}) {
		t.Fatalf("standing registration missing pin or provenance: %+v", newStanding)
	}
	standingRequest.IdentityName = subject.Name
	standingRequest.RecordUid = newStanding.UID.String()
	if _, err := standingWriter.EnsureStandingWorkloadRegistration(ctx, standingRequest); err != nil {
		t.Fatalf("named retry of UID-only standing registration: %v", err)
	}
	standingRequest.RecordUid = newUID
	_, err = standingWriter.EnsureStandingWorkloadRegistration(ctx, standingRequest)
	wantCode(t, "stale registration UID", err, codes.Aborted)
	standingRequest.RecordUid = ""
	standingRequest.IdentityUid = subject.UID
	view, err := standingWriter.GetStandingWorkloadRegistration(ctx, &policypb.GetStandingWorkloadRegistrationRequest{Owner: standingRequest.Owner})
	if err != nil || view.GetIdentityUid() != subject.UID || view.GetRegistration().GetUid() != newStanding.UID.String() {
		t.Fatalf("pinned registration view: %v, %v", view, err)
	}
	pinned, err := state.policies.WorkloadRegistration(ctx, standing.Namespace, "new-standing")
	if err != nil || pinned.Generation != 1 || pinned.Subject != subjectIdentity {
		t.Fatalf("registration lost its Identity UID pin: %+v, %v", pinned, err)
	}
	_, err = standingWriter.RevokeStandingWorkloadRegistration(ctx, &policypb.RevokeStandingWorkloadRegistrationRequest{
		Owner: standingRequest.Owner, RecordUid: newStanding.UID.String(),
	})
	if err != nil {
		t.Fatal(err)
	}
	standingRequest.RecordUid = newStanding.UID.String()
	_, err = standingWriter.EnsureStandingWorkloadRegistration(ctx, standingRequest)
	wantCode(t, "stale update cannot recreate a revoked registration", err, codes.Aborted)
}

func TestWorkloadReaderNamespacesFenceRegistrationLookup(t *testing.T) {
	namespaces := []string{"policies", "standing-workloads", "runner-workloads"}
	subject := &identitySeed{Identity: auth.Identity{Name: "agent"}}
	_, _, state := newTestService(t, nil, nil, subject)
	makeRecord := func(namespace, name, identityName string) *registration.Registration {
		return &registration.Registration{
			Namespace: namespace, Name: name, Holder: testStandingHolder,
			Subject: registration.Identity{Name: identityName, UID: types.UID(subject.UID)},
			Status:  registration.Status{CredentialID: "0123456789abcdef0123456789abcdef"},
		}
	}
	var records []*registration.Registration
	for _, namespace := range namespaces {
		record := makeRecord(namespace, "standing", subject.Name)
		records = append(records, record)
		seedRegistration(t, state.policies, record)
	}

	for _, mode := range []string{"explicit-scopes"} {
		t.Run(mode, func(t *testing.T) {
			server, err := New("policies", namespaces, nil, nil, nil, state.policies)
			if err != nil {
				t.Fatal(err)
			}
			scopes := map[string][]string{
				peertls.LLMIngressURI:     {"policies"},
				peertls.ActionsURI:        {"standing-workloads"},
				peertls.GitHubObserverURI: {"policies"},
			}
			scopes[peertls.EgressProxyURI] = namespaces
			if err := server.ConfigureWorkloadResolution(scopes); err != nil {
				t.Fatal(err)
			}
			methods, err := server.Methods()
			if err != nil {
				t.Fatal(err)
			}
			uri := registrationURI(t, *records[0])
			conn := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.PolicyControllerURI, methods, func(s *grpc.Server) {
				policypb.RegisterPolicyServiceServer(s, server)
			}, peertls.EgressProxyURI, peertls.LLMIngressURI, peertls.ActionsURI, peertls.GitHubObserverURI, peertls.AppURI, uri)
			resolve := func(caller, uri string, code codes.Code) {
				t.Helper()
				peer := policypb.NewPolicyServiceClient(grpcmethods.AsCaller(conn, caller))
				proof, err := peer.ResolveWorkloadCredential(testContext(t), &policypb.ResolveWorkloadCredentialRequest{Uri: uri})
				wantCode(t, caller+" resolves "+uri, err, code)
				if code == codes.OK && proof.GetIdentityUid() != subject.UID {
					t.Fatalf("resolved wrong Identity: %v", proof)
				}
			}
			resolve(peertls.LLMIngressURI, uri, codes.OK)
			resolve(peertls.LLMIngressURI, registrationURI(t, *records[1]), codes.PermissionDenied)
			resolve(peertls.GitHubObserverURI, uri, codes.OK)
			resolve(peertls.GitHubObserverURI, registrationURI(t, *records[1]), codes.PermissionDenied)
			resolve(peertls.GitHubObserverURI, registrationURI(t, *records[2]), codes.PermissionDenied)
			resolve(peertls.ActionsURI, uri, codes.PermissionDenied)
			resolve(peertls.ActionsURI, registrationURI(t, *records[1]), codes.OK)
			resolve(peertls.AppURI, uri, codes.PermissionDenied)
			resolve(uri, uri, codes.Unauthenticated)
			resolve(peertls.LLMIngressURI, registrationURI(t, *makeRecord("unknown", "standing", subject.Name)), codes.NotFound)
			for _, record := range records {
				resolve(peertls.EgressProxyURI, registrationURI(t, *record), codes.OK)
			}
		})
	}
}

func TestWorkloadReadsPolicyRecordsAsItsIdentity(t *testing.T) {
	subject := &identitySeed{Identity: auth.Identity{Name: "test-reading-agent"}}
	_, _, state := newTestService(t, nil, nil, subject)
	record := &registration.Registration{
		Namespace: "test-workloads", Name: "test-reader", Holder: testStandingHolder,
		Subject: registration.Identity{Name: subject.Name, UID: types.UID(subject.UID)},
		Status:  registration.Status{CredentialID: "0123456789abcdef0123456789abcdef"},
	}
	seedRegistration(t, state.policies, record)
	uri := registrationURI(t, *record)
	serve := func(t *testing.T, resolution bool) policypb.PolicyServiceClient {
		t.Helper()
		server, err := New("test-policies", []string{"test-workloads"}, nil, testDirectMethods([]string{peertls.AppURI}, []string{peertls.AppURI}, peertls.AppURI), nil, state.policies)
		if err != nil {
			t.Fatal(err)
		}
		if resolution {
			if err := server.ConfigureWorkloadResolution(map[string][]string{peertls.EgressProxyURI: {"test-workloads"}}); err != nil {
				t.Fatal(err)
			}
		}
		methods, err := server.Methods()
		if err != nil {
			t.Fatal(err)
		}
		conn := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.PolicyControllerURI, methods, func(s *grpc.Server) {
			policypb.RegisterPolicyServiceServer(s, server)
		}, uri)
		return policypb.NewPolicyServiceClient(grpcmethods.AsCaller(conn, uri))
	}

	workload := serve(t, true)
	got, err := workload.GetIdentity(testContext(t), &policypb.GetIdentityRequest{Uid: subject.UID})
	wantCode(t, "GetIdentity", err, codes.OK)
	if got.GetIdentity().GetIdentity().GetName() != subject.Name {
		t.Fatalf("GetIdentity answered %v", got)
	}
	_, err = workload.ListPolicySetNames(testContext(t), &policypb.ListPolicySetNamesRequest{})
	wantCode(t, "ListPolicySetNames", err, codes.OK)
	_, err = workload.GetEgressCredential(testContext(t), &policypb.GetEgressCredentialRequest{Name: "test-absent-credential"})
	wantCode(t, "GetEgressCredential", err, codes.NotFound)
	// Workload callers write nothing and resolve no other workload.
	_, err = workload.CreateIdentity(testContext(t), &policypb.CreateIdentityRequest{Name: "test-created-identity"})
	wantCode(t, "CreateIdentity", err, codes.Unauthenticated)
	_, err = workload.ResolveWorkloadCredential(testContext(t), &policypb.ResolveWorkloadCredentialRequest{Uri: uri})
	wantCode(t, "ResolveWorkloadCredential", err, codes.Unauthenticated)

	_, err = serve(t, false).GetIdentity(testContext(t), &policypb.GetIdentityRequest{Uid: subject.UID})
	wantCode(t, "GetIdentity without workload resolution", err, codes.Unauthenticated)
}

func TestIssuerMintsAndCollectsRegistrations(t *testing.T) {
	const namespace = "fake-workloads"
	subject := &identitySeed{Name: "agent"}
	server, _, _ := newTestService(t, nil, nil, subject)
	kube := fake.NewClientBuilder().Build()
	if err := server.ConfigureWorkloadWriters(WorkloadWriterNamespaces{Actions: []string{namespace}}); err != nil {
		t.Fatal(err)
	}
	rules, err := server.Methods()
	if err != nil {
		t.Fatal(err)
	}
	conn := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.PolicyControllerURI, rules, func(grpcServer *grpc.Server) {
		policypb.RegisterPolicyServiceServer(grpcServer, server)
	}, peertls.ActionsURI, peertls.EgressProxyURI)
	actions := policypb.NewPolicyServiceClient(grpcmethods.AsCaller(conn, peertls.ActionsURI))
	proxy := policypb.NewPolicyServiceClient(grpcmethods.AsCaller(conn, peertls.EgressProxyURI))
	ctx := testContext(t)
	key := types.NamespacedName{Namespace: namespace, Name: "new-from-database"}
	records := IssuerRecords(server.policies)
	subjectIdentity := registration.Identity{Name: subject.Name, UID: types.UID(subject.UID)}
	record := registration.Registration{
		Namespace: key.Namespace, Name: key.Name, Holder: registration.ActionBox{Caller: subjectIdentity}, Subject: subjectIdentity,
	}
	if err := records.Create(ctx, record); err != nil {
		t.Fatal(err)
	}
	for range 2 { // The first pass commits the ID before the second pass requests its Certificate.
		if err := workloadprovisioner.ReconcileOnce(ctx, records, []string{namespace}, kube, kube, "test-issuer"); err != nil {
			t.Fatal(err)
		}
	}
	issued, err := records.Get(ctx, key.Namespace, key.Name)
	if err != nil || issued.Status.CredentialID == "" || issued.Status.SecretName == "" {
		t.Fatalf("database registration has no credential: %v, %v", issued, err)
	}
	inspect := &policypb.InspectWorkloadRegistrationRequest{
		Owner: &policypb.WorkloadRegistrationOwner{Namespace: namespace, Name: key.Name, Subject: &identitypb.Identity{
			Name: subject.Name, Uid: subject.UID,
		}},
		ExpectedRecordUid: issued.UID.String(),
	}
	view, err := actions.InspectWorkloadRegistration(ctx, inspect)
	if err != nil || view.GetRecordUid() != issued.UID.String() || view.GetCredentialId() != issued.Status.CredentialID {
		t.Fatalf("owner did not see issued database registration: %v, %v", view, err)
	}
	_, err = proxy.InspectWorkloadRegistration(ctx, inspect)
	wantCode(t, "receiver cannot inspect lifecycle state", err, codes.PermissionDenied)
	inspect.Owner.Subject.Name = "foreign"
	_, err = actions.InspectWorkloadRegistration(ctx, inspect)
	wantCode(t, "wrong box caller name", err, codes.NotFound)
	inspect.Owner.Subject.Name = ""
	if got, err := actions.InspectWorkloadRegistration(ctx, inspect); err != nil || !proto.Equal(view, got) {
		t.Fatalf("UID-only inspection: %v, %v", got, err)
	}
	inspect.Owner.Subject.Uid = "00000000-0000-0000-0000-000000000025"
	_, err = actions.InspectWorkloadRegistration(ctx, inspect)
	wantCode(t, "different delegated Identity cannot inspect registration", err, codes.NotFound)
	inspect.Owner.Subject.Uid = subject.UID
	certKey := types.NamespacedName{Namespace: namespace, Name: issued.Status.SecretName}
	certificate := issuer.NewCertificate()
	if err := kube.Get(ctx, certKey, certificate); err != nil {
		t.Fatal(err)
	}
	if len(certificate.GetOwnerReferences()) != 0 || certificate.GetAnnotations()[issuer.RegistrationOwnerAnnotation] != issued.UID.String() {
		t.Fatal("Certificate has an owner reference or lost registration provenance")
	}
	revoke := &policypb.RevokeActionBoxWorkloadRegistrationRequest{
		Owner: inspect.Owner, RecordUid: issued.UID.String(), PodUid: "box-pod",
		CredentialId: issued.Status.CredentialID,
	}
	wrongCredential := proto.CloneOf(revoke)
	wrongCredential.CredentialId = "stale-box-credential"
	_, err = actions.RevokeActionBoxWorkloadRegistration(ctx, wrongCredential)
	wantCode(t, "stale database box credential is fenced", err, codes.Aborted)
	if kept, err := records.Get(ctx, key.Namespace, key.Name); err != nil || kept.UID != issued.UID {
		t.Fatalf("mismatched database revoke changed the registration: %v, %v", kept, err)
	}
	if _, err := proxy.RevokeActionBoxWorkloadRegistration(ctx, revoke); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("non-writer revoked an Action box: %v", err)
	}
	if _, err := actions.RevokeActionBoxWorkloadRegistration(ctx, revoke); err != nil {
		t.Fatal(err)
	}
	_, err = actions.InspectWorkloadRegistration(ctx, inspect)
	wantCode(t, "revoked database registration cannot be inspected", err, codes.NotFound)
	if err := workloadprovisioner.ReconcileOnce(ctx, records, []string{namespace}, kube, kube, "test-issuer"); err != nil {
		t.Fatal(err)
	}
	if err := kube.Get(ctx, certKey, issuer.NewCertificate()); !apierrors.IsNotFound(err) {
		t.Fatalf("revoked registration's Certificate remains: %v", err)
	}
}

func TestWatchEnvironmentCredentialReadiness(t *testing.T) {
	subject := &identitySeed{Name: "agent", Description: "test"}
	const uid = "00000000-0000-0000-0000-000000000013"
	service, _, state := newTestService(t, nil, nil, subject)
	if err := service.ConfigureWorkloadWriters(WorkloadWriterNamespaces{Environments: []string{"policies"}}); err != nil {
		t.Fatal(err)
	}
	rules, err := service.Methods()
	if err != nil {
		t.Fatal(err)
	}
	conn := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.PolicyControllerURI, rules, func(server *grpc.Server) {
		policypb.RegisterPolicyServiceServer(server, service)
	}, peertls.EnvironmentControllerURI)
	client := policypb.NewPolicyServiceClient(grpcmethods.AsCaller(conn, peertls.EnvironmentControllerURI))
	ctx := testContext(t)
	record, err := state.policies.CreateWorkloadRegistration(ctx, registration.Registration{
		Namespace: "policies", Name: "worker", Holder: registration.Environment{Name: "worker", UID: uid},
		Subject: registration.Identity{Name: subject.Name, UID: types.UID(subject.UID)},
	})
	if err != nil {
		t.Fatal(err)
	}
	watch := func(ownerUID string) grpc.ServerStreamingClient[policypb.WatchEnvironmentWorkloadIdentityResponse] {
		t.Helper()
		stream, err := client.WatchEnvironmentWorkloadIdentity(ctx, &policypb.WatchEnvironmentWorkloadIdentityRequest{
			Owner: &policypb.WorkloadRegistrationOwner{Namespace: record.Namespace, Name: record.Name, EnvironmentUid: ownerUID},
		})
		if err != nil {
			t.Fatal(err)
		}
		return stream
	}
	check := func(stream grpc.ServerStreamingClient[policypb.WatchEnvironmentWorkloadIdentityResponse], wantSubject string, ready bool) {
		t.Helper()
		frame, err := stream.Recv()
		if err != nil || frame.GetSubject().GetUid() != wantSubject || frame.GetCredentialReady() != ready {
			t.Fatalf("watch = %v, %v, want subject %q and ready %t", frame, err, wantSubject, ready)
		}
	}
	stream := watch(uid)
	check(stream, subject.UID, false)
	if err := state.policies.ReportWorkloadRegistration(ctx, record, registration.Status{
		ObservedGeneration: record.Generation, CredentialID: "0123456789abcdef0123456789abcdef", SecretName: "svid-worker",
		Ready: &registration.Condition{True: true, Reason: "Issued"},
	}); err != nil {
		t.Fatal(err)
	}
	check(stream, subject.UID, true)
	check(watch(uid), subject.UID, true)
	check(watch("00000000-0000-0000-0000-000000000014"), "", false)
	// Rebinding leaves the previous generation's status in place.
	bound, err := state.policies.WorkloadRegistration(ctx, record.Namespace, record.Name)
	if err != nil {
		t.Fatal(err)
	}
	bound.Binding = registration.Pod{Name: record.Name, UID: "00000000-0000-0000-0000-000000000015"}
	if err := state.policies.UpdateWorkloadRegistration(ctx, bound); err != nil {
		t.Fatal(err)
	}
	check(stream, subject.UID, false)
}

func fixtureSets(t *testing.T, store *identitystore.Store, names ...string) []*resourcepb.SetReference {
	t.Helper()
	refs := make([]*resourcepb.SetReference, len(names))
	for i, name := range names {
		set, err := store.Policy(t.Context(), identitystore.Set, name)
		if errors.Is(err, identitystore.ErrPolicyNotFound) {
			set = *policySet(name)
			seedPolicy(t, store, &set)
		} else if err != nil {
			t.Fatal(err)
		}
		refs[i] = &resourcepb.SetReference{Uid: set.UID.String()}
	}
	return refs
}
