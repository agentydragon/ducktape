package sessionstore

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/protobuf/proto"
)

func TestLegacyWriterRepairRequiresCompleteJournal(t *testing.T) {
	f, writer := legacyWriterFixture(t)
	splitAuditLocalBlock(t, f)
	simulateReclaimedRows(t, f.store, f.session.ID, 1)
	_, err := f.store.PruneLegacyWriterHTTPBodies(t.Context(), f.historyDB, f.session.ID, writer, HTTPBodyPruneOptions{})
	if err == nil || !strings.Contains(err.Error(), "complete local journal") {
		t.Fatalf("repair after reclamation: %v", err)
	}
}

func legacyWriterFixture(t *testing.T) (journalAuditFixture, *identitypb.ServiceAccountIdentity) {
	t.Helper()
	f := newJournalAuditFixture(t)
	setAuditInlineProviderWire(t, f)
	f.store.httpBodyReleaseTarget = "history"
	if err := f.store.CommitCheckpoint(t.Context(), f.session.ID, "history", 5); err != nil {
		t.Fatal(err)
	}
	tail, err := readJournalRange(t.Context(), f.store.DB(), f.session.ID, 5, 5)
	if err != nil {
		t.Fatal(err)
	}
	f.entries = append(f.entries, tail[0])
	if _, err := f.historyDB.ExecContext(t.Context(), `INSERT INTO session_event(session_id,cursor,payload,kind) VALUES($1,5,$2,$3)`,
		f.session.ID, marshalAuditEntry(t, tail[0]), eventKind(tail[0])); err != nil {
		t.Fatal(err)
	}
	writer := &identitypb.ServiceAccountIdentity{
		Account: &identitypb.ServiceAccount{Namespace: "test", Name: "central-sampler"},
		Uid:     "12345678-1234-4321-8000-123456789abc",
	}
	if _, err := f.historyDB.ExecContext(t.Context(), `UPDATE session_history SET writer_service_uri=NULL,
		writer_namespace=$2, writer_name=$3, writer_uid=$4 WHERE id=$1`,
		f.session.ID, writer.Account.Namespace, writer.Account.Name, writer.Uid); err != nil {
		t.Fatal(err)
	}
	return f, writer
}

func TestPruneLegacyWriterHTTPBodies(t *testing.T) {
	f, writer := legacyWriterFixture(t)
	id := f.session.ID
	installJournalAuditWriteGuards(t, f.historyDB, "session_history", "session_event", "session_event_block")
	installJournalAuditWriteGuards(t, f.store.DB(), "sampler_export_checkpoint", "sampler_session", "sampler_conversation", "sampler_http_body")
	ordinary, err := f.store.AuditJournalHistory(t.Context(), f.historyDB, JournalAuditOptions{
		SessionID: id, Destination: "history", RecentTail: 1, MaxSessions: 1, MaxEntriesPerSession: 100, MaxEncodedBytesPerSession: 1 << 20,
	})
	if err != nil || ordinary.Sessions[0].Blocker != "history_binding_mismatch" {
		t.Fatalf("ordinary audit accepted historical writer: %+v, %v", ordinary, err)
	}
	before := eventFrames(t, f.store, id, 1, 5)
	options := HTTPBodyPruneOptions{LockBudget: DefaultJournalCompactionOptions().LockBudget}
	preview, err := f.store.PruneLegacyWriterHTTPBodies(t.Context(), f.historyDB, id, writer, options)
	if err != nil || preview.PrunedFragments != 1 || preview.ChangedBlocks != 1 || preview.ScannedEvents != 5 || preview.Through != 5 {
		t.Fatalf("preview: %+v, %v", preview, err)
	}
	assertFramesEqual(t, eventFrames(t, f.store, id, 1, 5), before)
	options.Apply = true
	if _, err := f.store.PruneLegacyWriterHTTPBodies(t.Context(), f.historyDB, id, writer, options); err == nil {
		t.Fatal("unguarded apply succeeded")
	}
	var guarded []int64
	options.BeforeBatch = func(_ context.Context, bytes int64) error {
		guarded = append(guarded, bytes)
		return nil
	}
	applied, err := f.store.PruneLegacyWriterHTTPBodies(t.Context(), f.historyDB, id, writer, options)
	if err != nil || applied != preview || len(guarded) != 2 || guarded[0] != 0 || guarded[1] < applied.SourceBytes {
		t.Fatalf("apply: %+v, guard %v, %v", applied, guarded, err)
	}
	assertHTTPPruneFixture(t, readHTTPPruneFixture(t, f.store, id, 1), f.entries, 5)
	rerun, err := f.store.PruneLegacyWriterHTTPBodies(t.Context(), f.historyDB, id, writer, options)
	if err != nil || rerun.PrunedFragments != 0 || rerun.Through != 5 {
		t.Fatalf("repeat: %+v, %v", rerun, err)
	}
}

