package dispatcher

import (
	"testing"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

func TestSessionOptionsAreOnTheDurableSessionAndWatch(t *testing.T) {
	queueStore, databaseURL := testStoreWithURL(t, 3)
	ctx := admitted(t)
	service := sessionWatchService(queueStore, sessionWatchHub(t, databaseURL, "options-watch"))
	environment := EnvironmentSnapshot{Name: "options-environment", UID: uuid.NewString()}
	service.Environments = testCatalog{environment: environment}
	id := uuid.NewString()
	request := nativeCreateRequest(id, environment.UID, testExecutionIdentity())
	request.Options = &dispatcherpb.SessionOptions{}
	created, err := service.CreateSession(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	requireOptions := func(session *dispatcherpb.Session) {
		t.Helper()
		if session.GetSessionId() != id || !proto.Equal(session.GetOptions(), request.Options) {
			t.Fatalf("Session %v did not carry its options", session)
		}
	}
	requireOptions(created.GetSession())
	retry := proto.CloneOf(request)
	retry.Options = nil
	replayed, err := service.CreateSession(ctx, retry)
	if err != nil {
		t.Fatal(err)
	}
	requireOptions(replayed.GetSession())
	read, err := service.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: id})
	if err != nil {
		t.Fatal(err)
	}
	requireOptions(read.GetSession())
	watch := startSessionWatch(t, service, ctx, "")
	requireOptions(receiveSessionWatchFrame(t, watch).GetSession())
	receiveCaughtUp(t, watch)

	before, err := queueStore.GetSession(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	update := &dispatcherpb.UpdateSessionOptionsRequest{SessionId: id, Options: request.Options, UpdateMask: &fieldmaskpb.FieldMask{}}
	result, err := service.UpdateSessionOptions(ctx, update)
	if err != nil {
		t.Fatal(err)
	}
	requireOptions(result.GetSession())
	for _, path := range []string{"missing_option", "nested.path", "*"} {
		update.UpdateMask.Paths = []string{path}
		if _, err := service.UpdateSessionOptions(ctx, update); status.Code(err) != codes.InvalidArgument {
			t.Errorf("UpdateSessionOptions mask %q = %v, want InvalidArgument", path, err)
		}
	}
	update.UpdateMask = nil
	if _, err := service.UpdateSessionOptions(ctx, update); status.Code(err) != codes.InvalidArgument {
		t.Errorf("UpdateSessionOptions without a mask = %v, want InvalidArgument", err)
	}
	after, err := queueStore.GetSession(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if after.Version != before.Version {
		t.Fatalf("empty or rejected updates changed Session version from %d to %d", before.Version, after.Version)
	}
	update.SessionId, update.UpdateMask = uuid.NewString(), &fieldmaskpb.FieldMask{}
	if _, err := service.UpdateSessionOptions(ctx, update); status.Code(err) != codes.NotFound {
		t.Errorf("UpdateSessionOptions on an absent Session = %v, want NotFound", err)
	}
}

func TestWorkloadCannotSetOptionsOnItsOwnSession(t *testing.T) {
	queueStore, databaseURL := testStoreWithURL(t, 3)
	environment := EnvironmentSnapshot{Name: "options-owner-environment", UID: uuid.NewString()}
	inventory := &authorityInventory{snapshot: environment}
	peers := authorityClients(t, queueStore, inventory, sessionWatchHub(t, databaseURL, "options-owner-watch"))
	inventory.identity = peers.owner
	id := uuid.NewString()
	ctx := authoritySVIDContext(t)
	request := nativeCreateRequest(id, environment.UID, peers.owner)
	if _, err := peers.component.CreateSession(ctx, request); err != nil {
		t.Fatal(err)
	}
	if _, err := peers.sameNamedIdentity.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: id}); err != nil {
		t.Fatalf("fixture Identity cannot read its own Session: %v", err)
	}
	request.Options = &dispatcherpb.SessionOptions{}
	if _, err := peers.sameNamedIdentity.CreateSession(ctx, request); status.Code(err) != codes.PermissionDenied {
		t.Errorf("workload CreateSession with options = %v, want PermissionDenied", err)
	}
	_, err := peers.sameNamedIdentity.UpdateSessionOptions(ctx, &dispatcherpb.UpdateSessionOptionsRequest{
		SessionId: id, Options: &dispatcherpb.SessionOptions{}, UpdateMask: &fieldmaskpb.FieldMask{},
	})
	if status.Code(err) != codes.Unauthenticated {
		t.Errorf("workload UpdateSessionOptions = %v, want Unauthenticated", err)
	}
}
