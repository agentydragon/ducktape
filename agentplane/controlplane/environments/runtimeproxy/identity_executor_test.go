package runtimeproxy

import (
	"bytes"
	"context"
	"net"
	"strconv"
	"testing"
	"time"

	process "github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/processpb"
	"github.com/agentydragon/ducktape/agentplane/env/api/processbackendpb"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeproxy/forwarding"
	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/native"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/testing/limitstest"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/typedbackend"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/delegationconfig"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func (f *environmentFixture) serveIdentityRuntime(t *testing.T, g *Server, boot string, executor executorpb.ExecutorServer, processes ...processbackendpb.ProcessBackendServiceServer) forwarding.Destination {
	t.Helper()
	destination, err := g.runtimeDestination(t.Context(), f.environment)
	if err != nil {
		t.Fatal(err)
	}
	security := peertls.Security{Mode: peertls.MutualTLS, TLS: &f.runtimeTLS}
	creds, err := security.ServerCredentials(peertls.RuntimeProxyURI)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(grpc.Creds(creds))
	environmentruntimepb.RegisterEnvironmentRuntimeServer(server, &observedRuntime{environmentUID: string(f.environment.UID), incarnationUID: string(f.pod.UID), bootID: boot})
	executorpb.RegisterExecutorServer(server, executor)
	for _, backend := range processes {
		processbackendpb.RegisterProcessBackendServiceServer(server, backend)
	}
	destination.Target = grpcserver.Serve(t, server)
	_, done, _ := runObserver(t, g, destination)
	awaitConnection(t, g, string(f.environment.UID), boot, done)
	host, portString, err := net.SplitHostPort(destination.Target)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portString)
	if err != nil {
		t.Fatal(err)
	}
	generation := int64(1)
	if previous := f.environment.Status.RuntimeAssignment; previous != nil {
		generation = previous.Generation + 1
	}
	f.environment.Status.RuntimeAssignment = &environmentapi.RuntimeAssignment{
		Generation: generation, Admission: environmentapi.RuntimeServing, AcceptedBootID: boot,
		Host: host, Port: int32(port), ExpectedPeerURI: destination.PeerURI, IncarnationUID: string(f.pod.UID),
	}
	if err := f.rows.WriteStatus(t.Context(), f.environment); err != nil {
		t.Fatal(err)
	}
	return destination
}

