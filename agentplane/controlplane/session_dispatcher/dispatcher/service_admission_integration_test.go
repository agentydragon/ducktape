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
		_, err := createSessionForCaller(queueStore, t.Context(), id, environment.UID, spec, nil, identity, store.ServiceCaller{SPIFFEID: peertls.AppURI})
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
	rules.PutIdentity(owner.Uid)
	connection := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.SessionDispatcherURI, methods, func(server *grpc.Server) {
		dispatcherpb.RegisterSessionDispatcherServiceServer(server, &Service{IdentityNames: identityNames(testExecutionIdentity()), Store: queueStore, Environments: inventory, DispatcherServices: sets.New(peertls.AppURI), SessionRules: createRules(owner), EnvironmentRules: rules, PolicyReady: func() error { return nil }})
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
	if wake := store.WakeRequest(queued.Attribution); wake.GetServiceSpiffeId() != peertls.ActionsURI {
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

// Every Session and Dispatch names its creator or actor, so a read refuses a row that names neither.
func TestUnattributedRowsAreRefused(t *testing.T) {
	ctx := admitted(t)
	queueStore := testStore(t, 3)
	const sessionID, commandID = "test-unattributed-session", "test-unattributed-command"
	if _, err := enqueueWithSession(t, queueStore, ctx, sessionID, environmentUID, input(commandID, "test input")); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"session_record", "dispatch_record"} {
		if _, err := queueStore.DB.ExecContext(ctx, `UPDATE `+table+` SET service_spiffe_id=NULL WHERE session_id=$1`, sessionID); err != nil {
			t.Fatalf("seed unattributed %s: %v", table, err)
		}
	}
	if row, err := queueStore.GetSession(ctx, sessionID); err == nil {
		t.Fatalf("read unattributed Session: %+v", row)
	}
	if row, err := queueStore.GetDispatch(ctx, commandID); err == nil {
		t.Fatalf("read unattributed Dispatch: %+v", row)
	}
}
