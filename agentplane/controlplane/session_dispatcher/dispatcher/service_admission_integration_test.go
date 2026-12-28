package dispatcher

import (
	"context"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/access"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/util/sets"
)

type serviceIdentityReader map[string]string

func (r serviceIdentityReader) GetIdentityUID(_ context.Context, name string) (string, bool, error) {
	uid, ok := r[name]
	return uid, ok, nil
}

func (r serviceIdentityReader) GetIdentityName(_ context.Context, uid string) (string, bool, error) {
	for name, current := range r {
		if current == uid {
			return name, true, nil
		}
	}
	return "", false, nil
}

func TestServiceActorsRetainSeparateProofAndIdentityScope(t *testing.T) {
	owner := &identitypb.Identity{Name: "owner", Uid: uuid.NewString()}
	other := &identitypb.Identity{Name: "other", Uid: uuid.NewString()}
	queueStore := testStore(t, 10)
	environment := EnvironmentSnapshot{Name: "service-target", UID: uuid.NewString()}
	inventory := &authorityInventory{snapshot: environment, identity: owner}
	seed := func(identity *identitypb.Identity) string {
		t.Helper()
		id := uuid.NewString()
		spec := &sessionpb.SessionSpec{}
		_, err := createSessionForCaller(queueStore, t.Context(), id, environment.Name, environment.UID, spec, nil, identity, store.ServiceCaller{SPIFFEID: peertls.AppURI})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	owned, foreign := seed(owner), seed(other)
	row, err := queueStore.GetSession(t.Context(), owned)
	if err != nil {
		t.Fatal(err)
	}
	if attribution, ok := row.Attribution.(*store.ServiceAttribution); !ok || attribution.ActorSPIFFEID != peertls.AppURI || attribution.Identity != nil {
		t.Fatalf("service creator attribution: %#v", row.Attribution)
	}
	rule, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		t.Fatal(err)
	}
	methods := Methods(rule)
	methods, err = methods.WithServiceDelegation([]string{dispatcherpb.SessionDispatcherService_SubmitInput_FullMethodName, dispatcherpb.SessionDispatcherService_GetSession_FullMethodName, dispatcherpb.SessionDispatcherService_CreateSession_FullMethodName}, []auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}}, serviceIdentityReader{owner.Name: owner.Uid, other.Name: other.Uid})
	if err != nil {
		t.Fatal(err)
	}
	rules := access.NewIndex()
	rules.PutIdentity(auth.Identity{Name: owner.Name, UID: owner.Uid})
	connection := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.SessionDispatcherURI, methods, func(server *grpc.Server) {
		dispatcherpb.RegisterSessionDispatcherServiceServer(server, &Service{Store: queueStore, Environments: inventory, DispatcherServices: sets.New(peertls.AppURI), SessionRules: createRules(owner), EnvironmentRules: rules, PolicyReady: func() error { return nil }})
	}, peertls.AppURI, peertls.ActionsURI, peertls.SessionDispatcherURI)
	client := func(serviceID string) dispatcherpb.SessionDispatcherServiceClient {
		t.Helper()
		return dispatcherpb.NewSessionDispatcherServiceClient(grpcmethods.AsCaller(connection, serviceID))
	}
	app, actions, denied := client(peertls.AppURI), client(peertls.ActionsURI), client(peertls.SessionDispatcherURI)
	if _, err := app.GetSession(t.Context(), &dispatcherpb.GetSessionRequest{SessionId: foreign}); err != nil {
		t.Fatalf("direct component read: %v", err)
	}
	if _, err := denied.GetSession(t.Context(), &dispatcherpb.GetSessionRequest{SessionId: owned}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("unlisted combined Gateway service read: %v", err)
	}
	action := &delegationpb.ActionProvenance{RequestId: uuid.NewString(), ExecutionId: uuid.NewString()}
	envelope := &delegationpb.Delegation{EffectiveCaller: &delegationpb.Delegation_Identity{Identity: owner}, Provenance: &delegationpb.Delegation_Action{Action: action}}
	encoded, err := auth.MarshalDelegation(envelope)
	if err != nil {
		t.Fatal(err)
	}
	delegated := metadata.NewOutgoingContext(t.Context(), metadata.Pairs(auth.DelegationMetadataKey, string(encoded)))
	commandID := uuid.NewString()
	if _, err := actions.SubmitInput(delegated, &dispatcherpb.SubmitInputRequest{CommandId: commandID, SessionId: owned, Text: "delegated service"}); err != nil {
		t.Fatal(err)
	}
	queued, err := queueStore.GetDispatch(t.Context(), commandID)
	if err != nil {
		t.Fatal(err)
	}
	attribution, ok := queued.Attribution.(*store.ServiceAttribution)
	if !ok || attribution.ActorSPIFFEID != peertls.ActionsURI || !store.SameIdentity(attribution.Identity, owner) || attribution.Action.RequestID != action.RequestId {
		t.Fatalf("delegated service proof: %#v", queued.Attribution)
	}
	if wake, _ := store.WakeRequest(queued.Attribution); wake.GetServiceSpiffeId() != peertls.ActionsURI {
		t.Fatalf("Action attribution did not use the Actions wake broker: %v", wake)
	}
	if _, err := actions.GetSession(delegated, &dispatcherpb.GetSessionRequest{SessionId: foreign}); status.Code(err) != codes.NotFound {
		t.Fatalf("delegator inherited component authority: %v", err)
	}
	if _, err := actions.CreateSession(delegated, nativeCreateRequest(uuid.NewString(), environment.UID, owner)); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("ungranted delegated lifecycle: %v", err)
	}
	appRequest := nativeCreateRequest(uuid.NewString(), environment.UID, owner)
	for range 2 {
		if _, err := app.CreateSession(t.Context(), appRequest); err != nil {
			t.Fatalf("direct service native creation/receipt: %v", err)
		}
	}
	addEnvironmentGrant(rules, "service-bind-session", auth.Identity{Name: owner.Name, UID: owner.Uid}, resourcepb.EnvironmentAccess_OPERATION_BIND_SESSION, &resourcepb.EnvironmentSelector{
		BoundIdentity: &resourcepb.BoundIdentitySelector{Self: true},
	}, nil)
	request := nativeCreateRequest(uuid.NewString(), environment.UID, owner)
	if _, err := actions.CreateSession(delegated, request); err != nil {
		t.Fatalf("granted service-delegated native creation: %v", err)
	}
	created, err := queueStore.GetSession(t.Context(), request.SessionId)
	if err != nil {
		t.Fatal(err)
	}
	creator, ok := created.Attribution.(*store.ServiceAttribution)
	if !ok || creator.ActorSPIFFEID != peertls.ActionsURI || !store.SameIdentity(creator.Identity, owner) || creator.Action.RequestID != action.RequestId {
		t.Fatalf("service-delegated creator proof: %#v", created.Attribution)
	}
	rules.DeleteBinding("service-bind-session")
	if _, err := actions.CreateSession(delegated, request); err != nil {
		t.Fatalf("service-delegated receipt after grant revocation: %v", err)
	}
	ambiguous := metadata.AppendToOutgoingContext(delegated, "authorization", "Bearer legacy")
	if _, err := actions.GetSession(ambiguous, &dispatcherpb.GetSessionRequest{SessionId: owned}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("bearer fallback: %v", err)
	}
}