func TestIdentityExecutor(t *testing.T) {
	f := newEnvironmentFixture(t)
	policy := policyservicetesting.New(t, f.namespace, peertls.EnvironmentControllerURI)
	a := workloadauthtesting.NewWorkload(t, api, policy, f.namespace, "builder-a")
	b := workloadauthtesting.NewWorkload(t, api, policy, f.namespace, "builder-b")
	identities := policy.View()
	health := watchhealth.New()
	health.MarkSynced()
	grant := &auth.ServiceDelegationConfig{
		Actors:  []auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}},
		Methods: []string{executorpb.Executor_OpenSession_FullMethodName, executorpb.Executor_StartProcess_FullMethodName},
	}
	config := Config{
		Namespace: f.namespace, RunnerSecurity: peertls.Security{Mode: peertls.MutualTLS, TLS: &f.serverTLS},
		ControlTiming:      ControlTiming{LivenessTimeout: 10 * time.Second},
		ControllerServices: []string{peertls.ActionsURI},
		ExecutorWorkloads:  a.SVIDResolver(t, []string{f.namespace}, identities), ExecutorDelegation: grant,
	}
	g, err := New(config, f.objects, f.rows, health, identities)
	if err != nil {
		t.Fatal(err)
	}
	methods, err := g.Methods()
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range grpcmethods.Of(executorpb.Executor_ServiceDesc) {
		if _, ok := methods[method.Name]; !ok {
			t.Errorf("%s is missing", method.Name)
		}
	}
	proxy := grpcmethods.ServeTLS(t, peertls.SessionDispatcherURI, methods, g.RegisterProxy, a.URI, b.URI, peertls.ActionsURI, peertls.CentralSamplerURI)
	client := executorpb.NewExecutorClient(proxy)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	direct := grpcmethods.Caller(ctx, a.URI)
	actor := grpcmethods.Caller(ctx, peertls.ActionsURI)
	delegated := grpcmethods.WithActionDelegation(t, actor, a.Identity)
	bind := func(identity auth.Identity) {
		t.Helper()
		f.environment.Spec.Identity = &environmentapi.IdentityRef{UID: identity.UID}
		if err := f.rows.WriteSpec(ctx, f.environment); err != nil {
			t.Fatal(err)
		}
	}
	f.environment.Spec.Running = true
	// A stale display name matches B. Only A holds the bound UID.
	bind(auth.Identity{Name: b.Identity.Name, UID: a.Identity.UID})
	f.serveIdentityRuntime(t, g, "first-boot", &echoForwardExecutor{})
	uid := string(f.environment.UID)
	open := func(ctx context.Context) *executorpb.StartProcessRequest {
		t.Helper()
		stream, err := client.OpenSession(ctx, &executorpb.OpenSessionRequest{EnvironmentUid: uid, Scope: &executorpb.ExecutionScope{}, RequestId: "open"})
		if err != nil {
			t.Fatal(err)
		}
		first, err := stream.Recv()
		if err != nil || first.GetIncarnationUid() != string(f.pod.UID) || first.GetExecutionSessionId() == "" {
			t.Fatalf("open: %v, %v", first, err)
		}
		if len(first.GetNativeFrames()) != 1 || string(first.GetNativeFrames()[0].GetPayload()) != `{"id":"1","result":{}}` {
			t.Fatalf("forwarded NativeFrames: %v", first.GetNativeFrames())
		}
		return &executorpb.StartProcessRequest{EnvironmentUid: uid, Scope: &executorpb.ExecutionScope{ExpectedIncarnationUid: first.IncarnationUid}, ExecutionSessionId: first.ExecutionSessionId, RequestId: "start", ProcessId: "build", Argv: []string{"./build.sh"}}
	}
	start := func(ctx context.Context, request *executorpb.StartProcessRequest, want codes.Code) {
		t.Helper()
		response, err := client.StartProcess(ctx, request)
		if status.Code(err) != want || err == nil && response.GetProcessId() != request.ProcessId {
			t.Fatalf("start: %v, %v, want %v", response, err, want)
		}
	}
	command := open(direct)
	unfenced := proto.CloneOf(command)
	unfenced.Scope.ExpectedIncarnationUid = ""
	start(direct, unfenced, codes.InvalidArgument)
	resume, err := client.OpenSession(direct, &executorpb.OpenSessionRequest{
		EnvironmentUid: uid, Scope: unfenced.Scope, ResumeSessionId: &command.ExecutionSessionId, RequestId: "unfenced-resume",
	})
	if err == nil {
		_, err = resume.Recv()
	}
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("unfenced resume = %v", err)
	}
	start(direct, command, codes.OK)
	command.Scope.IdentityUid = new(b.Identity.UID)
	start(direct, command, codes.InvalidArgument)
	command.Scope.IdentityUid = new("")
	start(delegated, command, codes.InvalidArgument)
	command.Scope.IdentityUid = nil
	missing := proto.CloneOf(command)
	missing.EnvironmentUid = ""
	start(direct, missing, codes.InvalidArgument)
	queued := open(delegated)
	start(delegated, queued, codes.OK)
	start(grpcmethods.Caller(ctx, b.URI), command, codes.PermissionDenied)
	start(grpcmethods.WithActionDelegation(t, actor, b.Identity), command, codes.PermissionDenied)
	start(actor, command, codes.PermissionDenied)
	start(grpcmethods.WithActionDelegation(t, grpcmethods.Caller(ctx, peertls.CentralSamplerURI), a.Identity), command, codes.PermissionDenied)
	if _, err := client.ReadProcess(delegated, &executorpb.ReadProcessRequest{EnvironmentUid: uid, Scope: command.Scope}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("ungranted delegated method: %v", err)
	}
	for caller, want := range map[context.Context]codes.Code{direct: codes.Unauthenticated, delegated: codes.PermissionDenied} {
		if _, err := environmentruntimepb.NewEnvironmentRuntimeClient(proxy).Quiesce(caller, nil); status.Code(err) != want {
			t.Fatalf("Identity lifecycle call: %v", err)
		}
	}
	// Simulate a dispatch delayed past a rebind. Keep the old Runtime healthy
	// so neither a broken connection nor a stale incarnation can mask an auth bug.
	queued.RequestId = "queued"
	bind(b.Identity)
	start(delegated, queued, codes.PermissionDenied)
	start(direct, command, codes.PermissionDenied)
	second := grpcmethods.Caller(ctx, b.URI)
	current := open(second)
	start(second, current, codes.OK)

	f.environment.Spec.Identity = nil
	if err := f.rows.WriteSpec(ctx, f.environment); err != nil {
		t.Fatal(err)
	}
	start(second, current, codes.PermissionDenied)
	bind(b.Identity)

	// A held handle does not bypass admission during drain.
	f.environment.Status.RuntimeAssignment.Generation++
	f.environment.Status.RuntimeAssignment.Admission = environmentapi.RuntimeDraining
	if err := f.rows.WriteStatus(ctx, f.environment); err != nil {
		t.Fatal(err)
	}
	start(second, current, codes.Unavailable)
	// Caller A lost its binding. Do not disclose even the drain state.
	foreign, err := client.OpenSession(direct, &executorpb.OpenSessionRequest{
		EnvironmentUid: uid, Scope: &executorpb.ExecutionScope{}, RequestId: "foreign",
	})
	if err == nil {
		_, err = foreign.Recv()
	}
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("foreign open while draining = %v", err)
	}
	for _, detail := range status.Convert(err).Details() {
		if _, ok := detail.(*executorpb.ExecutionEnvironmentFailure); ok {
			t.Fatalf("foreign open disclosed the Environment state: %v", detail)
		}
	}
	f.environment.Status.RuntimeAssignment.Admission = environmentapi.RuntimeServing

	// The observer remains connected while the controller replaces its accepted boot.
	f.environment.Status.RuntimeAssignment.AcceptedBootID = "replacement"
	f.environment.Status.RuntimeAssignment.Generation++
	if err := f.rows.WriteStatus(ctx, f.environment); err != nil {
		t.Fatal(err)
	}
	start(second, current, codes.Unavailable)

	f.createReadyPod(t, "replacement")
	f.environment.Status.Incarnation = &environmentapi.Incarnation{Name: f.pod.Name, UID: string(f.pod.UID)}
	if err := f.rows.WriteStatus(ctx, f.environment); err != nil {
		t.Fatal(err)
	}
	f.serveIdentityRuntime(t, g, "replacement", &echoForwardExecutor{})
	start(second, current, codes.FailedPrecondition)
	start(second, open(second), codes.OK)
}

