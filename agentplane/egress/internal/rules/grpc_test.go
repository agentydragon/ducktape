package rules

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"

	egressrulespb "github.com/agentydragon/ducktape/agentplane/egress/api/egress_rulespb"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/identity"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policytest"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/resolver"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	grpccredentials "google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// rulesFixture serves the production Rules authentication policy over verified TLS, with live
// workload registration and Identity reads from PolicyService. Its second client has no certificate.
type rulesFixture struct {
	client, noCertificate egressrulespb.EgressRulesServiceClient
	reader                *rulesReader
}

type rulesReader struct {
	resolver.Records
	unavailable atomic.Bool
}

func (r *rulesReader) GetByIssuedURI(ctx context.Context, uri string) (registration.Registration, error) {
	if r.unavailable.Load() {
		return registration.Registration{}, errors.New("test registration store unavailable")
	}
	return r.Records.GetByIssuedURI(ctx, uri)
}

// rulesCaller is a Workload running as an Identity that policy created, in the Workload's namespace.
type rulesCaller struct {
	workloadauthtesting.Workload
	policy *policyservice.Fixture
}

func rulesWorkload(t *testing.T, name string) rulesCaller {
	t.Helper()
	policy := rulesPolicy(t)
	return rulesCaller{Workload: workloadauthtesting.NewRegisteredWorkload(t, policy, policy.Namespace(), name), policy: policy}
}

func rulesPolicy(t *testing.T) *policyservice.Fixture {
	t.Helper()
	return policyservice.New(t, "rules-"+uuid.NewString()[:8], peertls.SessionsURI)
}

func serveGRPC(t *testing.T, workload rulesCaller, index *policy.Index) rulesFixture {
	t.Helper()
	ca := transporttesting.NewCA(t)
	serverFiles := ca.Issue(t, peertls.EgressProxyURI)
	config := &listenerconfig.Listener{
		ListenAddress: proto.String("127.0.0.1:0"),
		Tls:           &listenerconfig.TLS{CertFile: proto.String(serverFiles.CertFile), KeyFile: proto.String(serverFiles.KeyFile)},
		Spiffe:        &listenerconfig.SpiffeAuth{CaFile: proto.String(serverFiles.CAFile)},
	}
	reader := &rulesReader{Records: workload.Policy.WorkloadRecords()}
	records, err := resolver.New(reader, []string{workload.Record.Namespace}, workload.policy.View())
	if err != nil {
		t.Fatal(err)
	}
	authentication, err := identity.NewAuthenticator(records)
	if err != nil {
		t.Fatal(err)
	}
	credentials, err := listener.ServerCredentials(config, peertls.EgressProxyURI)
	if err != nil {
		t.Fatal(err)
	}
	socket, err := net.Listen("tcp", config.GetListenAddress())
	if err != nil {
		t.Fatal(err)
	}
	methods := auth.Methods{egressrulespb.EgressRulesService_GetRules_FullMethodName: auth.AnySubject(authentication)}
	server := grpc.NewServer(append(methods.ServerOptions(0), grpc.Creds(credentials))...)
	egressrulespb.RegisterEgressRulesServiceServer(server, NewService(index))
	go func() { _ = server.Serve(socket) }()
	t.Cleanup(server.Stop)
	callerFiles := ca.Issue(t, workload.URI)
	dial := func(certificate bool) egressrulespb.EgressRulesServiceClient {
		clientTLS, err := callerFiles.ClientTLSConfig(peertls.EgressProxyURI)
		if err != nil {
			t.Fatal(err)
		}
		if !certificate {
			clientTLS.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
				return &tls.Certificate{}, nil
			}
		}
		connection := grpcserver.NewClient(t, socket.Addr().String(), grpc.WithTransportCredentials(grpccredentials.NewTLS(clientTLS)), grpc.WithNoProxy())
		return egressrulespb.NewEgressRulesServiceClient(connection)
	}
	return rulesFixture{client: dial(true), noCertificate: dial(false), reader: reader}
}

