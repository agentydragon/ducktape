package service_test

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/resume"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/sandboxclaims"
	environmentservice "github.com/agentydragon/ducktape/agentplane/environments/internal/service"
	"github.com/agentydragon/ducktape/agentplane/environments/lifecycle"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	environmentlifecyclepb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/sandboxes/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// wakeExecutorClient serves EnvironmentService with Sessions as its only wake executor and
// Notifications as its only wake service caller; App and Sessions may connect.
func wakeExecutorClient(t *testing.T, policy *policyservicetesting.Fixture, objects client.WithWatch) environmentpb.EnvironmentServiceClient {
	t.Helper()
	identities := policy.View()
	manager, err := resume.NewManager(lifecycle.Options{
		Namespace: testNamespace, Objects: objects, Identities: identities,
		WakeServiceCallers: []string{peertls.NotificationsURI},
	})
	if err != nil {
		t.Fatal(err)
	}
	methods, err := environmentservice.WithServiceCallers(environmentservice.Methods(nil), nil, nil, nil, nil, []string{peertls.SessionsURI})
	if err != nil {
		t.Fatal(err)
	}
	apiService, err := environmentservice.New(testNamespace, objects, identities, runtimeconfig.Catalog{}, manager, environmentservice.Options{
		Claims: sandboxclaims.Disabled(), WakeExecutors: sets.New(peertls.SessionsURI),
	})
	if err != nil {
		t.Fatal(err)
	}
	return environmentpb.NewEnvironmentServiceClient(grpcmethods.ServeTLS(t, peertls.SandboxControllerURI, methods, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, apiService)
	}, peertls.SessionsURI, peertls.AppURI))
}

// wakeRequest asks to advance the test Sandbox past expected for requester.
func wakeRequest(expected int64, requester *environmentpb.WakeEnvironmentRequest) *environmentpb.WakeEnvironmentRequest {
	requester.Target = &identitypb.EnvironmentTarget{Namespace: testNamespace, Name: testSandbox, Uid: testSandboxUID}
	requester.ExpectedWakeGeneration = expected
	return requester
}

func identityRequester(name, uid string) *environmentpb.WakeEnvironmentRequest {
	return &environmentpb.WakeEnvironmentRequest{Requester: &environmentpb.WakeEnvironmentRequest_Identity{
		Identity: &identitypb.Identity{Name: name, Uid: uid},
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
	}{
		"execution Identity": {
			request: func(execution auth.Identity) *environmentpb.WakeEnvironmentRequest {
				return wakeRequest(4, identityRequester(execution.Name, execution.UID))
			},
			state: environmentlifecyclepb.WakeState_WAKE_STATE_REQUESTED, generationAfter: 5,
		},
		"configured service": {
			request: func(auth.Identity) *environmentpb.WakeEnvironmentRequest {
				return wakeRequest(4, serviceRequester(peertls.NotificationsURI))
			},
			state: environmentlifecyclepb.WakeState_WAKE_STATE_REQUESTED, reason: environmentlifecyclepb.WakeReason_WAKE_REASON_ALLOWED_WAKE_BROKER, generationAfter: 5,
		},
		"stale expected generation": {
			request: func(execution auth.Identity) *environmentpb.WakeEnvironmentRequest {
				return wakeRequest(3, identityRequester(execution.Name, execution.UID))
			},
			state: environmentlifecyclepb.WakeState_WAKE_STATE_NOT_EVALUATED, reason: environmentlifecyclepb.WakeReason_WAKE_REASON_TARGET_CHANGED, generationAfter: 4,
		},
		"replaced Identity": {
			request: func(execution auth.Identity) *environmentpb.WakeEnvironmentRequest {
				return wakeRequest(4, identityRequester(execution.Name, "replaced-identity-uid"))
			},
			state: environmentlifecyclepb.WakeState_WAKE_STATE_DENIED, reason: environmentlifecyclepb.WakeReason_WAKE_REASON_EXECUTION_ACCOUNT_CHANGED, generationAfter: 4,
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
			objects := testIdentityObjects(t, suspendedSandbox(&sandboxapi.ResumePolicy{AllowOwnServiceAccount: true}, true, sandboxapi.SuspendedByIdle, 4), executionUID)
			policy, identity := newExecutionIdentity(t, objects)
			response, err := wakeExecutorClient(t, policy, objects).WakeEnvironment(directContext(t, peertls.SessionsURI), tc.request(identity))
			if err != nil {
				t.Fatal(err)
			}
			wake := response.GetWake()
			if wake.GetState() != tc.state || wake.GetReason() != tc.reason || wake.GetTargetGeneration() != tc.generationAfter {
				t.Fatalf("WakeEnvironment = %v %v at %d; want %v %v at %d",
					wake.GetState(), wake.GetReason(), wake.GetTargetGeneration(), tc.state, tc.reason, tc.generationAfter)
			}
			var current sandboxapi.Sandbox
			if err := objects.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: testSandbox}, &current); err != nil {
				t.Fatal(err)
			}
			if current.Spec.WakeGeneration != tc.generationAfter {
				t.Fatalf("stored wake generation = %d; want %d", current.Spec.WakeGeneration, tc.generationAfter)
			}
		})
	}
}

func TestWakeEnvironmentAdmitsOnlyWakeExecutorsWithARequester(t *testing.T) {
	objects := testIdentityObjects(t, suspendedSandbox(&sandboxapi.ResumePolicy{AllowOwnServiceAccount: true}, true, sandboxapi.SuspendedByIdle, 4), executionUID)
	policy, identity := newExecutionIdentity(t, objects)
	service := wakeExecutorClient(t, policy, objects)
	request := wakeRequest(4, identityRequester(identity.Name, identity.UID))

	if _, err := service.WakeEnvironment(directContext(t, peertls.AppURI), request); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("WakeEnvironment from a non-executor = %v; want PermissionDenied", err)
	}
	request.Requester = nil
	if _, err := service.WakeEnvironment(directContext(t, peertls.SessionsURI), request); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("WakeEnvironment without a requester = %v; want InvalidArgument", err)
	}
	var current sandboxapi.Sandbox
	if err := objects.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: testSandbox}, &current); err != nil {
		t.Fatal(err)
	}
	if current.Spec.WakeGeneration != 4 {
		t.Fatalf("refused wake requests wrote generation %d; want 4", current.Spec.WakeGeneration)
	}
}