func TestNativeExecutorRoutes(t *testing.T) {
	f := newEnvironmentFixture(t)
	policy := policyservicetesting.New(t, f.namespace, peertls.EnvironmentControllerURI)
	bound := workloadauthtesting.NewWorkload(t, api, policy, f.namespace, "bound")
	other := workloadauthtesting.NewWorkload(t, api, policy, f.namespace, "other")
	identities := policy.View()
	health := watchhealth.New()
	health.MarkSynced()
	g, err := New(Config{
		Namespace: f.namespace, RunnerSecurity: peertls.Security{Mode: peertls.MutualTLS, TLS: &f.serverTLS},
		ControlTiming: ControlTiming{LivenessTimeout: 10 * time.Second},
		ExecutorDelegation: &auth.ServiceDelegationConfig{
			Actors:  []auth.ServiceDelegator{{SPIFFEID: peertls.CentralSamplerURI}},
			Methods: []string{executorpb.Executor_OpenSession_FullMethodName, executorpb.Executor_StartProcess_FullMethodName, executorpb.Executor_ReadProcess_FullMethodName, executorpb.Executor_WriteProcess_FullMethodName},
		},
		ExecutorWorkloads: bound.SVIDResolver(t, []string{f.namespace}, identities),
	}, f.objects, f.rows, health, identities)
	if err != nil {
		t.Fatal(err)
	}
	f.environment.Spec.Running = true
	f.environment.Spec.Identity = &environmentapi.IdentityRef{UID: bound.Identity.UID}
	if err := f.rows.WriteSpec(t.Context(), f.environment); err != nil {
		t.Fatal(err)
	}
	core, err := native.NewWithLimits(limitstest.Native())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = core.Close() })
	destination := f.serveIdentityRuntime(t, g, "native-boot", typedbackend.New(core, nil))
	uid := string(f.environment.UID)
	t.Run("Environments", func(t *testing.T) {
		methods, err := g.Methods()
		if err != nil {
			t.Fatal(err)
		}
		conn := grpcmethods.ServeTLS(t, peertls.SessionDispatcherURI, methods, g.RegisterProxy, bound.URI, other.URI, peertls.CentralSamplerURI)
		client := executorpb.NewExecutorClient(conn)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		checkProcess(t, client, uid, grpcmethods.Caller(ctx, bound.URI), grpcmethods.Caller(ctx, other.URI))
		t.Run("CentralSampler", func(t *testing.T) {
			caller := grpcmethods.Caller(ctx, peertls.CentralSamplerURI)
			delegated := func(id auth.Identity) context.Context {
				t.Helper()
				data, err := auth.MarshalDelegation(&delegationpb.Delegation{
					EffectiveCaller: &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{Uid: id.UID}},
					Provenance:      &delegationpb.Delegation_Session{Session: &delegationpb.SessionProvenance{SessionId: "1741f3ae-5a54-42bb-bbec-f5a33339cf1b"}},
				})
				if err != nil {
					t.Fatal(err)
				}
				return metadata.AppendToOutgoingContext(caller, auth.DelegationMetadataKey, string(data))
			}
			checkProcess(t, client, uid, delegated(bound.Identity), delegated(other.Identity))
		})
	})
	t.Run("Gateway", func(t *testing.T) {
		gateway, _ := assignedGateway(t, f, destination, "native-boot")
		methods, err := gateway.Methods()
		if err != nil {
			t.Fatal(err)
		}
		conn := grpcmethods.ServeTLS(t, peertls.RuntimeProxyURI, methods, gateway.RegisterGateway, peertls.CentralSamplerURI, bound.URI, other.URI)
		// The standalone Gateway has neither an admission rule nor a handler.
		for _, method := range grpcmethods.Of(executorpb.Executor_ServiceDesc) {
			if _, ok := methods[method.Name]; ok {
				t.Errorf("Gateway still grants %s", method.Name)
			}
			for _, actor := range []string{peertls.CentralSamplerURI, bound.URI, other.URI} {
				ctx, cancel := context.WithTimeout(grpcmethods.Caller(t.Context(), actor), 5*time.Second)
				err := method.Call(ctx, conn)
				cancel()
				if status.Code(err) != codes.Unimplemented {
					t.Errorf("Gateway %s as %s = %v, want Unimplemented", method.Name, actor, err)
				}
			}
		}
	})
}

