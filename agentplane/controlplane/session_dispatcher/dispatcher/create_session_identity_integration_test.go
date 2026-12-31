package dispatcher

import (
	"errors"
	"testing"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/grpc/requestvalidation"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/util/sets"
)

func createSessionIdentityFixture(t *testing.T) (*Service, *store.Store, EnvironmentSnapshot, *identitypb.Identity) {
	t.Helper()
	queueStore := testStore(t, 3)
	runsAs := &identitypb.Identity{Name: "runs-as-identity", Uid: uuid.NewString()}
	environment := EnvironmentSnapshot{Name: "identity-target", UID: uuid.NewString()}
	service := &Service{IdentityNames: identityNames(runsAs), Store: queueStore, DispatcherServices: sets.New(peertls.AppURI), Environments: &authorityInventory{snapshot: environment, identity: runsAs}}
	return service, queueStore, environment, runsAs
}

func createSessionValidationClient(t *testing.T, service *Service) dispatcherpb.SessionDispatcherServiceClient {
	t.Helper()
	server := grpc.NewServer(requestvalidation.ServerOptions()...)
	dispatcherpb.RegisterSessionDispatcherServiceServer(server, service)
	return dispatcherpb.NewSessionDispatcherServiceClient(grpcserver.ConnectInMemory(t, server))
}

func TestCreateSessionRequiresIdentityUID(t *testing.T) {
	service, queueStore, environment, runsAs := createSessionIdentityFixture(t)
	client := createSessionValidationClient(t, service)
	for name, uid := range map[string]*string{
		"omitted": nil,
		"empty":   new(""),
	} {
		t.Run(name, func(t *testing.T) {
			request := nativeCreateRequest(uuid.NewString(), environment.UID, runsAs)
			request.IdentityUid = uid
			if _, err := client.CreateSession(t.Context(), request); status.Code(err) != codes.InvalidArgument {
				t.Fatalf("CreateSession with %s Identity UID = %v, want InvalidArgument", name, err)
			}
			if _, err := queueStore.GetSession(t.Context(), request.GetSessionId()); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("rejected CreateSession left a Session row: %v", err)
			}
		})
	}
}

func TestCreateSessionRejectsAnIdentityTheEnvironmentDoesNotRunAs(t *testing.T) {
	ctx := admitted(t)
	service, queueStore, environment, runsAs := createSessionIdentityFixture(t)
	for name, identity := range map[string]*identitypb.Identity{
		"same name, different UID": {Name: runsAs.GetName(), Uid: uuid.NewString()},
		"different name and UID":   {Name: "another-identity", Uid: uuid.NewString()},
	} {
		t.Run(name, func(t *testing.T) {
			request := nativeCreateRequest(uuid.NewString(), environment.UID, identity)
			if _, err := service.CreateSession(ctx, request); status.Code(err) != codes.FailedPrecondition {
				t.Fatalf("CreateSession naming Identity %v = %v, want FailedPrecondition", identity, err)
			}
			if _, err := queueStore.GetSession(ctx, request.GetSessionId()); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("rejected CreateSession left a Session row: %v", err)
			}
		})
	}
}

func TestCreateSessionRetryMustNameTheSameIdentity(t *testing.T) {
	ctx := admitted(t)
	service, queueStore, environment, runsAs := createSessionIdentityFixture(t)
	request := nativeCreateRequest(uuid.NewString(), environment.UID, runsAs)
	first, err := service.CreateSession(ctx, request)
	if err != nil || !proto.Equal(first.GetSession().GetIdentity(), runsAs) {
		t.Fatalf("CreateSession = %v, %v; want a Session executing as %v", first, err, runsAs)
	}
	again, err := service.CreateSession(ctx, proto.CloneOf(request))
	if err != nil || !proto.Equal(first, again) {
		t.Fatalf("retry with the same Identity UID = %v, %v; want the same Session %v", again, err, first)
	}
	for name, identity := range map[string]*identitypb.Identity{
		"same name, different UID": {Name: runsAs.GetName(), Uid: uuid.NewString()},
	} {
		retry := proto.CloneOf(request)
		retry.IdentityUid = new(identity.GetUid())
		if _, err := service.CreateSession(ctx, retry); status.Code(err) != codes.AlreadyExists {
			t.Fatalf("retry naming Identity (%s) = %v, want AlreadyExists", name, err)
		}
	}
	stored, err := queueStore.GetSession(ctx, request.GetSessionId())
	if err != nil || !store.SameIdentity(stored.ExecutionIdentity, runsAs) {
		t.Fatalf("stored Session after conflicting retries = %v, %v; want it unchanged", stored, err)
	}
}

func TestCreateSessionByUID(t *testing.T) {
	ctx := admitted(t)
	service, _, environment, _ := createSessionIdentityFixture(t)
	service.Environments, service.IdentityNames = testCatalog{environment: environment}, identityNames(testExecutionIdentity())
	request := nativeCreateRequest(uuid.NewString(), environment.UID, &identitypb.Identity{Uid: testExecutionIdentity().GetUid()})
	opened, err := service.CreateSession(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(opened.GetSession().GetIdentity(), testExecutionIdentity()) {
		t.Fatalf("execution identity: %v", opened)
	}
}
