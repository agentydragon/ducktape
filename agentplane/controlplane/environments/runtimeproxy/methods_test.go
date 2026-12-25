package runtimeproxy

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/observedstate"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	environmentruntimepb "github.com/agentydragon/ducktape/agentplane/env/runtime/control/environmentruntimepb"
	executorpb "github.com/agentydragon/ducktape/agentplane/env/runtime/execution/executorpb"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// registerStandIns registers servicers that answer Unimplemented to every call the policy admitted.
func registerStandIns(server *grpc.Server) {
	environmentruntimepb.RegisterGatewayLifecycleServer(server, environmentruntimepb.UnimplementedGatewayLifecycleServer{})
	environmentruntimepb.RegisterEnvironmentRuntimeServer(server, environmentruntimepb.UnimplementedEnvironmentRuntimeServer{})
	harnesshostpb.RegisterHarnessHostServer(server, harnesshostpb.UnimplementedHarnessHostServer{})
	executorpb.RegisterExecutorServer(server, executorpb.UnimplementedExecutorServer{})
}

func bearing(t *testing.T, token string) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	if token == "" {
		return ctx
	}
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
}

func TestEveryRPCRefusesLegacyBearerCallers(t *testing.T) {
	f := newSandboxFixture(t)
	g := f.newServer(t)
	methods := serverMethods(t, g)
	connection := serveServer(t, g, registerStandIns)
	for _, desc := range []grpc.ServiceDesc{environmentruntimepb.EnvironmentRuntime_ServiceDesc, environmentruntimepb.GatewayLifecycle_ServiceDesc, harnesshostpb.HarnessHost_ServiceDesc, executorpb.Executor_ServiceDesc} {
		for _, method := range grpcmethods.Of(desc) {
			want := codes.Unauthenticated
			if _, listed := methods[method.Name]; !listed {
				want = codes.PermissionDenied
			}
			for name, token := range map[string]string{
				"none": "", "app": f.appToken, "dispatcher": f.dispatcherToken,
				"unbound dispatcher": f.unboundDispatcherToken, "executor": f.executorToken,
				"controller": f.controllerToken, "workload": f.runtimeToken,
			} {
				if got := status.Code(method.Call(bearing(t, token), connection)); got != want {
					t.Errorf("%s %s: %v, want %v", method.Name, name, got, want)
				}
			}
		}
	}
}

func TestUnauthorizedExecutorCallerCannotReadEnvironmentFailureState(t *testing.T) {
	f := newSandboxFixture(t)
	sandbox := f.sandbox.DeepCopy()
	sandbox.Status.OperatingMode = sandboxapi.OperatingModeSuspended
	sandbox.Status.Incarnation = nil
	if err := f.rows.WriteStatus(t.Context(), sandbox); err != nil {
		t.Fatal(err)
	}
	g := f.newServer(t)
	connection := grpcmethods.Serve(t, serverMethods(t, g), func(server *grpc.Server) {
		executorpb.RegisterExecutorServer(server, &executorServer{server: &Gateway{}})
	})
	stream, err := executorpb.NewExecutorClient(connection).OpenSession(bearing(t, ""), &executorpb.OpenSessionRequest{
		Scope: &executorpb.ExecutionScope{
			Destination: &identitypb.SandboxDestination{
				Target: &identitypb.EnvironmentTarget{Namespace: f.namespace, Name: f.sandbox.Name, Uid: string(f.sandbox.UID)}, Owner: &identitypb.ServiceAccount{Namespace: f.namespace, Name: f.sandbox.Name},
			},
			ExpectedIncarnationUid: string(f.pod.UID), SessionId: "sampler-session",
		},
	})
	if err == nil {
		_, err = stream.Recv()
	}
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("unauthorized executor call error=%v, want Unauthenticated", err)
	}
	for _, detail := range status.Convert(err).Details() {
		if _, ok := detail.(*executorpb.ExecutionEnvironmentFailure); ok {
			t.Fatalf("unauthorized executor call disclosed the environment state: %v", detail)
		}
	}
}