func checkProcess(t *testing.T, client executorpb.ExecutorClient, uid string, caller context.Context, denied ...context.Context) {
	t.Helper()
	const denial = codes.PermissionDenied
	scope := &executorpb.ExecutionScope{}
	open := &executorpb.OpenSessionRequest{EnvironmentUid: uid, Scope: scope, RequestId: "open"}
	stream, err := client.OpenSession(caller, open)
	if err != nil {
		t.Fatal(err)
	}
	first, err := stream.Recv()
	if err != nil || first.GetExecutionSessionId() == "" || first.GetIncarnationUid() == "" {
		t.Fatalf("open: %v, %v", first, err)
	}
	fence := proto.CloneOf(scope)
	fence.ExpectedIncarnationUid = first.IncarnationUid
	start := &executorpb.StartProcessRequest{
		EnvironmentUid: uid, Scope: fence, ExecutionSessionId: first.ExecutionSessionId,
		RequestId: "start", ProcessId: "copy", Argv: []string{"/usr/bin/head", "-c", "3"}, Cwd: "file:///tmp", PipeStdin: true,
	}
	read := &executorpb.ReadProcessRequest{
		EnvironmentUid: uid, Scope: fence, ExecutionSessionId: first.ExecutionSessionId,
		RequestId: "read", ProcessId: start.ProcessId, MaxBytes: 1024, WaitMs: 1000,
	}
	for i, foreign := range denied {
		s, err := client.OpenSession(foreign, open)
		if err == nil {
			_, err = s.Recv()
		}
		if status.Code(err) != denial {
			t.Fatalf("caller %d open: %v, want %v", i, err, denial)
		}
		if _, err := client.StartProcess(foreign, start); status.Code(err) != denial {
			t.Fatalf("caller %d start: %v, want %v", i, err, denial)
		}
	}
	if r, err := client.StartProcess(caller, start); err != nil || r.GetProcessId() != start.ProcessId {
		t.Fatalf("start: %v, %v", r, err)
	}
	data := []byte{0, 0xff, 'x'}
	write := &executorpb.WriteProcessRequest{
		EnvironmentUid: uid, Scope: fence, ExecutionSessionId: first.ExecutionSessionId,
		RequestId: "write", ProcessId: start.ProcessId, WriteId: "input", Data: data,
	}
	for i, foreign := range denied {
		if _, err := client.WriteProcess(foreign, write); status.Code(err) != denial {
			t.Fatalf("caller %d write: %v, want %v", i, err, denial)
		}
		if _, err := client.ReadProcess(foreign, read); status.Code(err) != denial {
			t.Fatalf("caller %d read: %v, want %v", i, err, denial)
		}
	}
	if r, err := client.WriteProcess(caller, write); err != nil || r.GetStatus().GetOutcome() != executorpb.ExecutionStatus_OUTCOME_COMPLETED {
		t.Fatalf("write: %v, %v", r, err)
	}
	var output []byte
	for {
		r, err := client.ReadProcess(caller, read)
		if err != nil || r.GetStatus().GetOutcome() != executorpb.ExecutionStatus_OUTCOME_COMPLETED {
			t.Fatalf("read: %v, %v", r, err)
		}
		for _, chunk := range r.Chunks {
			if chunk.Stream != "stdout" {
				t.Fatalf("unexpected output: %v", chunk)
			}
			output = append(output, chunk.Data...)
		}
		if r.Closed {
			if r.ExitCode == nil || *r.ExitCode != 0 || !bytes.Equal(output, data) {
				t.Fatalf("output %x, want %x; final read: %v", output, data, r)
			}
			return
		}
		if r.NextSeq > 0 {
			read.AfterSeq = proto.Uint64(r.NextSeq - 1)
		}
	}
}

