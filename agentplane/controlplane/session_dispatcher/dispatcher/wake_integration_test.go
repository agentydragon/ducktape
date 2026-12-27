package dispatcher

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	environmentlifecyclepb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// sameWakeCaller reports whether Environments was asked to wake for want's requester.
func sameWakeCaller(got, want *environmentpb.WakeEnvironmentRequest) bool {
	return proto.Equal(&environmentpb.WakeEnvironmentRequest{Requester: got.Requester}, &environmentpb.WakeEnvironmentRequest{Requester: want.Requester})
}

func identityRequester(identity *identitypb.Identity) *environmentpb.WakeEnvironmentRequest {
	return &environmentpb.WakeEnvironmentRequest{Requester: &environmentpb.WakeEnvironmentRequest_RequesterIdentityUid{RequesterIdentityUid: identity.GetUid()}}
}

type testWake struct{}

func (testWake) RequestWake(context.Context, *environmentpb.WakeEnvironmentRequest, string) (*environmentlifecyclepb.WakeAssessment, error) {
	return &environmentlifecyclepb.WakeAssessment{
		State:      environmentlifecyclepb.WakeState_WAKE_STATE_NOT_NEEDED,
		ObservedAt: timestamppb.Now(), TargetGeneration: proto.Int64(0),
	}, nil
}

type scriptedWake struct {
	assessments []*environmentlifecyclepb.WakeAssessment
	callers     []*environmentpb.WakeEnvironmentRequest
}

func (w *scriptedWake) RequestWake(_ context.Context, request *environmentpb.WakeEnvironmentRequest, _ string) (*environmentlifecyclepb.WakeAssessment, error) {
	w.callers = append(w.callers, request)
	if len(w.assessments) == 0 {
		return nil, errors.New("unexpected lifecycle wake request")
	}
	assessment := w.assessments[0]
	w.assessments = w.assessments[1:]
	return assessment, nil
}

type wakeWorkerFixture struct {
	queueStore  *store.Store
	opening     *store.Session
	dispatch    *store.Dispatch
	owner       store.SessionOwner
	environment EnvironmentSnapshot
	// caller is the Identity that opened the Session and queued dispatch; wakeCaller is whom
	// their retained attribution wakes as.
	caller     store.IdentityCaller
	wakeCaller *environmentpb.WakeEnvironmentRequest
	worker     *DeliveryWorker
}

func newWakeWorkerFixture(t *testing.T, spec *sessionpb.SessionSpec, wake WakeRequester) wakeWorkerFixture {
	t.Helper()
	ctx := context.Background()
	queueStore := testStore(t, 3)
	environmentName, environmentUID := "sandbox-"+uuid.NewString()[:8], uuid.NewString()
	if spec.GetPlacement().GetCentralSamplerV1() != nil {
		spec.GetPlacement().GetCentralSamplerV1().ExecutorEnvironment = &sessionpb.ExactEnvironment{Name: environmentName, Uid: environmentUID}
	}
	sessionID, commandID := uuid.NewString(), uuid.NewString()
	// The Session runs as the Identity the test catalogs report, so delivery reaches its wake.
	identity := testExecutionIdentity()
	caller := store.IdentityCaller{Identity: identity, Proof: store.IdentitySVID{Pod: &store.PodIdentity{Name: "test-wake-owner-pod", UID: uuid.NewString()}}}
	opening, err := createSessionForCaller(queueStore, ctx, sessionID, environmentName, environmentUID, spec, nil, identity, caller)
	if err != nil {
		t.Fatal(err)
	}
	dispatch, err := queueStore.Enqueue(ctx, sessionID, environmentName, environmentUID, input(commandID, "hello"), caller)
	if err != nil {
		t.Fatal(err)
	}
	worker := &DeliveryWorker{Store: queueStore, Wake: wake}
	worker.init()
	t.Cleanup(worker.queue.ShutDown)
	return wakeWorkerFixture{
		queueStore: queueStore, opening: opening, dispatch: dispatch, owner: claimSessionOwner(t, queueStore, sessionID),
		caller: caller, wakeCaller: identityRequester(identity),
		environment: EnvironmentSnapshot{
			Name: environmentName, Namespace: "agentplane", UID: environmentUID, Incarnation: "before-wake",
			Blocker: "sandbox_suspended", WakeOnSend: true, WakeGeneration: 7,
		},
		worker: worker,
	}
}