func TestGetRulesTellsTheCallerHowToPresentEveryCredential(t *testing.T) {
	workload := rulesWorkload(t, "sb")
	fixture := serveGRPC(t, workload, githubIndex(workload.Identity, workload.policy.Namespace()))

	got, err := fixture.client.GetRules(t.Context(), &egressrulespb.GetRulesRequest{})
	if err != nil {
		t.Fatal(err)
	}

	want := &egressrulespb.GetRulesResponse{
		Identity: &identitypb.Identity{Name: "sb", Uid: string(workload.Identity.UID)},
		Policies: []*egressrulespb.Policy{{Name: "github", Rules: []*egressrulespb.Rule{
			{
				Hosts:   []string{"api.github.com"},
				Methods: &egressrulespb.StringList{Values: []string{"GET", "POST"}},
				Paths:   &egressrulespb.StringList{Values: []string{"/repos/**"}},
				Credential: &egressrulespb.Credential{
					Uid: githubCredential.UID, Name: "github-pat", Description: description, Placeholder: "agentplane-credential-github-pat",
					Targets: []*egressrulespb.Target{
						{Method: egressrulespb.Target_METHOD_SCHEME_TOKEN, Header: proto.String("Authorization"), Scheme: proto.String("Bearer")},
						{Method: egressrulespb.Target_METHOD_BASIC_PASSWORD, Header: proto.String("Authorization")},
					},
				},
			},
			{Hosts: []string{"*.example.com"}},
		}}},
	}
	if !proto.Equal(got, want) {
		t.Errorf("response = %v, want %v", got, want)
	}
	for _, forbidden := range []string{secretValue, "vault-entry", "credential-key", "secretRef", workload.URI} {
		if strings.Contains(got.String(), forbidden) {
			t.Errorf("%q reached an Environment-readable response", forbidden)
		}
	}
}

func TestGetRulesDiscoversPostgresTargetWithoutCredentialMaterial(t *testing.T) {
	workload := rulesWorkload(t, "db-reader")
	index := policy.NewIndex()
	index.Rules.PutIdentity(workload.Identity.UID)
	index.Rules.PutPolicySet(policytest.Set(workload.policy.Namespace(), "database", &resourcepb.Grant{Permission: &resourcepb.Grant_Postgres{Postgres: &resourcepb.PostgresAccess{CredentialRef: &resourcepb.CredentialRef{Uid: "credential-uid"}, Endpoint: &resourcepb.PostgresRule{
		Host: "postgres.example.test", Port: 6432, Databases: []string{"application", "analytics"},
		Username: "app-reader", ClusterInternal: true,
	}}}}))
	index.Rules.PutBinding(binding(workload.policy.Namespace(), workload.Identity, "b-db", "database"))
	index.PutCredential(resources.Credential{
		UID: "credential-uid", Name: "db-reader", Description: "read-only database login",
		Source:  resources.SecretKey{Name: "private-secret", Key: "private-password"},
		Targets: []resources.Target{resources.PostgresPassword{}},
	})
	index.PutSecret(resources.NewSecret("private-secret", map[string]string{"private-password": "do-not-disclose"}))
	fixture := serveGRPC(t, workload, index)

	got, err := fixture.client.GetRules(t.Context(), &egressrulespb.GetRulesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.GetPolicies()) != 1 || len(got.GetPolicies()[0].GetRules()) != 1 {
		t.Fatalf("rules response = %v", got)
	}
	rule := got.GetPolicies()[0].GetRules()[0]
	wantPostgres := &egressrulespb.PostgresRule{
		Host: "postgres.example.test", Port: 6432, Databases: []string{"application", "analytics"},
		Username: "app-reader", ClusterInternal: true,
	}
	if !proto.Equal(rule.GetPostgres(), wantPostgres) {
		t.Errorf("PostgresRule = %v, want %v", rule.GetPostgres(), wantPostgres)
	}
	credential := rule.GetCredential()
	if credential == nil || credential.GetPlaceholder() != resources.Placeholder("db-reader") || len(credential.GetTargets()) != 1 ||
		credential.GetTargets()[0].GetMethod() != egressrulespb.Target_METHOD_POSTGRES_PASSWORD {
		t.Errorf("credential presentation = %v", credential)
	}
	for _, forbidden := range []string{"do-not-disclose", "private-secret", "private-password", "secretRef"} {
		if strings.Contains(got.String(), forbidden) {
			t.Errorf("%q reached an Environment-readable response", forbidden)
		}
	}
}

