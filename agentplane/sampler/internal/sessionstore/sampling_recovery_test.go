package sessionstore

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/protobuf/proto"
)

func beginRecoverySampling(t *testing.T, store *Store, sessionID string, owner Owner, commandID string) string {
	t.Helper()
	admitInput(t, store, sessionID, commandID, "Start")
	if _, err := store.NextCommand(t.Context(), owner, sessionID); err != nil {
		t.Fatal(err)
	}
	request, prepare := providerAttemptTestPreparation(PendingIntentSampling)
	intentID, _, err := store.Begin(t.Context(), owner, request, prepare, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	return intentID
}

func requireSamplingProjectionCleared(t *testing.T, store *Store, intentID string) {
	t.Helper()
	for _, table := range []string{"sampler_intent_source", "sampler_intent_started_item"} {
		if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM `+table+` WHERE intent_id=$1`, intentID); got != 0 {
			t.Fatalf("settled attempt retained %s projection rows: %d", table, got)
		}
	}
	var projectionCleared bool
	if err := store.DB().QueryRowContext(t.Context(), `SELECT dispatch_turn_id IS NULL AND dispatch_sequence IS NULL FROM sampler_intent WHERE id=$1`, intentID).
		Scan(&projectionCleared); err != nil {
		t.Fatal(err)
	}
	if !projectionCleared {
		t.Fatal("settled attempt retained its dispatch projection")
	}
}

func TestSamplingRecoveryWithoutJournalAcrossOwnerChange(t *testing.T) {
	store, dsn := newTestStoreWithDSN(t)
	session := openSessionForStore(t, store, "")
	owner := claim(t, store, session)
	const commandID = "indexed-sampling-command"
	intentID := beginRecoverySampling(t, store, session.ID, owner, commandID)
	partialID := "indexed-partial-item"
	beforeLarge, err := store.CurrentCursor(t.Context(), session.ID)
	if err != nil {
		t.Fatal(err)
	}
	largeFrame := bytes.Repeat([]byte("x"), BoundaryBytes+1)
	if err := (&ResponseEvidence{Store: store, Owner: owner, IntentID: intentID, ProgressLease: time.Minute}).Record(t.Context(),
		providerTestFrame{Delta: string(largeFrame)}, true,
		&eventpb.Event{Observation: &eventpb.Event_ItemStarted{ItemStarted: &eventpb.ItemStarted{ItemId: partialID}}}); err != nil {
		t.Fatal(err)
	}

	// An unrelated boundary and a linked ItemStarted between this attempt's evidence
	// must not enter the attempt-keyed projection or the recovery report.
	if err := appendUnrelatedSamplingStartedItem(t, store, session.ID); err != nil {
		t.Fatal(err)
	}
	if err := (&ResponseEvidence{Store: store, Owner: owner, IntentID: intentID}).Record(t.Context(),
		providerTestFrame{Delta: "unstarted provider frame"}, false); err != nil {
		t.Fatal(err)
	}
	beforeDuplicate, err := store.CurrentCursor(t.Context(), session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := (&ResponseEvidence{Store: store, Owner: owner, IntentID: intentID}).Record(t.Context(),
		providerTestFrame{Delta: "duplicate item observation"}, false,
		&eventpb.Event{Observation: &eventpb.Event_ItemStarted{ItemStarted: &eventpb.ItemStarted{ItemId: partialID}}}); err != nil {
		t.Fatal(err)
	}

	var turnID sql.NullString
	var dispatchSequence sql.NullInt64
	if err := store.DB().QueryRowContext(t.Context(), `SELECT dispatch_turn_id,dispatch_sequence FROM sampler_intent WHERE id=$1`, intentID).
		Scan(&turnID, &dispatchSequence); err != nil {
		t.Fatal(err)
	}
	if !turnID.Valid || turnID.String != commandID || !dispatchSequence.Valid {
		t.Fatalf("dispatch projection turn=%v sequence=%v", turnID, dispatchSequence)
	}
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_intent_source WHERE intent_id=$1`, intentID); got != 3 {
		t.Fatalf("source-linked boundary fragments=%d, want the two fragmented and one duplicate-item evidence sources", got)
	}
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_intent_started_item WHERE intent_id=$1`, intentID); got != 1 {
		t.Fatalf("deduplicated started items=%d, want 1", got)
	}

	expireLease(t, store, session)
	newOwner := claim(t, store, session)
	if newOwner.Generation <= owner.Generation {
		t.Fatalf("ownership generation did not advance: old=%d new=%d", owner.Generation, newOwner.Generation)
	}
	store = reopenProviderAttemptStore(t, store, dsn)
	indexed := readSamplingReconciliation(t, store, session.ID, intentID)
	if got := indexed.GetConversationReconciled(); got == nil || got.GetTurnId() != commandID || len(got.GetItems()) != 1 ||
		got.GetItems()[0].GetItemId() != partialID || got.GetItems()[0].GetDisposition() != eventpb.RecoveryDisposition_RECOVERY_DISPOSITION_ABSENT {
		t.Fatalf("indexed recovery report=%+v", got)
	}
	wantSources := []uint64{uint64(dispatchSequence.Int64), beforeLarge + 1, beforeLarge + 2, beforeDuplicate + 1}
	if !slices.Equal(indexed.GetSourceSequences(), wantSources) {
		t.Fatalf("recovery sources=%v, want %v", indexed.GetSourceSequences(), wantSources)
	}

	// Removing both physical journal tables inside this transaction proves the complete
	// projection answers without reading or decoding an event block.
	var noJournalRead *eventpb.Event
	if err := store.transaction(t.Context(), "test.sampling_recovery_without_journal", func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE sampler_event RENAME TO sampler_event_sampling_recovery_scan_disabled`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `ALTER TABLE sampler_event_block RENAME TO sampler_event_block_sampling_recovery_scan_disabled`); err != nil {
			return err
		}
		_, lockedSession, err := lockSessionHeader(ctx, tx, session.ID)
		if err != nil {
			return err
		}
		noJournalRead, err = samplingReconciliation(ctx, tx, lockedSession, intentID)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `ALTER TABLE sampler_event_block_sampling_recovery_scan_disabled RENAME TO sampler_event_block`); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `ALTER TABLE sampler_event_sampling_recovery_scan_disabled RENAME TO sampler_event`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(indexed, noJournalRead) {
		t.Fatalf("report changed when journal tables were unavailable:\nindexed=%v\nno-journal=%v", indexed, noJournalRead)
	}
}