func TestWorkerKeepsWakeBlockedWorkQueuedAndObservable(t *testing.T) {
	cases := []struct {
		name       string
		wakeOnSend bool
		manualStop bool
		assessment *environmentlifecyclepb.WakeAssessment
		wantState  environmentlifecyclepb.WakeState
		wantReason environmentlifecyclepb.WakeReason
		wantCalls  int
	}{
		{name: "automatic wake disabled", wantState: environmentlifecyclepb.WakeState_WAKE_STATE_AUTOMATIC_WAKE_DISABLED},
		{
			name: "caller denied", wakeOnSend: true,
			assessment: &environmentlifecyclepb.WakeAssessment{
				State:  environmentlifecyclepb.WakeState_WAKE_STATE_DENIED,
				Reason: environmentlifecyclepb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED,
			},
			wantState:  environmentlifecyclepb.WakeState_WAKE_STATE_DENIED,
			wantReason: environmentlifecyclepb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED,
			wantCalls:  1,
		},
		{
			name: "manual stop is sticky", wakeOnSend: true, manualStop: true,
			wantState:  environmentlifecyclepb.WakeState_WAKE_STATE_DENIED,
			wantReason: environmentlifecyclepb.WakeReason_WAKE_REASON_OPERATOR_REQUESTED_STOP,
		},
		{
			name: "known backend failure", wakeOnSend: true,
			assessment: &environmentlifecyclepb.WakeAssessment{
				State:  environmentlifecyclepb.WakeState_WAKE_STATE_FAILED,
				Reason: environmentlifecyclepb.WakeReason_WAKE_REASON_BACKEND_STATE_UNAVAILABLE,
				Error:  status.New(codes.Unavailable, "Sandbox API is unavailable").Proto(),
			},
			wantState:  environmentlifecyclepb.WakeState_WAKE_STATE_FAILED,
			wantReason: environmentlifecyclepb.WakeReason_WAKE_REASON_BACKEND_STATE_UNAVAILABLE,
			wantCalls:  1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wake := &scriptedWake{}
			fixture := newWakeWorkerFixture(t, &sessionpb.SessionSpec{}, wake)
			if tc.assessment != nil {
				assessment := proto.CloneOf(tc.assessment)
				assessment.ObservedAt = timestamppb.Now()
				assessment.TargetGeneration = proto.Int64(fixture.environment.WakeGeneration)
				repeated := proto.CloneOf(assessment)
				repeated.ObservedAt = timestamppb.New(assessment.ObservedAt.AsTime().Add(time.Second))
				wake.assessments = []*environmentlifecyclepb.WakeAssessment{assessment, repeated}
			}
			fixture.environment.WakeOnSend = tc.wakeOnSend
			fixture.environment.ManualStop = tc.manualStop
			row := fixture.prepareBlockedDispatch(t)
			if row.WakeAssessment.GetState() != tc.wantState ||
				row.WakeAssessment.GetReason() != tc.wantReason || row.WakeAssessment.GetObservedAt() == nil ||
				row.WakeAssessment.GetTargetGeneration() != fixture.environment.WakeGeneration || row.DeliveryBlocker.GetKind() == 0 {
				t.Fatalf("wake-blocked dispatch was not durably observable: %+v", row)
			}
			if calls := len(wake.callers); calls != tc.wantCalls {
				t.Fatalf("lifecycle calls = %d, want %d", calls, tc.wantCalls)
			}
			again := fixture.prepareBlockedDispatch(t)
			if !proto.Equal(again.WakeAssessment, row.WakeAssessment) || len(wake.callers) != 2*tc.wantCalls {
				t.Fatalf("unchanged decision went from %v to %v after %d calls", row.WakeAssessment, again.WakeAssessment, len(wake.callers))
			}
		})
	}
}

