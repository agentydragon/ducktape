package dispatcher

import (
	"context"
	"crypto/x509"
	"errors"
	"slices"
	"testing"
	"time"

	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"github.com/agentydragon/ducktape/agentplane/sandboxes/environmentruntimeclient"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcherconfig"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/internal/placement"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type openingFixture struct{ opening *store.Session }

func (s openingFixture) GetSession(context.Context, string) (*store.Session, error) {
	if s.opening == nil {
		return nil, store.ErrNotFound
	}
	return s.opening, nil
}

// A host must see only Dispatcher routing; the SVID is the only caller credential. A nil Sandbox means
// the central sampler, which must not receive any proxy headers.
func checkHostMetadata(t *testing.T, ctx context.Context, sandbox *SandboxSnapshot) {
	t.Helper()
	md, _ := metadata.FromIncomingContext(ctx)
	if len(md.Get("authorization")) != 0 {
		t.Error("unexpected HarnessHost authorization metadata")
	}
	var route SandboxSnapshot
	if sandbox != nil {
		route = *sandbox
	}
	for key, value := range map[string]string{
		environmentruntimeclient.EnvironmentUIDMetadataKey: route.UID,
		environmentruntimeclient.IncarnationUIDMetadataKey: "",
	} {
		var want []string
		if value != "" {
			want = []string{value}
		}
		if got := md.Get(key); !slices.Equal(got, want) {
			t.Errorf("routing %s = %q, want %q", key, got, want)
		}
	}
}

func callerContext(t *testing.T) context.Context {
	return metadata.AppendToOutgoingContext(t.Context(),
		"authorization", "untrusted-caller",
		environmentruntimeclient.EnvironmentUIDMetadataKey, "wrong-uid",
		environmentruntimeclient.IncarnationUIDMetadataKey, "wrong-incarnation")
}

func serveSessionsTLS(t *testing.T, serverURI string, host harnesshostpb.HarnessHostServer) (string, *peertls.ClientTLS) {
	t.Helper()
	ca := peertlstesting.NewCA(t)
	leaf := ca.IssueWithUsage(t, serverURI, x509.ExtKeyUsageServerAuth)
	creds, err := leaf.ServerCredentials(peertls.SessionsURI)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(grpc.Creds(creds))
	harnesshostpb.RegisterHarnessHostServer(server, host)
	return grpcserver.Serve(t, server), ca.IssueClientTLS(t, peertls.SessionsURI, serverURI)
}

// centralSampler is the `central_sampler` settings block dialing target with tls.
func centralSampler(target string, tls *peertls.ClientTLS) *dispatcherconfig.CentralSampler {
	return &dispatcherconfig.CentralSampler{
		Target: proto.String(target),
		Tls: &peertlsconfig.ClientTLS{
			CaFile: proto.String(tls.CAFile), ServerUri: proto.String(tls.ServerURI),
			CertFile: proto.String(tls.CertFile), KeyFile: proto.String(tls.KeyFile), ClientUri: proto.String(tls.ClientURI),
		},
	}
}

type deliveryHost struct {
	harnesshostpb.UnimplementedHarnessHostServer
	t        *testing.T
	sandbox  *SandboxSnapshot
	requests chan proto.Message
}

func (h *deliveryHost) record(ctx context.Context, request proto.Message) {
	checkHostMetadata(h.t, ctx, h.sandbox)
	if _, ok := ctx.Deadline(); !ok {
		h.t.Errorf("missing RPC deadline on %T", request)
	}
	select {
	case h.requests <- request:
	default:
		h.t.Errorf("extra HarnessHost call %T", request)
	}
}

func (h *deliveryHost) expect(want proto.Message) {
	h.t.Helper()
	select {
	case got := <-h.requests:
		if !proto.Equal(got, want) {
			h.t.Fatalf("HarnessHost got %T %v, want %T %v", got, got, want, want)
		}
	default:
		h.t.Fatalf("missing %T", want)
	}
}

func (h *deliveryHost) CreateSession(ctx context.Context, r *harnesshostpb.CreateSessionRequest) (*harnesshostpb.CreateSessionResponse, error) {
	h.record(ctx, r)
	return &harnesshostpb.CreateSessionResponse{}, nil
}

func (h *deliveryHost) SubmitInput(ctx context.Context, r *harnesshostpb.SubmitInputRequest) (*harnesshostpb.SubmitInputResponse, error) {
	h.record(ctx, r)
	return &harnesshostpb.SubmitInputResponse{Admission: &eventlogpb.EventEntry{Cursor: 17}}, nil
}

func (h *deliveryHost) ChangeModel(ctx context.Context, r *harnesshostpb.ChangeModelRequest) (*harnesshostpb.ChangeModelResponse, error) {
	h.record(ctx, r)
	return &harnesshostpb.ChangeModelResponse{Admission: &eventlogpb.EventEntry{Cursor: 18}}, nil
}

func (h *deliveryHost) ChangeReasoningEffort(ctx context.Context, r *harnesshostpb.ChangeReasoningEffortRequest) (*harnesshostpb.ChangeReasoningEffortResponse, error) {
	h.record(ctx, r)
	return &harnesshostpb.ChangeReasoningEffortResponse{Admission: &eventlogpb.EventEntry{Cursor: 19}}, nil
}

func (h *deliveryHost) InterruptTurn(ctx context.Context, r *harnesshostpb.InterruptTurnRequest) (*harnesshostpb.InterruptTurnResponse, error) {
	h.record(ctx, r)
	return &harnesshostpb.InterruptTurnResponse{Admission: &eventlogpb.EventEntry{Cursor: 20}}, nil
}

func TestSessionDeliveryTargetsAndCommands(t *testing.T) {
	for _, kind := range []placement.SessionPlacement{placement.EnvironmentHosted, placement.CentralSampler} {
		t.Run(string(kind), func(t *testing.T) { checkDelivery(t, kind) })
	}
}

func checkDelivery(t *testing.T, kind placement.SessionPlacement) {
	sandbox := SandboxSnapshot{PlacementGeneration: 7, Name: "test-executor", Namespace: "test", UID: "test-sandbox-uid", Incarnation: "test-pod-uid", Blocker: "sandbox_not_ready"}
	proxy := &deliveryHost{t: t, sandbox: &sandbox, requests: make(chan proto.Message, 1)}
	sampler := &deliveryHost{t: t, requests: make(chan proto.Message, 1)}
	selected := proxy
	env := &sessionpb.ExactEnvironment{Name: sandbox.Name, Uid: sandbox.UID}
	harness := sessionpb.Harness_HARNESS_CODEX
	if kind == placement.CentralSampler {
		// Logical admission does not need an execution Pod.
		sandbox.Incarnation, sandbox.Blocker = "", "sandbox_suspended"
		harness = sessionpb.Harness_HARNESS_CENTRAL_SAMPLER
		selected = sampler
	}
	spec := &sessionpb.SessionSpec{Placement: sessionplacement.ForHarness(harness, env)}
	host := &HarnessHostClient{Namespace: sandbox.Namespace, Timeout: time.Second}
	host.TargetTemplate, host.GatewayTLS = serveSessionsTLS(t, peertls.SessionDispatcherURI, proxy)
	target, tls := serveSessionsTLS(t, peertls.CentralSamplerURI, sampler)
	central := centralSampler(target, tls)
	var guard *harnesshostpb.DeliveryGuard
	if kind == placement.EnvironmentHosted {
		guard = &harnesshostpb.DeliveryGuard{PlacementGeneration: 7, EnvironmentUid: sandbox.UID}
	}
	router := &SessionDeliveryRouter{
		Host: host, Target: central,
		Store: openingFixture{&store.Session{SandboxName: sandbox.Name, SandboxUID: sandbox.UID, PlacementGeneration: 7, Placement: kind}},
	}
	execution := store.SessionExecution{Identity: &identitypb.Identity{Name: "test-identity", Uid: "00000000-0000-4000-8000-00000000a008"}}
	setup := "printf test-setup"
	ctx := callerContext(t)
	if err := router.CreateSession(ctx, sandbox, "test-session", spec, &setup, execution); err != nil {
		t.Fatal(err)
	}
	selected.expect(&harnesshostpb.CreateSessionRequest{Guard: guard, SessionId: "test-session", Spec: spec, SetupScript: &setup, ExecutionIdentity: execution.Identity})

	commands := []struct {
		command *commandpb.Command
		want    proto.Message
		cursor  uint64
	}{
		{
			&commandpb.Command{CommandId: "input", Operation: &commandpb.Command_SubmitInput{SubmitInput: &commandpb.SubmitInput{Text: "test-input"}}},
			&harnesshostpb.SubmitInputRequest{Guard: guard, SessionId: "test-session", CommandId: "input", Text: "test-input"},
			17,
		},
		{
			&commandpb.Command{CommandId: "model", Operation: &commandpb.Command_ChangeModel{ChangeModel: &commandpb.ChangeModel{Model: "test-model"}}},
			&harnesshostpb.ChangeModelRequest{Guard: guard, SessionId: "test-session", CommandId: "model", Model: "test-model"},
			18,
		},
		{
			&commandpb.Command{CommandId: "effort", Operation: &commandpb.Command_ChangeReasoningEffort{ChangeReasoningEffort: &commandpb.ChangeReasoningEffort{Effort: "high"}}},
			&harnesshostpb.ChangeReasoningEffortRequest{Guard: guard, SessionId: "test-session", CommandId: "effort", Effort: "high"},
			19,
		},
		{
			&commandpb.Command{CommandId: "interrupt", Operation: &commandpb.Command_InterruptTurn{InterruptTurn: &commandpb.InterruptTurn{TurnId: "test-turn"}}},
			&harnesshostpb.InterruptTurnRequest{Guard: guard, SessionId: "test-session", CommandId: "interrupt", TurnId: "test-turn"},
			20,
		},
	}

	for _, test := range commands {
		admission, err := router.Deliver(ctx, sandbox, "test-session", test.command)
		if err != nil || admission.GetCursor() != test.cursor {
			t.Fatalf("%s admission = %v, %v, want cursor %d", test.command.CommandId, admission, err, test.cursor)
		}
		selected.expect(test.want)
	}
	if _, err := router.Deliver(ctx, sandbox, "test-session", &commandpb.Command{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("unsupported command = %v", err)
	}
	valid := commands[0].command
	changed := sandbox
	changed.PlacementGeneration++
	if _, err := router.Deliver(ctx, changed, "test-session", valid); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("obsolete generation delivery = %v", err)
	}
	if err := router.CreateSession(ctx, changed, "test-session", spec, nil, execution); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("obsolete generation creation = %v", err)
	}
	changed = sandbox
	changed.UID = "test-replacement"
	if _, err := router.Deliver(ctx, changed, "test-session", valid); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("replacement Sandbox = %v", err)
	}
	if err := router.CreateSession(ctx, changed, "test-session", spec, nil, execution); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("replacement creation = %v", err)
	}
	router.Store = openingFixture{}
	if _, err := router.Deliver(ctx, sandbox, "missing", valid); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing Session = %v", err)
	}
	if len(proxy.requests) != 0 || len(sampler.requests) != 0 {
		t.Fatal("a rejected request or a call to the wrong host reached HarnessHost")
	}
}