func TestGetRulesDoesNotAdvertiseUnpinnedCredential(t *testing.T) {
	for name, uid := range map[string]string{
		"empty UID":      "",
		"unresolved UID": resolution.UnresolvedCredentialUID,
	} {
		t.Run(name, func(t *testing.T) {
			workload := rulesWorkload(t, "sb")
			index := policy.NewIndex()
			index.Rules.PutIdentity(workload.Identity.UID)
			index.Rules.PutPolicySet(policytest.Set(workload.policy.Namespace(), "github", &resourcepb.Grant{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{"api.github.com"}, CredentialRef: &resourcepb.CredentialRef{Uid: uid}}}}))
			index.Rules.PutBinding(binding(workload.policy.Namespace(), workload.Identity, "grant", "github"))
			index.PutCredential(githubCredential)
			fixture := serveGRPC(t, workload, index)

			got, err := fixture.client.GetRules(t.Context(), &egressrulespb.GetRulesRequest{})
			if err != nil {
				t.Fatal(err)
			}
			if rule := got.GetPolicies()[0].GetRules()[0]; rule.GetCredential() != nil {
				t.Fatalf("rules response advertised unpinned credential: %v", rule.GetCredential())
			}
		})
	}
}

func TestGetRulesNamesEachTargetByItsOwnFields(t *testing.T) {
	workload := rulesWorkload(t, "sb")
	index := policy.NewIndex()
	index.Rules.PutIdentity(workload.Identity.UID)
	index.Rules.PutPolicySet(policytest.Set(workload.policy.Namespace(), "all-targets", githubRule))
	index.Rules.PutBinding(binding(workload.policy.Namespace(), workload.Identity, "b", "all-targets"))
	index.PutCredential(resources.Credential{
		UID: policytest.CredentialUID("github-pat"), Name: "github-pat", Description: description, Source: resources.SecretKey{Name: "github", Key: "token"},
		Targets: []resources.Target{
			resources.WholeValue{Header: "X-Key"},
			resources.SchemeToken{Header: "Authorization", Scheme: "Bearer"},
			resources.BasicUsername{Header: "Authorization"},
			resources.BasicPassword{Header: "Authorization"},
			resources.BasicWhole{Header: "Authorization"},
			resources.JSONField{Field: "password"},
		},
	})
	fixture := serveGRPC(t, workload, index)

	got, err := fixture.client.GetRules(t.Context(), &egressrulespb.GetRulesRequest{})
	if err != nil {
		t.Fatal(err)
	}

	want := []*egressrulespb.Target{
		{Method: egressrulespb.Target_METHOD_WHOLE_VALUE, Header: proto.String("X-Key")},
		{Method: egressrulespb.Target_METHOD_SCHEME_TOKEN, Header: proto.String("Authorization"), Scheme: proto.String("Bearer")},
		{Method: egressrulespb.Target_METHOD_BASIC_USERNAME, Header: proto.String("Authorization")},
		{Method: egressrulespb.Target_METHOD_BASIC_PASSWORD, Header: proto.String("Authorization")},
		{Method: egressrulespb.Target_METHOD_BASIC_WHOLE, Header: proto.String("Authorization")},
		{Method: egressrulespb.Target_METHOD_JSON_FIELD, Field: proto.String("password")},
	}
	targets := got.GetPolicies()[0].GetRules()[0].GetCredential().GetTargets()
	if len(targets) != len(want) {
		t.Fatalf("targets = %v, want %v", targets, want)
	}
	for i := range want {
		if !proto.Equal(targets[i], want[i]) {
			t.Errorf("target %d = %v, want %v", i, targets[i], want[i])
		}
	}
}

func TestGetRulesKeepsAnEmptyListDistinctFromAnAbsentOne(t *testing.T) {
	workload := rulesWorkload(t, "sb")
	index := policy.NewIndex()
	index.Rules.PutIdentity(workload.Identity.UID)
	index.Rules.PutPolicySet(policytest.Set(workload.policy.Namespace(), "none", &resourcepb.Grant{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{"a.example.com"}, Methods: []string{}, Paths: []string{}}}}))
	index.Rules.PutBinding(binding(workload.policy.Namespace(), workload.Identity, "b", "none"))
	fixture := serveGRPC(t, workload, index)

	got, err := fixture.client.GetRules(t.Context(), &egressrulespb.GetRulesRequest{})
	if err != nil {
		t.Fatal(err)
	}

	// A rule that admits no method is not one that admits any.
	if rule := got.GetPolicies()[0].GetRules()[0]; rule.Methods == nil || rule.Paths == nil {
		t.Errorf("rule = %v, want empty methods and paths present", rule)
	}
}

