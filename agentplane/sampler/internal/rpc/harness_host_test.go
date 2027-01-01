package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	sampleradminpb "github.com/agentydragon/ducktape/agentplane/sampler/api/sampleradminpb"
	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerrequest"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/residentruntime"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/migrations"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

var rpcIntegrationDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, migrations.Up, &rpcIntegrationDatabase))
}

func newHostFixture(t *testing.T) (*HarnessHost, string) {
	t.Helper()
	store, dsn := storetest.NewWithDSN(t, rpcIntegrationDatabase)
	hub := testwakeups.NewHub(t, dsn, sessionstore.ActivityChannel)
	settings := fixtureSettings()
	settings.ServiceCallerMethods.Callers[peertls.ActionsURI] = &samplerconfig.ServiceCallerMethods_Grant{
		Methods: []string{
			harnesshostpb.HarnessHost_CreateSession_FullMethodName,
			harnesshostpb.HarnessHost_ListSessions_FullMethodName,
			harnesshostpb.HarnessHost_SubmitInput_FullMethodName,
		},
	}
	return &HarnessHost{Sampler: Sampler{Store: store, Runtime: &residentruntime.Runtime{}, Settings: settings, Wakeups: hub}}, dsn
}

func hostCreateRequest() *harnesshostpb.CreateSessionRequest {
	r := &sessionconfig.Configuration{SessionId: uuid.NewString(), Spec: &sessionpb.SessionSpec{Cwd: "/fixture", Model: "test-model"}}
	testsupport.FillSessionConfigurationDefaults(r)
	return &harnesshostpb.CreateSessionRequest{SessionId: r.SessionId, Spec: r.Spec, ExecutionIdentity: r.ExecutionIdentity}
}

func TestCreateSessionLimitsSetupScriptInUTF8Bytes(t *testing.T) {
	h, _ := newHostFixture(t)
	ctx := serviceContext(t, peertls.SessionsURI)
	// "λ" is two UTF-8 bytes, so both scripts are well under 65536 characters.
	over := hostCreateRequest()
	over.SetupScript = new("#" + strings.Repeat("λ", 32768) + "\n")
	if _, err := h.CreateSession(ctx, over); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("CreateSession with a 65538-byte setup script: %v, want InvalidArgument", err)
	}
	atLimit := hostCreateRequest()
	atLimit.SetupScript = new("#" + strings.Repeat("λ", 32767) + "\n")
	if _, err := h.CreateSession(ctx, atLimit); err != nil {
		t.Fatalf("CreateSession with a 65536-byte setup script: %v", err)
	}
}