func TestProcessServiceAcrossReplicas(t *testing.T) {
	f := newEnvironmentFixture(t)
	policy := policyservicetesting.New(t, f.namespace, peertls.EnvironmentControllerURI)
	bound := workloadauthtesting.NewWorkload(t, api, policy, f.namespace, "test-bound")
	other := workloadauthtesting.NewWorkload(t, api, policy, f.namespace, "test-other")
	identities := policy.View()
	health := watchhealth.New()
	health.MarkSynced()
	grant := &auth.ServiceDelegationConfig{Actors: []auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}}, Methods: []string{process.ProcessService_StartProcess_FullMethodName}}
	config := Config{
		Namespace: f.namespace, RunnerSecurity: peertls.Security{Mode: peertls.MutualTLS, TLS: &f.serverTLS},
		ControlTiming:     ControlTiming{LivenessTimeout: 10 * time.Second},
		ExecutorWorkloads: bound.SVIDResolver(t, []string{f.namespace}, identities), ExecutorDelegation: grant,
	}
	if _, err := New(config, f.objects, f.rows, health, identities); err == nil {
		t.Fatal("accepted start delegation without write")
	}
	config.ExecutorDelegation = nil
	config.ProcessDelegation = &delegationconfig.ServiceDelegation{
		ToolHosts: proto.Bool(true),
		Actors:    []*delegationconfig.ServiceDelegator{{SpiffeId: proto.String(peertls.ActionsURI)}},
	}
	replica := func() (*Server, process.ProcessServiceClient) {
		t.Helper()
		g, err := New(config, f.objects, f.rows, health, identities)
		if err != nil {
			t.Fatal(err)
		}
		rules, err := g.Methods()
		if err != nil {
			t.Fatal(err)
		}
		return g, process.NewProcessServiceClient(grpcmethods.ServeTLS(t, peertls.SessionDispatcherURI, rules, g.RegisterProxy, bound.URI, other.URI, peertls.ActionsURI, peertls.CentralSamplerURI, peertls.MCPEdgeURI))
	}
	first, a := replica()
	config.ProcessDelegation = &delegationconfig.ServiceDelegation{ToolHosts: proto.Bool(true)}
	second, b := replica()
	f.environment.Spec.Running = true
	f.environment.Spec.Identity = &environmentapi.IdentityRef{UID: bound.Identity.UID}
	if err := f.rows.WriteSpec(t.Context(), f.environment); err != nil {
		t.Fatal(err)
	}
	core, err := native.NewWithLimits(limitstest.Native())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = core.Close() })
	shell := &executorpb.ExecutionShell{Name: "test-shell", Path: "/test/shell"}
	destination := f.serveIdentityRuntime(t, first, "test-boot", typedbackend.New(core, shell), &typedbackend.ProcessServer{Native: core, Shell: shell})
	uid := string(f.environment.UID)
	_, done, _ := runObserver(t, second, destination)
	awaitConnection(t, second, uid, "test-boot", done)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	direct := grpcmethods.Caller(ctx, bound.URI)
	actor := grpcmethods.Caller(ctx, peertls.ActionsURI)
	delegated := grpcmethods.WithActionDelegation(t, actor, bound.Identity)
	start := &process.StartProcessRequest{EnvironmentUid: uid, Argv: []string{"/bin/sh", "-c", "cat; printf marker-err >&2; exit 7"}, Cwd: "file:///tmp", IdleTimeout: durationpb.New(time.Minute), Wait: durationpb.New(0), PipeStdin: true}
	launched, err := a.StartProcess(delegated, start)
	if err != nil || launched.GetProcessId() == "" {
		t.Fatalf("start: %v, %v", launched, err)
	}
	id := launched.ProcessId
	read := &process.ReadProcessRequest{EnvironmentUid: uid, ProcessId: id, Wait: durationpb.New(time.Second)}
	write := &process.WriteProcessRequest{EnvironmentUid: uid, ProcessId: id, Text: "marker-out", CloseStdin: true}
	release := &process.ReleaseProcessRequest{EnvironmentUid: uid, ProcessId: id}
	list := &process.ListProcessesRequest{EnvironmentUid: uid}
	if _, err := b.ListProcesses(delegated, list); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("Action Service admitted by tool-host-only grant: %v", err)
	}
	foreignCallers := []context.Context{grpcmethods.Caller(ctx, other.URI), grpcmethods.WithActionDelegation(t, actor, other.Identity)}
	for _, host := range []string{peertls.CentralSamplerURI, peertls.MCPEdgeURI} {
		caller := grpcmethods.Caller(ctx, host)
		if _, err := b.ListProcesses(grpcmethods.WithActionDelegation(t, caller, bound.Identity), list); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("%s as Action Service: %v", host, err)
		}
		tool := func(id auth.Identity) context.Context {
			t.Helper()
			envelope := &delegationpb.Delegation{EffectiveCaller: &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{Name: id.Name, Uid: id.UID}}}
			if host == peertls.CentralSamplerURI {
				envelope.Provenance = &delegationpb.Delegation_Session{Session: &delegationpb.SessionProvenance{SessionId: "aba2529c-da0c-45d9-aa65-681a99a52b61"}}
			} else {
				envelope.Provenance = &delegationpb.Delegation_Connection{Connection: &delegationpb.ConnectionProvenance{ConnectionId: "04e34f49-b1ef-4c03-8118-276ff466bd19", GrantId: "b4c07008-101e-46a1-92c0-30b92598cbae"}}
			}
			data, err := auth.MarshalDelegation(envelope)
			if err != nil {
				t.Fatal(err)
			}
			return metadata.AppendToOutgoingContext(caller, auth.DelegationMetadataKey, string(data))
		}
		if got, err := b.ListProcesses(tool(bound.Identity), list); err != nil || len(got.GetProcesses()) != 1 || got.Processes[0].ProcessId != id {
			t.Fatalf("%s as bound Identity: %v, %v", host, got, err)
		}
		foreignCallers = append(foreignCallers, tool(other.Identity))
	}
	describe := &process.GetExecutorRequest{EnvironmentUid: uid}
	incarnation := f.environment.Status.Incarnation
	f.environment.Status.Incarnation = nil
	if err := f.rows.WriteStatus(ctx, f.environment); err != nil {
		t.Fatal(err)
	}
	_, err = b.GetExecutor(direct, describe)
	st := status.Convert(err)
	if st.Code() != codes.Unavailable || len(st.Details()) != 1 {
		t.Fatalf("starting: %v", err)
	}
	detail, ok := st.Details()[0].(*executorpb.ExecutionEnvironmentFailure)
	if !ok || detail.State != executorpb.ExecutionEnvironmentFailure_STATE_STARTING ||
		detail.Outcome != executorpb.ExecutionEnvironmentFailure_OUTCOME_NOT_DISPATCHED {
		t.Fatalf("starting detail: %v", st.Details())
	}
	f.environment.Status.Incarnation = incarnation
	if err := f.rows.WriteStatus(ctx, f.environment); err != nil {
		t.Fatal(err)
	}
	info, err := b.GetExecutor(direct, describe)
	limits := limitstest.Native().GetProcessService()
	if err != nil || info.GetShellName() != shell.Name || info.GetShellPath() != shell.Path ||
		info.GetMaxOutputBytes() != limits.GetMaxOutputBytes() || !proto.Equal(info.GetMaxWait(), limits.GetMaxWait()) ||
		!proto.Equal(info.GetStartWait(), limits.GetStartWait()) || !proto.Equal(info.GetMaxIdleTimeout(), limits.GetMaxIdleTimeout()) {
		t.Fatalf("executor: %v, %v", info, err)
	}
	for _, client := range []process.ProcessServiceClient{a, b} {
		for _, foreign := range foreignCallers {
			_, g := client.GetExecutor(foreign, describe)
			_, s := client.StartProcess(foreign, start)
			_, r := client.ReadProcess(foreign, read)
			_, w := client.WriteProcess(foreign, write)
			_, i := client.SignalProcess(foreign, &process.SignalProcessRequest{EnvironmentUid: uid, ProcessId: id})
			_, k := client.TerminateProcess(foreign, &process.TerminateProcessRequest{EnvironmentUid: uid, ProcessId: id})
			_, l := client.ListProcesses(foreign, list)
			_, d := client.ReleaseProcess(foreign, release)
			for op, err := range map[string]error{"get": g, "start": s, "read": r, "write": w, "signal": i, "terminate": k, "list": l, "release": d} {
				if status.Code(err) != codes.PermissionDenied {
					t.Fatalf("foreign %s: %v", op, err)
				}
			}
		}
	}
	if got, err := b.ListProcesses(direct, list); err != nil || len(got.GetProcesses()) != 1 || got.Processes[0].ProcessId != id {
		t.Fatalf("second replica list: %v, %v", got, err)
	}
	if _, err := b.WriteProcess(direct, write); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr string
	for {
		result, err := b.ReadProcess(direct, read)
		if err != nil {
			t.Fatal(err)
		}
		output := result.Output
		stdout += output.GetStdout()
		stderr += output.GetStderr()
		read.Offset = output.NextOffset
		if output.Closed && !output.More {
			if stdout != "marker-out" || stderr != "marker-err" || output.GetExitCode() != 7 {
				t.Fatalf("stdout=%q stderr=%q output=%v", stdout, stderr, output)
			}
			break
		}
	}
	if _, err := b.ReleaseProcess(direct, release); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ReadProcess(direct, read); status.Code(err) != codes.NotFound {
		t.Fatalf("read after release: %v", err)
	}
}