func TestSamplingRecoveryOutsideTurnRequiresDispatch(t *testing.T) {
	store, session, owner := claimedSession(t)
	request, prepare := providerAttemptTestPreparation(PendingIntentSampling)
	intentID, _, err := store.Begin(t.Context(), owner, request, prepare, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	report := readSamplingReconciliation(t, store, session.ID, intentID)
	if report.GetConversationReconciled().GetTurnId() != "" || len(report.GetSourceSequences()) != 1 {
		t.Fatalf("unexpected dispatch outside turn: %v", report)
	}

	// Even with an intact journal, missing dispatch metadata must roll back settlement.
	postgres.Exec(t, store.DB(), `UPDATE sampler_intent SET dispatch_turn_id=NULL,dispatch_sequence=NULL WHERE id=$1`, intentID)
	err = store.AbandonProviderAttempt(t.Context(), owner, intentID, ProviderAttemptFailure{
		Class: ProviderAttemptPermanent, Reason: "interrupted sampling attempt",
	})
	if !errors.Is(err, protocol.ErrPrecondition) {
		t.Fatalf("abandonment without dispatch: %v", err)
	}
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_intent WHERE id=$1 AND result_proto IS NULL`, intentID); got != 1 {
		t.Fatal("missing dispatch evidence settled the attempt")
	}
}

func TestAbandonmentCleansSamplingRecoveryProjection(t *testing.T) {
	store, session, owner := claimedSession(t)
	const commandID = "abandon-sampling-command"
	intentID := beginRecoverySampling(t, store, session.ID, owner, commandID)
	if err := (&ResponseEvidence{Store: store, Owner: owner, IntentID: intentID, ProgressLease: time.Minute}).Record(t.Context(),
		providerTestFrame{Delta: "partial provider frame"}, true,
		&eventpb.Event{Observation: &eventpb.Event_ItemStarted{ItemStarted: &eventpb.ItemStarted{ItemId: "legacy-partial-item"}}}); err != nil {
		t.Fatal(err)
	}
	if err := store.AbandonProviderAttempt(t.Context(), owner, intentID, ProviderAttemptFailure{
		Class: ProviderAttemptPermanent, Reason: "interrupted sampling attempt",
	}); err != nil {
		t.Fatal(err)
	}
	requireSamplingProjectionCleared(t, store, intentID)
}

func TestInterruptSettlementCleansSamplingRecoveryProjection(t *testing.T) {
	store, session, owner := claimedSession(t)
	const commandID = "interrupted-sampling-command"
	admitInput(t, store, session.ID, commandID, "Start")
	if _, err := store.NextCommand(t.Context(), owner, session.ID); err != nil {
		t.Fatal(err)
	}
	intentID, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	if err := (&ResponseEvidence{Store: store, Owner: owner, IntentID: intentID}).Record(t.Context(),
		providerTestFrame{Delta: "partial provider response"}, false,
		&eventpb.Event{Observation: &eventpb.Event_ItemStarted{ItemStarted: &eventpb.ItemStarted{ItemId: "interrupted-item"}}}); err != nil {
		t.Fatal(err)
	}
	requestID, err := store.RequestInterrupt(t.Context(), owner.ConversationID, owner.Generation)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AcknowledgeInterrupt(t.Context(), owner, []string{requestID}, &intentrecord.InterruptResult{CleanupComplete: true}); err != nil {
		t.Fatal(err)
	}
	requireSamplingProjectionCleared(t, store, intentID)
}

func appendUnrelatedSamplingStartedItem(t *testing.T, store *Store, sessionID string) error {
	t.Helper()
	return store.transaction(t.Context(), "test.append_unrelated_sampling_item", func(ctx context.Context, tx *sql.Tx) error {
		_, session, err := lockSessionHeader(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		boundary, err := store.appendEvent(ctx, tx, session, &eventpb.Event{Observation: &eventpb.Event_BoundaryRecord{
			BoundaryRecord: &eventpb.BoundaryRecord{
				Boundary: "sampling", Direction: "received", CorrelationId: "unrelated-operation",
				Payload: []byte(`{"unrelated":true}`), MediaType: "application/json",
			},
		}})
		if err != nil {
			return err
		}
		_, err = store.appendEvent(ctx, tx, session, &eventpb.Event{
			SourceSequences: []uint64{boundary.GetOrigin().GetSequence()},
			Observation:     &eventpb.Event_ItemStarted{ItemStarted: &eventpb.ItemStarted{ItemId: "unrelated-started-item"}},
		})
		return err
	})
}

func readSamplingReconciliation(t *testing.T, store *Store, sessionID, intentID string) *eventpb.Event {
	t.Helper()
	var report *eventpb.Event
	if err := store.transaction(t.Context(), "test.read_sampling_reconciliation", func(ctx context.Context, tx *sql.Tx) error {
		_, session, err := lockSessionHeader(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		report, err = samplingReconciliation(ctx, tx, session, intentID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return report
}

func TestRecoveryRequiresExplicitEvidenceForUndispatchedCell(t *testing.T) {
	rejectedCell := func(failure *intentrecord.Failure) proto.Message {
		return &intentrecord.CellResult{Outcome: &intentrecord.CellResult_Rejected{Rejected: &intentrecord.Rejection{Failure: failure}}}
	}
	interruptedCell := func(cleanupComplete bool) proto.Message {
		return &intentrecord.CellResult{Outcome: &intentrecord.CellResult_Interrupted{
			Interrupted: &intentrecord.Interrupted{Turn: &intentrecord.InterruptResult{CleanupComplete: cleanupComplete}},
		}}
	}
	for _, tc := range []struct {
		name string
		kind IntentKind
		// result is the stored result: a message, a JSON result written before results were protos, or nil.
		result any
		want   recoveryDecision
	}{
		{"lost reply", IntentCell, nil, recoveryDecision{eligible: true}},
		{"partial reply", IntentCell, `{"status":`, recoveryDecision{}},
		{"unknown dispatch", IntentCell, `{"status":"rejected"}`, recoveryDecision{}},
		{"already dispatched", IntentCell, `{"status":"rejected","dispatched":true}`, recoveryDecision{}},
		{
			"rejected locally", IntentCell, `{"status":"rejected","dispatched":false,"reason":"invalid"}`,
			recoveryDecision{eligible: true, rejectedCall: "cell", rejectionReason: "invalid"},
		},
		{"provider rejection", IntentSampling, `{"status":"rejected"}`, recoveryDecision{eligible: true}},
		{"interrupt pending", IntentInterrupt, `{"cleanup_complete":false}`, recoveryDecision{eligible: true, interrupted: true}},
		{"interrupt finished", IntentInterrupt, `{"cleanup_complete":true}`, recoveryDecision{}},
		{"unknown dispatch proto", IntentCell, rejectedCell(&intentrecord.Failure{Reason: "invalid"}), recoveryDecision{}},
		{"already dispatched proto", IntentCell, rejectedCell(&intentrecord.Failure{Reason: "invalid", Dispatched: new(true)}), recoveryDecision{}},
		{
			"rejected locally proto", IntentCell, rejectedCell(&intentrecord.Failure{Reason: "invalid", Dispatched: new(false)}),
			recoveryDecision{eligible: true, rejectedCall: "cell", rejectionReason: "invalid"},
		},
		{
			"cell output", IntentCell,
			&intentrecord.CellResult{Outcome: &intentrecord.CellResult_Output{Output: &intentrecord.CellOutput{Output: []byte(`[]`)}}},
			recoveryDecision{},
		},
		{
			"provider rejection proto", IntentSampling,
			&intentrecord.ProviderResult{Outcome: &intentrecord.ProviderResult_Rejected{Rejected: &intentrecord.Rejection{}}},
			recoveryDecision{eligible: true},
		},
		{"interrupted cell pending", IntentCell, interruptedCell(false), recoveryDecision{eligible: true, interrupted: true}},
		{"interrupted cell finished", IntentCell, interruptedCell(true), recoveryDecision{}},
		{"interrupt pending proto", IntentInterrupt, &intentrecord.InterruptResult{}, recoveryDecision{eligible: true, interrupted: true}},
		{"interrupt finished proto", IntentInterrupt, &intentrecord.InterruptResult{CleanupComplete: true}, recoveryDecision{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			intent := &Intent{Kind: tc.kind, CallID: "cell"}
			switch result := tc.result.(type) {
			case string:
				intent.resultJSON = []byte(result)
			case proto.Message:
				wire, err := proto.Marshal(result)
				if err != nil {
					t.Fatal(err)
				}
				intent.resultProto = wire
			}
			if got := classifyPendingResult(intent); got != tc.want {
				t.Fatalf("decision = %+v, want %+v", got, tc.want)
			}
		})
	}
}