func TestHarnessHostUsesSamplerAdmissionAndFencing(t *testing.T) {
	h, _ := newHostFixture(t)
	ctx := serviceContext(t, peertls.SessionsURI)
	request := hostCreateRequest()
	if _, err := h.CreateSession(ctx, request); err != nil {
		t.Fatal(err)
	}
	// An exact retry confirms the immutable admission row.
	createRetry := proto.CloneOf(request)
	createRetry.ExecutionIdentity.Name = ""
	again, err := h.CreateSession(ctx, createRetry)
	if err != nil || again.GetAttached() == nil {
		t.Fatalf("createRetry=%v err=%v", again, err)
	}
	createRetry.ExecutionIdentity.Uid = uuid.NewString()
	if _, err := h.CreateSession(ctx, createRetry); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("changed execution UID=%v", err)
	}
	changed := proto.CloneOf(request)
	changed.Spec.Cwd = "/changed"
	if _, err := h.CreateSession(ctx, changed); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("changed creation=%v", err)
	}
	input := &harnesshostpb.SubmitInputRequest{SessionId: request.SessionId, CommandId: "input", Text: "hello"}
	admitted, err := h.SubmitInput(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	retry, err := h.SubmitInput(ctx, &harnesshostpb.SubmitInputRequest{SessionId: request.SessionId, CommandId: "input", Text: "hello"})
	if err != nil || !proto.Equal(admitted.GetAdmission(), retry.GetAdmission()) {
		t.Fatalf("shared admission=%v err=%v", retry, err)
	}
	input.Text = "different"
	if _, err := h.SubmitInput(ctx, input); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("command collision=%v", err)
	}
	if _, err := h.SubmitInput(serviceContext(t, peertls.ActionsURI), input); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("cross-owner admission=%v", err)
	}
	if _, err := h.ChangeModel(ctx, &harnesshostpb.ChangeModelRequest{SessionId: request.SessionId, CommandId: "model", Model: "test-model"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ChangeReasoningEffort(ctx, &harnesshostpb.ChangeReasoningEffortRequest{SessionId: request.SessionId, CommandId: "effort", Effort: "high"}); err != nil {
		t.Fatal(err)
	}
	session, err := h.Store.GetSession(t.Context(), request.SessionId, peertls.SessionsURI)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := h.Store.Claim(t.Context(), session.ConversationID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Store.NextCommand(t.Context(), owner, session.ID); err != nil {
		t.Fatal(err)
	}
	_, staleErr := h.InterruptTurn(ctx, &harnesshostpb.InterruptTurnRequest{SessionId: session.ID, CommandId: "stale", TurnId: "earlier-turn"})
	if status.Code(staleErr) != codes.FailedPrecondition {
		t.Fatalf("stale interrupt=%v", staleErr)
	}
	if _, err := h.Store.GetCommand(ctx, session.ID, "stale"); !errors.Is(err, protocol.ErrMissing) {
		t.Fatalf("stale interrupt admission=%v, want missing", err)
	}
	if _, err := h.InterruptTurn(ctx, &harnesshostpb.InterruptTurnRequest{SessionId: session.ID, CommandId: "interrupt", TurnId: "input"}); err != nil {
		t.Fatal(err)
	}
	listed, err := h.ListSessions(ctx, &harnesshostpb.ListSessionsRequest{})
	if err != nil || len(listed.GetSessions()) != 1 || listed.Sessions[0].GetActiveTurnId() != "input" || listed.Sessions[0].GetPendingCommands() != 3 {
		t.Fatalf("list=%v err=%v", listed, err)
	}
	hidden, err := h.ListSessions(serviceContext(t, peertls.ActionsURI), &harnesshostpb.ListSessionsRequest{})
	if err != nil || len(hidden.GetSessions()) != 0 {
		t.Fatalf("cross-owner list=%v err=%v", hidden, err)
	}
	if err := h.Store.Release(ctx, owner); err != nil {
		t.Fatal(err)
	}
	_, unownedErr := h.InterruptTurn(ctx, &harnesshostpb.InterruptTurnRequest{SessionId: session.ID, CommandId: "unowned", TurnId: "input"})
	if status.Code(unownedErr) != codes.FailedPrecondition || status.Convert(unownedErr).Message() == status.Convert(staleErr).Message() {
		t.Fatalf("unowned interrupt=%v, want FailedPrecondition with a different reason from %v", unownedErr, staleErr)
	}
}

func TestHarnessHostBlockedAdmissionPreservesRetryAndKeepsRecoveryEvidencePrivate(t *testing.T) {
	h, _ := newHostFixture(t)
	ctx := serviceContext(t, peertls.SessionsURI)
	request := hostCreateRequest()
	if _, err := h.CreateSession(ctx, request); err != nil {
		t.Fatal(err)
	}
	input := &harnesshostpb.SubmitInputRequest{SessionId: request.SessionId, CommandId: "first", Text: "hello"}
	admitted, err := h.SubmitInput(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	session, err := h.Store.GetSession(ctx, request.SessionId, peertls.SessionsURI)
	if err != nil {
		t.Fatal(err)
	}
	// Model a retained block from before automatic execution recovery.
	const privateEvidence = "private test executor output"
	if _, err := h.Store.DB().ExecContext(ctx, `UPDATE sampler_session SET blocked=true,blocked_reason=$2 WHERE id=$1`, session.ID, privateEvidence); err != nil {
		t.Fatal(err)
	}
	blocked, err := h.Store.GetSession(ctx, session.ID, peertls.SessionsURI)
	if err != nil || blocked == nil || !blocked.Blocked || blocked.BlockedReason == nil || !strings.Contains(*blocked.BlockedReason, privateEvidence) {
		t.Fatalf("blocked session=%+v err=%v, want retained evidence", blocked, err)
	}
	_, err = h.SubmitInput(ctx, &harnesshostpb.SubmitInputRequest{SessionId: session.ID, CommandId: "second", Text: "continue"})
	if status.Code(err) != codes.FailedPrecondition || strings.Contains(status.Convert(err).Message(), privateEvidence) {
		t.Fatalf("blocked session admission=%v, want FailedPrecondition without retained evidence", err)
	}
	if _, err := h.Store.GetCommand(ctx, session.ID, "second"); !errors.Is(err, protocol.ErrMissing) {
		t.Fatalf("new command admission=%v, want missing", err)
	}
	retry, err := h.SubmitInput(ctx, input)
	if err != nil || !proto.Equal(admitted.GetAdmission(), retry.GetAdmission()) {
		t.Fatalf("exact retry while blocked=%v err=%v", retry, err)
	}
}

func TestSamplerRefusesUnsupportedEffortAndCompaction(t *testing.T) {
	h, _ := newHostFixture(t)
	h.Settings.Models["fixed-effort"] = &samplerconfig.Model{
		Connection: proto.String("provider"), ProviderModel: proto.String("fixed-effort"), Api: proto.String("anthropic_messages"),
		AnthropicMessages: &samplerconfig.AnthropicMessages{MaxTokens: proto.Int32(1024)}, ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum(),
		ReasoningEfforts: []string{"low", "high"},
	}
	grant := h.Settings.ServiceCallerMethods.Callers[peertls.SessionsURI]
	grant.Methods = append(grant.Methods, sampleradminpb.SamplerAdminService_Compact_FullMethodName)
	admin := SamplerAdmin{Sampler: h.Sampler}
	ctx := serviceContext(t, peertls.SessionsURI)
	request := hostCreateRequest()
	request.Spec.Model = "fixed-effort"
	request.Spec.ReasoningEffort = "low"
	if _, err := h.CreateSession(ctx, request); err != nil {
		t.Fatal(err)
	}
	_, unsupported := h.ChangeReasoningEffort(ctx, &harnesshostpb.ChangeReasoningEffortRequest{SessionId: request.SessionId, CommandId: "unsupported", Effort: "medium"})
	_, fixed := h.ChangeReasoningEffort(ctx, &harnesshostpb.ChangeReasoningEffortRequest{SessionId: request.SessionId, CommandId: "fixed", Effort: "high"})
	_, compact := admin.Compact(ctx, &sampleradminpb.CompactRequest{SessionId: request.SessionId, CommandId: "compact"})
	for _, refusal := range []struct {
		commandID string
		err       error
		want      codes.Code
	}{
		{"unsupported", unsupported, codes.InvalidArgument},
		{"fixed", fixed, codes.FailedPrecondition},
		{"compact", compact, codes.FailedPrecondition},
	} {
		if status.Code(refusal.err) != refusal.want {
			t.Errorf("%s=%v, want %s", refusal.commandID, refusal.err, refusal.want)
		}
		if _, err := h.Store.GetCommand(ctx, request.SessionId, refusal.commandID); !errors.Is(err, protocol.ErrMissing) {
			t.Errorf("%s admission=%v, want missing", refusal.commandID, err)
		}
	}
	if status.Convert(fixed).Message() == status.Convert(compact).Message() {
		t.Fatalf("fixed effort and unavailable compaction share a reason: %v", fixed)
	}
}

type hostWatchStream struct {
	grpc.ServerStream
	ctx      context.Context
	messages chan *harnesshostpb.WatchSessionsResponse
}

func (*hostWatchStream) SendHeader(metadata.MD) error { return nil }

func (s *hostWatchStream) Context() context.Context { return s.ctx }
func (s *hostWatchStream) Send(r *harnesshostpb.WatchSessionsResponse) error {
	select {
	case s.messages <- r:
		return nil
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
}

func hostWatchBatch(t *testing.T, stream *hostWatchStream) []*harnesshostpb.Session {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	var sessions []*harnesshostpb.Session
	for {
		select {
		case frame := <-stream.messages:
			if frame.GetCaughtUp() != nil {
				return sessions
			}
			if frame.GetUpsert() == nil {
				t.Fatalf("invalid frame=%v", frame)
			}
			sessions = append(sessions, frame.GetUpsert())
		case <-timer.C:
			t.Fatal("watch did not catch up")
			return nil
		}
	}
}

func TestHarnessHostWatchSkipsUnchangedWakeups(t *testing.T) {
	idle := &harnesshostpb.Session{SessionId: "a"}
	previous := map[string]*harnesshostpb.Session{idle.SessionId: idle}
	var frames []*harnesshostpb.WatchSessionsResponse
	send := func(frame *harnesshostpb.WatchSessionsResponse) error {
		frames = append(frames, frame)
		return nil
	}
	if err := sendSessionChanges(previous, []*harnesshostpb.Session{proto.CloneOf(idle)}, send); err != nil {
		t.Fatal(err)
	}
	busy := proto.CloneOf(idle)
	busy.ActiveTurnId = "turn"
	if err := sendSessionChanges(previous, []*harnesshostpb.Session{busy}, send); err != nil {
		t.Fatal(err)
	}
	if len(frames) != 2 || !proto.Equal(frames[0].GetUpsert(), busy) || frames[1].GetCaughtUp() == nil {
		t.Fatalf("want just the turn update and its checkpoint, got %v", frames)
	}
}

func TestHarnessHostWatchSnapshotChangesAndReconnect(t *testing.T) {
	h, _ := newHostFixture(t)
	ctx := serviceContext(t, peertls.SessionsURI)
	original := hostCreateRequest()
	if _, err := h.CreateSession(ctx, original); err != nil {
		t.Fatal(err)
	}
	if _, err := h.CreateSession(serviceContext(t, peertls.ActionsURI), hostCreateRequest()); err != nil {
		t.Fatal(err)
	}
	watchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream := &hostWatchStream{ctx: watchCtx, messages: make(chan *harnesshostpb.WatchSessionsResponse, 32)}
	done := make(chan error, 1)
	go func() { done <- h.WatchSessions(&harnesshostpb.WatchSessionsRequest{}, stream) }()
	if batch := hostWatchBatch(t, stream); len(batch) != 1 || batch[0].SessionId != original.SessionId {
		t.Fatalf("snapshot=%v", batch)
	}
	created := hostCreateRequest()
	if _, err := h.CreateSession(ctx, created); err != nil {
		t.Fatal(err)
	}
	if batch := hostWatchBatch(t, stream); len(batch) != 1 || batch[0].SessionId != created.SessionId {
		t.Fatalf("new session batch=%v", batch)
	}
	if _, err := h.SubmitInput(ctx, &harnesshostpb.SubmitInputRequest{SessionId: original.SessionId, CommandId: "queued", Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	if batch := hostWatchBatch(t, stream); len(batch) != 1 || batch[0].SessionId != original.SessionId || batch[0].PendingCommands != 1 {
		t.Fatalf("changed batch=%v", batch)
	}
	cancel()
	if err := <-done; status.Code(err) != codes.Canceled {
		t.Fatalf("watch end=%v", err)
	}
	// A new stream starts with every currently visible Session, including unchanged ones.
	reconnectCtx, reconnectCancel := context.WithCancel(ctx)
	reconnect := &hostWatchStream{ctx: reconnectCtx, messages: make(chan *harnesshostpb.WatchSessionsResponse, 32)}
	go func() { done <- h.WatchSessions(&harnesshostpb.WatchSessionsRequest{}, reconnect) }()
	if batch := hostWatchBatch(t, reconnect); len(batch) != 2 {
		t.Fatalf("reconnect snapshot=%v", batch)
	}
	reconnectCancel()
	<-done
}

func TestHarnessHostRejectsUnadmittedService(t *testing.T) {
	h, _ := newHostFixture(t)
	ctx := serviceContext(t, peertls.HistoryIngressURI)
	if _, err := h.CreateSession(ctx, hostCreateRequest()); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("creation=%v", err)
	}
	if _, err := h.ListSessions(ctx, &harnesshostpb.ListSessionsRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("list=%v", err)
	}
	stream := &hostWatchStream{ctx: ctx, messages: make(chan *harnesshostpb.WatchSessionsResponse, 1)}
	if err := h.WatchSessions(&harnesshostpb.WatchSessionsRequest{}, stream); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("watch=%v", err)
	}
	if len(stream.messages) != 0 {
		t.Fatal("unadmitted watch exposed status")
	}
}

func TestHarnessHostIdleWatchEndsOnShutdown(t *testing.T) {
	h, _ := newHostFixture(t)
	shutdown := make(chan struct{})
	h.WatchStop = shutdown

	ctx, cancel := context.WithCancel(serviceContext(t, peertls.SessionsURI))
	defer cancel()
	stream := &hostWatchStream{ctx: ctx, messages: make(chan *harnesshostpb.WatchSessionsResponse, 32)}
	done := make(chan error, 1)
	go func() { done <- h.WatchSessions(&harnesshostpb.WatchSessionsRequest{}, stream) }()
	if batch := hostWatchBatch(t, stream); len(batch) != 0 {
		t.Fatalf("initial snapshot=%v", batch)
	}

	close(shutdown)
	select {
	case err := <-done:
		if status.Code(err) != codes.Unavailable {
			t.Fatalf("shutdown watch=%v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("idle watch held shutdown")
	}
	if ctx.Err() != nil {
		t.Fatalf("watch ended by canceling the caller: %v", ctx.Err())
	}
}

func TestHarnessHostWatchEndsOnWakeupConnectionLoss(t *testing.T) {
	h, dsn := newHostFixture(t)
	ctx, cancel := context.WithCancel(serviceContext(t, peertls.SessionsURI))
	defer cancel()
	stream := &hostWatchStream{ctx: ctx, messages: make(chan *harnesshostpb.WatchSessionsResponse, 32)}
	done := make(chan error, 1)
	go func() { done <- h.WatchSessions(&harnesshostpb.WatchSessionsRequest{}, stream) }()
	if batch := hostWatchBatch(t, stream); len(batch) != 0 {
		t.Fatalf("initial snapshot=%v", batch)
	}
	// Losing LISTEN may lose committed changes. End the stream even if the
	// listener reconnects before its buffered wakeup is consumed.
	db := postgres.Open(t, dsn)
	var terminated bool
	if err := db.QueryRowContext(t.Context(), `SELECT pg_terminate_backend(pid) FROM pg_stat_activity
 WHERE datname=current_database() AND pid<>pg_backend_pid() AND query LIKE 'LISTEN %'`).Scan(&terminated); err != nil {
		t.Fatal(err)
	}
	if !terminated {
		t.Fatal("listener was not terminated")
	}
	select {
	case err := <-done:
		if status.Code(err) != codes.Unavailable {
			t.Fatalf("disconnected watch=%v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("disconnected watch did not end")
	}
}

func TestModelChangeExplainsRejectedResponsesSession(t *testing.T) {
	h, _ := newHostFixture(t)
	ctx := serviceContext(t, peertls.SessionsURI)
	request := hostCreateRequest()
	if _, err := h.CreateSession(ctx, request); err != nil {
		t.Fatal(err)
	}
	replacement := cloneModel(h.Settings.Models["test-model"])
	replacement.ProviderModel = proto.String("another-model")
	h.Settings.Models["replacement"] = replacement
	change := &harnesshostpb.ChangeModelRequest{SessionId: request.SessionId, CommandId: "change", Model: "replacement"}
	_, err := h.ChangeModel(ctx, change)
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(status.Convert(err).Message(), "sampler policy") {
		t.Fatalf("incompatible change: %v", err)
	}
	delete(h.Settings.Models, "test-model")
	_, err = h.ChangeModel(ctx, change)
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(status.Convert(err).Message(), "current model configuration is no longer available") {
		t.Fatalf("missing current model: %v", err)
	}
	_, err = h.SubmitInput(ctx, &harnesshostpb.SubmitInputRequest{SessionId: request.SessionId, CommandId: "input", Text: "continue"})
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(status.Convert(err).Message(), "selected model is no longer configured") {
		t.Fatalf("input with missing model: %v", err)
	}
}

func TestResponsesModelChangeContinuesRetainedConversation(t *testing.T) {
	for _, scenario := range []string{"configured", "removed", "compacted", "foreign-history", "foreign-compaction", "group-standard", "group-lite-compacted", "group-foreign-history"} {
		t.Run(scenario, func(t *testing.T) {
			h, _ := newHostFixture(t)
			settings, store := &h.Settings, h.Store
			ctx := serviceContext(t, peertls.SessionsURI)
			const oldModel = "chatgpt-sub/oai-responses/fixture-old"
			const newModel = "chatgpt-sub/oai-responses/fixture-new"
			connection := &samplerconfig.Connection{
				BaseUrl: proto.String("https://ingress.example.test"),
				Auth:    testsupport.AgentplaneIngressAuth(),
			}
			old := cloneModel(settings.Models["test-model"])
			old.Connection, old.ProviderModel = proto.String("fixture-ingress"), proto.String(oldModel)
			replacement := cloneModel(old)
			replacement.ProviderModel = proto.String(newModel)
			grouped := strings.HasPrefix(scenario, "group-")
			if grouped {
				// Route IDs and provider model names deliberately differ. Neither wire model
				// matches the subscription naming convention.
				old.ProviderModel, replacement.ProviderModel = proto.String("provider-a"), proto.String("provider-b")
				settings.ContextCompatibilityRouteGroups = map[string]*samplerconfig.RouteGroup{"fixture": {Routes: []string{oldModel, newModel}}}
				if scenario == "group-standard" {
					old.Responses.ApiDialect, replacement.Responses.ApiDialect = samplerconfig.ResponsesDialect_RESPONSES_DIALECT_STANDARD.Enum(), samplerconfig.ResponsesDialect_RESPONSES_DIALECT_STANDARD.Enum()
					old.ExecToolEncoding, replacement.ExecToolEncoding = samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum(), samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum()
				}
			}
			settings.Connections[old.GetConnection()] = connection
			settings.Models[oldModel], settings.Models[newModel] = old, replacement
			chat := &samplerconfig.Model{Connection: old.Connection, ProviderModel: proto.String("fixture-chat"), Api: proto.String("chat_completions"), ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum(), ReasoningEfforts: []string{""}}
			settings.Models["fixture-chat"] = chat
			standard := cloneModel(replacement)
			standard.Responses.ApiDialect = samplerconfig.ResponsesDialect_RESPONSES_DIALECT_STANDARD.Enum()
			settings.Models["fixture-standard"] = standard
			otherProvider := cloneModel(replacement)
			otherProvider.ProviderModel = proto.String("fixture-account/oai-responses/fixture-new")
			settings.Models["fixture-other-provider"] = otherProvider
			otherConnection := cloneModel(replacement)
			otherConnection.Connection = proto.String("other-ingress")
			settings.Connections[otherConnection.GetConnection()] = connection
			settings.Models["fixture-other-connection"] = otherConnection

			request := hostCreateRequest()
			request.Spec.Model = oldModel
			if _, err := h.CreateSession(ctx, request); err != nil {
				t.Fatal(err)
			}
			session, err := store.GetSession(ctx, request.SessionId, peertls.SessionsURI)
			if err != nil {
				t.Fatal(err)
			}
			owner, err := store.Claim(ctx, session.ConversationID, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			submit := func(id, message string) error {
				_, err := h.SubmitInput(ctx, &harnesshostpb.SubmitInputRequest{SessionId: session.ID, CommandId: id, Text: message})
				return err
			}
			switchTo := func(id, model string) error {
				_, err := h.ChangeModel(ctx, &harnesshostpb.ChangeModelRequest{SessionId: session.ID, CommandId: id, Model: model})
				return err
			}
			next := func(id string) {
				t.Helper()
				command, err := store.NextCommand(ctx, owner, session.ID)
				if err != nil || command == nil || command.ID != id {
					t.Fatalf("next command=%v err=%v, want %s", command, err, id)
				}
			}
			if err := submit("initial", "Remember the fixture's earlier request."); err != nil {
				t.Fatal(err)
			}
			next("initial")
			source := cloneModel(old)
			if scenario == "foreign-history" || scenario == "group-foreign-history" {
				source.ProviderModel = otherProvider.ProviderModel
			}
			prep := providerrequest.Preparation{Model: source, SessionConfiguration: session.Configuration}
			initial, _, err := store.Begin(ctx, owner, sessionstore.ProviderRequestIntent(sessionstore.PendingIntentSampling, connection, source), &prep, storetest.AttemptPolicy())
			if err != nil {
				t.Fatal(err)
			}
			records := []json.RawMessage{
				json.RawMessage(`{"type":"reasoning","id":"rs_fixture","summary":[],"encrypted_content":"fixture-opaque-reasoning"}`),
				json.RawMessage(`{"type":"message","id":"msg_fixture","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"Earlier answer"}]}`),
			}
			if err := store.Finish(ctx, owner, initial, testsupport.ResponsesResult(), records, nil); err != nil {
				t.Fatal(err)
			}
			if err := store.FinishCommand(ctx, owner, session.ID, "initial", sessionstore.TurnDone); err != nil {
				t.Fatal(err)
			}

			compactionItem := json.RawMessage(`{"type":"compaction","id":"cmp_fixture","encrypted_content":"fixture-summary","created_by":"fixture-provider"}`)
			compactedWindow := scenario == "compacted" || scenario == "group-lite-compacted"
			if compactedWindow || scenario == "foreign-compaction" {
				conversation, err := store.Read(ctx, owner)
				if err != nil {
					t.Fatal(err)
				}
				prep.Compaction = true
				if scenario == "foreign-compaction" {
					prep.Model = otherProvider
				}
				request := sessionstore.ProviderRequestIntent(sessionstore.PendingIntentCompaction, connection, prep.Model)
				compaction, _, err := store.BeginCompaction(ctx, owner, request, conversation.Context(), &prep, *storetest.AttemptPolicy())
				if err != nil {
					t.Fatal(err)
				}
				compacted, err := responses.ValidateCompaction(conversation.Context().(*responses.Context), []json.RawMessage{compactionItem}, nil, nil, "fixture-compaction")
				if err != nil {
					t.Fatal(err)
				}
				if err := store.FinishCompaction(ctx, owner, compaction, testsupport.ResponsesResult(), conversation.Context(), compacted, nil); err != nil {
					t.Fatal(err)
				}
			}
			if scenario != "configured" && !grouped {
				delete(settings.Models, oldModel)
				if err := submit("before-switch", "Cannot submit on the retired model."); status.Code(err) != codes.FailedPrecondition {
					t.Fatalf("input on missing model: %v", err)
				}
			}
			for _, model := range []string{"fixture-chat", "fixture-standard", "fixture-other-provider", "fixture-other-connection"} {
				if err := switchTo("reject-"+model, model); status.Code(err) != codes.FailedPrecondition {
					t.Fatalf("change to %q: %v", model, err)
				}
			}
			if err := switchTo("switch", newModel); scenario == "group-foreign-history" {
				if status.Code(err) != codes.FailedPrecondition {
					t.Fatalf("accepted foreign provider history in a group: %v", err)
				}
				return
			} else if scenario == "foreign-history" || scenario == "foreign-compaction" {
				if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "current model configuration is no longer available") {
					t.Fatalf("change with a different retained provider account: %v", err)
				}
				return
			} else if err != nil {
				t.Fatal(err)
			}
			if err := submit("continue", "Continue on the replacement."); err != nil {
				t.Fatalf("input immediately after queued switch: %v", err)
			}
			next("switch")
			next("continue")
			session, err = store.GetSession(ctx, session.ID, peertls.SessionsURI)
			if err != nil || session.Model != newModel || session.Blocked {
				t.Fatalf("session after change=%+v err=%v", session, err)
			}
			prep.Model = replacement
			prep.Compaction = false
			_, body, err := store.Begin(ctx, owner, sessionstore.ProviderRequestIntent(sessionstore.PendingIntentSampling, connection, replacement), &prep, storetest.AttemptPolicy())
			if err != nil {
				t.Fatal(err)
			}
			var continued struct {
				Model string
				Input []json.RawMessage
			}
			if err := json.Unmarshal(body, &continued); err != nil {
				t.Fatal(err)
			}
			if continued.Model != replacement.GetProviderModel() {
				t.Fatalf("continued provider model = %q, want %q", continued.Model, replacement.GetProviderModel())
			}
			var input strings.Builder
			for _, item := range continued.Input {
				input.Write(item)
			}
			fragments := []string{"Remember the fixture's earlier request.", "fixture-opaque-reasoning", "Earlier answer", "Continue on the replacement."}
			if compactedWindow {
				sameItem := func(actual, expected json.RawMessage) bool {
					var actualFields, expectedFields map[string]any
					if err := json.Unmarshal(actual, &actualFields); err != nil {
						t.Fatal(err)
					}
					if err := json.Unmarshal(expected, &expectedFields); err != nil {
						t.Fatal(err)
					}
					return reflect.DeepEqual(actualFields, expectedFields)
				}
				if !slices.ContainsFunc(continued.Input, func(item json.RawMessage) bool { return sameItem(item, compactionItem) }) {
					t.Fatalf("continuation omitted or changed the opaque compaction item: %s", body)
				}
				if strings.Contains(input.String(), "fixture-opaque-reasoning") {
					t.Fatalf("continuation sent the full transcript instead of the active context: %s", body)
				}
				fragments = []string{"environment_context", "fixture-summary", "Continue on the replacement."}
				conversation, err := store.Read(ctx, owner)
				if err != nil {
					t.Fatal(err)
				}
				history, err := store.ReadTranscript(ctx, conversation)
				if err != nil {
					t.Fatal(err)
				}
				transcript, err := history.Records()
				if err != nil || !slices.ContainsFunc(transcript, func(item json.RawMessage) bool { return sameItem(item, records[0]) }) {
					t.Fatalf("retained reasoning changed after switch: %s, %v", transcript, err)
				}
			}
			at := -1
			for _, fragment := range fragments {
				index := strings.Index(input.String(), fragment)
				if index <= at {
					t.Fatalf("missing or out-of-order %q in continued request: %s", fragment, body)
				}
				at = index
			}
		})
	}
}

// A compatible change behind a running turn or queued commands waits in the queue for them. Until it
// applies, the Session can still sample on its applied model and earlier queued models, so the target
// must accept their history too.
func TestModelChangeBehindWorkWaitsForIt(t *testing.T) {
	h, _ := newHostFixture(t)
	settings, store := &h.Settings, h.Store
	ctx := serviceContext(t, peertls.SessionsURI)
	settings.Connections["fixture-ingress"] = &samplerconfig.Connection{
		BaseUrl: proto.String("https://ingress.example.test"),
		Auth:    testsupport.AgentplaneIngressAuth(),
	}
	route := func(providerModel string) *samplerconfig.Model {
		model := cloneModel(settings.Models["test-model"])
		model.Connection, model.ProviderModel = proto.String("fixture-ingress"), proto.String(providerModel)
		return model
	}
	const (
		grouped       = "fixture-grouped"
		subscriptionA = "chatgpt-sub/oai-responses/fixture-a"
		subscriptionB = "chatgpt-sub/oai-responses/fixture-b"
		ungrouped     = "fixture-ungrouped"
	)
	settings.Models[grouped] = route("fixture-grouped-provider")
	settings.Models[subscriptionA] = route(subscriptionA)
	settings.Models[subscriptionB] = route(subscriptionB)
	settings.Models[ungrouped] = route("fixture-ungrouped-provider")
	settings.ContextCompatibilityRouteGroups = map[string]*samplerconfig.RouteGroup{"fixture": {Routes: []string{grouped, subscriptionA}}}
	request := hostCreateRequest()
	request.Spec.Model = grouped
	if _, err := h.CreateSession(ctx, request); err != nil {
		t.Fatal(err)
	}
	session, err := store.GetSession(ctx, request.SessionId, peertls.SessionsURI)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := store.Claim(ctx, session.ConversationID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	switchTo := func(id, model string) error {
		_, err := h.ChangeModel(ctx, &harnesshostpb.ChangeModelRequest{SessionId: session.ID, CommandId: id, Model: model})
		return err
	}
	next := func(id string, outcome samplerpb.CommandOutcome) {
		t.Helper()
		command, err := store.NextCommand(ctx, owner, session.ID)
		if err != nil || command == nil || command.ID != id || command.Outcome != outcome {
			t.Fatalf("next command=%+v err=%v, want %s %v", command, err, id, outcome)
		}
	}
	if _, err := h.SubmitInput(ctx, &harnesshostpb.SubmitInputRequest{SessionId: session.ID, CommandId: "turn", Text: "start"}); err != nil {
		t.Fatal(err)
	}
	if err := switchTo("to-a", subscriptionA); err != nil {
		t.Fatalf("group change behind queued input: %v", err)
	}
	// The subscription policy covers subscription A's history, but not the grouped route's that the
	// queued input samples on first.
	if err := switchTo("to-b", subscriptionB); status.Code(err) != codes.FailedPrecondition || !strings.Contains(status.Convert(err).Message(), "sampler policy") {
		t.Fatalf("change past an interim model the target does not accept: %v", err)
	}
	if err := switchTo("to-ungrouped", ungrouped); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("incompatible change behind queued input: %v", err)
	}
	next("turn", samplerpb.CommandOutcome_COMMAND_OUTCOME_ACCEPTED)
	if err := switchTo("during-turn", grouped); err != nil {
		t.Fatalf("group change during a turn: %v", err)
	}
	if err := store.FinishCommand(ctx, owner, session.ID, "turn", sessionstore.TurnDone); err != nil {
		t.Fatal(err)
	}
	next("to-a", samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	if changed, err := store.GetSession(ctx, session.ID, peertls.SessionsURI); err != nil || changed.Model != subscriptionA {
		t.Fatalf("session after the first change=%+v err=%v", changed, err)
	}
	next("during-turn", samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	if changed, err := store.GetSession(ctx, session.ID, peertls.SessionsURI); err != nil || changed.Model != grouped {
		t.Fatalf("session after the second change=%+v err=%v", changed, err)
	}
}

// Each change is checked against the model and effort that the changes queued before it leave.
func TestModelAndEffortChangesCheckTheQueuedSettings(t *testing.T) {
	h, _ := newHostFixture(t)
	ctx := serviceContext(t, peertls.SessionsURI)
	withEfforts := func(efforts ...string) *samplerconfig.Model {
		model := cloneModel(h.Settings.Models["test-model"])
		model.ReasoningEfforts = efforts
		return model
	}
	h.Settings.Models["high-only"] = withEfforts("high")
	h.Settings.Models["default-only"] = withEfforts("")
	request := hostCreateRequest()
	if _, err := h.CreateSession(ctx, request); err != nil {
		t.Fatal(err)
	}
	if _, err := h.SubmitInput(ctx, &harnesshostpb.SubmitInputRequest{SessionId: request.SessionId, CommandId: "hold-turn", Text: "start"}); err != nil {
		t.Fatal(err)
	}
	changeModel := func(id, model string) error {
		_, err := h.ChangeModel(ctx, &harnesshostpb.ChangeModelRequest{SessionId: request.SessionId, CommandId: id, Model: model})
		return err
	}
	changeEffort := func(id, effort string) error {
		_, err := h.ChangeReasoningEffort(ctx, &harnesshostpb.ChangeReasoningEffortRequest{SessionId: request.SessionId, CommandId: id, Effort: effort})
		return err
	}
	for _, step := range []struct {
		id     string
		change func(string, string) error
		value  string
		want   codes.Code
	}{
		{"unknown", changeModel, "unknown-model", codes.InvalidArgument},
		{"high-only-at-default", changeModel, "high-only", codes.InvalidArgument},
		{"default-only", changeModel, "default-only", codes.OK},
		{"high-on-default-only", changeEffort, "high", codes.InvalidArgument},
		{"restore", changeModel, "test-model", codes.OK},
		{"high", changeEffort, "high", codes.OK},
		{"high-only", changeModel, "high-only", codes.OK},
		{"default-only-at-high", changeModel, "default-only", codes.InvalidArgument},
	} {
		if err := step.change(step.id, step.value); status.Code(err) != step.want {
			t.Fatalf("%s: %v, want %s", step.id, err, step.want)
		}
	}
}

// A removed Chat Completions route continues only on a route whose context compatibility group
// covers every model that produced the retained history; replayed reasoning text is model-specific.
func TestRemovedChatRouteSwitchFollowsContextCompatibilityGroups(t *testing.T) {
	for _, scenario := range []string{"grouped", "ungrouped", "foreign-history"} {
		t.Run(scenario, func(t *testing.T) {
			h, _ := newHostFixture(t)
			chat := &samplerconfig.Model{Connection: proto.String("provider"), ProviderModel: proto.String("old-provider-model"), Api: proto.String("chat_completions"), ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum(), ReasoningEfforts: []string{""}}
			h.Settings.Models["old-chat"] = chat
			// The removed route's provider model stays served under another route ID.
			h.Settings.Models["renamed-chat"] = cloneModel(chat)
			replacement := cloneModel(chat)
			replacement.ProviderModel = proto.String("replacement-provider-model")
			h.Settings.Models["new-chat"] = replacement
			if scenario != "ungrouped" {
				h.Settings.ContextCompatibilityRouteGroups = map[string]*samplerconfig.RouteGroup{"fixture": {Routes: []string{"renamed-chat", "new-chat"}}}
			}
			ctx := serviceContext(t, peertls.SessionsURI)
			request := hostCreateRequest()
			request.Spec.Model = "old-chat"
			if _, err := h.CreateSession(ctx, request); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SubmitInput(ctx, &harnesshostpb.SubmitInputRequest{SessionId: request.SessionId, CommandId: "old-input", Text: "remember this"}); err != nil {
				t.Fatal(err)
			}
			session, err := h.Store.GetSession(t.Context(), request.SessionId, peertls.SessionsURI)
			if err != nil {
				t.Fatal(err)
			}
			owner, err := h.Store.Claim(t.Context(), session.ConversationID, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			command, err := h.Store.NextCommand(t.Context(), owner, session.ID)
			if err != nil || command == nil || command.ID != "old-input" {
				t.Fatalf("old input=%v err=%v", command, err)
			}
			source := cloneModel(chat)
			if scenario == "foreign-history" {
				source.ProviderModel = proto.String("ungrouped-provider-model")
			}
			prep := providerrequest.Preparation{Model: source, SessionConfiguration: session.Configuration}
			intent, _, err := h.Store.Begin(t.Context(), owner, sessionstore.ProviderRequestIntent(sessionstore.PendingIntentSampling, h.Settings.Connections["provider"], source), &prep, storetest.AttemptPolicy())
			if err != nil {
				t.Fatal(err)
			}
			if err := h.Store.Finish(t.Context(), owner, intent, testsupport.ResponsesResult(),
				[]json.RawMessage{json.RawMessage(`{"role":"assistant","content":"Earlier answer","reasoning_content":"fixture reasoning"}`)}, nil); err != nil {
				t.Fatal(err)
			}
			delete(h.Settings.Models, "old-chat")
			if _, err := h.ChangeModel(ctx, &harnesshostpb.ChangeModelRequest{SessionId: request.SessionId, CommandId: "while-active", Model: "new-chat"}); status.Code(err) != codes.FailedPrecondition {
				t.Fatalf("active turn: %v", err)
			}
			if err := h.Store.FinishCommand(t.Context(), owner, session.ID, "old-input", sessionstore.TurnDone); err != nil {
				t.Fatal(err)
			}
			if _, err := h.ChangeModel(ctx, &harnesshostpb.ChangeModelRequest{SessionId: request.SessionId, CommandId: "wrong-protocol", Model: "test-model"}); status.Code(err) != codes.FailedPrecondition {
				t.Fatalf("incompatible protocol: %v", err)
			}
			_, err = h.ChangeModel(ctx, &harnesshostpb.ChangeModelRequest{SessionId: request.SessionId, CommandId: "change", Model: "new-chat"})
			if scenario != "grouped" {
				if status.Code(err) != codes.FailedPrecondition {
					t.Fatalf("switch outside the history's compatibility group: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			// Queued input is validated against the replacement, before the model change drains.
			if _, err := h.SubmitInput(ctx, &harnesshostpb.SubmitInputRequest{SessionId: request.SessionId, CommandId: "input-after-switch", Text: "continue"}); err != nil {
				t.Fatal(err)
			}
			command, err = h.Store.NextCommand(t.Context(), owner, session.ID)
			if err != nil || command == nil || command.ID != "change" {
				t.Fatalf("model change=%v err=%v", command, err)
			}
			session, err = h.Store.GetSession(t.Context(), session.ID, peertls.SessionsURI)
			if err != nil || session.Model != "new-chat" || session.Blocked {
				t.Fatalf("session=%+v err=%v", session, err)
			}
		})
	}
}

func cloneModel(model *samplerconfig.Model) *samplerconfig.Model {
	return proto.Clone(model).(*samplerconfig.Model)
}
