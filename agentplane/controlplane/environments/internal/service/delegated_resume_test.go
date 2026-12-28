package service

import (
	"errors"
	"testing"
	"time"

	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/access"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/resume"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/lifecycle"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	environmentlifecyclepb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
)

// Exercise certificate admission and the guarded row write.
// Even an actor with a separate direct operator grant cannot lend it to its effective Identity.
func TestServiceDelegatedResumeUsesEffectiveIdentityGrant(t *testing.T) {
	for _, tc := range []struct {
		name     string
		other    bool
		grant    bool
		token    bool
		allowOwn bool
		wantCode codes.Code
	}{
		{name: "granted Identity", grant: true, token: true, allowOwn: true},
		{name: "other Identity", other: true, grant: true, token: true, allowOwn: true, wantCode: codes.NotFound},
		{name: "no resume grant", token: true, allowOwn: true, wantCode: codes.PermissionDenied},
		{name: "actor cannot waive token", grant: true, allowOwn: true, wantCode: codes.InvalidArgument},
		{name: "explicit grant independent of automatic wake opt-in", grant: true, token: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			environment := environmentObject(environmentUID)
			environment.Spec.Identity = &environmentapi.IdentityRef{Name: "test-owner"}
			environment.Spec.WakeGeneration = 3
			environment.Spec.WakeOnSend = true
			environment.Spec.ResumePolicy.AllowOwnServiceAccount = tc.allowOwn
			idle := observedstate.SuspendedByIdle
			environment.Status = environmentapi.EnvironmentStatus{
				OperatingMode: environmentapi.OperatingModeSuspended, StopStage: observedstate.StopStageStopped,
				SuspendedBy: &idle, SuspendedAtWakeGeneration: proto.Int64(3),
			}
			objects := readerWithEnvironments(t, environment)
			policy := newPolicy(t)
			identity := policy.CreateIdentityAndWait(t, "test-owner")
			environment.Spec.Identity.UID = identity.UID
			objects.record(t, environment)
			other := policy.CreateIdentityAndWait(t, "test-other")
			rules := access.NewIndex()
			caller := identity
			if tc.other {
				caller = other
			}
			rules.PutIdentity(caller)
			if tc.grant {
				const policySetUID = "00000000-0000-4000-8000-00000000000e"
				rules.PutPolicySet(&policypb.PolicySet{
					Identity: &policypb.PolicyResourceIdentity{Namespace: discoveryNamespace, Name: "test-resume", Uid: policySetUID},
					Spec:     &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Environment{Environment: &resourcepb.EnvironmentAccess{Operations: []resourcepb.EnvironmentAccess_Operation{resourcepb.EnvironmentAccess_OPERATION_RESUME}, Environments: []*resourcepb.EnvironmentSelector{{BoundIdentity: &resourcepb.BoundIdentitySelector{Self: true}}}}}}}},
				})
				rules.PutBinding(&policypb.PolicyBinding{
					Identity: &policypb.PolicyResourceIdentity{Namespace: discoveryNamespace, Name: "test-binding"},
					Spec: &resourcepb.PolicyBindingSpec{
						Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: caller.UID}}},
						PolicySetRefs: []*resourcepb.SetReference{{Uid: policySetUID}},
					},
				})
			}
			identities := policy.View()
			manager, err := resume.NewManager(lifecycle.Options{
				Namespace: discoveryNamespace, Objects: objects.objects, Records: objects.records(), Identities: identities,
				EnvironmentRules: rules, PolicyReady: func() error { return nil },
				OperatorServiceCallers: []string{peertls.ActionsURI},
			})
			if err != nil {
				t.Fatal(err)
			}
			service, err := New(discoveryNamespace, objects.objects, identities, runtimeconfig.Catalog{}, manager, objects.options(Options{Claims: environmentclaims.Disabled()}))
			if err != nil {
				t.Fatal(err)
			}
			methods, err := Callers{Operators: []string{peertls.ActionsURI}}.Methods(nil)
			if err != nil {
				t.Fatal(err)
			}
			methods, err = methods.WithServiceDelegation([]string{environmentpb.EnvironmentService_ResumeEnvironment_FullMethodName}, []auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}}, identities)
			if err != nil {
				t.Fatal(err)
			}
			connection := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.SessionDispatcherURI, methods, func(server *grpc.Server) {
				environmentpb.RegisterEnvironmentServiceServer(server, service)
			}, peertls.ActionsURI)
			target := &identitypb.EnvironmentTarget{Namespace: discoveryNamespace, Name: environment.Name, Uid: string(environment.UID)}
			// Automatic wake has a separate policy: matching execution Identity plus opt-in.
			// Explicit resume below continues to require its current environment grant.
			wake, err := manager.AssessAutomaticWake(t.Context(), target, lifecycle.IdentityWakeCaller{
				Identity: &identitypb.Identity{Name: caller.Name, Uid: caller.UID},
			})
			wantWakeState := environmentlifecyclepb.WakeState_WAKE_STATE_ELIGIBLE
			wantWakeReason := environmentlifecyclepb.WakeReason_WAKE_REASON_UNSPECIFIED
			if tc.other {
				wantWakeState = environmentlifecyclepb.WakeState_WAKE_STATE_DENIED
				wantWakeReason = environmentlifecyclepb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED
			} else if !tc.allowOwn {
				wantWakeState = environmentlifecyclepb.WakeState_WAKE_STATE_DENIED
				wantWakeReason = environmentlifecyclepb.WakeReason_WAKE_REASON_RESUME_POLICY_DISABLED
			}
			if err != nil || wake.GetState() != wantWakeState || wake.GetReason() != wantWakeReason {
				t.Fatalf("automatic wake = %v, %v; want %v/%v", wake, err, wantWakeState, wantWakeReason)
			}
			request := &environmentpb.ResumeEnvironmentRequest{EnvironmentUid: target.GetUid()}
			if tc.token {
				request.ResumeToken = lifecycle.NewResumeToken(target, 3)
			}
			response, err := environmentpb.NewEnvironmentServiceClient(grpcmethods.AsCaller(connection, peertls.ActionsURI)).ResumeEnvironment(
				grpcmethods.WithActionDelegation(t, t.Context(), caller), request,
			)
			if status.Code(err) != tc.wantCode {
				t.Fatalf("ResumeEnvironment = %v, %v; want %v", response, err, tc.wantCode)
			}
			current := objects.environment(t, environment.Name)
			wantGeneration := int64(3)
			if tc.wantCode == codes.OK {
				wantGeneration++
				if response.GetOutcome() != environmentpb.ResumeOutcome_RESUME_OUTCOME_REQUESTED || response.GetEligibility().GetReason() != environmentlifecyclepb.ResumeEligibilityReason_RESUME_ELIGIBILITY_REASON_ALLOWED_IDENTITY_GRANT {
					t.Fatalf("resume did not use effective Identity grant: %v", response)
				}
			}
			if current.Spec.WakeGeneration != wantGeneration {
				t.Fatalf("wake generation = %d, want %d", current.Spec.WakeGeneration, wantGeneration)
			}
		})
	}
}

