package dispatcher

import (
	"context"
	"testing"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcherconfig"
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
	request.Spec = centralActivitySpec(environment.UID)
	service.CentralTarget = &dispatcherconfig.CentralSampler{Target: proto.String("fixture-sampler:8080")}
	service.CheckSamplerMidRequestInput = func(context.Context) error { return nil }
	request.Options = &dispatcherpb.SessionOptions{MidRequestInput: dispatcherpb.SessionOptions_MID_REQUEST_INPUT_CUT}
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
	replayed, err := service.CreateSession(ctx, retry)
	if err != nil {
		t.Fatal(err)
	}
	requireOptions(replayed.GetSession())
	changedRetry := proto.CloneOf(retry)
	changedRetry.Options = nil
	if _, err := service.CreateSession(ctx, changedRetry); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("CreateSession replay without the original CUT option: %v", err)
	}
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
	update.Options = &dispatcherpb.SessionOptions{MidRequestInput: dispatcherpb.SessionOptions_MID_REQUEST_INPUT_WAIT}
	update.UpdateMask = &fieldmaskpb.FieldMask{Paths: []string{"mid_request_input"}}
	service.CheckSamplerMidRequestInput = func(context.Context) error {
		return status.Error(codes.FailedPrecondition, "fixture host refuses the option")
	}
	if _, err := service.UpdateSessionOptions(ctx, update); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("host refusal was lost: %v", err)
	}
	refused, err := queueStore.GetSession(ctx, id)
	if err != nil || refused.Version != after.Version || !proto.Equal(refused.Options, after.Options) {
		t.Fatalf("host refusal changed the Session: %v, %v", refused, err)
	}
	service.CheckSamplerMidRequestInput = func(ctx context.Context) error {
		// The capability RPC can wait on the host without preventing writers from
		// taking the Session lock. NOWAIT makes a regression fail immediately.
		var sessionID string
		return queueStore.DB.QueryRowContext(ctx, "SELECT session_id FROM session_record WHERE session_id = $1 FOR UPDATE NOWAIT", id).Scan(&sessionID)
	}
	result, err = service.UpdateSessionOptions(ctx, update)
	if err != nil || !proto.Equal(result.GetSession().GetOptions(), update.Options) {
		t.Fatalf("UpdateSessionOptions did not store WAIT: %v, %v", result, err)
	}
	if update := receiveSessionWatchFrame(t, watch).GetSession(); update.GetOptions().GetMidRequestInput() != dispatcherpb.SessionOptions_MID_REQUEST_INPUT_WAIT {
		t.Fatalf("watch did not publish WAIT: %v", update)
	}
	replayed, err = service.CreateSession(ctx, retry)
	if err != nil || !proto.Equal(replayed.GetSession().GetOptions(), update.Options) {
		t.Fatalf("CreateSession replay did not retain the current options: %v, %v", replayed, err)
	}
	changedRetry.Options = update.Options
	if _, err := service.CreateSession(ctx, changedRetry); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("CreateSession replay with the current rather than original options: %v", err)
	}
	update.Options = &dispatcherpb.SessionOptions{MidRequestInput: 99}
	if _, err := service.UpdateSessionOptions(ctx, update); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("UpdateSessionOptions accepted an unknown mode: %v", err)
	}
	update.Options = &dispatcherpb.SessionOptions{}
	result, err = service.UpdateSessionOptions(ctx, update)
	if err != nil || !proto.Equal(result.GetSession().GetOptions(), update.Options) {
		t.Fatalf("UpdateSessionOptions did not reset the mode: %v, %v", result, err)
	}
	if replayed, err := service.CreateSession(ctx, retry); err != nil || !proto.Equal(replayed.GetSession().GetOptions(), update.Options) {
		t.Fatalf("CreateSession replay lost the original request after a second update: %v, %v", replayed, err)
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
	request.Spec = centralActivitySpec(environment.UID)
	if _, err := peers.component.CreateSession(ctx, request); err != nil {
		t.Fatal(err)
	}
	original := proto.CloneOf(request)
	if _, err := peers.sameNamedIdentity.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: id}); err != nil {
		t.Fatalf("fixture Identity cannot read its own Session: %v", err)
	}
	read := &dispatcherpb.ReadSessionOptionsRequest{SessionId: id}
	actual, err := peers.sampler.ReadSessionOptions(ctx, read)
	if err != nil || actual.GetOptions().GetMidRequestInput() != dispatcherpb.SessionOptions_MID_REQUEST_INPUT_UNSPECIFIED {
		t.Fatalf("Sampler read initial options: %v, %v", actual, err)
	}
	if _, err := peers.component.ReadSessionOptions(ctx, read); status.Code(err) != codes.PermissionDenied {
		t.Errorf("operator sampling options read = %v, want PermissionDenied", err)
	}
	if _, err := peers.sameNamedIdentity.ReadSessionOptions(ctx, read); status.Code(err) != codes.Unauthenticated {
		t.Errorf("Identity owner sampling options read = %v, want Unauthenticated", err)
	}
	request.Options = &dispatcherpb.SessionOptions{MidRequestInput: dispatcherpb.SessionOptions_MID_REQUEST_INPUT_CUT}
	if _, err := peers.component.UpdateSessionOptions(ctx, &dispatcherpb.UpdateSessionOptionsRequest{
		SessionId: id, Options: request.Options, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"mid_request_input"}},
	}); err != nil {
		t.Fatal(err)
	}
	actual, err = peers.sampler.ReadSessionOptions(ctx, read)
	if err != nil || actual.GetOptions().GetMidRequestInput() != dispatcherpb.SessionOptions_MID_REQUEST_INPUT_CUT {
		t.Fatalf("Sampler did not see the operator's update: %v, %v", actual, err)
	}
	if _, err := peers.component.CreateSession(ctx, original); err != nil {
		t.Fatalf("CreateSession replay with originally unset options: %v", err)
	}
	if _, err := peers.component.CreateSession(ctx, request); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("CreateSession replay with the current CUT option: %v", err)
	}
	if _, err := peers.sameNamedIdentity.CreateSession(ctx, request); status.Code(err) != codes.PermissionDenied {
		t.Errorf("workload CreateSession with options = %v, want PermissionDenied", err)
	}
	_, err = peers.sameNamedIdentity.UpdateSessionOptions(ctx, &dispatcherpb.UpdateSessionOptionsRequest{
		SessionId: id, Options: &dispatcherpb.SessionOptions{}, UpdateMask: &fieldmaskpb.FieldMask{},
	})
	if status.Code(err) != codes.PermissionDenied {
		t.Errorf("workload UpdateSessionOptions = %v, want PermissionDenied", err)
	}
}