func TestWorkerDoesNotRequestWakeAfterLosingQueueLease(t *testing.T) {
	wake := &scriptedWake{}
	fixture := newWakeWorkerFixture(t, &sessionpb.SessionSpec{}, wake)
	expireSessionLease(t, fixture.queueStore, fixture.owner)
	claimSessionOwner(t, fixture.queueStore, fixture.dispatch.SessionID)
	ready, err := fixture.worker.prepareDispatch(context.Background(), fixture.dispatch, fixture.environment, fixture.owner)
	if err != nil || ready || len(wake.callers) != 0 {
		t.Fatalf("wake after lease loss: ready=%v calls=%d err=%v", ready, len(wake.callers), err)
	}
	stored, err := fixture.queueStore.GetDispatch(context.Background(), fixture.dispatch.CommandID)
	if err != nil || stored.State != store.QueueState || stored.WakeAssessment.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_NOT_EVALUATED {
		t.Fatalf("lease loss changed queued receipt: %+v %v", stored, err)
	}
}

// Read the receipt on both sides of each attempt so retries use only the
// assessment persisted by the previous attempt.
func (f wakeWorkerFixture) prepareBlockedDispatch(t *testing.T) *store.Dispatch {
	t.Helper()
	ctx := t.Context()
	row, err := f.queueStore.GetDispatch(ctx, f.dispatch.CommandID)
	if err != nil {
		t.Fatal(err)
	}
	if ready, err := f.worker.prepareDispatch(ctx, row, f.environment, f.owner); err != nil || ready {
		t.Fatalf("expected blocked dispatch: ready=%v err=%v", ready, err)
	}
	row, err = f.queueStore.GetDispatch(ctx, f.dispatch.CommandID)
	if err != nil || row.State != store.QueueState {
		t.Fatalf("expected queued dispatch: %+v %v", row, err)
	}
	return row
}