// Sessions and Dispatches written before service and Identity attribution carry only the retired
// ServiceAccount columns. They read as unattributed rather than failing every read that meets them.
func TestUnattributedRowsStayReadable(t *testing.T) {
	ctx := admitted(t)
	queueStore, databaseURL := testStoreWithURL(t, 3)
	const sessionID, commandID, environmentName = "test-legacy-session", "test-legacy-command", "test-legacy-sandbox"
	if _, err := enqueueWithSession(t, queueStore, ctx, sessionID, environmentName, environmentUID, input(commandID, "test legacy input")); err != nil {
		t.Fatal(err)
	}
	if _, err := queueStore.DB.ExecContext(ctx, `UPDATE session SET service_spiffe_id=NULL WHERE session_id=$1`, sessionID); err != nil {
		t.Fatal("seed unattributed Session:", err)
	}
	if _, err := queueStore.DB.ExecContext(ctx, `UPDATE dispatch SET service_spiffe_id=NULL WHERE command_id=$1`, commandID); err != nil {
		t.Fatal("seed unattributed Dispatch:", err)
	}
	if row, err := queueStore.GetSession(ctx, sessionID); err != nil || row.Attribution != nil {
		t.Fatalf("store read legacy Session: %+v %v", row, err)
	}
	if row, err := queueStore.GetDispatch(ctx, commandID); err != nil || row.Attribution != nil {
		t.Fatalf("store read legacy Dispatch: %+v %v", row, err)
	}

	service := &Service{Store: queueStore, DispatcherServices: sets.New(peertls.AppURI)}
	if got, err := service.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: sessionID}); err != nil || got.GetSession().GetSessionId() != sessionID {
		t.Fatalf("GetSession: %v, %v", got, err)
	}
	if got, err := service.ListSessions(ctx, &dispatcherpb.ListSessionsRequest{}); err != nil || len(got.GetSessions()) != 1 || got.GetSessions()[0].GetSessionId() != sessionID {
		t.Fatalf("ListSessions: %v, %v", got, err)
	}
	if got, err := service.GetDispatch(ctx, &dispatcherpb.GetDispatchRequest{CommandId: commandID}); err != nil || got.GetDispatch().GetCommandId() != commandID {
		t.Fatalf("GetDispatch: %v, %v", got, err)
	}
	if got, err := service.ListDispatches(ctx, &dispatcherpb.ListDispatchesRequest{Filter: testSessionDispatchFilter(sessionID)}); err != nil || len(got.GetDispatches()) != 1 || got.GetDispatches()[0].GetCommandId() != commandID {
		t.Fatalf("ListDispatches: %v, %v", got, err)
	}
	if got, err := service.ListSessionDispatches(ctx, &dispatcherpb.ListSessionDispatchesRequest{SessionId: sessionID}); err != nil || len(got.GetDispatches()) != 1 || got.GetDispatches()[0].GetCommandId() != commandID {
		t.Fatalf("ListSessionDispatches: %v, %v", got, err)
	}
	watch := startVersionWatch(t, ctx, queueStore, testwakeups.NewHub(t, databaseURL, store.NotifyChannel), testSessionDispatchFilter(sessionID), "")
	if got := watch.next(t).GetDispatch(); got.GetCommandId() != commandID {
		t.Fatalf("WatchDispatches snapshot = %v, want %s", got, commandID)
	}
	if watch.next(t).GetCaughtUp() == nil {
		t.Fatal("WatchDispatches did not finish its snapshot")
	}
	watch.stop(t)
}