func TestCheckpointedLauncherWithIncarnationRoutesAsSuspended(t *testing.T) {
	sandbox := &sandboxapi.Sandbox{}
	sandbox.Status.OperatingMode = sandboxapi.OperatingModeSuspended
	sandbox.Status.StopStage = observedstate.StopStageStopped
	sandbox.Status.Incarnation = &sandboxapi.Incarnation{Name: "launcher", UID: "pod-uid"}
	if phase := sandboxPhase(sandbox); phase != modeSuspended {
		t.Fatalf("checkpointed launcher phase = %s, want Suspended", phase)
	}
}

func TestRuntimeProxyServiceRolesStayMethodScoped(t *testing.T) {
	f := newSandboxFixture(t)
	g := f.newServer(t)
	g.config.RuntimeReaders = []string{peertls.AppURI, peertls.GitHubObserverURI}
	g.config.ControllerServices = []string{peertls.SandboxControllerURI}
	server := serveServer(t, g, registerStandIns)
	for _, actor := range proxyCallers {
		t.Run(actor, func(t *testing.T) {
			conn := grpcmethods.AsCaller(server, actor)
			for _, desc := range []grpc.ServiceDesc{environmentruntimepb.EnvironmentRuntime_ServiceDesc, environmentruntimepb.GatewayLifecycle_ServiceDesc, harnesshostpb.HarnessHost_ServiceDesc, executorpb.Executor_ServiceDesc} {
				for _, method := range grpcmethods.Of(desc) {
					allowed := false
					switch method.Name {
					case environmentruntimepb.EnvironmentRuntime_GetStatus_FullMethodName:
						allowed = actor == peertls.AppURI || actor == peertls.GitHubObserverURI
					case harnesshostpb.HarnessHost_ListSessions_FullMethodName:
						allowed = actor == peertls.SessionsURI
					case harnesshostpb.HarnessHost_RestoreHandoff_FullMethodName, harnesshostpb.HarnessHost_InspectHandoff_FullMethodName, harnesshostpb.HarnessHost_FenceSession_FullMethodName, harnesshostpb.HarnessHost_CreateSession_FullMethodName, harnesshostpb.HarnessHost_SubmitInput_FullMethodName, harnesshostpb.HarnessHost_ChangeModel_FullMethodName, harnesshostpb.HarnessHost_ChangeReasoningEffort_FullMethodName, harnesshostpb.HarnessHost_InterruptTurn_FullMethodName, harnesshostpb.HarnessHost_WatchSessions_FullMethodName:
						allowed = actor == peertls.SessionsURI
					case environmentruntimepb.GatewayLifecycle_Observe_FullMethodName, environmentruntimepb.GatewayLifecycle_PrepareSuspend_FullMethodName, environmentruntimepb.GatewayLifecycle_ResumeAdmission_FullMethodName, environmentruntimepb.GatewayLifecycle_Quiesce_FullMethodName, environmentruntimepb.EnvironmentRuntime_Quiesce_FullMethodName, environmentruntimepb.EnvironmentRuntime_PrepareSuspend_FullMethodName, environmentruntimepb.EnvironmentRuntime_ResumeAdmission_FullMethodName:
						allowed = actor == peertls.SandboxControllerURI
					default:
						if strings.HasPrefix(method.Name, "/"+executorpb.Executor_ServiceDesc.ServiceName+"/") {
							allowed = actor == peertls.CentralSamplerURI
						}
					}
					want := codes.PermissionDenied
					if allowed {
						want = codes.Unimplemented
					}
					ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
					err := method.Call(ctx, conn)
					cancel()
					if status.Code(err) != want {
						t.Fatalf("%s actor=%s: %v,want=%s", method.Name, actor, err, want)
					}
				}
			}
		})
	}
}

func TestEmptyServiceGrantsAdmitNobody(t *testing.T) {
	f := newSandboxFixture(t)
	g := f.newServer(t)
	g.config.RuntimeReaders = nil
	g.config.ControllerServices = nil
	connection := serveServer(t, g, registerStandIns)
	for _, desc := range []grpc.ServiceDesc{environmentruntimepb.EnvironmentRuntime_ServiceDesc} {
		for _, method := range grpcmethods.Of(desc) {
			for _, actor := range proxyCallers {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				err := method.Call(ctx, grpcmethods.AsCaller(connection, actor))
				cancel()
				if status.Code(err) != codes.PermissionDenied {
					t.Errorf("%s %s = %v, want PermissionDenied", method.Name, actor, err)
				}
			}
		}
	}
}
