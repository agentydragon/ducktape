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
	"github.com/agentydragon/ducktape/agentplane/sampler/historyexport"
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

func TestProtectJournalRetriesLostReplyAndCommitsOnlyVerifiedPage(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t)
	session := exportFixtureSession(t, store)
	appendAPBTestJournalThrough(t, store, session.ID, 6)
	replaceRowsWithBlock(t, store, session.ID, 2, 6)
	original := eventFrames(t, store, session.ID, 1, 6)
	entries, err := readJournalRange(ctx, store.DB(), session.ID, 1, 6)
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