func TestGetRulesAnswersNoEgressWithNoPolicies(t *testing.T) {
	workload := rulesWorkload(t, "nobody")
	index := policy.NewIndex()
	index.Rules.PutIdentity(workload.Identity.UID)
	fixture := serveGRPC(t, workload, index)

	got, err := fixture.client.GetRules(t.Context(), &egressrulespb.GetRulesRequest{})
	if err != nil {
		t.Fatal(err)
	}

	want := &egressrulespb.GetRulesResponse{Identity: &identitypb.Identity{Name: "nobody", Uid: string(workload.Identity.UID)}}
	if !proto.Equal(got, want) {
		t.Errorf("response = %v, want %v", got, want)
	}
}

func TestGetRulesRefusesBearersAndAmbiguousWorkloadCredentials(t *testing.T) {
	kube := kubeapiserver.StartForTest(t)
	policy := rulesPolicy(t)
	workload := rulesCaller{Workload: workloadauthtesting.NewWorkload(t, kube, policy, policy.Namespace(), "sb"), policy: policy}
	fixture := serveGRPC(t, workload, githubIndex(workload.Identity, workload.policy.Namespace()))
	bearer, err := kube.WorkloadToken(t.Context(), workload.Principal.Account, "retired-egress-rules")
	if err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		certificate bool
		pairs       []string
	}{
		"no credentials":                    {},
		"valid bearer without certificate":  {pairs: []string{"authorization", "Bearer " + bearer}},
		"forged bearer without certificate": {pairs: []string{"authorization", "Bearer forged"}},
		"only a hop bearer":                 {pairs: []string{"proxy-authorization", "Bearer " + bearer}},
		"certificate plus bearer":           {true, []string{"authorization", "Bearer " + bearer}},
		"certificate plus Basic":            {true, []string{"authorization", "Basic abc"}},
		"duplicate authorization":           {true, []string{"authorization", "Bearer " + bearer, "authorization", "Bearer " + bearer}},
		"certificate plus delegation":       {true, []string{auth.DelegationMetadataKey, "forged"}},
	} {
		t.Run(name, func(t *testing.T) {
			caller := fixture.noCertificate
			if test.certificate {
				caller = fixture.client
			}
			ctx := metadata.NewOutgoingContext(t.Context(), metadata.Pairs(test.pairs...))
			got, err := caller.GetRules(ctx, &egressrulespb.GetRulesRequest{})
			if status.Code(err) != codes.Unauthenticated || got != nil {
				t.Fatalf("got %v, %v; want Unauthenticated and no rules", got, err)
			}
			for _, secret := range []string{bearer, "forged"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("the response echoes the rejected credential: %v", err)
				}
			}
		})
	}
}

func TestGetRulesRevalidatesTheLiveWorkloadCredential(t *testing.T) {
	workload := rulesWorkload(t, "sb")
	fixture := serveGRPC(t, workload, githubIndex(workload.Identity, workload.policy.Namespace()))
	if _, err := fixture.client.GetRules(t.Context(), &egressrulespb.GetRulesRequest{}); err != nil {
		t.Fatal(err)
	}
	workload.Revoke(t)
	if _, err := fixture.client.GetRules(t.Context(), &egressrulespb.GetRulesRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("revoked credential returned %v, want Unauthenticated", err)
	}
}

func TestGetRulesIsUnavailableWhenTheLiveCredentialCannotBeRead(t *testing.T) {
	workload := rulesWorkload(t, "sb")
	fixture := serveGRPC(t, workload, githubIndex(workload.Identity, workload.policy.Namespace()))
	if _, err := fixture.client.GetRules(t.Context(), &egressrulespb.GetRulesRequest{}); err != nil {
		t.Fatal(err)
	}
	fixture.reader.unavailable.Store(true)
	if _, err := fixture.client.GetRules(t.Context(), &egressrulespb.GetRulesRequest{}); status.Code(err) != codes.Unavailable {
		t.Fatalf("got %v, want Unavailable: an unreadable credential says nothing about the caller", err)
	}
}
