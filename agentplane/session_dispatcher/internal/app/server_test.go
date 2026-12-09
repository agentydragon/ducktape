package app

import (
	"context"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

type dispatcherIdentity struct{}

func (dispatcherIdentity) GetIdentityUID(_ context.Context, name string) (string, bool, error) {
	return "identity-uid", name == "session-owner", nil
}

func TestActionsProfileDoesNotConferGeneralDispatcherAuthority(t *testing.T) {
	c := config{
		DispatcherServiceCallers:        []string{peertls.AppURI},
		DispatcherActionsServiceMethods: []string{dispatcherpb.SessionDispatcher_ChangeModel_FullMethodName},
		DispatcherServiceDelegation: &auth.ServiceDelegationConfig{
			Actors: []auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}},
			Methods: []string{
				dispatcherpb.SessionDispatcher_SubmitInput_FullMethodName,
				dispatcherpb.SessionDispatcher_ChangeModel_FullMethodName,
			},
		},
	}
	methods, err := c.dispatcherMethods(&auth.SVIDResolver{}, dispatcherIdentity{})
	if err != nil {
		t.Fatal(err)
	}
	ca := peertlstesting.NewCA(t)
	serverTLS, err := ca.Issue(t, peertls.SessionDispatcherURI).WorkloadServerTLSConfigWithServices(peertls.SessionDispatcherURI, true)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(append(methods.ServerOptions(0), grpc.Creds(credentials.NewTLS(serverTLS)))...)
	dispatcherpb.RegisterSessionDispatcherServer(server, &dispatcher.Service{DispatcherServices: c.directDispatcherCallers()})
	address := grpcserver.Serve(t, server)
	dial := func(uri string) *grpc.ClientConn {
		t.Helper()
		clientTLS, err := ca.Issue(t, uri).ClientTLSConfig(peertls.SessionDispatcherURI)
		if err != nil {
			t.Fatal(err)
		}
		connection, err := grpc.NewClient(address, grpc.WithNoProxy(), grpc.WithTransportCredentials(credentials.NewTLS(clientTLS)))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = connection.Close() })
		return connection
	}
	actions := dial(peertls.ActionsURI)
	app := dial(peertls.AppURI)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	delegation, err := auth.MarshalDelegation(&delegationpb.Delegation{
		EffectiveCaller: &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{Name: "session-owner", Uid: "identity-uid"}},
		Provenance: &delegationpb.Delegation_Action{Action: &delegationpb.ActionProvenance{
			RequestId: "00000000-0000-4000-8000-000000000001", ExecutionId: "00000000-0000-4000-8000-000000000002",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	delegated := metadata.AppendToOutgoingContext(ctx, auth.DelegationMetadataKey, string(delegation))
	// An admitted call reaches the handler and fails validation on the empty request.
	for _, test := range []struct {
		ctx    context.Context
		client *grpc.ClientConn
		method string
		want   codes.Code
	}{
		{ctx, actions, dispatcherpb.SessionDispatcher_ChangeModel_FullMethodName, codes.InvalidArgument},
		{ctx, actions, dispatcherpb.SessionDispatcher_ChangeReasoningEffort_FullMethodName, codes.PermissionDenied},
		{ctx, actions, dispatcherpb.SessionDispatcher_SubmitInput_FullMethodName, codes.PermissionDenied},
		{ctx, actions, dispatcherpb.SessionDispatcher_GetSession_FullMethodName, codes.PermissionDenied},
		{ctx, actions, dispatcherpb.SessionDispatcher_CreateSession_FullMethodName, codes.PermissionDenied},
		{ctx, actions, dispatcherpb.SessionDispatcher_ReadMailbox_FullMethodName, codes.PermissionDenied},
		{ctx, app, dispatcherpb.SessionDispatcher_ChangeModel_FullMethodName, codes.InvalidArgument},
		{ctx, app, dispatcherpb.SessionDispatcher_SubmitInput_FullMethodName, codes.InvalidArgument},
		{delegated, actions, dispatcherpb.SessionDispatcher_ChangeModel_FullMethodName, codes.InvalidArgument},
		{delegated, actions, dispatcherpb.SessionDispatcher_SubmitInput_FullMethodName, codes.InvalidArgument},
	} {
		if err := test.client.Invoke(test.ctx, test.method, &emptypb.Empty{}, &emptypb.Empty{}); status.Code(err) != test.want {
			t.Errorf("%s = %v, want %s", test.method, err, test.want)
		}
	}
}