func (f wakeWorkerFixture) prepareBlockedOpening(t *testing.T) *store.Session {
	t.Helper()
	ctx := t.Context()
	row, err := f.queueStore.GetSession(ctx, f.opening.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if ready, err := f.worker.prepareSession(ctx, row, f.environment, f.owner); err != nil || ready {
		t.Fatalf("expected blocked opening: ready=%v err=%v", ready, err)
	}
	row, err = f.queueStore.GetSession(ctx, f.opening.SessionID)
	if err != nil || row.State != store.SessionWaitingState {
		t.Fatalf("expected waiting opening: %+v %v", row, err)
	}
	return row
}

var wakeRetryCases = []struct {
	name    string
	prepare func(wakeWorkerFixture, *testing.T) *environmentlifecyclepb.WakeAssessment
}{
	{"dispatch", func(f wakeWorkerFixture, t *testing.T) *environmentlifecyclepb.WakeAssessment {
		return f.prepareBlockedDispatch(t).WakeAssessment
	}},
	{"opening", func(f wakeWorkerFixture, t *testing.T) *environmentlifecyclepb.WakeAssessment {
		return f.prepareBlockedOpening(t).WakeAssessment
	}},
}

func TestWorkerPersistsRateLimitForDispatchAndSession(t *testing.T) {
	for _, tc := range wakeRetryCases {
		t.Run(tc.name, func(t *testing.T) {
			wake := &scriptedWake{}
			fixture := newWakeWorkerFixture(t, &sessionpb.SessionSpec{}, wake)
			assessment := &environmentlifecyclepb.WakeAssessment{
				State:      environmentlifecyclepb.WakeState_WAKE_STATE_RATE_LIMITED,
				Reason:     environmentlifecyclepb.WakeReason_WAKE_REASON_WAKE_BUDGET_EXHAUSTED,
				ObservedAt: timestamppb.Now(), TargetGeneration: proto.Int64(fixture.environment.WakeGeneration),
				RetryAt: timestamppb.New(time.Now().Add(time.Minute)),
			}
			wake.assessments = append(wake.assessments, assessment)
			for range 2 {
				got := tc.prepare(fixture, t)
				if !proto.Equal(got, assessment) || len(wake.callers) != 1 {
					t.Fatalf("before retry_at: got %+v after %d calls, want %+v after one", got, len(wake.callers), assessment)
				}
			}
		})
	}
}

func TestWorkerRetriesAuthorizedWakeAfterDenialUsingEffectiveCaller(t *testing.T) {
	wake := &scriptedWake{assessments: []*environmentlifecyclepb.WakeAssessment{
		{State: environmentlifecyclepb.WakeState_WAKE_STATE_DENIED, Reason: environmentlifecyclepb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED},
		{State: environmentlifecyclepb.WakeState_WAKE_STATE_REQUESTED},
	}}
	fixture := newWakeWorkerFixture(t, &sessionpb.SessionSpec{}, wake)
	first := fixture.prepareBlockedDispatch(t)
	if first.WakeAssessment.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_DENIED {
		t.Fatalf("first denial failed queued delivery: %+v", first)
	}
	second := fixture.prepareBlockedDispatch(t)
	if second.WakeAssessment.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_REQUESTED || second.WakeRequestedAt == nil {
		t.Fatalf("later authorized wake was not recorded while queued: %+v", second)
	}
	if len(wake.callers) != 2 || !sameWakeCaller(wake.callers[0], fixture.wakeCaller) ||
		!sameWakeCaller(wake.callers[1], fixture.wakeCaller) {
		t.Fatalf("wake used callers %v, want retained effective caller %+v", wake.callers, fixture.wakeCaller)
	}
	for _, request := range wake.callers {
		target := request.GetEnvironmentUid()
		if target != fixture.environment.UID ||
			request.GetExpectedWakeGeneration() != fixture.environment.WakeGeneration {
			t.Fatalf("wake used the wrong target or generation: %+v", request)
		}
	}
	fixture.prepareBlockedDispatch(t)
	if len(wake.callers) != 2 {
		t.Fatalf("requested wake was retried before readiness: %d calls", len(wake.callers))
	}
}

func TestWorkerDoesNotRepeatUnknownWakeInSameGeneration(t *testing.T) {
	for _, tc := range wakeRetryCases {
		t.Run(tc.name, func(t *testing.T) {
			wake := &scriptedWake{}
			fixture := newWakeWorkerFixture(t, &sessionpb.SessionSpec{}, wake)
			generation := fixture.environment.WakeGeneration
			unknown := &environmentlifecyclepb.WakeAssessment{
				State: environmentlifecyclepb.WakeState_WAKE_STATE_OUTCOME_UNKNOWN, Reason: environmentlifecyclepb.WakeReason_WAKE_REASON_OUTCOME_UNKNOWN,
				ObservedAt: timestamppb.Now(), TargetGeneration: proto.Int64(generation),
				Error: status.New(codes.Unavailable, "patch reply was lost").Proto(),
			}
			wake.assessments = []*environmentlifecyclepb.WakeAssessment{
				unknown,
				{State: environmentlifecyclepb.WakeState_WAKE_STATE_DENIED, Reason: environmentlifecyclepb.WakeReason_WAKE_REASON_TARGET_CHANGED},
			}
			// A replica can see the receipt before its inventory catches up.
			for _, observed := range []int64{generation, generation - 1, generation} {
				fixture.environment.WakeGeneration = observed
				got := tc.prepare(fixture, t)
				if len(wake.callers) != 1 || !proto.Equal(got, unknown) {
					t.Fatalf("generation %d: got %+v after %d calls, want %+v after one", observed, got, len(wake.callers), unknown)
				}
			}
			fixture.environment.WakeGeneration = generation + 1
			changed := tc.prepare(fixture, t)
			if len(wake.callers) != 2 || wake.callers[1].GetExpectedWakeGeneration() != generation+1 ||
				changed.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_DENIED || changed.GetTargetGeneration() != generation+1 {
				t.Fatalf("newer generation did not trigger a fresh assessment: calls=%+v result=%+v", wake.callers, changed)
			}
		})
	}
}

func TestCentralSessionAndInputBypassSuspendedExecutorWake(t *testing.T) {
	fixture := newWakeWorkerFixture(t, &sessionpb.SessionSpec{Placement: sessionplacement.ForHarness(sessionpb.Harness_HARNESS_CENTRAL_SAMPLER, nil)}, nil)
	if ready, err := fixture.worker.prepareSession(context.Background(), fixture.opening, fixture.environment, fixture.owner); err != nil || !ready {
		t.Fatalf("central opening required executor wake: ready=%v err=%v", ready, err)
	}
	if ready, err := fixture.worker.prepareDispatch(context.Background(), fixture.dispatch, fixture.environment, fixture.owner); err != nil || !ready {
		t.Fatalf("central input required executor wake: ready=%v err=%v", ready, err)
	}
	dispatch, err := fixture.queueStore.GetDispatch(context.Background(), fixture.dispatch.CommandID)
	if err != nil || dispatch.State != store.QueueState || dispatch.WakeAssessment.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_NOT_NEEDED || dispatch.DeliveryBlocker != nil {
		t.Fatalf("central input did not retain a deliverable queued receipt: %+v %v", dispatch, err)
	}
	opening, err := fixture.queueStore.GetSession(context.Background(), fixture.opening.SessionID)
	if err != nil || opening.State != store.SessionWaitingState || opening.WakeAssessment.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_NOT_NEEDED || opening.DeliveryBlocker != nil {
		t.Fatalf("central opening did not retain a deliverable queued receipt: %+v %v", opening, err)
	}
}

// attributeDispatchToService rewrites a queued dispatch's attribution to a direct service caller,
// returning whom the dispatch then wakes as.
func attributeDispatchToService(t *testing.T, queueStore *store.Store, commandID, spiffeID string) *environmentpb.WakeEnvironmentRequest {
	t.Helper()
	if _, err := queueStore.DB.ExecContext(t.Context(), `UPDATE dispatch SET
		actor_identity_name=NULL,actor_identity_uid=NULL,actor_identity_pod_name=NULL,actor_identity_pod_uid=NULL,
		service_spiffe_id=$2 WHERE command_id=$1`, commandID, spiffeID); err != nil {
		t.Fatal(err)
	}
	return &environmentpb.WakeEnvironmentRequest{Requester: &environmentpb.WakeEnvironmentRequest_ServiceSpiffeId{ServiceSpiffeId: spiffeID}}
}

func TestQueuedSessionAllowsNotificationWakeWithoutBorrowingCaller(t *testing.T) {
	ctx := t.Context()
	wake := &scriptedWake{}
	fixture := newWakeWorkerFixture(t, &sessionpb.SessionSpec{}, wake)
	wake.assessments = append(wake.assessments, &environmentlifecyclepb.WakeAssessment{State: environmentlifecyclepb.WakeState_WAKE_STATE_DENIED, Reason: environmentlifecyclepb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED})
	notification := attributeDispatchToService(t, fixture.queueStore, fixture.dispatch.CommandID, peertls.GitHubObserverURI)
	wake.assessments = append(wake.assessments, &environmentlifecyclepb.WakeAssessment{State: environmentlifecyclepb.WakeState_WAKE_STATE_REQUESTED, ObservedAt: timestamppb.Now(), TargetGeneration: proto.Int64(fixture.environment.WakeGeneration + 1)})
	catalog := &growingCatalog{environments: []EnvironmentSnapshot{fixture.environment}}
	if err := fixture.queueStore.ReleaseSessionLease(ctx, fixture.owner); err != nil {
		t.Fatal(err)
	}
	runtime := &acceptingRuntime{calls: make(chan string, 2)}
	worker := &DeliveryWorker{Store: fixture.queueStore, Wake: wake, Catalog: catalog, Delivery: runtime}
	worker.init()
	defer worker.queue.ShutDown()
	if err := worker.reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if err := worker.processSession(ctx, fixture.opening.SessionID); err != nil {
		t.Fatal(err)
	}
	if len(wake.callers) == 0 || !sameWakeCaller(wake.callers[len(wake.callers)-1], notification) {
		t.Fatalf("downstream wake used wrong caller: %+v", wake.callers)
	}
	row, err := fixture.queueStore.GetDispatch(ctx, fixture.dispatch.CommandID)
	if err != nil || row.State != store.QueueState || row.WakeAssessment.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_REQUESTED || len(runtime.calls) != 0 {
		t.Fatalf("wake changed delivery ordering: %+v %v", row, err)
	}
	catalog.environments[0].Blocker = ""
	for range 2 {
		if err := worker.processSession(ctx, fixture.opening.SessionID); err != nil {
			t.Fatal(err)
		}
	}
	if len(runtime.calls) != 2 || <-runtime.calls != "opening:"+fixture.opening.SessionID || <-runtime.calls != fixture.dispatch.CommandID {
		t.Fatal("command did not follow opening admission")
	}
}

func TestSessionWakeCannotBypassCancelledCommandAssessmentAfterRestart(t *testing.T) {
	for _, state := range []environmentlifecyclepb.WakeState{environmentlifecyclepb.WakeState_WAKE_STATE_REQUESTED, environmentlifecyclepb.WakeState_WAKE_STATE_OUTCOME_UNKNOWN, environmentlifecyclepb.WakeState_WAKE_STATE_RATE_LIMITED} {
		t.Run(state.String(), func(t *testing.T) {
			ctx := t.Context()
			wake := &scriptedWake{}
			fixture := newWakeWorkerFixture(t, &sessionpb.SessionSpec{}, wake)
			assessment := &environmentlifecyclepb.WakeAssessment{State: state, TargetGeneration: proto.Int64(fixture.environment.WakeGeneration), ObservedAt: timestamppb.Now(), RetryAt: timestamppb.New(time.Now().Add(time.Hour))}
			if queued, err := fixture.queueStore.NoteWaking(ctx, fixture.dispatch.CommandID, fixture.owner, nil, false, assessment); err != nil || !queued {
				t.Fatalf("record wake ownership: %v %v", queued, err)
			}
			if err := fixture.queueStore.SetDeliveryAssessment(ctx, fixture.dispatch.CommandID, fixture.owner, false, nil, assessment); err != nil {
				t.Fatal(err)
			}
			if _, err := fixture.queueStore.CancelForCaller(ctx, fixture.dispatch.CommandID, testStoreCaller()); err != nil {
				t.Fatal(err)
			}
			if _, err := fixture.queueStore.Enqueue(ctx, fixture.opening.SessionID, fixture.environment.Name, fixture.environment.UID, input(uuid.NewString(), "later authorized notice"), fixture.caller); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				worker := &DeliveryWorker{Store: store.NewIsolatedStoreForTest(fixture.queueStore.DB, 3), Wake: wake}
				worker.init()
				opening, err := worker.Store.GetSession(ctx, fixture.opening.SessionID)
				if err != nil {
					t.Fatal(err)
				}
				if ready, err := worker.prepareSession(ctx, opening, fixture.environment, fixture.owner); err != nil || ready {
					t.Fatalf("pending wake bypassed: %v %v", ready, err)
				}
				worker.queue.ShutDown()
			}
			if len(wake.callers) != 0 {
				t.Fatalf("replayed wake through another caller: %+v", wake.callers)
			}
		})
	}
}

