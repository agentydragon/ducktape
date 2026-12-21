package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/agentydragon/ducktape/agentplane/app/appconfig"
	streamhttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/streams"
	egresspb "github.com/agentydragon/ducktape/agentplane/egress/api/admin/egress_adminpb"
	rulespb "github.com/agentydragon/ducktape/agentplane/egress/api/rules/egress_rulespb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/emptypb"
)

type policyFacadeService struct {
	policypb.UnimplementedPolicyServiceServer
	request   *policypb.WatchPolicyBindingsRequest
	admission auth.Admission
}

func (s *policyFacadeService) WatchPolicyBindings(request *policypb.WatchPolicyBindingsRequest, stream grpc.ServerStreamingServer[policypb.WatchPolicyBindingsResponse]) error {
	s.request = request
	var err error
	s.admission, err = auth.Admitted(stream.Context())
	if err != nil {
		return err
	}
	return stream.Send(&policypb.WatchPolicyBindingsResponse{Frame: &policypb.WatchPolicyBindingsResponse_SnapshotComplete{SnapshotComplete: &emptypb.Empty{}}})
}

// policyUpstream serves service behind the generated gateway, as the app's Policy Service facade does.
func policyUpstream(t *testing.T, service policypb.PolicyServiceServer) streamhttp.Upstream {
	t.Helper()
	ca := transporttesting.NewCA(t)
	serverSVID := ca.Issue(t, peertls.PolicyControllerURI)
	serverCredentials, err := listener.ServerCredentialsWithServices(&listenerconfig.Listener{
		Tls:    &listenerconfig.TLS{CertFile: new(serverSVID.CertFile), KeyFile: new(serverSVID.KeyFile)},
		Spiffe: &listenerconfig.SpiffeAuth{CaFile: new(ca.RootFile)},
	}, peertls.PolicyControllerURI)
	if err != nil {
		t.Fatal(err)
	}
	rule, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		t.Fatal(err)
	}
	methods := auth.Methods{
		policypb.PolicyService_WatchPolicyBindings_FullMethodName: rule,
		policypb.PolicyService_DeleteIdentity_FullMethodName:      rule,
	}
	server := grpc.NewServer(append(methods.ServerOptions(time.Second), grpc.Creds(serverCredentials))...)
	policypb.RegisterPolicyServiceServer(server, service)
	address := grpcserver.Serve(t, server)
	return appFacadesForTest(t, address, &appconfig.Settings{
		PolicyServiceTls: transporttesting.ClientTLSConfig(ca.IssueClientTLS(t, peertls.AppURI, peertls.PolicyControllerURI)),
	}).PolicyHTTP
}