// Managers create directly; only launchers may attach an Action launch origin. Both roles
// must reach the handler over mTLS without acquiring one another's authority.
func TestServiceManagerCreateAdmission(t *testing.T) {
	objects := readerWithEnvironments(t)
	policy := newPolicy(t)
	identity := policy.CreateIdentityAndWait(t, "owner")
	service := newService(t, policy, objects, runtimeconfig.Catalog{}, Options{
		Claims:          environmentclaims.Disabled(),
		ServiceManagers: sets.New(peertls.AppURI), ServiceLaunchers: sets.New(peertls.ActionsURI),
	})
	methods, err := Callers{
		Readers:   []string{peertls.GitHubObserverURI},
		Managers:  []string{peertls.AppURI},
		Launchers: []string{peertls.ActionsURI},
	}.Methods(nil)
	if err != nil {
		t.Fatal(err)
	}
	connection := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.SessionDispatcherURI, methods, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, service)
	}, peertls.AppURI, peertls.ActionsURI, peertls.GitHubObserverURI, peertls.CentralSamplerURI)
	dial := func(serviceID string) environmentpb.EnvironmentServiceClient {
		t.Helper()
		return environmentpb.NewEnvironmentServiceClient(grpcmethods.AsCaller(connection, serviceID))
	}
	for _, tc := range []struct {
		name, actor string
		origin      bool
		code        codes.Code
	}{
		{name: "manager-direct", actor: peertls.AppURI},
		{name: "manager-action-origin", actor: peertls.AppURI, origin: true, code: codes.PermissionDenied},
		{name: "launcher-direct", actor: peertls.ActionsURI, code: codes.PermissionDenied},
		{name: "launcher-action-origin", actor: peertls.ActionsURI, origin: true, code: codes.InvalidArgument},
		{name: "reader-direct", actor: peertls.GitHubObserverURI, code: codes.PermissionDenied},
		{name: "ungranted-direct", actor: peertls.CentralSamplerURI, code: codes.PermissionDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := &environmentpb.CreateEnvironmentRequest{Name: tc.name, Template: "test", ActingIdentityUid: identity.UID}
			if tc.code == codes.OK {
				request.HarnessStoreUid = recordstoretesting.LaunchStorage(t, objects.rows, discoveryNamespace, request.Template)
			}
			if tc.origin {
				request.LaunchOrigin = &environmentpb.EnvironmentLaunchOrigin{CallerIdentity: &identitypb.Identity{Name: identity.Name, Uid: identity.UID}, ActionGroup: "test"}
			}
			rpc := dial(tc.actor)
			created, err := rpc.CreateEnvironment(t.Context(), request)
			if status.Code(err) != tc.code {
				t.Fatalf("create = %v, %v; want %v", created, err, tc.code)
			}
			stored, readErr := objects.rows.Get(t.Context(), types.NamespacedName{Namespace: discoveryNamespace, Name: tc.name})
			if tc.code != codes.OK {
				if !errors.Is(readErr, recordstore.ErrNotFound) {
					t.Fatalf("denied create wrote a Sandbox: %v", readErr)
				}
				return
			}
			if readErr != nil || created.GetUid() == "" || created.GetUid() != string(stored.UID) {
				t.Fatalf("persisted create = %v, %v; target %v", stored, readErr, created)
			}
			retried, err := rpc.CreateEnvironment(t.Context(), request)
			if err != nil || !proto.Equal(created, retried) {
				t.Fatalf("idempotent retry = %v, %v; want %v", retried, err, created)
			}
		})
	}
}