type cancelDuringWake struct {
	queueStore *store.Store
	commandID  string
	calls      int
}

func (w *cancelDuringWake) RequestWake(ctx context.Context, _ *environmentpb.WakeEnvironmentRequest, _ string) (*environmentlifecyclepb.WakeAssessment, error) {
	w.calls++
	if _, err := w.queueStore.CancelForCaller(ctx, w.commandID, testStoreCaller()); err != nil {
		return nil, err
	}
	return nil, status.Error(codes.Unavailable, "uncertain wake result")
}

func TestCancellationDuringWakeRetainsUncertaintyForSession(t *testing.T) {
	ctx := t.Context()
	wake := &cancelDuringWake{}
	fixture := newWakeWorkerFixture(t, &sessionpb.SessionSpec{}, wake)
	wake.queueStore, wake.commandID = fixture.queueStore, fixture.dispatch.CommandID
	if ready, err := fixture.worker.prepareDispatch(ctx, fixture.dispatch, fixture.environment, fixture.owner); err != nil || ready {
		t.Fatalf("cancel during wake: %v %v", ready, err)
	}
	row, err := fixture.queueStore.GetDispatch(ctx, fixture.dispatch.CommandID)
	if err != nil || row.State != store.CancelledState || row.WakeAssessment.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_OUTCOME_UNKNOWN || row.WakeAssessment.GetTargetGeneration() != fixture.environment.WakeGeneration {
		t.Fatalf("lost in-flight wake marker: %+v %v", row, err)
	}
	if _, err := fixture.queueStore.Enqueue(ctx, fixture.opening.SessionID, fixture.environment.Name, fixture.environment.UID, input(uuid.NewString(), "later notice"), fixture.caller); err != nil {
		t.Fatal(err)
	}
	worker := &DeliveryWorker{Store: store.NewIsolatedStoreForTest(fixture.queueStore.DB, 3), Wake: wake}
	worker.init()
	defer worker.queue.ShutDown()
	if ready, err := worker.prepareSession(ctx, fixture.opening, fixture.environment, fixture.owner); err != nil || ready {
		t.Fatalf("cancelled wake bypassed: %v %v", ready, err)
	}
	if wake.calls != 1 {
		t.Fatalf("uncertain wake replayed %d times", wake.calls)
	}
}

