package rpc

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/issuer"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/workloadprovisioner"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type serviceTestClient struct {
	client.WithWatch
	policies *identitystore.Store
}

func (c *serviceTestClient) bindingNames(t *testing.T) []string {
	t.Helper()
	rows, err := c.policies.Policies(t.Context(), identitystore.Binding)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, row.Name)
	}
	return names
}

type policyClients map[string]policypb.PolicyServiceClient

type identitySeed struct {
	auth.Identity
	Description string
}

func fixture(t *testing.T, objects ...any) (policyClients, *serviceTestClient) {
	return fixtureWithWriters(t, []string{peertls.AppURI}, objects...)
}

// newTestService is the PolicyService over a fake cluster holding objects, with its per-method admission rules.
func newTestService(t *testing.T, readers, writers []string, objects ...any) (*Service, auth.Methods, *serviceTestClient) {
	t.Helper()
	return newTestServiceWithRoles(t, readers, writers, nil, objects...)
}

func newTestServiceWithRoles(t *testing.T, readers, writers []string, claimOwners map[string]ClaimOwnerKind, objects ...any) (*Service, auth.Methods, *serviceTestClient) {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, policyapi.AddToScheme, sandboxapi.AddToScheme, workloadapi.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	store, err := identitystore.Open(t.Context(), integrationDatabase.Clone(t), 8)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Listen(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Create Identities first so standing bindings can pin the UID.
	seeded := map[string]types.UID{}
	for _, value := range objects {
		if identity, ok := value.(*identitySeed); ok {
			row, err := store.Create(t.Context(), identity.Name, identity.Description, nil)
			if err != nil {
				t.Fatal(err)
			}
			identity.UID = row.UID.String()
			seeded[identity.Name] = types.UID(identity.UID)
		}
	}
	var liveObjects []client.Object
	for _, value := range objects {
		switch object := value.(type) {
		case *identitySeed:
			// Identities are seeded in PostgreSQL, not represented as Kubernetes objects.
		case client.Object:
			switch object := object.(type) {
			case *policyapi.PolicySet, *policyapi.PolicyBinding:
				if object.GetNamespace() == "policies" {
					seedPolicy(t, store, object)
				}
			case *workloadapi.WorkloadCredential:
				if ref := object.Spec.Subject.Identity; ref != nil && ref.UID == types.UID("uid-"+ref.Name) && seeded[ref.Name] != "" {
					ref.UID = seeded[ref.Name]
				}
				liveObjects = append(liveObjects, object)
			default:
				liveObjects = append(liveObjects, object)
			}
		default:
			t.Fatalf("unsupported fixture seed %T", value)
		}
	}
	kube := &serviceTestClient{WithWatch: fake.NewClientBuilder().WithScheme(scheme).WithObjects(liveObjects...).Build(), policies: store}
	service, err := New("policies", []string{"policies", "fake-workloads"}, kube, KubernetesEnvironments(kube), readers, writers, nil, claimOwners, store)
	if err != nil {
		t.Fatal(err)
	}
	startInformers(t, service)
	methods, err := service.Methods()
	if err != nil {
		t.Fatal(err)
	}
	return service, methods, kube
}

func fixtureWithWriters(t *testing.T, writers []string, objects ...any) (policyClients, *serviceTestClient) {
	t.Helper()
	clients, _, kube := serveFixture(t, writers, objects...)
	return clients, kube
}

// serveFixture is fixtureWithWriters that also returns the Service, for what no RPC reaches (the sweeper).
func serveFixture(t *testing.T, writers []string, objects ...any) (policyClients, *Service, *serviceTestClient) {
	t.Helper()
	service, methods, kube := newTestService(t, []string{peertls.AppURI}, writers, objects...)
	connection := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.PolicyControllerURI, methods, func(server *grpc.Server) {
		policypb.RegisterPolicyServiceServer(server, service)
	}, peertls.AppURI, peertls.NotificationsURI)
	clients := policyClients{}
	for name, uri := range map[string]string{"app": peertls.AppURI, "unlisted": peertls.NotificationsURI} {
		clients[name] = policypb.NewPolicyServiceClient(grpcmethods.AsCaller(connection, uri))
	}
	return clients, service, kube
}

func TestPolicyServicePeerTLSUsesSeparateReadAndWriteAllowlists(t *testing.T) {
	service, methods, _ := newTestService(t, []string{peertls.ActionsURI}, []string{peertls.EgressProxyURI}, policySet("base"))

	for _, method := range grpcmethods.Of(policypb.PolicyService_ServiceDesc) {
		ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs("authorization", "Bearer test-token"))
		if _, err := methods.AdmitContext(ctx, method.Name, time.Second); status.Code(err) != codes.Unauthenticated {
			t.Errorf("bearer admission for %s: %v", method.Name, err)
		}
	}

	ca := transporttesting.NewCA(t)
	serverSVID := ca.Issue(t, peertls.PolicyControllerURI)
	serverCredentials, err := (peertls.ServerTLSListener{
		Listen: ":0", CertFile: serverSVID.CertFile, KeyFile: serverSVID.KeyFile, ClientCAFile: ca.RootFile,
	}).Credentials(peertls.PolicyControllerURI)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(append(methods.ServerOptions(time.Second), grpc.Creds(serverCredentials))...)
	policypb.RegisterPolicyServiceServer(server, service)
	address := grpcserver.Serve(t, server)

	dial := func(t *testing.T, tlsConfig *tls.Config) policypb.PolicyServiceClient {
		t.Helper()
		connection, err := grpc.NewClient(address, grpc.WithNoProxy(), grpc.WithTransportCredentials(credentials.NewTLS(tlsConfig)))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = connection.Close() })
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
	readerClient := dial(t, clientTLS(peertls.ActionsURI))
	names, err := readerClient.ListPolicySetNames(context.Background(), &policypb.ListPolicySetNamesRequest{})
	if err != nil || !slices.Equal(names.GetNames(), []string{"base"}) {
		t.Fatalf("allowlisted service reader: names=%v, error=%v", names.GetNames(), err)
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

	wrongClient := dial(t, clientTLS(peertls.NotificationsURI))
	if _, err := wrongClient.ListPolicySetNames(context.Background(), &policypb.ListPolicySetNamesRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("unlisted service caller read PolicySets: %v", err)
	}
	if _, err := readerClient.ListPolicySetNames(tokenContext(t, "app"), &policypb.ListPolicySetNamesRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("service certificate was combined with a bearer: %v", err)
	}

	bearerTLS, err := (peertls.ClientTLS{CAFile: ca.RootFile, ServerURI: peertls.PolicyControllerURI}).TLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	bearerClient := dial(t, bearerTLS)
	if _, err := bearerClient.ListPolicySetNames(tokenContext(t, "app"), &policypb.ListPolicySetNamesRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("bearer read over TLS: %v", err)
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
}

func TestNewPolicyMethodsHaveNarrowServiceAdmission(t *testing.T) {
	// All identities in this test are allowed the existing reads and writes. That must not
	// widen the new method scopes.
	ids := []string{
		peertls.AppURI, peertls.CrossplaneProviderAgentplaneURI, peertls.ActionsURI,
		peertls.EgressProxyURI, peertls.SandboxControllerURI, peertls.SessionsURI,
	}
	service, _, _ := newTestService(t, ids, ids)
	service.policyManagerServices = []string{peertls.CrossplaneProviderAgentplaneURI, peertls.AppURI}
	if err := service.ConfigureWorkloadWriters(WorkloadWriterNamespaces{Sandboxes: []string{"policies"}, Actions: []string{"fake-workloads"}}); err != nil {
		t.Fatal(err)
	}
	methods, err := service.Methods()
	if err != nil {
		t.Fatal(err)
	}
	ca := transporttesting.NewCA(t)
	for _, id := range ids {
		files := ca.Issue(t, id)
		pair, err := tls.LoadX509KeyPair(files.CertFile, files.KeyFile)
		if err != nil {
			t.Fatal(err)
		}
		leaf, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		ctx := peer.NewContext(t.Context(), &peer.Peer{AuthInfo: credentials.TLSInfo{
			State: tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf}},
		}})
		for _, name := range []string{policypb.PolicyService_EnsureWorkloadRegistration_FullMethodName} {
			_, err := methods.AdmitContext(ctx, name, time.Second)
			if (err == nil) != (id == peertls.SandboxControllerURI || id == peertls.ActionsURI) {
				t.Errorf("%s admission of %s: %v", name, id, err)
			}
		}
		for _, method := range []struct {
			name    string
			allowed []string
		}{
			{policypb.PolicyService_RevokeWorkloadRegistration_FullMethodName, []string{peertls.SandboxControllerURI, peertls.ActionsURI}},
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
		if _, err := methods.AdmitContext(ctx, policypb.PolicyService_PutSandboxLauncherGrant_FullMethodName, time.Second); (err == nil) != (id == peertls.ActionsURI) {
			t.Errorf("launcher grant admission of %s: %v", id, err)
		}
		if _, err := methods.AdmitContext(ctx, policypb.PolicyService_WatchEgressCredentials_FullMethodName, time.Second); (err == nil) != (id == peertls.EgressProxyURI) {
			t.Errorf("credential definition watch admission of %s: %v", id, err)
		}
		if _, err := methods.AdmitContext(ctx, policypb.PolicyService_GetEgressCredential_FullMethodName, time.Second); (err == nil) != (id == peertls.CrossplaneProviderAgentplaneURI || id == peertls.AppURI) {
			t.Errorf("credential definition get admission of %s: %v", id, err)
		}
		canReport := id == peertls.SandboxControllerURI || id == peertls.SessionsURI
		if _, err := methods.AdmitContext(ctx, policypb.PolicyService_ReportPolicyBindingCondition_FullMethodName, time.Second); (err == nil) != canReport {
			t.Errorf("condition report admission of %s: %v", id, err)
		}
	}
}

