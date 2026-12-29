package wake

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	environmentlifecyclepb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	testNamespace      = "test-wake-namespace"
	testEnvironmentUID = "test-environment-uid"
	testServiceID      = "spiffe://test.invalid/test-service"
)

// Each wake requester spends its own budget: an Identity by its Environment namespace, name and UID, a service by its
// SPIFFE ID.
func TestBudgetKeyNamesTheRequester(t *testing.T) {
	manager := &Manager{namespace: testNamespace}
	for _, tc := range []struct {
		request *environmentpb.WakeEnvironmentRequest
		want    WakeBudgetKey
	}{
		{
			request: &environmentpb.WakeEnvironmentRequest{Requester: &environmentpb.WakeEnvironmentRequest_RequesterIdentityUid{
				RequesterIdentityUid: "00000000-0000-4000-8000-0000000000b1",
			}},
			want: WakeBudgetKey{Namespace: testNamespace, Name: "test-identity", UID: "00000000-0000-4000-8000-0000000000b1"},
		},
		{
			request: &environmentpb.WakeEnvironmentRequest{Requester: &environmentpb.WakeEnvironmentRequest_ServiceSpiffeId{
				ServiceSpiffeId: testServiceID,
			}},
			want: WakeBudgetKey{ServiceSPIFFEID: testServiceID},
		},
	} {
		if got, err := manager.budgetKey(tc.request, tc.want.Name); err != nil || got != tc.want {
			t.Errorf("budgetKey(%v) = %+v, %v; want %+v", tc.request.GetRequester(), got, err, tc.want)
		}
	}
	if _, err := manager.budgetKey(&environmentpb.WakeEnvironmentRequest{}, ""); err == nil {
		t.Error("budgetKey accepted a request without a requester")
	}
}

type reservation struct {
	key        WakeBudgetKey
	target     string
	generation int64
}

type fakeBudget struct {
	delay time.Duration
	err   error
	calls []reservation
}

func (b *fakeBudget) ReserveWakeAttempt(_ context.Context, key WakeBudgetKey, target string, generation int64) (time.Duration, error) {
	b.calls = append(b.calls, reservation{key: key, target: target, generation: generation})
	return b.delay, b.err
}

type fakeEnvironments struct {
	environmentpb.EnvironmentServiceClient
	err   error
	calls int
}

func (e *fakeEnvironments) WakeEnvironment(context.Context, *environmentpb.WakeEnvironmentRequest, ...grpc.CallOption) (*environmentpb.WakeEnvironmentResponse, error) {
	e.calls++
	if e.err != nil {
		return nil, e.err
	}
	return &environmentpb.WakeEnvironmentResponse{Wake: &environmentlifecyclepb.WakeAssessment{State: environmentlifecyclepb.WakeState_WAKE_STATE_REQUESTED}}, nil
}

// The budget is reserved for the generation the wake would advance to, before Environments is asked. Exhaustion and
// budget storage failure answer without calling Environments; a failed call is a retryable FAILED assessment.
func TestRequestWakeReservesBeforeAskingEnvironments(t *testing.T) {
	for name, tc := range map[string]struct {
		budget   fakeBudget
		callErr  error
		state    environmentlifecyclepb.WakeState
		code     codes.Code
		retryAt  bool
		envCalls int
	}{
		"requested":           {state: environmentlifecyclepb.WakeState_WAKE_STATE_REQUESTED, envCalls: 1},
		"target gone":         {budget: fakeBudget{err: ErrTargetGone}, state: environmentlifecyclepb.WakeState_WAKE_STATE_FAILED, code: codes.NotFound},
		"budget exhausted":    {budget: fakeBudget{delay: 30 * time.Second}, state: environmentlifecyclepb.WakeState_WAKE_STATE_RATE_LIMITED, retryAt: true},
		"budget unavailable":  {budget: fakeBudget{err: errors.New("test budget storage down")}, state: environmentlifecyclepb.WakeState_WAKE_STATE_FAILED, code: codes.Unavailable},
		"Environments failed": {callErr: status.Error(codes.PermissionDenied, "test denial"), state: environmentlifecyclepb.WakeState_WAKE_STATE_FAILED, code: codes.PermissionDenied, envCalls: 1},
	} {
		t.Run(name, func(t *testing.T) {
			budget := tc.budget
			environments := &fakeEnvironments{err: tc.callErr}
			manager, err := NewManager(environments, testNamespace, &budget)
			if err != nil {
				t.Fatal(err)
			}
			wake, err := manager.RequestWake(t.Context(), &environmentpb.WakeEnvironmentRequest{
				EnvironmentUid:         testEnvironmentUID,
				ExpectedWakeGeneration: 4,
				Requester:              &environmentpb.WakeEnvironmentRequest_ServiceSpiffeId{ServiceSpiffeId: testServiceID},
			}, "")
			if err != nil {
				t.Fatal(err)
			}
			if wake.GetState() != tc.state || codes.Code(wake.GetError().GetCode()) != tc.code || (wake.GetRetryAt() != nil) != tc.retryAt {
				t.Fatalf("RequestWake = %v; want %v, code %v, retry_at %t", wake, tc.state, tc.code, tc.retryAt)
			}
			want := reservation{key: WakeBudgetKey{ServiceSPIFFEID: testServiceID}, target: testEnvironmentUID, generation: 5}
			if len(budget.calls) != 1 || budget.calls[0] != want || environments.calls != tc.envCalls {
				t.Fatalf("reservations %+v, Environments calls %d; want [%+v], %d", budget.calls, environments.calls, want, tc.envCalls)
			}
		})
	}
}

func TestRequestWakeLeavesTheOutcomeUnknownOnlyWhenItsContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	manager, err := NewManager(&fakeEnvironments{err: status.Error(codes.Canceled, "test cancellation")}, testNamespace, &fakeBudget{})
	if err != nil {
		t.Fatal(err)
	}
	if wake, err := manager.RequestWake(ctx, &environmentpb.WakeEnvironmentRequest{
		Requester: &environmentpb.WakeEnvironmentRequest_ServiceSpiffeId{ServiceSpiffeId: testServiceID},
	}, ""); err == nil {
		t.Fatalf("RequestWake after its context ended = %v; want an error", wake)
	}
}