func TestCentralDeliveryRequiresConfiguredTarget(t *testing.T) {
	sandbox := SandboxSnapshot{Name: "test-sandbox", UID: "test-uid", Incarnation: "test-pod"}
	router := &SessionDeliveryRouter{Host: &HarnessHostClient{Timeout: time.Second}, Store: openingFixture{&store.Session{SandboxName: sandbox.Name, SandboxUID: sandbox.UID, Placement: placement.CentralSampler}}}
	execution := store.SessionExecution{Identity: &identitypb.Identity{Name: "test-identity", Uid: "test-identity-uid"}}
	if err := router.CreateSession(t.Context(), sandbox, "test-session", nil, nil, execution); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("disabled creation = %v", err)
	}
	input := &commandpb.Command{Operation: &commandpb.Command_SubmitInput{SubmitInput: &commandpb.SubmitInput{Text: "test"}}}
	if _, err := router.Deliver(t.Context(), sandbox, "test-session", input); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("disabled delivery = %v", err)
	}
}

func TestHostRouteRollbackPreservesResolvedWatch(t *testing.T) {
	host := HarnessHostClient{GatewayTLS: &peertls.ClientTLS{ServerURI: peertls.SandboxControllerURI}, TargetTemplate: "embedded:8082", CanaryUIDs: []string{"selected"}}
	watch, err := host.proxyTarget(SandboxSnapshot{UID: "selected"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := host.proxyTarget(SandboxSnapshot{UID: "other"})
	if err != nil {
		t.Fatal(err)
	}
	host.CanaryUIDs = nil
	after, err := host.proxyTarget(SandboxSnapshot{UID: "selected"})
	if err != nil {
		t.Fatal(err)
	}
	if watch.tls.ServerURI != peertls.RuntimeProxyURI || watch.address == after.address || after.address != other.address || after.tls.ServerURI != peertls.SandboxControllerURI || other.tls.ServerURI != peertls.SandboxControllerURI {
		t.Fatal("canary route leaked across targets or rollback")
	}
}

func TestGatewayDefaultCoversNewEnvironmentsAndReconnects(t *testing.T) {
	host := HarnessHostClient{GatewayTLS: &peertls.ClientTLS{ServerURI: peertls.SandboxControllerURI}, TargetTemplate: "embedded:8082", GatewayDefault: true}
	for _, uid := range []string{"existing", "new", "existing"} {
		target, err := host.proxyTarget(SandboxSnapshot{UID: uid})
		if err != nil {
			t.Fatal(err)
		}
		if target.address != "runtime-gateway:8082" || target.tls.ServerURI != peertls.RuntimeProxyURI {
			t.Fatalf("wrong gateway for %q", uid)
		}
	}
	if host.GatewayTLS.ServerURI != peertls.SandboxControllerURI {
		t.Fatal("changed the Environment lifecycle client identity pin")
	}
}