type changingWakeGrant struct {
	cancelDuringWake
	opener  *environmentpb.WakeEnvironmentRequest
	allowed bool
	callers []*environmentpb.WakeEnvironmentRequest
}

func (w *changingWakeGrant) RequestWake(ctx context.Context, request *environmentpb.WakeEnvironmentRequest, budgetName string) (*environmentlifecyclepb.WakeAssessment, error) {
	w.callers = append(w.callers, request)
	if sameWakeCaller(request, w.opener) {
		if w.allowed {
			return &environmentlifecyclepb.WakeAssessment{State: environmentlifecyclepb.WakeState_WAKE_STATE_REQUESTED}, nil
		}
		return &environmentlifecyclepb.WakeAssessment{State: environmentlifecyclepb.WakeState_WAKE_STATE_DENIED, Reason: environmentlifecyclepb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED}, nil
	}
	w.allowed = true
	return w.cancelDuringWake.RequestWake(ctx, request, budgetName)
}

func TestNewSessionWakeGrantCannotBypassCancelledNotificationUncertainty(t *testing.T) {
	ctx := t.Context()
	wake := &changingWakeGrant{}
	fixture := newWakeWorkerFixture(t, &sessionpb.SessionSpec{}, wake)
	wake.queueStore, wake.commandID, wake.opener = fixture.queueStore, fixture.dispatch.CommandID, fixture.wakeCaller
	notification := attributeDispatchToService(t, fixture.queueStore, fixture.dispatch.CommandID, peertls.GitHubObserverURI)
	if ready, err := fixture.worker.prepareSession(ctx, fixture.opening, fixture.environment, fixture.owner); err != nil || ready {
		t.Fatalf("initial denied opening/notice wake: %v %v", ready, err)
	}
	if len(wake.callers) != 2 || !sameWakeCaller(wake.callers[0], fixture.wakeCaller) || !sameWakeCaller(wake.callers[1], notification) || !wake.allowed {
		t.Fatalf("wake attribution/grant transition: %+v", wake.callers)
	}
	for range 2 {
		worker := &DeliveryWorker{Store: store.NewIsolatedStoreForTest(fixture.queueStore.DB, 3), Wake: wake}
		worker.init()
		opening, err := worker.Store.GetSession(ctx, fixture.opening.SessionID)
		if err != nil {
			t.Fatal(err)
		}
		if ready, err := worker.prepareSession(ctx, opening, fixture.environment, fixture.owner); err != nil || ready {
			t.Fatalf("new opening grant bypassed uncertainty: %v %v", ready, err)
		}
		worker.queue.ShutDown()
	}
	if len(wake.callers) != 2 {
		t.Fatalf("newly authorized opener replayed notice wake: %+v", wake.callers)
	}
	fixture.environment.WakeGeneration++
	opening, err := fixture.queueStore.GetSession(ctx, fixture.opening.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if ready, err := fixture.worker.prepareSession(ctx, opening, fixture.environment, fixture.owner); err != nil || ready {
		t.Fatalf("reassess after observed generation change: %v %v", ready, err)
	}
	if len(wake.callers) != 3 || !sameWakeCaller(wake.callers[2], fixture.wakeCaller) {
		t.Fatalf("later generation did not reassess opening caller: %+v", wake.callers)
	}
}

// An unattributed dispatch (historically, one attributed only to a ServiceAccount) is refused a
// wake without consulting Environments.
func TestUnattributedDispatchDoesNotWake(t *testing.T) {
	ctx := t.Context()
	queueStore := testStore(t, 3)
	const uid = "00000000-0000-4000-8000-000000000092"
	const namespace = "test-historical-wake"
	row, err := enqueueWithSession(t, queueStore, ctx, "historical-wake-session", "historical-wake-sandbox", uid,
		input("historical-wake-command", "hello"))
	if err != nil {
		t.Fatal("enqueue attributed row:", err)
	}
	_, err = queueStore.DB.ExecContext(ctx, `UPDATE dispatch SET
		service_spiffe_id=NULL,
		actor_identity_name=NULL,actor_identity_uid=NULL,actor_identity_pod_name=NULL,actor_identity_pod_uid=NULL
		WHERE command_id=$1`, row.CommandID)
	if err != nil {
		t.Fatal("seed unattributed dispatch:", err)
	}
	row, err = queueStore.GetDispatch(ctx, row.CommandID)
	if err != nil || row.Attribution != nil {
		t.Fatalf("read unattributed dispatch: %+v %v", row, err)
	}
	deliveryOwner := claimSessionOwner(t, queueStore, row.SessionID)
	wake := &scriptedWake{}
	worker := &DeliveryWorker{Store: queueStore, Wake: wake}
	worker.init()
	defer worker.queue.ShutDown()
	_, err = worker.prepareDispatch(ctx, row, EnvironmentSnapshot{
		Name: "historical-wake-sandbox", Namespace: namespace, UID: uid,
		Incarnation: "old-pod", Blocker: "sandbox_suspended", WakeOnSend: true,
	}, deliveryOwner)
	if err != nil {
		t.Fatal("prepare unattributed dispatch:", err)
	}
	stored, err := queueStore.GetDispatch(ctx, row.CommandID)
	if err != nil {
		t.Fatal("read refused dispatch:", err)
	}
	if stored.WakeAssessment.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_DENIED ||
		stored.WakeAssessment.GetReason() != environmentlifecyclepb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED ||
		len(wake.callers) != 0 {
		t.Fatalf("unattributed dispatch gained wake authority: assessment=%+v wake calls=%v",
			stored.WakeAssessment, wake.callers)
	}
}

// Queued input from an Identity's own workload wakes the suspended recipient Sandbox as that
// Identity: Environments is asked for the Identity.
func TestAnIdentitySenderWakesASuspendedRecipient(t *testing.T) {
	ctx := t.Context()
	identity := &identitypb.Identity{Name: "identity-sender", Uid: uuid.NewString()}
	queueStore := testStore(t, 3)
	sessionID, environmentName, environmentUID := "identity-wake-session-"+uuid.NewString()[:8], "identity-wake-sandbox", uuid.NewString()
	// Only the Identity's own workload opens the Session here (a seed: in production a privileged
	// caller does); the sender under test then queues input to it.
	if _, err := createSessionForCaller(queueStore, ctx, sessionID, environmentName, environmentUID, &sessionpb.SessionSpec{}, nil,
		identity, store.IdentityCaller{Identity: identity, Proof: store.IdentitySVID{}}); err != nil {
		t.Fatal("open the Identity-run Session:", err)
	}
	sender := store.IdentityCaller{Identity: identity, Proof: store.IdentitySVID{Pod: &store.PodIdentity{Name: "sender-pod", UID: "sender-pod-uid"}}}
	row, err := queueStore.Enqueue(ctx, sessionID, environmentName, environmentUID, input("identity-wake-command-"+uuid.NewString()[:8], "hello"), sender)
	if err != nil {
		t.Fatal("enqueue the Identity sender's input:", err)
	}
	deliveryOwner := claimSessionOwner(t, queueStore, sessionID)
	wake := &scriptedWake{assessments: []*environmentlifecyclepb.WakeAssessment{
		{State: environmentlifecyclepb.WakeState_WAKE_STATE_REQUESTED, ObservedAt: timestamppb.Now(), TargetGeneration: proto.Int64(1)},
	}}
	worker := &DeliveryWorker{Store: queueStore, Wake: wake}
	worker.init()
	defer worker.queue.ShutDown()
	ready, err := worker.prepareDispatch(ctx, row, EnvironmentSnapshot{
		Name: environmentName, Namespace: "agentplane", UID: environmentUID,
		Incarnation: "old-pod", Blocker: "sandbox_suspended", WakeOnSend: true,
	}, deliveryOwner)
	if err != nil || ready {
		t.Fatalf("prepare the Identity sender's input: ready=%v error=%v", ready, err)
	}
	if len(wake.callers) != 1 || !sameWakeCaller(wake.callers[0], identityRequester(identity)) {
		t.Fatalf("Environments asked to wake for %+v, want the sender's Identity %v", wake.callers, identity)
	}
	stored, err := queueStore.GetDispatch(ctx, row.CommandID)
	if err != nil || stored.WakeAssessment.GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_REQUESTED || stored.WakeRequestedAt == nil {
		t.Fatalf("queued input after the wake: %+v, %v; want a requested wake", stored, err)
	}
}
