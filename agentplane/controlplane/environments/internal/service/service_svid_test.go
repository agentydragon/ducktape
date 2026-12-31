package service

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/resume"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/lifecycle"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func TestEnvironmentMethodMapGrantsExactSettingsMutation(t *testing.T) {
	objects := readerWithEnvironments(t, environmentObject(environmentUID))
	policy := newPolicy(t)
	service := newService(t, policy, objects, runtimeconfig.Catalog{}, Options{
		Claims: environmentclaims.Disabled(),
	})
	methods, err := (DirectServiceMethods{
		testMethodCaller: {environmentpb.EnvironmentService_SetEnvironmentWakeOnSend_FullMethodName},
	}).Methods(nil)
	if err != nil {
		t.Fatal(err)
	}
	server := grpcmethods.ServeTLS(t, peertls.EnvironmentControllerURI, methods, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, service)
	}, testMethodCaller, peertls.ActionsURI)
	client := environmentpb.NewEnvironmentServiceClient(grpcmethods.AsCaller(server, testMethodCaller))
	request := &environmentpb.SetEnvironmentWakeOnSendRequest{EnvironmentUid: environmentUID, WakeOnSend: true}
	if _, err := client.SetEnvironmentWakeOnSend(t.Context(), request); err != nil {
		t.Fatalf("the assigned RPC must work without any legacy role: %v", err)
	}
	if current := objects.environment(t, environmentName); !current.Spec.WakeOnSend {
		t.Fatal("the assigned RPC did not persist the new policy")
	}
	if _, err := client.SetEnvironmentIdleSuspend(t.Context(), &environmentpb.SetEnvironmentIdleSuspendRequest{EnvironmentUid: environmentUID}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("an unset RPC must stay denied: %v", err)
	}
	actions := environmentpb.NewEnvironmentServiceClient(grpcmethods.AsCaller(server, peertls.ActionsURI))
	if _, err := actions.SetEnvironmentWakeOnSend(t.Context(), request); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("the unlisted Action Service must not receive a direct grant: %v", err)
	}
}