func TestPruneLegacyWriterRejectsIncompleteComparison(t *testing.T) {
	for _, tc := range []struct {
		name, statement, blocker string
		local                    bool
	}{
		{"successor", "UPDATE session_history SET writer_uid='12345678-1234-4321-8000-123456789abd'", "history_binding_mismatch", false},
		{"service", `UPDATE session_history SET writer_namespace=NULL, writer_name=NULL, writer_uid=NULL,
			writer_service_uri='spiffe://agentplane/central-sampler'`, "history_binding_mismatch", false},
		{"identity writer", `UPDATE session_history SET writer_namespace=NULL, writer_name=NULL, writer_uid=NULL,
			writer_identity_name='another', writer_identity_uid='another-uid'`, "history_binding_mismatch", false},
		{"execution identity successor", "UPDATE session_history SET execution_identity_uid='another'", "history_binding_mismatch", false},
		{"environment successor", "UPDATE session_history SET environment_uid='another'", "history_binding_mismatch", false},
		{"source", "UPDATE session_history SET source_id='another'", "history_binding_mismatch", false},
		{"missing tail", "DELETE FROM session_event WHERE cursor=5", "history_missing", false},
		{"unsettled setup", "UPDATE sampler_session SET setup_state=2", "setup_not_settled", true},
		{"wrong destination", "UPDATE sampler_export_checkpoint SET destination='unrelated'", "export_checkpoint_missing", true},
		{"pending", "INSERT INTO sampler_http_body(session_id,sequence,destination,payload) SELECT id,3,'other','body' FROM sampler_session", "pending_http_body", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, writer := legacyWriterFixture(t)
			db := f.historyDB
			if tc.local {
				db = f.store.DB()
			}
			if _, err := db.ExecContext(t.Context(), tc.statement); err != nil {
				t.Fatal(err)
			}
			before := eventFrames(t, f.store, f.session.ID, 1, 5)
			options := HTTPBodyPruneOptions{
				Apply: true, LockBudget: DefaultJournalCompactionOptions().LockBudget,
				BeforeBatch: func(context.Context, int64) error { return nil },
			}
			_, err := f.store.PruneLegacyWriterHTTPBodies(t.Context(), f.historyDB, f.session.ID, writer, options)
			if err == nil || !strings.Contains(err.Error(), tc.blocker) {
				t.Fatalf("want %s, got %v", tc.blocker, err)
			}
			assertFramesEqual(t, eventFrames(t, f.store, f.session.ID, 1, 5), before)
		})
	}
}

func TestPruneLegacyWriterRejectsChangedTail(t *testing.T) {
	for _, side := range []string{"history", "sampler"} {
		t.Run(side, func(t *testing.T) {
			f, writer := legacyWriterFixture(t)
			id := f.session.ID
			before := eventFrames(t, f.store, id, 1, 4)
			changed := proto.CloneOf(f.entries[4])
			changed.Origin.Sequence++
			wire := marshalAuditEntry(t, changed)
			options := HTTPBodyPruneOptions{
				Apply: true, LockBudget: DefaultJournalCompactionOptions().LockBudget,
				BeforeBatch: func(ctx context.Context, bytes int64) error {
					if side == "sampler" && bytes > 0 {
						_, err := f.store.DB().ExecContext(ctx, "UPDATE sampler_event SET entry=$2 WHERE session_id=$1 AND sequence=5", id, wire)
						return err
					}
					return nil
				},
			}
			if side == "history" {
				if _, err := f.historyDB.ExecContext(t.Context(), "UPDATE session_event SET payload=$2 WHERE session_id=$1 AND cursor=5", id, wire); err != nil {
					t.Fatal(err)
				}
			}
			_, err := f.store.PruneLegacyWriterHTTPBodies(t.Context(), f.historyDB, id, writer, options)
			if side == "history" && (err == nil || !strings.Contains(err.Error(), "history_entry_mismatch")) ||
				side == "sampler" && !errors.Is(err, ErrJournalBatchChanged) {
				t.Fatalf("changed tail: %v", err)
			}
			assertFramesEqual(t, eventFrames(t, f.store, id, 1, 4), before)
		})
	}
}

func TestPruneLegacyWriterRequiresHistoryPayloadForLocalBody(t *testing.T) {
	f, writer := legacyWriterFixture(t)
	id := f.session.ID
	released := proto.CloneOf(f.entries[2])
	record := released.GetEvent().GetBoundaryRecord()
	digest := sha256.Sum256(record.GetPayload())
	record.Payload, record.HttpBodySha256 = nil, digest[:]
	if _, err := f.historyDB.ExecContext(t.Context(), "DELETE FROM session_event_block WHERE session_id=$1 AND first_cursor=1", id); err != nil {
		t.Fatal(err)
	}
	insertAuditHistoryBlock(t, f.historyDB, id, f.entries[0], released)
	before := eventFrames(t, f.store, id, 1, 5)
	options := HTTPBodyPruneOptions{
		Apply: true, LockBudget: DefaultJournalCompactionOptions().LockBudget,
		BeforeBatch: func(context.Context, int64) error { return nil },
	}
	_, err := f.store.PruneLegacyWriterHTTPBodies(t.Context(), f.historyDB, id, writer, options)
	if err == nil || !strings.Contains(err.Error(), "history_entry_mismatch") {
		t.Fatalf("History held only the digest: %v", err)
	}
	assertFramesEqual(t, eventFrames(t, f.store, id, 1, 5), before)
}
