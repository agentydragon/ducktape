package server

import (
	"context"
	"errors"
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
	"google.golang.org/protobuf/encoding/protojson"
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

// policyUpstream uses App's Connect proxy with the Policy Service peer credentials.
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

func TestPolicyConnectFacadeUsesAppSVIDAndSubject(t *testing.T) {
	service := &policyFacadeService{}
	server := connectTestServer(t, policyUpstream(t, service), "")
	client := connect.NewClient[policypb.WatchPolicyBindingsRequest, policypb.WatchPolicyBindingsResponse](
		server.Client(), server.URL+policypb.PolicyService_WatchPolicyBindings_FullMethodName,
	)
	var message policypb.WatchPolicyBindingsRequest
	if err := protojson.Unmarshal([]byte(`{"subject":{"namespace":"agents","name":"alice"}}`), &message); err != nil {
		t.Fatal(err)
	}
	request := connect.NewRequest(&message)
	stream, err := client.CallServerStream(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if !stream.Receive() || stream.Msg().GetSnapshotComplete() == nil {
		t.Fatalf("policy watch response = %v, err = %v", stream.Msg(), stream.Err())
	}
	if service.request.GetSubject().GetNamespace() != "agents" || service.request.GetSubject().GetName() != "alice" {
		t.Fatalf("request = %v", service.request)
	}
	if service.admission != (auth.ServiceAdmission{Caller: auth.ServicePrincipal{SPIFFEID: peertls.AppURI}}) {
		t.Fatalf("admission = %#v", service.admission)
	}
}

func TestPolicyConnectFacadeSelectsIdentityBindings(t *testing.T) {
	for _, tc := range []struct {
		name  string
		json  string
		check func(*policypb.WatchPolicyBindingsRequest) bool
	}{
		{"identity uid", `{"identityUid":"00000000-0000-4000-8000-000000000001"}`, func(r *policypb.WatchPolicyBindingsRequest) bool {
			return r.GetIdentityUid() == "00000000-0000-4000-8000-000000000001"
		}},
		{"every identity", `{"everyIdentity":true}`, func(r *policypb.WatchPolicyBindingsRequest) bool { return r.GetEveryIdentity() }},
		{"identity uid and diagnostics", `{"identityUid":"00000000-0000-4000-8000-000000000001","includeEgressDiagnostics":true}`, func(r *policypb.WatchPolicyBindingsRequest) bool {
			return r.GetIdentityUid() == "00000000-0000-4000-8000-000000000001" && r.GetIncludeEgressDiagnostics()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := &policyFacadeService{}
			server := connectTestServer(t, policyUpstream(t, service), "")
			client := connect.NewClient[policypb.WatchPolicyBindingsRequest, policypb.WatchPolicyBindingsResponse](
				server.Client(), server.URL+policypb.PolicyService_WatchPolicyBindings_FullMethodName,
			)
			var message policypb.WatchPolicyBindingsRequest
			if err := protojson.Unmarshal([]byte(tc.json), &message); err != nil {
				t.Fatal(err)
			}
			stream, err := client.CallServerStream(t.Context(), connect.NewRequest(&message))
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			if !stream.Receive() || !tc.check(service.request) {
				t.Fatalf("request = %v; stream error = %v", service.request, stream.Err())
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
	service := &identityDeleteService{}
	server := connectTestServer(t, policyUpstream(t, service), "")
	client := connect.NewClient[policypb.DeleteIdentityRequest, policypb.DeleteIdentityResponse](server.Client(), server.URL+policypb.PolicyService_DeleteIdentity_FullMethodName)
	_, err := client.CallUnary(t.Context(), connect.NewRequest(&policypb.DeleteIdentityRequest{Uid: "uid-1", ValidateOnly: true}))
	if service.request.GetUid() != "uid-1" || !service.request.GetValidateOnly() {
		t.Fatalf("delete request = %v", service.request)
	}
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
	server := connectTestServer(t, upstream, "")
	client := connect.NewClient[egresspb.WatchCredentialsRequest, egresspb.WatchCredentialsResponse](
		server.Client(), server.URL+egresspb.EgressAdmin_WatchCredentials_FullMethodName,
	)
	stream, err := client.CallServerStream(t.Context(), connect.NewRequest(&egresspb.WatchCredentialsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if !stream.Receive() || len(stream.Msg().GetSnapshot().GetCredentials()) != 1 || stream.Msg().GetSnapshot().GetCredentials()[0].GetDescription() != "GitHub access" {
		t.Fatalf("credentials = %v, stream error = %v", stream.Msg(), stream.Err())
	}
	if len(service.authorization) != 0 || service.clientIdentity != peertls.AppURI {
		t.Fatalf("authorization=%v peer=%q", service.authorization, service.clientIdentity)
	}
}