func TestEnvironmentServiceServiceRolesStayMethodScoped(t *testing.T) {
	const (
		readerID   = peertls.CentralSamplerURI
		managerID  = peertls.SessionsURI
		operatorID = peertls.ActionsURI
	)
	environment := environmentObject(environmentUID)
	environment.Spec.WakeGeneration = 3
	environment.Status.OperatingMode = environmentapi.OperatingModeSuspended
	environment.Status.StopStage = observedstate.StopStageStopped
	idle := observedstate.SuspendedByIdle
	environment.Status.SuspendedBy = &idle
	environment.Status.SuspendedAtWakeGeneration = proto.Int64(3)
	objects := readerWithEnvironments(t, environment)
	policy := newPolicy(t)
	agent := policy.CreateIdentityAndWait(t, "agent")
	identities := policy.View()
	lifecycleManager, err := resume.NewManager(lifecycle.Options{
		Namespace: discoveryNamespace, Objects: objects.objects, Records: objects.records(), Identities: identities,
		OperatorServiceCallers: []string{operatorID},
	})
	if err != nil {
		t.Fatal(err)
	}
	service, err := New(discoveryNamespace, objects.objects, identities, runtimeconfig.Catalog{}, lifecycleManager, objects.options(Options{
		Claims: environmentclaims.Disabled(),
	}))
	if err != nil {
		t.Fatal(err)
	}
	methods, err := DirectServiceMethods{
		readerID:   {environmentpb.EnvironmentService_ListEnvironments_FullMethodName},
		managerID:  {environmentpb.EnvironmentService_SetEnvironmentWakeOnSend_FullMethodName},
		creatorID:  {environmentpb.EnvironmentService_CreateEnvironment_FullMethodName},
		operatorID: {environmentpb.EnvironmentService_ResumeEnvironment_FullMethodName},
	}.Methods(nil)
	if err != nil {
		t.Fatal(err)
	}
	connection := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.SessionDispatcherURI, methods, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, service)
	}, readerID, managerID, operatorID, creatorID)

	dial := func(serviceID string) environmentpb.EnvironmentServiceClient {
		t.Helper()
		return environmentpb.NewEnvironmentServiceClient(grpcmethods.AsCaller(connection, serviceID))
	}
	target := &identitypb.EnvironmentTarget{Namespace: discoveryNamespace, Name: environmentName, Uid: environmentUID}
	reader := dial(readerID)
	listed, err := reader.ListEnvironments(t.Context(), &environmentpb.ListEnvironmentsRequest{Limit: 10})
	if err != nil || len(listed.GetItems()) != 1 {
		t.Fatalf("service reader list = %v, %v", listed, err)
	}
	if _, err := reader.SetEnvironmentWakeOnSend(t.Context(), &environmentpb.SetEnvironmentWakeOnSendRequest{EnvironmentUid: target.GetUid(), WakeOnSend: true}); status.Code(err) == 0 {
		t.Fatal("service reader mutated Environment wake policy")
	}
	manager := dial(managerID)
	if _, err := manager.ListEnvironments(t.Context(), &environmentpb.ListEnvironmentsRequest{Limit: 10}); status.Code(err) == 0 {
		t.Fatal("service manager inherited the reader role")
	}
	if _, err := manager.SetEnvironmentWakeOnSend(t.Context(), &environmentpb.SetEnvironmentWakeOnSendRequest{EnvironmentUid: target.GetUid(), WakeOnSend: true}); err != nil {
		t.Fatalf("service manager could not change wake policy: %v", err)
	}
	creator := dial(creatorID)
	if _, err := creator.SetEnvironmentWakeOnSend(t.Context(), &environmentpb.SetEnvironmentWakeOnSendRequest{EnvironmentUid: target.GetUid(), WakeOnSend: true}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("direct creator acquired manager authority: %v", err)
	}
	createRequest := &environmentpb.CreateEnvironmentRequest{
		Name: "service-created", Spec: recordstoretesting.NewPodSpec(t, objects.rows, discoveryNamespace, agent.UID), ActingIdentityUid: agent.UID,
	}
	created, err := creator.CreateEnvironment(t.Context(), createRequest)
	createdEnvironment := objects.environment(t, "service-created")
	if err != nil || created.GetUid() != string(createdEnvironment.UID) {
		t.Fatalf("direct creator create = %v, %v", created, err)
	}
	retried, err := creator.CreateEnvironment(t.Context(), createRequest)
	if err != nil || !proto.Equal(created, retried) {
		t.Fatalf("direct creator retry = %v, %v; want exact original target %v", retried, err, created)
	}
	operator := dial(operatorID)
	response, err := operator.ResumeEnvironment(t.Context(), &environmentpb.ResumeEnvironmentRequest{EnvironmentUid: target.GetUid()})
	if err != nil || response.GetOutcome() != environmentpb.ResumeOutcome_RESUME_OUTCOME_REQUESTED {
		t.Fatalf("service operator resume = %v, %v", response, err)
	}
	updated := objects.environment(t, environmentName)
	if !updated.Spec.Running || updated.Spec.WakeGeneration != 4 {
		t.Fatalf("service operator did not update desired state: running=%t generation=%d", updated.Spec.Running, updated.Spec.WakeGeneration)
	}
}

const (
	creatorID = peertls.RuntimeProxyURI
	actionsID = peertls.ActionsURI
)