func tokenContext(t *testing.T, token string) context.Context {
	t.Helper()
	return metadata.NewOutgoingContext(testContext(t), metadata.Pairs("authorization", "Bearer "+token))
}

func binding(name, subject string, sets ...string) *policyapi.PolicyBinding {
	return &policyapi.PolicyBinding{ObjectMeta: metav1.ObjectMeta{Namespace: "policies", Name: name, UID: types.UID("uid-" + name), ResourceVersion: "1", Generation: 1}, Spec: policyapi.PolicyBindingSpec{Subject: policyapi.Subject{Namespace: "tools", Name: subject}, PolicySets: sets}}
}

func testSandbox(name, uid string) *sandboxapi.Sandbox {
	return &sandboxapi.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Namespace: "policies", Name: name, UID: types.UID(uid)},
		Spec:       sandboxapi.SandboxSpec{Identity: &sandboxapi.IdentityRef{Name: "agent-" + name}},
	}
}

func policySet(name string) *policyapi.PolicySet {
	return &policyapi.PolicySet{ObjectMeta: metav1.ObjectMeta{Namespace: "policies", Name: name, UID: types.UID("uid-" + name), Generation: 1}, Spec: policyapi.PolicySetSpec{Rules: []policyapi.Rule{{Type: "action_auto_approve", Policy: &policyapi.ActionPolicy{Type: "exact_actions", Actions: map[string]policyapi.ActionNames{"group": {"inspect", "write"}}}}}}}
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
				testSandbox("worker", "sandbox-uid"), testIdentity("agent-worker"), policySet("base"),
			)
			grant := &policypb.GrantSandboxPolicyBindingRequest{SandboxNamespace: "policies", SandboxName: "worker", SandboxUid: "sandbox-uid", PolicySets: []string{"base"}}
			if _, err := api[tc.caller].GrantSandboxPolicyBinding(testContext(t), grant); status.Code(err) != codes.PermissionDenied {
				t.Fatalf("grant: %v", err)
			}
			revoke := &policypb.RevokeSandboxPolicyBindingRequest{SandboxNamespace: "policies", SandboxName: "worker", SandboxUid: "sandbox-uid", BindingName: "grant", BindingUid: "binding-uid"}
			if _, err := api[tc.caller].RevokeSandboxPolicyBinding(testContext(t), revoke); status.Code(err) != codes.PermissionDenied {
				t.Fatalf("revoke: %v", err)
			}
		})
	}
}