func TestGeneratedPolicyFacadeUsesAppSVIDAndSubject(t *testing.T) {
	service := &policyFacadeService{}
	upstream := policyUpstream(t, service)
	request := httptest.NewRequest(http.MethodGet, "/upstream/policy/v1/policy-bindings:watch?subject.namespace=agents&subject.name=alice", nil)
	response := httptest.NewRecorder()
	if err := upstream.ForwardHTTP(response, request, context.Background(), "v1/policy-bindings:watch", ""); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"snapshotComplete"`) {
		t.Fatalf("response = %d %s", response.Code, response.Body.String())
	}
	if service.request.GetSubject().GetNamespace() != "agents" || service.request.GetSubject().GetName() != "alice" {
		t.Fatalf("request = %v", service.request)
	}
	if service.admission != (auth.ServiceAdmission{Caller: auth.ServicePrincipal{SPIFFEID: peertls.AppURI}}) {
		t.Fatalf("admission = %#v", service.admission)
	}
}

func TestGeneratedPolicyFacadeSelectsIdentityBindings(t *testing.T) {
	for _, tc := range []struct {
		query string
		check func(*policypb.WatchPolicyBindingsRequest) bool
	}{
		{"identityUid=00000000-0000-4000-8000-000000000001", func(r *policypb.WatchPolicyBindingsRequest) bool {
			return r.GetIdentityUid() == "00000000-0000-4000-8000-000000000001"
		}},
		{"everyIdentity=true", func(r *policypb.WatchPolicyBindingsRequest) bool { return r.GetEveryIdentity() }},
		{"identityUid=00000000-0000-4000-8000-000000000001&includeEgressDiagnostics=true", func(r *policypb.WatchPolicyBindingsRequest) bool {
			return r.GetIdentityUid() == "00000000-0000-4000-8000-000000000001" && r.GetIncludeEgressDiagnostics()
		}},
	} {
		t.Run(tc.query, func(t *testing.T) {
			service := &policyFacadeService{}
			upstream := policyUpstream(t, service)
			request := httptest.NewRequest(http.MethodGet, "/upstream/policy/v1/policy-bindings:watch?"+tc.query, nil)
			response := httptest.NewRecorder()
			if err := upstream.ForwardHTTP(response, request, context.Background(), "v1/policy-bindings:watch", ""); err != nil {
				t.Fatal(err)
			}
			if response.Code != http.StatusOK || !tc.check(service.request) {
				t.Fatalf("response = %d %s, request = %v", response.Code, response.Body.String(), service.request)
			}
		})
	}
}

type identityDeleteService struct {
	policypb.UnimplementedPolicyServiceServer
	request *policypb.DeleteIdentityRequest
}

func (s *identityDeleteService) DeleteIdentity(_ context.Context, request *policypb.DeleteIdentityRequest) (*policypb.DeleteIdentityResponse, error) {
	s.request = request
	refusal, err := status.New(codes.FailedPrecondition, "Identity is named by PolicyBindings it does not own: standing-grant; and by WorkloadCredentials: fake-workloads/standing-agent").WithDetails(&errdetails.PreconditionFailure{
		Violations: []*errdetails.PreconditionFailure_Violation{
			{Type: "PolicyBinding", Subject: "standing-grant", Description: "names this Identity and is not owned by it"},
			{Type: "WorkloadCredential", Subject: "fake-workloads/standing-agent", Description: "acts as this Identity"},
		},
	})
	if err != nil {
		return nil, err
	}
	return nil, refusal.Err()
}

func TestConnectPreservesIdentityDeleteReferences(t *testing.T) {
	server := connectTestServer(t, policyUpstream(t, &identityDeleteService{}), "")
	client := connect.NewClient[policypb.DeleteIdentityRequest, policypb.DeleteIdentityResponse](server.Client(), server.URL+policypb.PolicyService_DeleteIdentity_FullMethodName)
	_, err := client.CallUnary(t.Context(), connect.NewRequest(&policypb.DeleteIdentityRequest{Uid: "uid-1", ValidateOnly: true}))
	var refusal *connect.Error
	if !errors.As(err, &refusal) || refusal.Code() != connect.CodeFailedPrecondition || len(refusal.Details()) != 1 {
		t.Fatalf("unexpected refusal: %v", err)
	}
	detail, err := refusal.Details()[0].Value()
	if err != nil {
		t.Fatal(err)
	}
	failure, ok := detail.(*errdetails.PreconditionFailure)
	if !ok || len(failure.Violations) != 2 || failure.Violations[0].Subject != "standing-grant" || failure.Violations[1].Subject != "fake-workloads/standing-agent" {
		t.Fatalf("references: %v", detail)
	}
}

// The app's identity page reads what references the identity from this body (frontend/identities/client.ts).
func TestGeneratedPolicyFacadeRelaysIdentityDeleteRefusal(t *testing.T) {
	service := &identityDeleteService{}
	upstream := policyUpstream(t, service)
	request := httptest.NewRequest(http.MethodDelete, "/upstream/policy/v1/identity-uids/uid-1?validateOnly=true", nil)
	response := httptest.NewRecorder()
	if err := upstream.ForwardHTTP(response, request, context.Background(), "v1/identity-uids/uid-1", ""); err != nil {
		t.Fatal(err)
	}
	if service.request.GetNamespace() != "" || service.request.GetName() != "" || service.request.GetUid() != "uid-1" || !service.request.GetValidateOnly() {
		t.Fatalf("request = %v", service.request)
	}
	type violation struct {
		Type    string `json:"type"`
		Subject string `json:"subject"`
	}
	var body struct {
		Code    int `json:"code"`
		Details []struct {
			Type       string      `json:"@type"`
			Violations []violation `json:"violations"`
		} `json:"details"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("response = %d %s: %v", response.Code, response.Body.String(), err)
	}
	if response.Code != http.StatusBadRequest || body.Code != int(codes.FailedPrecondition) || len(body.Details) != 1 ||
		body.Details[0].Type != "type.googleapis.com/google.rpc.PreconditionFailure" ||
		!slices.Equal(body.Details[0].Violations, []violation{{"PolicyBinding", "standing-grant"}, {"WorkloadCredential", "fake-workloads/standing-agent"}}) {
		t.Fatalf("response = %d %s", response.Code, response.Body.String())
	}
}

type egressFacadeService struct {
	egresspb.UnimplementedEgressAdminServer
	authorization  []string
	clientIdentity string
}

func (s *egressFacadeService) WatchCredentials(_ *egresspb.WatchCredentialsRequest, stream grpc.ServerStreamingServer[egresspb.WatchCredentialsResponse]) error {
	s.clientIdentity, _ = peertls.PeerIdentity(stream.Context())
	md, _ := metadata.FromIncomingContext(stream.Context())
	s.authorization = md.Get("authorization")
	return stream.Send(&egresspb.WatchCredentialsResponse{Frame: &egresspb.WatchCredentialsResponse_Snapshot{Snapshot: &egresspb.CredentialSnapshot{Credentials: []*rulespb.Credential{{Name: "github", Uid: "uid", Description: "GitHub access"}}}}})
}

func TestGeneratedEgressFacadeUsesAppSVID(t *testing.T) {
	service := &egressFacadeService{}
	address, tls := appMTLSPeer(t, peertls.EgressProxyURI, func(server *grpc.Server) {
		egresspb.RegisterEgressAdminServer(server, service)
	})
	upstream := appFacadesForTest(t, address, &appconfig.Settings{EgressAdminTls: tls, EgressAdminRequestTimeout: durationpb.New(time.Second)}).EgressHTTP
	request := httptest.NewRequest(http.MethodGet, "/upstream/egress/v1/credentials:watch", nil)
	response := httptest.NewRecorder()
	if err := upstream.ForwardHTTP(response, request, context.Background(), "v1/credentials:watch", ""); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"description":"GitHub access"`) {
		t.Fatalf("response = %d %s", response.Code, response.Body.String())
	}
	if len(service.authorization) != 0 || service.clientIdentity != peertls.AppURI {
		t.Fatalf("authorization=%v peer=%q", service.authorization, service.clientIdentity)
	}
}
