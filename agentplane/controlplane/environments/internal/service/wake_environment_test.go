package service_test

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/resume"
	environmentservice "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/service"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/lifecycle"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	environmentlifecyclepb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/util/sets"
)

// wakeExecutorClient serves EnvironmentService with Sessions as its only wake executor and
// Notifications as its only wake service caller; App and Sessions may connect.
func wakeExecutorClient(t *testing.T, policy *policyservicetesting.Fixture, objects lifecycleObjects) environmentpb.EnvironmentServiceClient {
	t.Helper()
	return wakeExecutorClientWithMethodGrants(t, policy, objects, false)
}

func wakeExecutorClientWithMethodGrants(t *testing.T, policy *policyservicetesting.Fixture, objects lifecycleObjects, useMethodGrants bool) environmentpb.EnvironmentServiceClient {
	t.Helper()
	identities := policy.View()
	manager, err := resume.NewManager(lifecycle.Options{
		Namespace: testNamespace, Objects: objects.objects, Records: objects.records(), Identities: identities,
		WakeServiceCallers: []string{peertls.GitHubObserverURI},
	})
	if err != nil {
		t.Fatal(err)
	}
	var methods auth.Methods
	options := environmentservice.Options{
		Claims: environmentclaims.Disabled(), Records: objects.rows, MinimumIdleSuspendAfter: time.Minute,
		UseMethodGrants: useMethodGrants,
	}
	if useMethodGrants {
		methods, err = (environmentservice.DirectServiceMethods{
			peertls.SessionsURI: {environmentpb.EnvironmentService_WakeEnvironment_FullMethodName},
		}).Methods(nil)
	} else {
		methods, err = (environmentservice.Callers{WakeExecutors: []string{peertls.SessionsURI}}).Methods(nil)
		options.WakeExecutors = sets.New(peertls.SessionsURI)
	}
	if err != nil {
		t.Fatal(err)
	}
	apiService, err := environmentservice.New(testNamespace, objects.objects, identities, runtimeconfig.Catalog{}, manager, options)
	if err != nil {
		t.Fatal(err)
	}
	return environmentpb.NewEnvironmentServiceClient(grpcmethods.ServeTLS(t, peertls.EnvironmentControllerURI, methods, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, apiService)
	}, peertls.SessionsURI, peertls.AppURI, peertls.GitHubObserverURI))
}

func TestWakeMethodGrantDoesNotGrantRequesterEligibility(t *testing.T) {
	objects := testIdentityObjects(t, suspendedEnvironment(&environmentapi.ResumePolicy{AllowOwnServiceAccount: true}, true, observedstate.SuspendedByIdle, 4), executionUID)
	policy, _ := newExecutionIdentity(t, objects)
	client := wakeExecutorClientWithMethodGrants(t, policy, objects, true)
	request := wakeRequest(4, serviceRequester(peertls.GitHubObserverURI))
	if _, err := client.WakeEnvironment(directContext(t, peertls.GitHubObserverURI), request); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("an eligible requester must not acquire the WakeEnvironment RPC: %v", err)
	}
	executor := directContext(t, peertls.SessionsURI)
	refused, err := client.WakeEnvironment(executor, wakeRequest(4, serviceRequester(peertls.SessionsURI)))
	if err != nil {
		t.Fatalf("wake for the unlisted executor as requester: %v", err)
	}
	if current := objects.environment(t); refused.GetWake().GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_DENIED ||
		refused.GetWake().GetReason() != environmentlifecyclepb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED || current.Spec.WakeGeneration != 4 {
		t.Fatalf("the executor's method grant gave it wake eligibility: reply=%v generation=%d", refused, current.Spec.WakeGeneration)
	}
	wake, err := client.WakeEnvironment(executor, request)
	if err != nil || wake.GetWake().GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_REQUESTED || wake.GetWake().GetTargetGeneration() != 5 {
		t.Fatalf("the authorized executor could not wake for an eligible requester: %v, %v", wake, err)
	}
}

// wakeRequest asks to advance the test Environment past expected for requester.
func wakeRequest(expected int64, requester *environmentpb.WakeEnvironmentRequest) *environmentpb.WakeEnvironmentRequest {
	requester.EnvironmentUid = testEnvironmentUID
	requester.ExpectedWakeGeneration = expected
	return requester
}

func identityRequester(uid string) *environmentpb.WakeEnvironmentRequest {
	return &environmentpb.WakeEnvironmentRequest{Requester: &environmentpb.WakeEnvironmentRequest_RequesterIdentityUid{
		RequesterIdentityUid: uid,
	}}
}

func serviceRequester(spiffeID string) *environmentpb.WakeEnvironmentRequest {
	return &environmentpb.WakeEnvironmentRequest{Requester: &environmentpb.WakeEnvironmentRequest_ServiceSpiffeId{ServiceSpiffeId: spiffeID}}
}