func TestGrantCreatesBindingForExactSandboxIncarnation(t *testing.T) {
	api, kube := fixture(
		t,
		testSandbox("worker", "sandbox-uid"), testIdentity("agent-worker"), policySet("base"),
	)
	expiresAt := timestamppb.New(time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC))
	created, err := api["app"].GrantSandboxPolicyBinding(testContext(t), &policypb.GrantSandboxPolicyBindingRequest{
		SandboxNamespace: "policies", SandboxName: "worker", SandboxUid: "sandbox-uid", PolicySets: []string{"base"}, ExpiresAt: expiresAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	binding := created.GetBinding()
	if binding.GetIdentity().GetNamespace() != "policies" || !strings.HasPrefix(binding.GetIdentity().GetName(), "worker-") || binding.GetIdentity().GetUid() == "" {
		t.Fatalf("created identity = %v", binding.GetIdentity())
	}
	if binding.GetSpec().GetSubject().GetIdentity().GetName() != "agent-worker" || binding.GetSpec().GetSubject().GetNamespace() != "" ||
		len(binding.GetSpec().GetPolicySets()) != 1 || binding.GetSpec().GetPolicySets()[0] != "base" ||
		binding.GetSpec().GetExpiresAt() == nil || !binding.GetSpec().GetExpiresAt().AsTime().Equal(expiresAt.AsTime()) {
		t.Fatalf("created binding spec = %v", binding.GetSpec())
	}
	owners := binding.GetOwnerReferences()
	if len(owners) != 1 || owners[0].GetApiVersion() != sandboxapi.GroupVersion.String() || owners[0].GetKind() != sandboxapi.SandboxKind ||
		owners[0].GetName() != "worker" || owners[0].GetUid() != "sandbox-uid" || owners[0].GetController() {
		t.Fatalf("created binding owners = %v", owners)
	}
	row, err := kube.policies.Policy(t.Context(), identitystore.Binding, binding.GetIdentity().GetName())
	if err != nil || row.UID.String() != binding.GetIdentity().GetUid() {
		t.Fatalf("stored grant: %+v, %v", row, err)
	}
}

func TestGrantRejectsStaleSandboxAndInvalidPolicySets(t *testing.T) {
	api, kube := fixture(
		t,
		testSandbox("worker", "sandbox-current"), testIdentity("agent-worker"), policySet("base"),
	)
	call := func(uid string, sets ...string) error {
		_, err := api["app"].GrantSandboxPolicyBinding(testContext(t), &policypb.GrantSandboxPolicyBindingRequest{
			SandboxNamespace: "policies", SandboxName: "worker", SandboxUid: uid, PolicySets: sets,
		})
		return err
	}
	if err := call("sandbox-replaced", "base"); status.Code(err) != codes.NotFound {
		t.Fatalf("stale Sandbox UID grant: %v", err)
	}
	if _, err := api["app"].GrantSandboxPolicyBinding(testContext(t), &policypb.GrantSandboxPolicyBindingRequest{
		SandboxNamespace: "policies", SandboxName: "Upper", SandboxUid: "sandbox-current", PolicySets: []string{"base"},
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("grant with invalid Sandbox name: %v", err)
	}
	for _, sets := range [][]string{nil, {"missing"}, {"base", "base"}, {""}} {
		if err := call("sandbox-current", sets...); status.Code(err) != codes.InvalidArgument {
			t.Errorf("grant with PolicySets %q: %v", sets, err)
		}
	}
	if names := kube.bindingNames(t); len(names) != 0 {
		t.Fatalf("invalid grants created bindings: %v", names)
	}
}

func operatorBinding(sandboxUID string) *policyapi.PolicyBinding {
	operator := binding("operator-grant", "worker", "base")
	operator.Spec.Subject = policyapi.Subject{Identity: &policyapi.IdentityRef{Name: "agent-worker"}}
	controller, blockOwnerDeletion := false, false
	operator.OwnerReferences = []metav1.OwnerReference{{
		APIVersion: sandboxapi.GroupVersion.String(), Kind: sandboxapi.SandboxKind, Name: "worker", UID: types.UID(sandboxUID),
		Controller: &controller, BlockOwnerDeletion: &blockOwnerDeletion,
	}}
	return operator
}

func TestRevokeRejectsStaleOrOwnedBindings(t *testing.T) {
	controller := true
	for _, test := range []struct {
		name       string
		binding    func() *policyapi.PolicyBinding
		bindingUID string
	}{
		{name: "stale binding uid", binding: func() *policyapi.PolicyBinding { return operatorBinding("sandbox-uid") }, bindingUID: "another-binding-uid"},
		{name: "Flux owned", binding: func() *policyapi.PolicyBinding {
			item := operatorBinding("sandbox-uid")
			item.Labels = map[string]string{policyapi.FluxKustomizationNameLabel: "agentplane-staging"}
			return item
		}, bindingUID: "uid-operator-grant"},
		{name: "Sandbox controller owned", binding: func() *policyapi.PolicyBinding {
			item := operatorBinding("sandbox-uid")
			item.OwnerReferences[0].Controller = &controller
			return item
		}, bindingUID: "uid-operator-grant"},
		{name: "another Sandbox incarnation", binding: func() *policyapi.PolicyBinding { return operatorBinding("sandbox-old") }, bindingUID: "uid-operator-grant"},
		{name: "Identity owned, no Sandbox owner", binding: func() *policyapi.PolicyBinding {
			item := operatorBinding("sandbox-uid")
			item.OwnerReferences = []metav1.OwnerReference{{APIVersion: policyapi.SchemeGroupVersion.String(), Kind: "Identity", Name: "agent-worker", UID: "uid-agent-worker"}}
			return item
		}, bindingUID: "uid-operator-grant"},
		{name: "no owner", binding: func() *policyapi.PolicyBinding {
			item := operatorBinding("sandbox-uid")
			item.OwnerReferences = nil
			return item
		}, bindingUID: "uid-operator-grant"},
		{name: "another Identity", binding: func() *policyapi.PolicyBinding {
			item := operatorBinding("sandbox-uid")
			item.Spec.Subject.Identity.Name = "other"
			return item
		}, bindingUID: "uid-operator-grant"},
	} {
		t.Run(test.name, func(t *testing.T) {
			seed := test.binding()
			api, kube := fixture(t, testSandbox("worker", "sandbox-uid"), testIdentity("agent-worker"), seed)
			bindingUID := test.bindingUID
			if bindingUID == "uid-operator-grant" {
				bindingUID = string(seed.UID)
			}
			_, err := api["app"].RevokeSandboxPolicyBinding(testContext(t), &policypb.RevokeSandboxPolicyBindingRequest{
				SandboxNamespace: "policies", SandboxName: "worker", SandboxUid: "sandbox-uid", BindingName: "operator-grant", BindingUid: bindingUID,
			})
			if status.Code(err) != codes.Aborted {
				t.Fatalf("revoke result = %v", err)
			}
			if _, err := kube.policies.Policy(t.Context(), identitystore.Binding, "operator-grant"); err != nil {
				t.Fatalf("refused binding was deleted: %v", err)
			}
		})
	}
}

func TestBindingMessagePreservesOwnerReferences(t *testing.T) {
	controller := true
	source := binding("worker", "worker", "base")
	source.OwnerReferences = []metav1.OwnerReference{
		{APIVersion: "v1", Kind: "Sandbox", Name: "worker", UID: "sandbox-uid", Controller: &controller},
		{APIVersion: "batch/v1", Kind: "Job", Name: "cleanup", UID: "job-uid"},
	}
	message, err := bindingMessage(source)
	if err != nil {
		t.Fatal(err)
	}
	owners := message.GetOwnerReferences()
	if len(owners) != 2 || owners[0].GetApiVersion() != "v1" || owners[0].GetKind() != "Sandbox" ||
		owners[0].GetName() != "worker" || owners[0].GetUid() != "sandbox-uid" || !owners[0].GetController() ||
		owners[1].GetUid() != "job-uid" || owners[1].GetController() {
		t.Fatalf("PolicyBinding owner references = %v", owners)
	}
}

func TestGeneratedSpecPreservesCRDJSON(t *testing.T) {
	source := policySet("base")
	source.Spec.Rules = append(
		source.Spec.Rules,
		policyapi.Rule{Type: "egress", Hosts: []string{"example.test"}, Methods: []string{"GET"}, CredentialRef: &policyapi.CredentialRef{Name: "credential"}, ClusterInternal: true},
		policyapi.Rule{Type: "kubernetes_role_binding", Role: &policyapi.RoleRef{Kind: "Role", Name: "reader"}, Namespaces: []string{"tools"}},
		policyapi.Rule{Type: "session_inbox_access", Operations: []string{"send_message"}, Targets: &policyapi.SandboxTargets{Sandboxes: []policyapi.SandboxTarget{{Name: "worker", UID: "worker-uid"}}, InboxTags: []string{"tag"}}},
		policyapi.Rule{Type: "action_auto_approve", Policy: &policyapi.ActionPolicy{Type: "argument_schema", Actions: map[string]policyapi.ActionNames{"group": {"inspect"}}, Schema: &runtime.RawExtension{Raw: []byte(`{"type":"object","required":["owner"],"properties":{"owner":{"const":"team"}}}`)}}},
	)
	message, err := policySetMessage(source)
	if err != nil {
		t.Fatal(err)
	}
	original, err := json.Marshal(source.Spec)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := protojson.Marshal(message.Spec)
	if err != nil {
		t.Fatal(err)
	}
	var a, b any
	if err := json.Unmarshal(original, &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(encoded, &b); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("CRD spec %s differs from protobuf %s", original, encoded)
	}
}

func TestBindingWatchScopeAndChanges(t *testing.T) {
	otherNamespace := binding("other-namespace", "alice", "base")
	otherNamespace.Namespace = "other-policies"
	api, kube := fixture(t, binding("one", "alice", "base"), binding("foreign", "bob", "private"), otherNamespace)
	stream, err := api["app"].WatchPolicyBindings(testContext(t), &policypb.WatchPolicyBindingsRequest{Selector: &policypb.WatchPolicyBindingsRequest_Subject{Subject: &identitypb.ServiceAccount{Namespace: "tools", Name: "alice"}}})
	if err != nil {
		t.Fatal(err)
	}
	first, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if got := first.GetSnapshot().GetBindings(); len(got) != 1 || got[0].GetIdentity().GetNamespace() != "policies" || got[0].GetIdentity().GetName() != "one" {
		t.Fatalf("snapshot = %v", got)
	}
	if frame, err := stream.Recv(); err != nil || frame.GetSnapshotComplete() == nil {
		t.Fatalf("snapshot complete %v %v", frame, err)
	}
	row, err := kube.policies.Policy(t.Context(), identitystore.Binding, "one")
	if err != nil {
		t.Fatal(err)
	}
	removePolicy(t, kube.policies, identitystore.Binding, "one")
	frame, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if frame.GetRemoved().GetUid() != row.UID.String() {
		t.Fatalf("removed = %v", frame)
	}
	denied, err := api["unlisted"].WatchPolicyBindings(testContext(t), &policypb.WatchPolicyBindingsRequest{Selector: &policypb.WatchPolicyBindingsRequest_Subject{Subject: &identitypb.ServiceAccount{Namespace: "tools", Name: "bob"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = denied.Recv(); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("cross-subject read: %v", err)
	}
}

func TestSetWatchFollowsPolicySetRemoval(t *testing.T) {
	otherNamespace := policySet("base")
	otherNamespace.Namespace = "other-policies"
	api, kube := fixture(t, policySet("base"), otherNamespace)
	stream, err := api["app"].WatchPolicySets(testContext(t), &policypb.WatchPolicySetsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	first, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if got := first.GetSnapshot().GetPolicySets(); len(got) != 1 || got[0].GetIdentity().GetNamespace() != "policies" || got[0].GetIdentity().GetName() != "base" {
		t.Fatalf("snapshot = %v", got)
	}
	if frame, err := stream.Recv(); err != nil || frame.GetSnapshotComplete() == nil {
		t.Fatalf("snapshot complete %v %v", frame, err)
	}
	row, err := kube.policies.Policy(t.Context(), identitystore.Set, "base")
	if err != nil {
		t.Fatal(err)
	}
	removePolicy(t, kube.policies, identitystore.Set, "base")
	frame, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if frame.GetRemoved().GetUid() != row.UID.String() {
		t.Fatalf("removed = %v", frame)
	}
}

func TestBindingChangesReachEveryOpenStream(t *testing.T) {
	api, kube := fixture(t, binding("first", "alice", "base"))
	request := &policypb.WatchPolicyBindingsRequest{Selector: &policypb.WatchPolicyBindingsRequest_Subject{Subject: &identitypb.ServiceAccount{Namespace: "tools", Name: "alice"}}}
	var streams []grpc.ServerStreamingClient[policypb.WatchPolicyBindingsResponse]
	for range 3 {
		stream, err := api["app"].WatchPolicyBindings(testContext(t), request)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"snapshot", "complete"} {
			if frame, err := stream.Recv(); err != nil || (want == "snapshot") != (frame.GetSnapshot() != nil) {
				t.Fatalf("%s frame = %v, %v", want, frame, err)
			}
		}
		streams = append(streams, stream)
	}
	for _, name := range []string{"second", "third"} {
		created := binding(name, "alice", "base")
		created.ResourceVersion = ""
		seedPolicy(t, kube.policies, created)
		for _, stream := range streams {
			if frame, err := stream.Recv(); err != nil || frame.GetUpsert().GetIdentity().GetName() != name {
				t.Fatalf("upsert of %s = %v, %v", name, frame, err)
			}
		}
	}
}

func TestListPolicySetNamesReturnsOneSortedCallerVisibleSnapshot(t *testing.T) {
	otherNamespace := policySet("other-namespace")
	otherNamespace.Namespace = "other-policies"
	api, _ := fixture(
		t,
		binding("one", "alice", "base"), policySet("z-private"), policySet("base"), policySet("alpha"), otherNamespace,
	)

	response, err := api["app"].ListPolicySetNames(testContext(t), &policypb.ListPolicySetNamesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"alpha", "base", "z-private"}; !slices.Equal(response.GetNames(), want) {
		t.Errorf("names = %v, want %v", response.GetNames(), want)
	}
}

func testIdentity(name string) *identitySeed {
	return &identitySeed{Identity: auth.Identity{Name: name, UID: "uid-" + name}, Description: "Fake agent " + name}
}

func identityBinding(name, identity string) *policyapi.PolicyBinding {
	bound := binding(name, "", "base")
	bound.Spec.Subject = policyapi.Subject{Identity: &policyapi.IdentityRef{Name: identity}}
	return bound
}

func identityCredential(namespace, name string, identity *identitySeed) *workloadapi.WorkloadCredential {
	return &workloadapi.WorkloadCredential{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Spec: workloadapi.WorkloadCredentialSpec{
			Subject: workloadapi.Subject{Identity: &workloadapi.IdentitySubject{Name: identity.Name, UID: types.UID(identity.UID)}},
		},
	}
}

func TestIdentityBindingWatchesSelectOnlyIdentitySubjects(t *testing.T) {
	api, _ := fixture(t, identityBinding("names-agent", "fake-agent"), identityBinding("names-other", "other-agent"), binding("account", "fake-agent", "base"))
	byName := &policypb.WatchPolicyBindingsRequest{Selector: &policypb.WatchPolicyBindingsRequest_Identity{Identity: "fake-agent"}}
	every := &policypb.WatchPolicyBindingsRequest{Selector: &policypb.WatchPolicyBindingsRequest_EveryIdentity{EveryIdentity: true}}
	for _, tc := range []struct {
		request *policypb.WatchPolicyBindingsRequest
		want    []string
	}{
		{byName, []string{"names-agent"}},
		{every, []string{"names-agent", "names-other"}},
	} {
		stream, err := api["app"].WatchPolicyBindings(testContext(t), tc.request)
		if err != nil {
			t.Fatal(err)
		}
		first, err := stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, item := range first.GetSnapshot().GetBindings() {
			got = append(got, item.GetIdentity().GetName())
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%v snapshot = %v, want %v", tc.request, got, tc.want)
		}
	}
	for _, tc := range []struct {
		caller  string
		request *policypb.WatchPolicyBindingsRequest
		want    codes.Code
	}{
		{"unlisted", byName, codes.PermissionDenied},
		{"unlisted", every, codes.PermissionDenied},
		{"app", &policypb.WatchPolicyBindingsRequest{Selector: &policypb.WatchPolicyBindingsRequest_EveryIdentity{}}, codes.InvalidArgument},
		{"app", &policypb.WatchPolicyBindingsRequest{Selector: &policypb.WatchPolicyBindingsRequest_Identity{}}, codes.InvalidArgument},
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

func TestDeleteIdentityIgnoresCredentialsActingAsAnotherIdentity(t *testing.T) {
	identity := testIdentity("unreferenced-identity")
	previous := testIdentity("unreferenced-identity")
	previous.UID = "uid-previous-incarnation"
	api, kube := fixture(
		t, identity,
		identityCredential("fake-workloads", "other-agent", testIdentity("other-identity")),
		identityCredential("fake-workloads", "previous-agent", previous),
		&workloadapi.WorkloadCredential{
			ObjectMeta: metav1.ObjectMeta{Namespace: "policies", Name: "account-agent"},
			Spec:       workloadapi.WorkloadCredentialSpec{Subject: workloadapi.Subject{}},
		},
	)
	if _, err := api["app"].DeleteIdentity(testContext(t), &policypb.DeleteIdentityRequest{Namespace: "policies", Name: identity.Name, Uid: string(identity.UID)}); err != nil {
		t.Fatal(err)
	}
	if _, err := kube.policies.Get(t.Context(), identity.Name); !errors.Is(err, identitystore.ErrNotFound) {
		t.Fatalf("deleted Identity remains: %v", err)
	}
}

func TestDeleteIdentityRefusesWhileAWorkloadCredentialActsAsIt(t *testing.T) {
	credentialed := testIdentity("credentialed-identity")
	both := testIdentity("doubly-referenced-identity")
	api, kube := fixture(
		t, credentialed, both,
		identityCredential("fake-workloads", "standing-agent", credentialed),
		identityCredential("policies", "sandbox-agent", credentialed),
		identityCredential("fake-workloads", "standing-agent-2", both),
		identityBinding("standing-grant", "doubly-referenced-identity"),
	)
	for _, tc := range []struct {
		identity *identitySeed
		want     []string
	}{
		{credentialed, []string{"WorkloadCredential/fake-workloads/standing-agent", "WorkloadCredential/policies/sandbox-agent"}},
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
		if _, err := kube.policies.Get(t.Context(), identity.Name); err != nil {
			t.Fatalf("refused delete removed %s: %v", identity.Name, err)
		}
	}
}

func TestDeleteIdentityRefusesNameOnlyCredentialUntilRemoved(t *testing.T) {
	identity := testIdentity("credentialed-identity")
	credential := identityCredential("fake-workloads", "standing-agent", identity)
	credential.Spec.Subject.Identity.UID = ""
	api, kube := fixture(t, identity, credential)
	request := &policypb.DeleteIdentityRequest{Namespace: "policies", Name: identity.Name, Uid: string(identity.UID)}
	_, err := api["app"].DeleteIdentity(testContext(t), request)
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("delete with name-only credential: %v, want FailedPrecondition", err)
	}
	if got, want := refusalViolations(err), []string{"WorkloadCredential/fake-workloads/standing-agent"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("refusal names %v, want %v", got, want)
	}
	if kept, err := kube.policies.Get(t.Context(), identity.Name); err != nil || kept.UID.String() != string(identity.UID) {
		t.Fatalf("refused deletion changed Identity: %+v, %v", kept, err)
	}
	if err := kube.Delete(t.Context(), credential); err != nil {
		t.Fatal(err)
	}
	if _, err := api["app"].DeleteIdentity(testContext(t), request); err != nil {
		t.Fatalf("delete after credential removal: %v", err)
	}
	if _, err := kube.policies.Get(t.Context(), identity.Name); !errors.Is(err, identitystore.ErrNotFound) {
		t.Fatalf("deleted Identity remains: %v", err)
	}
}

func TestDeleteIdentityValidateOnlyChecksWithoutDeleting(t *testing.T) {
	unreferenced := testIdentity("unreferenced-identity")
	credentialed := testIdentity("credentialed-identity")
	api, kube := fixture(t, unreferenced, credentialed, identityCredential("fake-workloads", "standing-agent", credentialed))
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
		if _, err := kube.policies.Get(t.Context(), identity.Name); err != nil {
			t.Fatalf("validate-only removed %s: %v", identity.Name, err)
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
	pair, err := tls.LoadX509KeyPair(files.CertFile, files.KeyFile)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	ctx := peer.NewContext(t.Context(), &peer.Peer{AuthInfo: credentials.TLSInfo{State: tls.ConnectionState{PeerCertificates: []*x509.Certificate{leaf}}}})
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
	if err := send(ctx, stream, frame); err != nil {
		t.Fatal(err)
	}
	leaf.NotAfter = time.Now().Add(-time.Minute)
	if err := send(ctx, stream, frame); status.Code(err) != codes.Unauthenticated {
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

func identityGrants(t *testing.T, kube *serviceTestClient, identity *identitySeed) []string {
	t.Helper()
	items, err := kube.policies.Policies(t.Context(), identitystore.Binding)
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
	api, kube := fixture(t, identity, policySet("base"), policySet("extra"))
	keyed := &policypb.GrantIdentityPolicyBindingRequest{IdentityName: "launch-a", IdentityUid: string(identity.UID), PolicySets: []string{"base"}, IdempotencyKey: "test-grant"}
	first, err := api["app"].GrantIdentityPolicyBinding(testContext(t), keyed)
	if err != nil {
		t.Fatal(err)
	}
	retried, err := api["app"].GrantIdentityPolicyBinding(testContext(t), keyed)
	if err != nil {
		t.Fatalf("identical retry: %v", err)
	}
	if !proto.Equal(retried.GetBinding(), first.GetBinding()) {
		t.Fatalf("retry = %v, want the first call's %v", retried.GetBinding(), first.GetBinding())
	}
	if grants := identityGrants(t, kube, identity); !slices.Equal(grants, []string{first.GetBinding().GetIdentity().GetName()}) {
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
	api, kube := fixture(t, identity, policySet("base"))
	request := &policypb.GrantIdentityPolicyBindingRequest{IdentityName: "launch-a", IdentityUid: string(identity.UID), PolicySets: []string{"base"}}
	for range 2 {
		if _, err := api["app"].GrantIdentityPolicyBinding(testContext(t), request); err != nil {
			t.Fatal(err)
		}
	}
	if grants := identityGrants(t, kube, identity); len(grants) != 2 {
		t.Fatalf("Identity grants = %v, want two", grants)
	}
}

func TestWorkloadWritersUseLiveOwnerAndFenceActionRevocation(t *testing.T) {
	subject := &identitySeed{Name: "agent", Description: "test"}
	const oldUID = "00000000-0000-0000-0000-000000000011"
	const newUID = "00000000-0000-0000-0000-000000000012"
	const sandboxUID = "00000000-0000-0000-0000-000000000013"
	box := &workloadapi.WorkloadCredential{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "fake-workloads", Name: "agent-box", UID: newUID,
			Labels: map[string]string{
				"sandbox-actions.agentplane.allegedly.works/caller-identity": "agent",
				"agentplane.allegedly.works/unowned-workload-credential":     "true",
			},
		},
		Spec: workloadapi.WorkloadCredentialSpec{
			Subject: workloadapi.Subject{Identity: &workloadapi.IdentitySubject{Name: "agent", UID: "uid-agent"}},
			Binding: &workloadapi.Binding{PodUID: "box-pod"},
			Pod:     &workloadapi.PodRef{Name: "agent-box", UID: "box-pod"},
		},
		Status: workloadapi.WorkloadCredentialStatus{CredentialID: "box-credential"},
	}
	sandbox := &sandboxapi.Sandbox{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "policies", Name: "agent", UID: sandboxUID, Finalizers: []string{"agentplane.allegedly.works/state-volume"},
		},
		Spec: sandboxapi.SandboxSpec{Identity: &sandboxapi.IdentityRef{Name: "agent"}},
	}
	standing := &workloadapi.WorkloadCredential{
		ObjectMeta: metav1.ObjectMeta{Namespace: "policies", Name: "standing", UID: oldUID},
		Spec: workloadapi.WorkloadCredentialSpec{
			Subject: workloadapi.Subject{Identity: &workloadapi.IdentitySubject{Name: subject.Name}},
		},
	}
	service, _, kube := newTestService(t, nil, nil, subject, sandbox, standing)
	box.Labels["sandbox-actions.agentplane.allegedly.works/caller-identity-uid"] = subject.UID
	if err := kube.Create(t.Context(), box); err != nil {
		t.Fatal(err)
	}
	if err := service.ConfigureWorkloadWriters(WorkloadWriterNamespaces{Sandboxes: []string{"policies"}, Actions: []string{"fake-workloads"}, Standing: []string{"policies"}}); err != nil {
		t.Fatal(err)
	}
	rules, err := service.Methods()
	if err != nil {
		t.Fatal(err)
	}
	peers := []string{peertls.ActionsURI, peertls.SandboxControllerURI, peertls.EgressProxyURI, peertls.CrossplaneProviderAgentplaneURI}
	conn := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.PolicyControllerURI, rules, func(server *grpc.Server) {
		policypb.RegisterPolicyServiceServer(server, service)
	}, peers...)
	forCaller := func(id string) policypb.PolicyServiceClient {
		return policypb.NewPolicyServiceClient(grpcmethods.AsCaller(conn, id))
	}
	ctx := testContext(t)
	provisioner := forCaller(peertls.SandboxControllerURI)
	boxes := forCaller(peertls.ActionsURI)
	proxy := forCaller(peertls.EgressProxyURI)
	standingWriter := forCaller(peertls.CrossplaneProviderAgentplaneURI)
	identity := &identitypb.Identity{Name: subject.Name, Uid: subject.UID}
	spec := &policypb.EnsureWorkloadRegistrationRequest{Owner: &policypb.WorkloadRegistrationOwner{
		Namespace: sandbox.Namespace, Name: sandbox.Name, SandboxUid: oldUID, Subject: identity,
	}}
	_, err = provisioner.EnsureWorkloadRegistration(ctx, spec)
	wantCode(t, "replaced Sandbox cannot register", err, codes.NotFound)
	spec.Owner.SandboxUid = sandboxUID
	_, err = boxes.EnsureWorkloadRegistration(ctx, spec)
	wantCode(t, "Actions cannot write Sandbox namespace", err, codes.PermissionDenied)
	_, err = proxy.EnsureWorkloadRegistration(ctx, spec)
	wantCode(t, "proxy is not a workload writer", err, codes.PermissionDenied)
	if response, err := provisioner.EnsureWorkloadRegistration(ctx, spec); err != nil || response.GetPending() == nil {
		t.Fatalf("register existing Sandbox = %v, %v", response, err)
	}
	// A deleting Sandbox's Environment Runtime runs once more to seal its Sessions, so its
	// controller still registers until teardown.
	if err := kube.Delete(ctx, sandbox); err != nil {
		t.Fatal(err)
	}
	if response, err := provisioner.EnsureWorkloadRegistration(ctx, spec); err != nil || response.GetPending() == nil {
		t.Fatalf("register deleting Sandbox = %v, %v", response, err)
	}

	legacyRevoke := &policypb.RevokeWorkloadRegistrationRequest{Owner: &policypb.WorkloadRegistrationOwner{
		Namespace: box.Namespace, Name: box.Name, Subject: identity,
	}, RecordUid: oldUID}
	if _, err := boxes.RevokeWorkloadRegistration(ctx, legacyRevoke); err != nil {
		t.Fatalf("legacy Action client revoke of a replaced registration = %v, want an idempotent no-op", err)
	}
	key := client.ObjectKeyFromObject(box)
	if err := kube.Get(ctx, key, &workloadapi.WorkloadCredential{}); err != nil {
		t.Fatalf("legacy revoke deleted successor: %v", err)
	}
	revoke := &policypb.RevokeActionBoxWorkloadRegistrationRequest{Owner: legacyRevoke.Owner, RecordUid: oldUID, PodUid: "box-pod", CredentialId: "box-credential"}
	if _, err := boxes.RevokeActionBoxWorkloadRegistration(ctx, revoke); status.Code(err) != codes.Aborted {
		t.Fatalf("stale registration revoke = %v, want Aborted", err)
	}
	if err := kube.Get(ctx, key, &workloadapi.WorkloadCredential{}); err != nil {
		t.Fatalf("old revoke deleted successor: %v", err)
	}
	revoke.RecordUid = newUID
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
	if err := kube.Get(ctx, key, &workloadapi.WorkloadCredential{}); err != nil {
		t.Fatalf("mismatched revoke deleted the box: %v", err)
	}
	if _, err := boxes.RevokeActionBoxWorkloadRegistration(ctx, revoke); err != nil {
		t.Fatal(err)
	}
	if err := kube.Get(ctx, key, &workloadapi.WorkloadCredential{}); !apierrors.IsNotFound(err) {
		t.Fatalf("current revoke did not remove box: %v", err)
	}

	standingRequest := &policypb.EnsureStandingWorkloadRegistrationRequest{
		Owner:        &policypb.StandingWorkloadRegistration{Namespace: standing.Namespace, Name: standing.Name, DeclarationUid: sandboxUID},
		IdentityName: subject.Name,
	}
	_, err = provisioner.EnsureStandingWorkloadRegistration(ctx, standingRequest)
	wantCode(t, "Sandbox writer cannot claim a standing record", err, codes.PermissionDenied)
	_, err = standingWriter.EnsureStandingWorkloadRegistration(ctx, standingRequest)
	wantCode(t, "cannot implicitly adopt a native Git registration", err, codes.AlreadyExists)
	standingRequest.Owner.Name = "new-standing"
	if _, err := standingWriter.EnsureStandingWorkloadRegistration(ctx, standingRequest); err != nil {
		t.Fatal(err)
	}
	var newStanding workloadapi.WorkloadCredential
	if err := kube.Get(ctx, types.NamespacedName{Namespace: standing.Namespace, Name: "new-standing"}, &newStanding); err != nil {
		t.Fatal(err)
	}
	if newStanding.Spec.Subject.Identity.UID != "" || newStanding.Spec.Subject.Identity.Name != subject.Name ||
		newStanding.Spec.Binding != nil || newStanding.Labels[standingOwnerLabel] != sandboxUID {
		t.Fatalf("standing registration was pinned or missing provenance: %+v", newStanding)
	}
}

type workloadLookupCountingClient struct {
	client.WithWatch
	gets atomic.Int64
}

func (c *workloadLookupCountingClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*workloadapi.WorkloadCredential); ok {
		c.gets.Add(1)
	}
	return c.WithWatch.Get(ctx, key, obj, opts...)
}

func TestWorkloadReaderNamespacesFenceRegistrationLookup(t *testing.T) {
	namespaces := []string{"policies", "standing-workloads", "runner-workloads"}
	subject := &identitySeed{Identity: auth.Identity{Name: "agent"}}
	makeRecord := func(namespace, name, identityName string) *workloadapi.WorkloadCredential {
		const id = "0123456789abcdef0123456789abcdef"
		return &workloadapi.WorkloadCredential{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
			Spec: workloadapi.WorkloadCredentialSpec{
				Subject: workloadapi.Subject{Identity: &workloadapi.IdentitySubject{Name: identityName}},
			},
			Status: workloadapi.WorkloadCredentialStatus{
				URI: "spiffe://agentplane/" + namespace + "/" + name + "/" + id, CredentialID: id,
			},
		}
	}
	objects := []any{subject}
	var records []*workloadapi.WorkloadCredential
	for _, namespace := range namespaces {
		record := makeRecord(namespace, "standing", subject.Name)
		records = append(records, record)
		objects = append(objects, record)
	}
	missingIdentity := makeRecord("policies", "removed-identity", "removed")
	objects = append(objects, missingIdentity)
	_, _, kube := newTestService(t, nil, nil, objects...)
	client := &workloadLookupCountingClient{WithWatch: kube}

	for _, mode := range []string{"explicit-scopes"} {
		t.Run(mode, func(t *testing.T) {
			server, err := New("policies", namespaces, client, nil, nil, nil, nil, nil, kube.policies)
			if err != nil {
				t.Fatal(err)
			}
			scopes := map[string][]string{
				peertls.LLMIngressURI:    {"policies"},
				peertls.ActionsURI:       {"standing-workloads"},
				peertls.NotificationsURI: {"policies"},
			}
			scopes[peertls.EgressProxyURI] = namespaces
			if err := server.ConfigureWorkloadResolution(scopes); err != nil {
				t.Fatal(err)
			}
			methods, err := server.Methods()
			if err != nil {
				t.Fatal(err)
			}
			uri := records[0].Status.URI
			conn := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.PolicyControllerURI, methods, func(s *grpc.Server) {
				policypb.RegisterPolicyServiceServer(s, server)
			}, peertls.EgressProxyURI, peertls.LLMIngressURI, peertls.ActionsURI, peertls.NotificationsURI, peertls.AppURI, uri)
			resolve := func(caller, uri string, code codes.Code, lookup bool) {
				t.Helper()
				before := client.gets.Load()
				peer := policypb.NewPolicyServiceClient(grpcmethods.AsCaller(conn, caller))
				response, err := peer.ResolveWorkloadCredential(testContext(t), &policypb.ResolveWorkloadCredentialRequest{Uri: uri})
				wantCode(t, caller+" resolves "+uri, err, code)
				wantGets := before
				if lookup {
					wantGets++
				}
				if got := client.gets.Load(); got != wantGets {
					t.Fatalf("%s resolves %s with %d registration reads, want %d", caller, uri, got-before, wantGets-before)
				}
				if code == codes.OK && response.GetIdentity().GetUid() != subject.UID {
					t.Fatalf("resolved wrong Identity: %v", response.GetIdentity())
				}
			}
			resolve(peertls.LLMIngressURI, uri, codes.OK, true)
			resolve(peertls.LLMIngressURI, records[1].Status.URI, codes.PermissionDenied, false)
			resolve(peertls.NotificationsURI, uri, codes.OK, true)
			resolve(peertls.NotificationsURI, records[1].Status.URI, codes.PermissionDenied, false)
			resolve(peertls.NotificationsURI, records[2].Status.URI, codes.PermissionDenied, false)
			resolve(peertls.ActionsURI, uri, codes.PermissionDenied, false)
			resolve(peertls.ActionsURI, records[1].Status.URI, codes.OK, true)
			resolve(peertls.AppURI, uri, codes.PermissionDenied, false)
			resolve(uri, uri, codes.Unauthenticated, false)
			resolve(peertls.LLMIngressURI, missingIdentity.Status.URI, codes.NotFound, true)
			resolve(peertls.LLMIngressURI, makeRecord("unknown", "standing", subject.Name).Status.URI, codes.NotFound, false)
			for _, record := range records {
				resolve(peertls.EgressProxyURI, record.Status.URI, codes.OK, true)
			}
		})
	}
}

func TestWorkloadAPIAuthoritySwitchDoesNotFallBackToNativeRecords(t *testing.T) {
	const importedUID = "00000000-0000-0000-0000-000000000021"
	const declarationUID = "00000000-0000-0000-0000-000000000022"
	const uri = "spiffe://agentplane/fake-workloads/standing/0123456789abcdef0123456789abcdef"
	subject := &identitySeed{Name: "agent", Description: "test"}
	record := &workloadapi.WorkloadCredential{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "fake-workloads", Name: "standing", UID: importedUID, Generation: 1,
			Labels: map[string]string{standingOwnerLabel: declarationUID, "agentplane.allegedly.works/unowned-workload-credential": "true"},
		},
		Spec: workloadapi.WorkloadCredentialSpec{
			Subject: workloadapi.Subject{Identity: &workloadapi.IdentitySubject{Name: subject.Name}},
		},
		Status: workloadapi.WorkloadCredentialStatus{CredentialID: "0123456789abcdef0123456789abcdef", URI: uri, SecretName: "svid-standing"},
	}
	server, _, kube := newTestService(t, nil, []string{peertls.CrossplaneProviderAgentplaneURI}, subject, record)
	server.EnableWorkloadAuthoritySelection()
	if err := server.ConfigureWorkloadResolution(map[string][]string{peertls.EgressProxyURI: {"fake-workloads"}}); err != nil {
		t.Fatal(err)
	}
	if err := server.ConfigureWorkloadWriters(WorkloadWriterNamespaces{Standing: []string{record.Namespace}}); err != nil {
		t.Fatal(err)
	}
	rules, err := server.Methods()
	if err != nil {
		t.Fatal(err)
	}
	conn := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.PolicyControllerURI, rules, func(s *grpc.Server) {
		policypb.RegisterPolicyServiceServer(s, server)
	}, peertls.EgressProxyURI, peertls.CrossplaneProviderAgentplaneURI)
	reader := policypb.NewPolicyServiceClient(grpcmethods.AsCaller(conn, peertls.EgressProxyURI))
	writer := policypb.NewPolicyServiceClient(grpcmethods.AsCaller(conn, peertls.CrossplaneProviderAgentplaneURI))
	ctx := testContext(t)
	resolve := &policypb.ResolveWorkloadCredentialRequest{Uri: uri}
	expectLive := func() {
		t.Helper()
		peer, err := reader.ResolveWorkloadCredential(ctx, resolve)
		if err != nil || peer.GetIdentity().GetUid() != subject.UID {
			t.Fatalf("credential was not accepted: %v, %v", peer, err)
		}
	}
	expectLive()
	deleteIdentity := &policypb.DeleteIdentityRequest{Namespace: server.namespace, Name: subject.Name, Uid: subject.UID, ValidateOnly: true}
	_, err = writer.DeleteIdentity(ctx, deleteIdentity)
	wantCode(t, "the native registration protects its Identity", err, codes.FailedPrecondition)
	native, err := server.workloadRecords(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := server.policies.ImportFrozenWorkloadRegistrations(ctx, 1, "test-only-fence", []*workloadapi.WorkloadCredential{record}); err != nil {
		t.Fatal(err)
	}
	expectLive()
	_, err = writer.DeleteIdentity(ctx, deleteIdentity)
	wantCode(t, "the database registration protects its Identity", err, codes.FailedPrecondition)
	provisioner, err := server.issuerRecords(ctx)
	if err != nil {
		t.Fatal(err)
	}
	key := client.ObjectKeyFromObject(record)
	observed, err := provisioner.Get(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	statusNow := *observed.Status.DeepCopy()
	statusNow.ObservedGeneration = observed.Generation
	if err := provisioner.UpdateStatus(ctx, observed, statusNow); err != nil {
		t.Fatal(err)
	}
	if err := provisioner.UpdateStatus(ctx, observed, statusNow); !apierrors.IsConflict(err) {
		t.Fatalf("stale issuer status crossed the version fence: %v", err)
	}
	if _, err := native.Get(ctx, client.ObjectKeyFromObject(record)); !errors.Is(err, identitystore.ErrRegistrationFenced) {
		t.Fatalf("old PolicyService operation crossed the authority switch: %v", err)
	}
	owner := &policypb.StandingWorkloadRegistration{Namespace: record.Namespace, Name: record.Name, DeclarationUid: declarationUID}
	if _, err := writer.RevokeStandingWorkloadRegistration(ctx, &policypb.RevokeStandingWorkloadRegistrationRequest{
		Owner: owner, RecordUid: importedUID,
	}); err != nil {
		t.Fatal(err)
	}
	_, err = reader.ResolveWorkloadCredential(ctx, resolve)
	wantCode(t, "revoked DB registration is not found even though native record still exists", err, codes.NotFound)
	if err := kube.Get(ctx, client.ObjectKeyFromObject(record), &workloadapi.WorkloadCredential{}); err != nil {
		t.Fatalf("DB revoke changed the sealed native inventory: %v", err)
	}
	if _, err := writer.DeleteIdentity(ctx, deleteIdentity); err != nil {
		t.Fatalf("stale native registration still blocks Identity deletion: %v", err)
	}
	if _, err := server.policies.FreezeWorkloadRegistrations(ctx, 2); err != nil {
		t.Fatal(err)
	}
	_, err = reader.ResolveWorkloadCredential(ctx, resolve)
	wantCode(t, "frozen backend refuses instead of reading the old record", err, codes.Unavailable)
	if err := server.policies.ResumeWorkloadRegistrations(ctx, 3); err != nil {
		t.Fatal(err)
	}
	_, err = reader.ResolveWorkloadCredential(ctx, resolve)
	wantCode(t, "resume did not revive the revoked certificate", err, codes.NotFound)
}

func TestPostgresIssuerMintsAndCollectsWithoutNativeRegistration(t *testing.T) {
	const namespace = "fake-workloads"
	subject := &identitySeed{Name: "agent"}
	server, _, kube := newTestService(t, nil, nil, subject)
	server.EnableWorkloadAuthoritySelection()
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
	if _, err := server.issuerRecords(ctx); !errors.Is(err, identitystore.ErrRegistrationFenced) {
		t.Fatalf("issuer must be fenced before the import: %v", err)
	}
	if err := server.policies.ImportFrozenWorkloadRegistrations(ctx, 1, "test-only-fence", nil); err != nil {
		t.Fatal(err)
	}
	key := types.NamespacedName{Namespace: namespace, Name: "new-from-database"}
	records, err := server.issuerRecords(ctx)
	if err != nil {
		t.Fatal(err)
	}
	record := &workloadapi.WorkloadCredential{
		ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name, Labels: map[string]string{
			"agentplane.allegedly.works/unowned-workload-credential":         "true",
			"sandbox-actions.agentplane.allegedly.works/caller-identity":     subject.Name,
			"sandbox-actions.agentplane.allegedly.works/caller-identity-uid": subject.UID,
		}},
		Spec: workloadapi.WorkloadCredentialSpec{
			Subject: workloadapi.Subject{Identity: &workloadapi.IdentitySubject{Name: subject.Name, UID: types.UID(subject.UID)}},
		},
	}
	if err := records.Create(ctx, record); err != nil {
		t.Fatal(err)
	}
	for range 2 { // The first pass commits the ID before the second pass requests its Certificate.
		if err := workloadprovisioner.ReconcileOnce(ctx, records, []string{namespace}, kube, kube, "test-issuer"); err != nil {
			t.Fatal(err)
		}
	}
	issued, err := records.Get(ctx, key)
	if err != nil || issued.Status.CredentialID == "" || issued.Status.URI == "" || issued.Status.SecretName == "" {
		t.Fatalf("database registration has no credential: %v, %v", issued, err)
	}
	if err := kube.Get(ctx, key, &workloadapi.WorkloadCredential{}); !apierrors.IsNotFound(err) {
		t.Fatalf("database issuer created a native registration: %v", err)
	}
	inspect := &policypb.InspectWorkloadRegistrationRequest{
		Owner: &policypb.WorkloadRegistrationOwner{Namespace: namespace, Name: key.Name, Subject: &identitypb.Identity{
			Name: subject.Name, Uid: subject.UID,
		}},
		ExpectedRecordUid: string(record.UID),
	}
	view, err := actions.InspectWorkloadRegistration(ctx, inspect)
	if err != nil || view.GetRecordUid() != string(record.UID) || view.GetCredentialId() != issued.Status.CredentialID {
		t.Fatalf("owner did not see issued database registration: %v, %v", view, err)
	}
	_, err = proxy.InspectWorkloadRegistration(ctx, inspect)
	wantCode(t, "receiver cannot inspect lifecycle state", err, codes.PermissionDenied)
	inspect.Owner.Subject.Uid = "00000000-0000-0000-0000-000000000025"
	_, err = actions.InspectWorkloadRegistration(ctx, inspect)
	wantCode(t, "different delegated Identity cannot inspect registration", err, codes.NotFound)
	inspect.Owner.Subject.Uid = subject.UID
	certKey := types.NamespacedName{Namespace: namespace, Name: issued.Status.SecretName}
	certificate := issuer.NewCertificate()
	if err := kube.Get(ctx, certKey, certificate); err != nil {
		t.Fatal(err)
	}
	if len(certificate.GetOwnerReferences()) != 0 || certificate.GetAnnotations()[issuer.RegistrationOwnerAnnotation] != string(issued.UID) {
		t.Fatal("Certificate depends on a native owner or lost registration provenance")
	}
	revoke := &policypb.RevokeActionBoxWorkloadRegistrationRequest{
		Owner: inspect.Owner, RecordUid: string(issued.UID), PodUid: "box-pod",
		CredentialId: issued.Status.CredentialID,
	}
	wrongCredential := proto.CloneOf(revoke)
	wrongCredential.CredentialId = "stale-box-credential"
	_, err = actions.RevokeActionBoxWorkloadRegistration(ctx, wrongCredential)
	wantCode(t, "stale database box credential is fenced", err, codes.Aborted)
	if kept, err := records.Get(ctx, key); err != nil || kept.UID != issued.UID {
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
