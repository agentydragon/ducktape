package sessionstore

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/history_service/api/journalproof"
	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/sampler/historyexport"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/migrations"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type protectionServer struct {
	ingresspb.UnimplementedSamplerJournalRetentionServiceServer
	get     func(*ingresspb.SamplerJournalBinding) (*ingresspb.SamplerJournalProtection, error)
	protect func(context.Context, *ingresspb.ProtectPrefixRequest) (*ingresspb.ProtectPrefixResponse, error)
}

func (s protectionServer) GetProtection(_ context.Context, request *ingresspb.GetProtectionRequest) (*ingresspb.GetProtectionResponse, error) {
	protection, err := s.get(request.GetBinding())
	if err != nil {
		return nil, err
	}
	return &ingresspb.GetProtectionResponse{Protection: protection}, nil
}

func (s protectionServer) ProtectPrefix(ctx context.Context, req *ingresspb.ProtectPrefixRequest) (*ingresspb.ProtectPrefixResponse, error) {
	return s.protect(ctx, req)
}

func protectionTestClient(t *testing.T, receiver protectionServer) ingresspb.SamplerJournalRetentionServiceClient {
	t.Helper()
	ca := peertlstesting.NewCA(t)
	credentials, err := ca.Issue(t, peertls.HistoryIngressURI).ServerCredentials(peertls.CentralSamplerURI)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(grpc.Creds(credentials))
	ingresspb.RegisterSamplerJournalRetentionServiceServer(server, receiver)
	target := grpcserver.Serve(t, server)
	tls := ca.IssueClientTLS(t, peertls.CentralSamplerURI, peertls.HistoryIngressURI)
	conn, err := historyexport.OpenJournalMaintenanceConn(target, tls, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return ingresspb.NewSamplerJournalRetentionServiceClient(conn)
}

var protectionOptions = JournalProtectionOptions{
	MaxEntries: 3, LockBudget: JournalLockBudget{Wait: 5 * time.Second, Hold: time.Second},
}

func TestStoppedSamplerReopensWithOriginalHistoryBinding(t *testing.T) {
	historical, current := samplerAdmissions(t)
	for _, tc := range []struct {
		name    string
		migrate bool
	}{
		{"migrated_executor", true},
		{"uid_only", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			store, dsn := newTestStoreWithDSN(t)
			session, err := openStoreSession(t, store, current, peertls.SessionsURI, protocol.APIStyleResponses)
			if err != nil {
				t.Fatal(err)
			}
			owner := claim(t, store, session)
			executor := current.Executor
			if err := store.BindInitialExecutorSession(ctx, owner, executor.Target.Uid, "incarnation", "native-session", nil); err != nil {
				t.Fatal(err)
			}
			if err := store.FailExecution(ctx, owner, session.ID, nil, &protocol.KnownFailureError{Message: "fixture rejection"}); err != nil {
				t.Fatal(err)
			}
			if conversation, err := store.Read(ctx, owner); err != nil || !conversation.Stopped {
				t.Fatalf("expected a stopped conversation before restart: %v", err)
			}
			if err := store.Release(ctx, owner); err != nil {
				t.Fatal(err)
			}

			want := &ingresspb.SamplerJournalBinding{
				SessionId: session.ID, SourceId: session.SourceID,
				ExecutionIdentity: current.ExecutionIdentity, Executor: executor.Target,
			}
			history := &reclaimHistory{storeID: uuid.New(), wantBinding: want}
			protect := func() []byte {
				t.Helper()
				snapshot, err := store.ExportSnapshot(ctx, session.ID)
				if err != nil {
					t.Fatal(err)
				}
				if !proto.Equal(snapshot.Description.GetExecutor(), executor) || snapshot.Description.GetExpectedIncarnationUid() != "incarnation" {
					t.Fatalf("changed executor or incarnation: %v", snapshot.Description)
				}
				after := history.protected
				history.lastCursor = snapshot.Cursor
				if err := store.CommitCheckpoint(ctx, session.ID, "history", snapshot.Cursor); err != nil {
					t.Fatal(err)
				}
				options := protectionOptions
				options.MaxEntries = MaxJournalProtectionEntries
				result, err := store.ProtectJournalPrefix(ctx, history, session.ID, "history", options)
				if err != nil || result.After != after || result.VerifiedThrough <= after || result.VerifiedThrough != snapshot.Cursor {
					t.Fatalf("protect after %d through %d: %+v, %v", after, snapshot.Cursor, result, err)
				}
				state, err := readJournalProtectionState(ctx, store.DB(), session.ID, "history")
				if err != nil {
					t.Fatal(err)
				}
				var pin ingresspb.SamplerJournalBinding
				if err := proto.Unmarshal(state.pinnedBinding, &pin); err != nil || !proto.Equal(&pin, want) {
					t.Fatalf("stored History binding = %v, want %v, err=%v", &pin, want, err)
				}
				if state.storeID.UUID != history.storeID || state.verified != snapshot.Cursor || history.protected != snapshot.Cursor {
					t.Fatalf("History store %v verified through %d, want %v through %d", state.storeID, state.verified, history.storeID, snapshot.Cursor)
				}
				return state.pinnedBinding
			}
			before := protect()
			if tc.migrate {
				// Seed the historical pair after the stop, including the original
				// incarnation fence and the corresponding History protection pin.
				config := proto.CloneOf(historical)
				config.ExpectedIncarnationUid = "incarnation"
				seedHistoricalExecutor(t, store, config)
				migrateExecutor(t, store, session, config)
			}

			store = reopenProviderAttemptStore(t, store, dsn)
			reopened, err := openStoreSession(t, store, current, session.OwnerKey, protocol.APIStyleResponses)
			if err != nil || reopened.ConversationID != session.ConversationID || reopened.SourceID != session.SourceID {
				t.Fatalf("UID-only retry did not reopen the original conversation and source: %v", err)
			}
			if tc.migrate {
				want := proto.CloneOf(current)
				want.ExpectedIncarnationUid = "incarnation"
				var stored sessionconfig.Configuration
				if err := proto.Unmarshal(reopened.Configuration, &stored); err != nil || !proto.Equal(&stored, want) {
					t.Fatalf("unexpected stored configuration after migration: %v, %v", &stored, err)
				}
				changed := proto.CloneOf(current)
				changed.Executor.Target.Uid = uuid.NewString()
				changed.Spec.Placement.GetCentralSamplerV1().ExecutorEnvironmentUid = changed.Executor.Target.Uid
				if _, err := openStoreSession(t, store, changed, session.OwnerKey, protocol.APIStyleResponses); !errors.Is(err, ErrConflict) {
					t.Fatalf("retry with a different executor UID: %v", err)
				}
			}
			owner = claim(t, store, reopened)
			if conversation, err := store.Read(ctx, owner); err != nil || !conversation.Stopped {
				t.Fatalf("expected a stopped conversation after reopen: %v", err)
			}
			admitInput(t, store, reopened.ID, "resume", "continue")
			if cmd, err := store.NextCommand(ctx, owner, reopened.ID); err != nil || cmd == nil || cmd.ID != "resume" {
				t.Fatalf("resume command = %v, %v", cmd, err)
			}
			if conversation, err := store.Read(ctx, owner); err != nil || conversation.Stopped {
				t.Fatalf("new input did not resume the conversation: %v", err)
			}
			if !bytes.Equal(before, protect()) {
				t.Fatal("resuming rewrote the retained History binding")
			}
		})
	}
}