func TestCodexSessionRefusesExplicitSamplingOptionsBeforeWriting(t *testing.T) {
	queue, databaseURL := testStoreWithURL(t, 3)
	ctx := admitted(t)
	service := sessionWatchService(queue, sessionWatchHub(t, databaseURL, "codex-options-watch"))
	environment := EnvironmentSnapshot{Name: "codex-options-environment", UID: uuid.NewString()}
	service.Environments = testCatalog{environment: environment}
	id := uuid.NewString()
	request := nativeCreateRequest(id, environment.UID, testExecutionIdentity())
	for _, mode := range []dispatcherpb.SessionOptions_MidRequestInput{
		dispatcherpb.SessionOptions_MID_REQUEST_INPUT_WAIT, dispatcherpb.SessionOptions_MID_REQUEST_INPUT_CUT,
	} {
		request.Options = &dispatcherpb.SessionOptions{MidRequestInput: mode}
		if _, err := service.CreateSession(ctx, request); status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("Codex accepted explicit %v at creation: %v", mode, err)
		}
		if _, err := service.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: id}); status.Code(err) != codes.NotFound {
			t.Fatalf("refused creation left a Session record: %v", err)
		}
	}
	request.Options = &dispatcherpb.SessionOptions{}
	if _, err := service.CreateSession(ctx, request); err != nil {
		t.Fatalf("Codex refused unset options: %v", err)
	}
	before, err := queue.GetSession(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	mask := &fieldmaskpb.FieldMask{Paths: []string{"mid_request_input"}}
	for _, mode := range []dispatcherpb.SessionOptions_MidRequestInput{
		dispatcherpb.SessionOptions_MID_REQUEST_INPUT_WAIT, dispatcherpb.SessionOptions_MID_REQUEST_INPUT_CUT,
	} {
		opts := &dispatcherpb.SessionOptions{MidRequestInput: mode}
		if _, err := service.UpdateSessionOptions(ctx, &dispatcherpb.UpdateSessionOptionsRequest{
			SessionId: id, Options: opts, UpdateMask: mask,
		}); status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("Codex accepted explicit %v as an update: %v", mode, err)
		}
		after, err := queue.GetSession(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(before.Options, after.Options) || before.Version != after.Version {
			t.Fatalf("refused update changed Session options or version: before=%v after=%v", before.Options, after.Options)
		}
	}
	if _, err := service.UpdateSessionOptions(ctx, &dispatcherpb.UpdateSessionOptionsRequest{
		SessionId: id, Options: &dispatcherpb.SessionOptions{}, UpdateMask: mask,
	}); err != nil {
		t.Fatalf("Codex refused an unset update: %v", err)
	}
}