func TestWakeEnvironmentAppliesRequesterPolicyAtExpectedGeneration(t *testing.T) {
	for name, tc := range map[string]struct {
		request         func(execution auth.Identity) *environmentpb.WakeEnvironmentRequest
		state           environmentlifecyclepb.WakeState
		reason          environmentlifecyclepb.WakeReason
		generationAfter int64
		code            codes.Code
	}{
		"execution Identity": {
			request: func(execution auth.Identity) *environmentpb.WakeEnvironmentRequest {
				return &environmentpb.WakeEnvironmentRequest{
					EnvironmentUid:         testEnvironmentUID,
					ExpectedWakeGeneration: 4,
					Requester:              &environmentpb.WakeEnvironmentRequest_RequesterIdentityUid{RequesterIdentityUid: execution.UID},
				}
			},
			state: environmentlifecyclepb.WakeState_WAKE_STATE_REQUESTED, generationAfter: 5,
		},
		"configured service": {
			request: func(auth.Identity) *environmentpb.WakeEnvironmentRequest {
				return wakeRequest(4, serviceRequester(peertls.GitHubObserverURI))
			},
			state: environmentlifecyclepb.WakeState_WAKE_STATE_REQUESTED, reason: environmentlifecyclepb.WakeReason_WAKE_REASON_ALLOWED_WAKE_BROKER, generationAfter: 5,
		},
		"stale expected generation": {
			request: func(execution auth.Identity) *environmentpb.WakeEnvironmentRequest {
				return wakeRequest(3, identityRequester(execution.UID))
			},
			state: environmentlifecyclepb.WakeState_WAKE_STATE_NOT_EVALUATED, reason: environmentlifecyclepb.WakeReason_WAKE_REASON_TARGET_CHANGED, generationAfter: 4,
		},
		"replaced Identity": {
			request: func(execution auth.Identity) *environmentpb.WakeEnvironmentRequest {
				return wakeRequest(4, identityRequester("replaced-identity-uid"))
			},
			code: codes.InvalidArgument, generationAfter: 4,
		},
		// The executor's own grant never stands in for an unlisted requester.
		"unlisted service": {
			request: func(auth.Identity) *environmentpb.WakeEnvironmentRequest {
				return wakeRequest(4, serviceRequester(peertls.ActionsURI))
			},
			state: environmentlifecyclepb.WakeState_WAKE_STATE_DENIED, reason: environmentlifecyclepb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED, generationAfter: 4,
		},
	} {
		t.Run(name, func(t *testing.T) {
			objects := testIdentityObjects(t, suspendedEnvironment(&environmentapi.ResumePolicy{AllowOwnServiceAccount: true}, true, observedstate.SuspendedByIdle, 4), executionUID)
			policy, identity := newExecutionIdentity(t, objects)
			response, err := wakeExecutorClient(t, policy, objects).WakeEnvironment(directContext(t, peertls.SessionsURI), tc.request(identity))
			if status.Code(err) != tc.code {
				t.Fatalf("wake returned %v, want %v", err, tc.code)
			}
			if err == nil {
				wake := response.GetWake()
				if wake.GetState() != tc.state || wake.GetReason() != tc.reason || wake.GetTargetGeneration() != tc.generationAfter {
					t.Fatalf("WakeEnvironment = %v %v at %d; want %v %v at %d",
						wake.GetState(), wake.GetReason(), wake.GetTargetGeneration(), tc.state, tc.reason, tc.generationAfter)
				}
			}
			if current := objects.environment(t); current.Spec.WakeGeneration != tc.generationAfter {
				t.Fatalf("stored wake generation = %d; want %d", current.Spec.WakeGeneration, tc.generationAfter)
			}
		})
	}
}

func TestWakeEnvironmentAdmitsOnlyWakeExecutorsWithARequester(t *testing.T) {
	objects := testIdentityObjects(t, suspendedEnvironment(&environmentapi.ResumePolicy{AllowOwnServiceAccount: true}, true, observedstate.SuspendedByIdle, 4), executionUID)
	policy, identity := newExecutionIdentity(t, objects)
	service := wakeExecutorClient(t, policy, objects)
	request := wakeRequest(4, identityRequester(identity.UID))

	if _, err := service.WakeEnvironment(directContext(t, peertls.AppURI), request); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("WakeEnvironment from a non-executor = %v; want PermissionDenied", err)
	}
	request.Requester = nil
	if _, err := service.WakeEnvironment(directContext(t, peertls.SessionsURI), request); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("WakeEnvironment without a requester = %v; want InvalidArgument", err)
	}
	if current := objects.environment(t); current.Spec.WakeGeneration != 4 {
		t.Fatalf("refused wake requests wrote generation %d; want 4", current.Spec.WakeGeneration)
	}
}