func TestEnvironmentServiceActionDelegationKeepsIdentityScopeAndNoLifecycleAuthority(t *testing.T) {
	const (
		identityName = "agent"
		otherName    = "other-agent"
	)
	current := environmentObject(environmentUID)
	current.Spec.Identity = &environmentapi.IdentityRef{UID: uuid.NewString()}
	other := environmentObject(otherEnvironmentUID)
	other.Name = "other-workspace"
	other.Spec.Identity = &environmentapi.IdentityRef{UID: uuid.NewString()}
	objects := readerWithEnvironments(t, current, other)
	policy := newPolicy(t)
	identity := policy.CreateIdentityAndWait(t, identityName)
	otherIdentity := policy.CreateIdentityAndWait(t, otherName)
	current.Spec.Identity.UID, other.Spec.Identity.UID = identity.UID, otherIdentity.UID
	objects.record(t, current)
	objects.record(t, other)
	identities := policy.View()
	lifecycleManager, err := resume.NewManager(lifecycle.Options{
		Namespace: discoveryNamespace, Objects: objects.objects, Records: objects.records(), Identities: identities,
		OperatorServiceCallers: []string{actionsID},
	})
	if err != nil {
		t.Fatal(err)
	}
	service, err := New(discoveryNamespace, objects.objects, identities, runtimeconfig.Catalog{}, lifecycleManager, objects.options(Options{
		Claims: environmentclaims.Disabled(),
	}))
	if err != nil {
		t.Fatal(err)
	}
	methods, err := DirectServiceMethods{
		actionsID: {environmentpb.EnvironmentService_ListEnvironments_FullMethodName, environmentpb.EnvironmentService_GetEnvironment_FullMethodName},
	}.Methods(nil)
	if err != nil {
		t.Fatal(err)
	}
	methods, err = methods.WithServiceDelegation([]string{
		environmentpb.EnvironmentService_ListEnvironments_FullMethodName,
		environmentpb.EnvironmentService_GetEnvironment_FullMethodName,
	}, []auth.ServiceDelegator{{SPIFFEID: actionsID}}, identities)
	if err != nil {
		t.Fatal(err)
	}
	connection := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.SessionDispatcherURI, methods, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, service)
	}, actionsID)
	client := environmentpb.NewEnvironmentServiceClient(grpcmethods.AsCaller(connection, actionsID))
	target := &identitypb.EnvironmentTarget{Namespace: discoveryNamespace, Name: environmentName, Uid: environmentUID}

	direct, err := client.ListEnvironments(t.Context(), &environmentpb.ListEnvironmentsRequest{Limit: 10})
	if err != nil || len(direct.GetItems()) != 2 {
		t.Fatalf("direct Actions component reader = %v, %v; want both Environments", direct, err)
	}
	delegated := grpcmethods.WithActionDelegation(t, t.Context(), identity)
	listed, err := client.ListEnvironments(delegated, &environmentpb.ListEnvironmentsRequest{Limit: 10})
	if err != nil || len(listed.GetItems()) != 1 || listed.GetItems()[0].GetName() != environmentName {
		t.Fatalf("delegated Actions list = %v, %v; want only effective Identity's Environment", listed, err)
	}
	if _, err := client.GetEnvironment(delegated, &environmentpb.GetEnvironmentRequest{EnvironmentUid: target.GetUid()}); err != nil {
		t.Fatalf("delegated Actions GetEnvironment = %v", err)
	}
	foreignTarget := &identitypb.EnvironmentTarget{Namespace: discoveryNamespace, Name: other.Name, Uid: string(other.UID)}
	if _, err := client.GetEnvironment(delegated, &environmentpb.GetEnvironmentRequest{EnvironmentUid: foreignTarget.GetUid()}); status.Code(err) != codes.NotFound {
		t.Fatalf("delegated Actions read crossed Identity binding: %v", err)
	}
	stale := grpcmethods.WithActionDelegation(t, t.Context(), auth.Identity{Name: identityName, UID: "agent-uid-replaced"})
	if _, err := client.ListEnvironments(stale, &environmentpb.ListEnvironmentsRequest{Limit: 10}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("stale delegated Identity UID was admitted: %v", err)
	}
	if _, err := client.SetEnvironmentWakeOnSend(delegated, &environmentpb.SetEnvironmentWakeOnSendRequest{EnvironmentUid: target.GetUid(), WakeOnSend: true}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("delegated Action inherited lifecycle manager authority: %v", err)
	}
	if _, err := client.ResumeEnvironment(delegated, &environmentpb.ResumeEnvironmentRequest{EnvironmentUid: target.GetUid()}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("delegated Action inherited operator authority: %v", err)
	}
}

func TestEmbeddedSessionsRequiresMethodGrant(t *testing.T) {
	const read = environmentpb.EnvironmentService_GetEnvironment_FullMethodName
	const wake = environmentpb.EnvironmentService_WakeEnvironment_FullMethodName
	rule, err := auth.Services([]string{peertls.SessionsURI})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		methods auth.Methods
		want    codes.Code
	}{
		{"granted", auth.Methods{read: rule, wake: rule}, codes.InvalidArgument},
		{"unlisted", auth.Methods{environmentpb.EnvironmentService_ListEnvironments_FullMethodName: rule}, codes.PermissionDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewSessions(&Service{}, tc.methods, time.Second)
			if _, err := c.GetEnvironment(t.Context(), &environmentpb.GetEnvironmentRequest{}); status.Code(err) != tc.want {
				t.Errorf("get: %v, want %v", err, tc.want)
			}
			if _, err := c.WakeEnvironment(t.Context(), &environmentpb.WakeEnvironmentRequest{}); status.Code(err) != tc.want {
				t.Errorf("wake: %v, want %v", err, tc.want)
			}
		})
	}
}
