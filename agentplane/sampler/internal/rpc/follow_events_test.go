package rpc

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"
	"time"

	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/history_service/testing/retentiontest"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	sampleradminpb "github.com/agentydragon/ducktape/agentplane/sampler/api/sampleradminpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/historyexport"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	postgresfixture "github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/agentydragon/ducktape/agentplane/testing/wakeups"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type eventStream struct {
	grpc.ServerStream
	ctx    context.Context
	onSend func(*eventlogpb.EventEntry)
	values []*eventlogpb.EventEntry
}

func (s *eventStream) Context() context.Context { return s.ctx }

func (s *eventStream) Send(response *sampleradminpb.FollowEventsResponse) error {
	s.values = append(s.values, response.GetEntry())
	if s.onSend != nil {
		s.onSend(response.GetEntry())
	}
	return nil
}

func TestFollowEventsReadsOriginalToolFragmentsAcrossMovingFloor(t *testing.T) {
	ctx := t.Context()
	store, dsn := storetest.NewWithDSN(t, rpcIntegrationDatabase)
	settings := fixtureSettings()
	settings.AdminServiceCallers = []string{peertls.SessionsURI, peertls.ActionsURI}
	limit := 2
	settings.FollowEventsPageEntries = &limit
	admin := &SamplerAdmin{Sampler: Sampler{
		Store: store, Settings: settings, Wakeups: wakeups.NewHub(t, dsn, sessionstore.OutboxChannel),
	}}

	session, err := storetest.CreateSession(t, store, testsupport.SessionConfig(""), peertls.SessionsURI, protocol.APIStyleResponses)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := store.Claim(ctx, session.ConversationID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	payload := map[string]any{"output": strings.Repeat("raw tool output\x00", sessionstore.BoundaryBytes/4)}
	if err := store.ProtocolEvent(ctx, owner, "tool-call", eventpb.ExecutionProgress_KIND_TOOL, eventpb.ExecutionProgress_PHASE_RESULT, payload); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := store.ProtocolEvent(ctx, owner, "later", eventpb.ExecutionProgress_KIND_TOOL, eventpb.ExecutionProgress_PHASE_RESULT, nil); err != nil {
			t.Fatal(err)
		}
	}
	original, err := store.Events(ctx, session.ID, 0, 32)
	if err != nil {
		t.Fatal(err)
	}
	var fragments []*eventlogpb.EventEntry
	for _, entry := range original {
		if entry.GetEvent().GetBoundaryRecord().GetCorrelationId() == "tool-call" {
			fragments = append(fragments, entry)
		}
	}
	if len(fragments) < 3 {
		t.Fatalf("fixture only has %d tool fragments", len(fragments))
	}
	first := fragments[0].GetCursor()
	last := fragments[len(fragments)-1].GetCursor()
	// Seed History using the retained export identity and executor.
	snapshot, err := store.ExportSnapshot(ctx, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	binding := &ingresspb.SamplerJournalBinding{
		SessionId: session.ID, SourceId: snapshot.SourceID,
		ExecutionIdentity: snapshot.Description.GetAttached().GetExecutionIdentity(),
		Executor:          snapshot.Description.GetExecutor().GetTarget(),
	}
	ca := peertlstesting.NewCA(t)
	historyFixture, err := postgresfixture.Start(ctx, postgresfixture.NoMigrations)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := historyFixture.Close(); err != nil {
			t.Error(err)
		}
	})
	historyDB := postgresfixture.Open(t, historyFixture.Clone(t))
	target := retentiontest.StartSamplerRetention(t, historyDB, ca, binding, original)
	history := ingresspb.NewSamplerJournalRetentionClient(ca.Connect(t, target, peertls.CentralSamplerURI, peertls.HistoryIngressURI))
	checkpoint, err := history.GetProtection(ctx, binding)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CommitCheckpoint(ctx, session.ID, target, last); err != nil {
		t.Fatal(err)
	}
	options := sessionstore.JournalProtectionOptions{
		MaxEntries: 2,
		LockBudget: sessionstore.JournalLockBudget{Wait: sessionstore.DefaultJournalLockWait, Hold: sessionstore.DefaultJournalLockHold},
	}
	for after := uint64(0); after < last; {
		result, err := store.ProtectJournalPrefix(ctx, history, session.ID, target, options)
		if err != nil || result.After != after || result.VerifiedThrough <= after || result.VerifiedThrough > last {
			t.Fatalf("protect after %d: %+v, %v", after, result, err)
		}
		after = result.VerifiedThrough
	}
	wire, err := proto.Marshal(binding)
	if err != nil {
		t.Fatal(err)
	}
	db := store.DB()
	reclaim := func(through uint64) {
		t.Helper()
		// Simulate a future reclaimer. No production deletion is needed to exercise the reader.
		err := postgres.Transaction(ctx, db, sql.TxOptions{}, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, "DELETE FROM sampler_event WHERE session_id=$1 AND sequence<=$2", session.ID, through); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "UPDATE sampler_journal_protection SET reclaimed_through=$2 WHERE session_id=$1", session.ID, through)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	follow := func(caller string, after uint64, onSend func(*eventlogpb.EventEntry)) ([]*eventlogpb.EventEntry, error) {
		t.Helper()
		stream := &eventStream{ctx: serviceContext(t, caller), onSend: onSend}
		err := admin.FollowEvents(&sampleradminpb.FollowEventsRequest{SessionId: session.ID, AfterCursor: after}, stream)
		return stream.values, err
	}
	assertPage := func(after uint64, onSend func(*eventlogpb.EventEntry)) {
		t.Helper()
		entries, err := follow(peertls.SessionsURI, after, onSend)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.EqualFunc(entries, original[after:], func(a, b *eventlogpb.EventEntry) bool { return proto.Equal(a, b) }) {
			t.Fatalf("replay after %d got %d entries, want %d matching entries", after, len(entries), len(original[after:]))
		}
	}
	assertPage(0, nil)
	reclaim(first)
	reader, err := historyexport.OpenProtectedJournalReader(target, ca.IssueClientTLS(t, peertls.CentralSamplerURI, peertls.HistoryIngressURI), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Close() })
	admin.ProtectedJournal = reader

	assertPage(0, func(entry *eventlogpb.EventEntry) {
		if entry.GetCursor() == first+1 {
			reclaim(last)
		}
	})
	assertPage(first+1, nil)
	if entries, err := follow(peertls.ActionsURI, 0, nil); status.Code(err) != codes.PermissionDenied || len(entries) != 0 {
		t.Fatalf("other owner got %d entries and %v", len(entries), err)
	}
	setOwner := func(principal string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, "UPDATE sampler_session SET service_spiffe_id=$2 WHERE id=$1", session.ID, principal); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := follow(peertls.SessionsURI, 0, func(entry *eventlogpb.EventEntry) {
		if entry.GetCursor() == 1 {
			setOwner(peertls.ActionsURI)
		}
	})
	setOwner(peertls.SessionsURI)
	if status.Code(err) != codes.PermissionDenied || len(entries) != limit {
		t.Fatalf("owner changed after first page: got %d entries and %v", len(entries), err)
	}
	badBinding := proto.CloneOf(binding)
	badBinding.ExecutionIdentity.Uid = "other-identity"
	badWire, err := proto.Marshal(badBinding)
	if err != nil {
		t.Fatal(err)
	}
	setBinding := func(value []byte) {
		t.Helper()
		if _, err := db.ExecContext(ctx, "UPDATE sampler_journal_protection SET binding=$2 WHERE session_id=$1", session.ID, value); err != nil {
			t.Fatal(err)
		}
	}
	setBinding(badWire)
	if entries, err := follow(peertls.SessionsURI, 0, nil); status.Code(err) != codes.DataLoss || len(entries) != 0 {
		t.Fatalf("mismatched binding returned %d entries and %v", len(entries), err)
	}
	setBinding(wire)

	promised := &ingresspb.ReadProtectedJournalRequest{Binding: binding, StoreId: checkpoint.GetStoreId(), Through: last, MaxEntries: 1}
	wrongStore := proto.CloneOf(promised)
	wrongStore.StoreId = uuid.NewString()
	if _, err := history.ReadProtectedJournal(ctx, wrongStore); status.Code(err) != codes.DataLoss {
		t.Fatalf("wrong History store: %v", err)
	}
	unprotected := proto.CloneOf(promised)
	unprotected.Through++
	if _, err := history.ReadProtectedJournal(ctx, unprotected); status.Code(err) != codes.DataLoss {
		t.Fatalf("missing History coverage: %v", err)
	}
	if _, err := historyDB.ExecContext(ctx, "DELETE FROM session_event WHERE session_id=$1 AND cursor=$2", session.ID, last); err != nil {
		t.Fatal(err)
	}
	if entries, err := follow(peertls.SessionsURI, last-1, nil); status.Code(err) != codes.DataLoss || len(entries) != 0 {
		t.Fatalf("missing protected entry returned %d entries and %v", len(entries), err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if entries, err := follow(peertls.SessionsURI, 0, nil); status.Code(err) != codes.Unavailable || len(entries) != 0 {
		t.Fatalf("History outage returned %d entries and %v", len(entries), err)
	}
	assertPage(last, nil)
	tail := original[len(original)-1].GetCursor()
	if _, err := db.ExecContext(ctx, "DELETE FROM sampler_event WHERE session_id=$1 AND sequence=$2", session.ID, tail); err != nil {
		t.Fatal(err)
	}
	if entries, err := follow(peertls.SessionsURI, tail-1, nil); status.Code(err) != codes.DataLoss || len(entries) != 0 {
		t.Fatalf("missing local entry returned %d entries and %v", len(entries), err)
	}
}