// Restore both halves of the old binding. Return the snapshot an older
// worker could have taken after pinning History and before sending a proof.
func seedHistoricalExecutor(t *testing.T, store *Store, config *sessionconfig.Configuration) journalProtectionState {
	t.Helper()
	ctx := t.Context()
	state, err := readJournalProtectionState(ctx, store.DB(), config.SessionId, "history")
	if err != nil || !state.storeID.Valid {
		t.Fatalf("expected an existing History pin: %v", err)
	}
	state.binding.Executor = config.Executor.Target
	state.pinnedBinding, err = proto.MarshalOptions{Deterministic: true}.Marshal(state.binding)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := proto.MarshalOptions{Deterministic: true}.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, store.DB(), "UPDATE sampler_session SET configuration=$2 WHERE id=$1", config.SessionId, wire)
	postgres.Exec(t, store.DB(), "UPDATE sampler_journal_protection SET binding=$2 WHERE session_id=$1", config.SessionId, state.pinnedBinding)
	if _, err := readJournalProtectionState(ctx, store.DB(), config.SessionId, "history"); err == nil {
		t.Fatal("accepted a legacy protection binding before migration")
	}
	return state
}

func migrateExecutor(t *testing.T, store *Store, session *Session, config *sessionconfig.Configuration) {
	t.Helper()
	target, identity := config.Executor.Target, config.ExecutionIdentity
	postgres.Exec(t, store.DB(), `INSERT INTO sampler_executor_selection VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		session.ID, session.SourceID, identity.Name, identity.Uid, target.Uid, target.Name, target.Namespace)
	options := background.Options{Lease: time.Minute, LockTimeout: time.Second, Poll: time.Second, MaxRetainedWAL: 1 << 30}
	if err := migrations.Background.RequireFinished("session_executor_uids", options)(t.Context(), store.DB()); err != nil {
		t.Fatal(err)
	}
}

func TestExecutorMigrationFencesInFlightJournalProof(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t)
	original, current := samplerAdmissions(t)
	session, err := openStoreSession(t, store, current, peertls.SessionsURI, protocol.APIStyleResponses)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := store.ExportSnapshot(ctx, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CommitCheckpoint(ctx, session.ID, "history", snapshot.Cursor); err != nil {
		t.Fatal(err)
	}
	// Simulate an older worker that already read its proof request before
	// the UID migration. Fresh reads reject the historical executor.
	state, err := readJournalProtectionState(ctx, store.DB(), session.ID, "history")
	if err != nil {
		t.Fatal(err)
	}
	storeID := uuid.New()
	if err := store.pinJournalProtection(ctx, state, "history", storeID, protectionOptions.LockBudget); err != nil {
		t.Fatal(err)
	}
	state = seedHistoricalExecutor(t, store, original)
	history := &reclaimHistory{
		storeID: storeID, lastCursor: snapshot.Cursor,
		wantBinding: proto.CloneOf(state.binding),
		beforeReply: func() { migrateExecutor(t, store, session, original) },
	}
	result, err := store.protectJournalPage(ctx, history, state, "history", protectionOptions)
	if !errors.Is(err, ErrJournalBatchChanged) || result.VerifiedThrough != 0 || history.protected == 0 {
		t.Fatalf("expected stale proof to be fenced: %+v, %v", result, err)
	}
	history.beforeReply = nil
	history.wantBinding.Executor = current.Executor.Target
	through := history.protected
	result, err = store.ProtectJournalPrefix(ctx, history, session.ID, "history", protectionOptions)
	if err != nil || result.After != 0 || result.VerifiedThrough != through || result.StoreID != history.storeID {
		t.Fatalf("expected re-verification of the original page: %+v, %v", result, err)
	}
}

func TestProtectJournalRetriesLostReplyAndCommitsOnlyVerifiedPage(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t)
	session := exportFixtureSession(t, store)
	appendAPBTestJournalThrough(t, store, session.ID, 6)
	replaceRowsWithBlock(t, store, session.ID, 2, 6)
	original := eventFrames(t, store, session.ID, 1, 6)
	entries, err := readJournalRange(ctx, blockReadLimits{}, store.DB(), session.ID, 1, 6)
	if err != nil {
		t.Fatal(err)
	}
	var digests [][]byte
	for _, entry := range entries {
		digest, err := journalproof.DigestV1(entry)
		if err != nil {
			t.Fatal(err)
		}
		digests = append(digests, digest)
	}
	// No proof without a completed checkpoint for the selected target.
	if err := store.CommitCheckpoint(ctx, session.ID, "another-history", 6); err != nil {
		t.Fatal(err)
	}
	var gets, protects atomic.Uint64
	storeID := uuid.New()
	get := func(binding *ingresspb.SamplerJournalBinding) (*ingresspb.SamplerJournalProtection, error) {
		gets.Add(1)
		snapshot, err := store.ExportSnapshot(ctx, session.ID)
		if err != nil {
			return nil, err
		}
		if binding.GetSessionId() != session.ID || binding.GetSourceId() != snapshot.SourceID ||
			!proto.Equal(binding.GetExecutionIdentity(), snapshot.Description.GetAttached().GetExecutionIdentity()) ||
			!proto.Equal(binding.GetExecutor(), snapshot.Description.GetExecutor().GetTarget()) {
			return nil, status.Error(codes.InvalidArgument, "bad binding")
		}
		return &ingresspb.SamplerJournalProtection{
			StoreId: storeID.String(), Binding: binding, WriterServiceUri: peertls.CentralSamplerURI, LastCursor: 6,
			// After the lost reply, a peer has advanced the remote watermark beyond our page.
			ProtectedThrough: 6 * min(protects.Load(), 1),
		}, nil
	}
	client := protectionTestClient(t, protectionServer{get: get, protect: func(ctx context.Context, req *ingresspb.ProtectPrefixRequest) (*ingresspb.ProtectPrefixResponse, error) {
		response, err := get(req.GetBinding())
		if err != nil {
			return nil, err
		}
		state, err := readJournalProtectionState(ctx, store.DB(), session.ID, "history")
		if err != nil {
			return nil, err
		}
		after, n := req.GetAfter(), uint64(len(req.GetEntrySha256V1()))
		if after != state.verified || req.GetStoreId() != storeID.String() || state.storeID.UUID != storeID ||
			n == 0 || after+n > 4 || !slices.EqualFunc(req.GetEntrySha256V1(), digests[after:after+n], bytes.Equal) {
			return nil, status.Error(codes.InvalidArgument, "bad local pin, cursor or digest")
		}
		switch protects.Add(1) {
		case 1:
			return nil, status.Error(codes.Unavailable, "reply lost after commit")
		case 2:
			return &ingresspb.ProtectPrefixResponse{Protection: response, After: after, VerifiedThrough: after + 2}, nil
		default:
			return &ingresspb.ProtectPrefixResponse{Protection: response, After: after, VerifiedThrough: after + n}, nil
		}
	}})
	run := func() (JournalProtectionResult, error) {
		return store.ProtectJournalPrefix(ctx, client, session.ID, "history", protectionOptions)
	}
	if result, err := run(); err != nil || gets.Load() != 0 || result.Stopped != "no completed export" {
		t.Fatalf("another destination checkpoint: %+v, %v; Get calls=%d", result, err, gets.Load())
	}
	if err := store.CommitCheckpoint(ctx, session.ID, "history", 4); err != nil {
		t.Fatal(err)
	}
	if result, err := run(); status.Code(err) != codes.Unavailable || result.StoreID != storeID || result.VerifiedThrough != 0 {
		t.Fatalf("lost reply: %+v, %v", result, err)
	}
	if result, err := run(); err != nil || result.After != 0 || result.Requested != 3 || result.VerifiedThrough != 2 {
		t.Fatalf("partial reply: %+v, %v", result, err)
	}
	if result, err := run(); err != nil || result.After != 2 || result.Requested != 2 || result.VerifiedThrough != 4 {
		t.Fatalf("checkpoint bound: %+v, %v", result, err)
	}
	state, err := readJournalProtectionState(ctx, store.DB(), session.ID, "history")
	if err != nil || state.verified != 4 || state.reclaimed != 0 {
		t.Fatalf("persisted cursor: %+v, %v", state, err)
	}
	assertFramesEqual(t, eventFrames(t, store, session.ID, 1, 6), original)
}

func TestProtectJournalRejectsChangedDestinationAndConcurrentLocalState(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t)
	session := exportFixtureSession(t, store)
	appendAPBTestJournalThrough(t, store, session.ID, 4)
	if err := store.CommitCheckpoint(ctx, session.ID, "history", 3); err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	var otherDestination atomic.Bool
	get := func(binding *ingresspb.SamplerJournalBinding) (*ingresspb.SamplerJournalProtection, error) {
		storeID := id
		if otherDestination.Load() {
			storeID = uuid.New()
		}
		return &ingresspb.SamplerJournalProtection{
			StoreId: storeID.String(), Binding: binding, WriterServiceUri: peertls.CentralSamplerURI, LastCursor: 4,
		}, nil
	}
	var mutations atomic.Uint64
	client := protectionTestClient(t, protectionServer{get: get, protect: func(ctx context.Context, req *ingresspb.ProtectPrefixRequest) (*ingresspb.ProtectPrefixResponse, error) {
		query := "UPDATE sampler_export_checkpoint SET cursor=1 WHERE session_id=$1 AND destination='history'"
		if mutations.Add(1) == 2 {
			query = "UPDATE sampler_event SET entry=entry || decode('a00601', 'hex') WHERE session_id=$1 AND sequence=1"
		}
		_, err := store.DB().ExecContext(ctx, query, session.ID)
		if err != nil {
			return nil, err
		}
		reply, _ := get(req.GetBinding())
		reply.ProtectedThrough = 3
		return &ingresspb.ProtectPrefixResponse{Protection: reply, After: req.GetAfter(), VerifiedThrough: 3}, nil
	}})
	if result, err := store.ProtectJournalPrefix(ctx, client, session.ID, "history", protectionOptions); !errors.Is(err, ErrJournalBatchChanged) || result.VerifiedThrough != 0 {
		t.Fatalf("checkpoint changed during RPC: %+v, %v", result, err)
	}
	if err := store.CommitCheckpoint(ctx, session.ID, "history", 3); err != nil {
		t.Fatal(err)
	}
	if result, err := store.ProtectJournalPrefix(ctx, client, session.ID, "history", protectionOptions); !errors.Is(err, ErrJournalBatchChanged) || result.VerifiedThrough != 0 {
		t.Fatalf("local entry changed during RPC: %+v, %v", result, err)
	}
	otherDestination.Store(true)
	if result, err := store.ProtectJournalPrefix(ctx, client, session.ID, "history", protectionOptions); err == nil || result.VerifiedThrough != 0 || mutations.Load() != 2 {
		t.Fatalf("changed History database: %+v, %v; Protect calls=%d", result, err, mutations.Load())
	}
	if count := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_journal_protection WHERE store_id=$1 AND verified_through=0 AND reclaimed_through=0`, id); count != 1 {
		t.Fatal("original store pin or verified cursor changed")
	}
}
