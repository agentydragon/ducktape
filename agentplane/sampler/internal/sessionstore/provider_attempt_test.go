package sessionstore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	backoffpb "github.com/agentydragon/ducktape/agentplane/proto/backoff"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/protosettings/backoff"
	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executionstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerrequest"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

func TestRenderCommittedProviderRequestDuringConversationLock(t *testing.T) {
	store := newTestStore(t)
	session, err := openStoreSession(t, store, &sessionconfig.Configuration{
		SessionId: "91000000-0000-4000-8000-000000000001",
		Spec:      &sessionpb.SessionSpec{Cwd: "/fixture", Model: "fixture-model"},
	}, peertls.SessionsURI, protocol.APIStyleResponses)
	if err != nil {
		t.Fatal(err)
	}
	owner := claim(t, store, session)
	request, preparation := providerAttemptTestPreparation(PendingIntentSampling)
	id, wire, err := store.Begin(t.Context(), owner, request, preparation, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	recipe := storedProviderRequest(t, store, PendingIntentSampling, id).ProviderRequest

	// The render fence must keep working after the legacy column is gone.
	postgres.Exec(t, store.DB(), `DROP TRIGGER IF EXISTS sampler_mirror_pending_from_legacy ON sampler_conversation;
		DROP TRIGGER IF EXISTS sampler_mirror_pending_to_legacy ON sampler_conversation;
		ALTER TABLE sampler_conversation DROP COLUMN IF EXISTS pending`)

	tx, err := store.DB().BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := lockOwnerHeader(t.Context(), tx, owner); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	_, rendered, err := store.renderStartedProviderRequest(ctx, owner, id, recipe)
	if err != nil || len(rendered) == 0 || !bytes.Equal(rendered, wire) {
		t.Fatalf("render under concurrent conversation lock: %d bytes, %v", len(rendered), err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}

	if _, err := store.RequestInterrupt(t.Context(), owner.ConversationID, owner.Generation); err != nil {
		t.Fatal(err)
	}
	_, rendered, err = store.renderStartedProviderRequest(t.Context(), owner, id, recipe)
	var pending InterruptPendingError
	if !errors.As(err, &pending) || len(rendered) != 0 {
		t.Fatalf("render after interrupt: %d bytes, %v", len(rendered), err)
	}
}

func providerAttemptTestPolicy() ProviderAttemptPolicy {
	return ProviderAttemptPolicy{Budget: 3, Lease: time.Minute}
}

func providerAttemptTestPolicyPointer() *ProviderAttemptPolicy {
	policy := providerAttemptTestPolicy()
	return &policy
}

func providerAttemptTestPreparation(kind PendingIntentKind) (IntentPayload, *providerrequest.Preparation) {
	connection := &samplerconfig.Connection{BaseUrl: proto.String("https://provider.example.test")}
	model := &samplerconfig.Model{
		Connection: proto.String("fixture-connection"), ProviderModel: proto.String("fixture-provider-model"), Api: proto.String("responses"),
		ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_FREEFORM.Enum(), Responses: &samplerconfig.Responses{ApiDialect: samplerconfig.ResponsesDialect_RESPONSES_DIALECT_LITE.Enum()},
	}
	return ProviderRequestIntent(kind, connection, model), &providerrequest.Preparation{Model: model, Compaction: kind == PendingIntentCompaction}
}

func admitProviderCommand(t *testing.T, store *Store, owner Owner, sessionID, commandID string, compact bool) {
	t.Helper()
	if compact {
		if _, err := store.Admit(t.Context(), sessionID, &commandpb.Command{
			CommandId: commandID,
			Operation: &commandpb.Command_Compact{Compact: &commandpb.Compact{}},
		}, peertls.SessionsURI, nil); err != nil {
			t.Fatal(err)
		}
	} else {
		admitInput(t, store, sessionID, commandID, "provider retry fixture")
	}
	command, err := store.NextCommand(t.Context(), owner, sessionID)
	if err != nil || command == nil || command.ID != commandID {
		t.Fatalf("next provider command=%v err=%v", command, err)
	}
	if _, err := store.PrepareSamplingContext(t.Context(), owner); err != nil {
		t.Fatal(err)
	}
}

// storedProviderRequest reads intentID's request as the store does.
func storedProviderRequest(t *testing.T, store *Store, kind PendingIntentKind, intentID string) IntentPayload {
	t.Helper()
	var stepID, recipeID string
	var intentJSON []byte
	if err := store.DB().QueryRowContext(t.Context(), `SELECT a.step_id, a.recipe_id, i.request_json FROM sampler_provider_attempt a
		JOIN sampler_intent i ON i.id = a.intent_id WHERE a.intent_id = $1`, intentID).Scan(&stepID, &recipeID, &intentJSON); err != nil {
		t.Fatal(err)
	}
	request, err := loadProviderIntentRequest(t.Context(), sqlcdb.New(store.DB()), kind, intentJSON, stepID, &recipeID)
	if err != nil || request.ProviderRequest == nil {
		t.Fatalf("stored request=%+v err=%v", request, err)
	}
	return request
}

func setProviderRetryDueNow(t *testing.T, store *Store, intentID string) {
	t.Helper()
	if _, err := store.DB().ExecContext(t.Context(), `UPDATE sampler_provider_attempt SET retry_not_before=clock_timestamp()-interval '1 millisecond' WHERE intent_id=$1`, intentID); err != nil {
		t.Fatal(err)
	}
}

func reopenProviderAttemptStore(t *testing.T, store *Store, dsn string) *Store {
	t.Helper()
	if err := store.DB().Close(); err != nil {
		t.Fatal(err)
	}
	db := postgres.Open(t, dsn)
	return New(db, 30*time.Second, testSettings())
}

func TestProviderAttemptLeaseAndOwnerFences(t *testing.T) {
	store, session, owner := claimedSession(t)
	policy := ProviderAttemptPolicy{Budget: 2, Lease: time.Minute}
	intentID, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, &policy)
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := store.CurrentProviderAttempt(t.Context(), owner, session.ID)
	if err != nil || attempt == nil || attempt.IntentID != intentID || attempt.Generation != owner.Generation || attempt.Expired {
		t.Fatalf("current attempt=%+v err=%v", attempt, err)
	}
	if _, err := store.DB().ExecContext(t.Context(), `UPDATE sampler_provider_attempt SET lease_until=clock_timestamp()-interval '1 second' WHERE intent_id=$1`, intentID); err != nil {
		t.Fatal(err)
	}
	attempt, err = store.CurrentProviderAttempt(t.Context(), owner, session.ID)
	if err != nil || attempt == nil || !attempt.Expired {
		t.Fatalf("expired attempt=%+v err=%v", attempt, err)
	}
	expiredLease, _ := readProviderAttemptLease(t, store, intentID)
	evidence := ResponseEvidence{Store: store, Owner: owner, IntentID: intentID, ProgressLease: time.Minute}
	frame := providerTestFrame{Delta: "late frame"}
	for _, progress := range []bool{false, true} {
		if err := evidence.Record(t.Context(), frame, progress); !errors.Is(err, protocol.ErrPrecondition) {
			t.Fatalf("expired attempt accepted evidence with progress=%t: %v", progress, err)
		}
	}
	if got, _ := readProviderAttemptLease(t, store, intentID); !got.Equal(expiredLease) {
		t.Fatalf("expired lease changed from %s to %s", expiredLease, got)
	}
	expireLease(t, store, session)
	if err := evidence.Record(t.Context(), frame, true); !errors.As(err, new(*LostOwnershipError)) {
		t.Fatalf("expired owner recorded provider progress: %v", err)
	}
	newOwner := claim(t, store, session)
	if newOwner.Generation != owner.Generation+1 {
		t.Fatalf("new generation=%d, old=%d", newOwner.Generation, owner.Generation)
	}
	if err := store.AbandonProviderAttempt(t.Context(), newOwner, intentID, ProviderAttemptFailure{
		Class: ProviderAttemptPermanent, Reason: "recovered after owner expiry",
	}); err != nil {
		t.Fatalf("current owner could not abandon unresolved old-generation provider attempt: %v", err)
	}
}

func TestReadAdvanceInterruptFencesDispatch(t *testing.T) {
	store, session, owner := claimedSession(t)
	admitProviderCommand(t, store, owner, session.ID, "advance-interrupt", false)
	step, err := store.ReadAdvance(t.Context(), owner, session.ID, true)
	if err != nil || len(step.Interrupts) != 0 || step.Conversation == nil || step.Conversation.Transcript.RecordCount() == 0 {
		t.Fatalf("ordinary advance step=%+v err=%v", step, err)
	}

	// An interrupt that commits after the snapshot still fences dispatch.
	id, err := store.RequestInterrupt(t.Context(), owner.ConversationID, owner.Generation)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if !errors.As(err, new(InterruptPendingError)) {
		t.Fatalf("dispatch after interrupt: %v", err)
	}
	step, err = store.ReadAdvance(t.Context(), owner, session.ID, true)
	if err != nil || len(step.Interrupts) != 1 || step.Interrupts[0] != id || step.Conversation != nil {
		t.Fatalf("interrupted advance step=%+v err=%v", step, err)
	}
}

func TestReadAdvanceDefersContextDuringRecovery(t *testing.T) {
	store, session, owner := claimedSession(t)
	admitProviderCommand(t, store, owner, session.ID, "advance-recovery", false)
	id, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	step, err := store.ReadAdvance(t.Context(), owner, session.ID, true)
	if err != nil || step.Current == nil || step.Current.IntentID != id || step.Conversation != nil {
		t.Fatalf("unresolved provider advance step=%+v err=%v", step, err)
	}
	interrupt, err := store.RequestInterrupt(t.Context(), owner.ConversationID, owner.Generation)
	if err != nil {
		t.Fatal(err)
	}
	step, err = store.ReadAdvance(t.Context(), owner, session.ID, true)
	if err != nil || len(step.Interrupts) != 1 || step.Interrupts[0] != interrupt || step.Pending == nil || step.Pending.ID != id || step.Current != nil || step.Conversation != nil {
		t.Fatalf("interrupt must precede provider recovery with the pending intent: step=%+v err=%v", step, err)
	}
}

func TestProviderAdvanceStateCombinesAttemptFrontierAndLiveCellChecks(t *testing.T) {
	store, session, owner := claimedSession(t)
	state, err := store.ProviderAdvanceState(t.Context(), owner, session.ID)
	if err != nil || state.API != protocol.APIStyleResponses || state.Stopped || state.Pending != nil ||
		state.Current != nil || state.Frontier != nil || state.LiveCellsPresent || state.LiveCellGenerationMismatch {
		t.Fatalf("empty advance state=%+v err=%v", state, err)
	}

	if err := store.CellResult(t.Context(), owner, "advance-live-cell", executionstate.CellLive); err != nil {
		t.Fatal(err)
	}
	state, err = store.ProviderAdvanceState(t.Context(), owner, session.ID)
	if err != nil || !state.LiveCellsPresent || state.CheckLiveCells(false) == nil {
		t.Fatalf("unavailable live cell state=%+v err=%v", state, err)
	}
	if err := state.CheckLiveCells(true); err != nil {
		t.Fatalf("available same-generation cell state=%+v err=%v", state, err)
	}
	if _, err := store.DB().ExecContext(t.Context(), `UPDATE sampler_cell SET generation=$3 WHERE id=$1 AND conversation_id=$2`,
		"advance-live-cell", owner.ConversationID, owner.Generation+1); err != nil {
		t.Fatal(err)
	}
	state, err = store.ProviderAdvanceState(t.Context(), owner, session.ID)
	if err != nil || !state.LiveCellsPresent || !state.LiveCellGenerationMismatch || state.CheckLiveCells(true) == nil {
		t.Fatalf("old-generation live cell state=%+v err=%v", state, err)
	}
	if _, err := store.DB().ExecContext(t.Context(), `DELETE FROM sampler_cell WHERE id=$1 AND conversation_id=$2`, "advance-live-cell", owner.ConversationID); err != nil {
		t.Fatal(err)
	}

	admitProviderCommand(t, store, owner, session.ID, "advance-provider-attempt", false)
	request, prepare := providerAttemptTestPreparation(PendingIntentSampling)
	intentID, _, err := store.Begin(t.Context(), owner, request, prepare, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	state, err = store.ProviderAdvanceState(t.Context(), owner, session.ID)
	if err != nil || state.Pending == nil || state.Pending.ID != intentID || state.Current == nil ||
		state.Current.IntentID != intentID || state.Frontier != nil {
		t.Fatalf("current provider attempt state=%+v err=%v", state, err)
	}
	if err := store.AbandonProviderAttempt(t.Context(), owner, intentID, ProviderAttemptFailure{
		Class: ProviderAttemptTransient, Reason: "fixture retry frontier",
	}); err != nil {
		t.Fatal(err)
	}
	state, err = store.ProviderAdvanceState(t.Context(), owner, session.ID)
	if err != nil || state.Pending != nil || state.Current != nil || state.Frontier == nil ||
		state.Frontier.IntentID != intentID || !state.Frontier.Retryable || state.Frontier.Ready {
		t.Fatalf("provider recovery frontier state=%+v err=%v", state, err)
	}
	setProviderRetryDueNow(t, store, intentID)
	state, err = store.ProviderAdvanceState(t.Context(), owner, session.ID)
	if err != nil || state.Frontier == nil || !state.Frontier.Ready {
		t.Fatalf("ready provider recovery frontier state=%+v err=%v", state, err)
	}
}

func TestProviderAdvanceStateFencesStaleOwner(t *testing.T) {
	store, session, owner := claimedSession(t)
	otherSession := openSessionForStore(t, store, "")
	if _, err := store.ProviderAdvanceState(t.Context(), owner, otherSession.ID); !errors.Is(err, protocol.ErrPrecondition) {
		t.Fatalf("foreign Session advance state error=%v, want precondition", err)
	}
	expireLease(t, store, session)
	claim(t, store, session)
	_, err := store.ProviderAdvanceState(t.Context(), owner, session.ID)
	if !errors.As(err, new(*LostOwnershipError)) {
		t.Fatalf("stale owner advance state error=%v, want lost ownership", err)
	}
}

func readProviderAttemptLease(t *testing.T, store *Store, intentID string) (deadline, now time.Time) {
	t.Helper()
	if err := store.DB().QueryRowContext(t.Context(), `SELECT a.lease_until,clock_timestamp()
		FROM sampler_provider_attempt a WHERE a.intent_id=$1`, intentID).Scan(&deadline, &now); err != nil {
		t.Fatal(err)
	}
	return deadline, now
}

type providerTestFrame struct {
	Delta string `json:"delta"`
}

func (providerTestFrame) Kind() eventpb.ExecutionProgress_Kind {
	return eventpb.ExecutionProgress_KIND_PROVIDER
}

func (e *ResponseEvidence) Record(ctx context.Context, payload protocol.ProviderEvidence, semanticProgress bool, observations ...*eventpb.Event) error {
	return e.RecordBatch(ctx, []protocol.EvidenceRecord{{Payload: payload, SemanticProgress: semanticProgress, Observations: observations}})
}

func TestResponseEvidenceRenewsLeaseOnlyOnSemanticProgress(t *testing.T) {
	store, session, owner := claimedSession(t)
	intentID, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	// Put the first renewal in the middle of a 30s bucket so a second progress
	// event can exercise the same deadline without sleeping or racing its boundary.
	_, now := readProviderAttemptLease(t, store, intentID)
	wantDeadline := now.Truncate(30 * time.Second).Add(2 * time.Minute)
	progressLease := wantDeadline.Add(-15 * time.Second).Sub(now)
	evidence := ResponseEvidence{Store: store, Owner: owner, IntentID: intentID, ProgressLease: progressLease}
	frame := providerTestFrame{Delta: "response bytes"}
	before, err := store.GetSession(t.Context(), session.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	initialLease, _ := readProviderAttemptLease(t, store, intentID)
	if err := evidence.Record(t.Context(), frame, false); err != nil {
		t.Fatal(err)
	}
	unchanged, _ := readProviderAttemptLease(t, store, intentID)
	if !unchanged.Equal(initialLease) {
		t.Fatalf("non-semantic evidence changed lease from %s to %s", initialLease, unchanged)
	}
	if err := evidence.Record(t.Context(), frame, true); err != nil {
		t.Fatal(err)
	}
	renewed, _ := readProviderAttemptLease(t, store, intentID)
	if !renewed.Equal(wantDeadline) {
		t.Fatalf("renewed lease=%s, want rounded DB deadline %s", renewed, wantDeadline)
	}
	rowVersion := func() string {
		t.Helper()
		var xmin string
		if err := store.DB().QueryRowContext(t.Context(), `SELECT xmin::text FROM sampler_provider_attempt WHERE intent_id=$1`, intentID).Scan(&xmin); err != nil {
			t.Fatal(err)
		}
		return xmin
	}
	version := rowVersion()
	if err := evidence.Record(t.Context(), frame, true); err != nil {
		t.Fatal(err)
	}
	if rowVersion() != version {
		t.Fatal("another chunk with the same deadline rewrote the attempt row")
	}
	// Shift the requested expiry by one bucket to exercise a subsequent renewal.
	evidence.ProgressLease += 30 * time.Second
	if err := evidence.Record(t.Context(), frame, true); err != nil {
		t.Fatal(err)
	}
	next, _ := readProviderAttemptLease(t, store, intentID)
	if !next.Equal(wantDeadline.Add(30*time.Second)) || rowVersion() == version {
		t.Fatalf("next renewal deadline=%s, want next bucket after %s and a new row version", next, wantDeadline)
	}
	// Silence after that last semantic event (including a non-semantic event)
	// leaves its full remaining idle and operation budgets on the durable attempt.
	version = rowVersion()
	if err := evidence.Record(t.Context(), frame, false); err != nil {
		t.Fatal(err)
	}
	if rowVersion() != version {
		t.Fatal("non-semantic activity after the last progress event rewrote the attempt")
	}
	current, err := store.GetSession(t.Context(), session.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if current.Cursor != before.Cursor+10 {
		t.Fatalf("want two events for each evidence record, cursor before=%d after=%d", before.Cursor, current.Cursor)
	}
	expireLease(t, store, session)
	_ = claim(t, store, session)
	if err := evidence.Record(t.Context(), frame, true); !errors.As(err, new(*LostOwnershipError)) {
		t.Fatalf("previous owner appended progress after handoff: %v", err)
	}
	if rowVersion() != version {
		t.Fatal("previous owner rewrote the attempt after handoff")
	}
}

func TestResponseEvidenceRollsBackLeaseWhenObservationAppendFails(t *testing.T) {
	store, session, owner := claimedSession(t)
	intentID, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	before, err := store.GetSession(t.Context(), session.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	initialLease, _ := readProviderAttemptLease(t, store, intentID)
	evidence := ResponseEvidence{Store: store, Owner: owner, IntentID: intentID, ProgressLease: 2 * time.Minute}
	// The invalid UTF-8 fails protobuf encoding after the raw record has been appended.
	observation := &eventpb.Event{Observation: &eventpb.Event_TextDelta{TextDelta: &eventpb.TextDelta{
		ItemId: "provider-item", Text: "\xff",
	}}}
	if err := evidence.RecordBatch(t.Context(), []protocol.EvidenceRecord{
		{Payload: providerTestFrame{Delta: "first"}, SemanticProgress: true},
		{Payload: providerTestFrame{Delta: "response bytes"}, Observations: []*eventpb.Event{observation}},
	}); err == nil || len(observation.GetSourceSequences()) == 0 {
		t.Fatalf("want observation append failure after raw append, err=%v sources=%v", err, observation.GetSourceSequences())
	}
	if got, _ := readProviderAttemptLease(t, store, intentID); !got.Equal(initialLease) {
		t.Fatalf("failed evidence changed lease from %s to %s", initialLease, got)
	}
	after, err := store.GetSession(t.Context(), session.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	events, err := store.Events(t.Context(), session.ID, before.Cursor, 32)
	if err != nil {
		t.Fatal(err)
	}
	if after.Cursor != before.Cursor || len(events) != 0 {
		t.Fatalf("failed evidence committed events=%d, cursor before=%d after=%d", len(events), before.Cursor, after.Cursor)
	}
}

func TestResponseEvidenceBatchWritesStartedProjectionsOnce(t *testing.T) {
	store, _, owner := claimedSession(t)
	intentID, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, store.DB(), `
		CREATE TABLE sampler_test_projection_statements (table_name text PRIMARY KEY, statements integer NOT NULL);
		INSERT INTO sampler_test_projection_statements VALUES
			('sampler_intent_source', 0), ('sampler_intent_started_item', 0);
		CREATE FUNCTION sampler_test_count_projection_statement() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			UPDATE sampler_test_projection_statements
			SET statements=statements+1 WHERE table_name=TG_TABLE_NAME;
			RETURN NULL;
		END $$;
		CREATE TRIGGER sampler_test_source_projection_statement AFTER INSERT ON sampler_intent_source
			FOR EACH STATEMENT EXECUTE FUNCTION sampler_test_count_projection_statement();
		CREATE TRIGGER sampler_test_item_projection_statement AFTER INSERT ON sampler_intent_started_item
			FOR EACH STATEMENT EXECUTE FUNCTION sampler_test_count_projection_statement();
	`)

	const itemCount, recordCount = 4, 3
	records := make([]protocol.EvidenceRecord, recordCount)
	for i := range records {
		var observations []*eventpb.Event
		if i < recordCount-1 {
			observations = make([]*eventpb.Event, itemCount/2)
		}
		for j := range observations {
			observations[j] = &eventpb.Event{Observation: &eventpb.Event_ItemStarted{ItemStarted: &eventpb.ItemStarted{
				ItemId: fmt.Sprintf("item-%d-%d", i, j),
			}}}
		}
		records[i] = protocol.EvidenceRecord{Payload: providerTestFrame{Delta: fmt.Sprintf("frame-%d", i)}, Observations: observations}
	}
	if err := (&ResponseEvidence{Store: store, Owner: owner, IntentID: intentID}).RecordBatch(t.Context(), records); err != nil {
		t.Fatal(err)
	}
	for table, wantRows := range map[string]int{
		"sampler_intent_source":       recordCount - 1,
		"sampler_intent_started_item": itemCount,
	} {
		if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM `+table+` WHERE intent_id=$1`, intentID); got != wantRows {
			t.Errorf("%s rows=%d, want %d", table, got, wantRows)
		}
		var statements int
		if err := store.DB().QueryRowContext(t.Context(), `SELECT statements FROM sampler_test_projection_statements WHERE table_name=$1`, table).Scan(&statements); err != nil {
			t.Fatal(err)
		}
		if statements != 1 {
			t.Errorf("%s insert statements=%d, want one statement for the evidence batch", table, statements)
		}
	}
}

func TestProviderAttemptAppliesConfiguredCoalescingAndRetryCap(t *testing.T) {
	store, session, owner := claimedSession(t)
	const coalescingSeconds, retrySeconds = 61, 45
	store = New(store.DB(), 30*time.Second, &samplersettings.Settings{Settings: testsupport.WithRequiredLimits(&samplerconfig.Settings{
		ProviderProgressLeaseCoalescing: durationpb.New(time.Duration(coalescingSeconds) * time.Second),
		ProviderRetry: &backoffpb.ExponentialBackoff{
			Initial: durationpb.New(time.Second), Max: durationpb.New(time.Duration(retrySeconds) * time.Second),
		},
	})})
	admitProviderCommand(t, store, owner, session.ID, "configured-provider-timing", false)
	request, prepare := providerAttemptTestPreparation(PendingIntentSampling)
	intentID, _, err := store.Begin(t.Context(), owner, request, prepare, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	const progressLease = 2 * time.Minute
	evidence := ResponseEvidence{Store: store, Owner: owner, IntentID: intentID, ProgressLease: progressLease}
	_, before := readProviderAttemptLease(t, store, intentID)
	if err := evidence.Record(t.Context(), providerTestFrame{Delta: "semantic evidence"}, true); err != nil {
		t.Fatal(err)
	}
	deadline, after := readProviderAttemptLease(t, store, intentID)
	if deadline.Unix()%coalescingSeconds != 0 || deadline.Before(before.Add(progressLease)) ||
		!deadline.Before(after.Add(progressLease+coalescingSeconds*time.Second)) {
		t.Fatalf("deadline=%s, want a %ds epoch boundary covering the progress lease", deadline, coalescingSeconds)
	}
	failure := ProviderAttemptFailure{Class: ProviderAttemptTransient, Reason: "retry configured fixture", RetryHint: (retrySeconds + 1) * time.Second}
	if err := store.AbandonProviderAttempt(t.Context(), owner, intentID, failure); err != nil {
		t.Fatalf("retry hint above configured cap: %v", err)
	}
	frontier, err := store.ProviderRecoveryFrontier(t.Context(), owner, session.ID)
	if err != nil || frontier == nil || !frontier.Retryable || frontier.Ready || frontier.RetryIn <= 0 || frontier.RetryIn > retrySeconds*time.Second {
		t.Fatalf("configured retry frontier=%+v err=%v", frontier, err)
	}
}

func TestReadProviderFinishDistinguishesOpenAndCommittedIntent(t *testing.T) {
	store, session, owner := claimedSession(t)
	const commandID = "provider-finish-readback"
	admitProviderCommand(t, store, owner, session.ID, commandID, false)
	request, prepare := providerAttemptTestPreparation(PendingIntentSampling)
	intentID, _, err := store.Begin(t.Context(), owner, request, prepare, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	state, err := store.ReadProviderFinish(t.Context(), owner, intentID)
	if err != nil || !state.Open || state.Completed {
		t.Fatalf("open provider finish readback=%+v err=%v", state, err)
	}
	if err := store.Finish(t.Context(), owner, intentID, testsupport.ResponsesResult(), nil, nil); err != nil {
		t.Fatal(err)
	}
	state, err = store.ReadProviderFinish(t.Context(), owner, intentID)
	if err != nil || state.Open || !state.Completed {
		t.Fatalf("committed provider finish readback=%+v err=%v", state, err)
	}
	for _, status := range []string{"rejected", "failed", "abandoned"} {
		if _, err := store.DB().ExecContext(t.Context(), `UPDATE sampler_provider_attempt SET result_status=$2::text,has_result_status=TRUE
		WHERE intent_id=$1`, intentID, status); err != nil {
			t.Fatal(err)
		}
		state, err = store.ReadProviderFinish(t.Context(), owner, intentID)
		if err != nil || state.Completed || state.Open || state.ResultStatus != status {
			t.Fatalf("terminal provider result marker %q readback=%+v err=%v", status, state, err)
		}
	}
	expireLease(t, store, session)
	newOwner := claim(t, store, session)
	if _, err := store.ReadProviderFinish(t.Context(), newOwner, intentID); !errors.As(err, new(*LostOwnershipError)) {
		t.Fatalf("readback accepted a prior owner generation: %v", err)
	}
}

func TestProviderFinishDoesNotCommitAfterDurableInterrupt(t *testing.T) {
	for _, kind := range []PendingIntentKind{PendingIntentSampling, PendingIntentCompaction} {
		t.Run(string(kind), func(t *testing.T) {
			store, session, owner := claimedSession(t)
			commandID := "provider-interrupt-" + string(kind)
			admitProviderCommand(t, store, owner, session.ID, commandID, kind == PendingIntentCompaction)
			request, prepare := providerAttemptTestPreparation(kind)
			var intentID string
			var original protocol.Context
			var err error
			if kind == PendingIntentSampling {
				intentID, _, err = store.Begin(t.Context(), owner, request, prepare, providerAttemptTestPolicyPointer())
			} else {
				conversation, readErr := store.Read(t.Context(), owner)
				if readErr != nil {
					t.Fatal(readErr)
				}
				original = conversation.Context()
				intentID, _, err = store.BeginCompaction(t.Context(), owner, request, original, prepare, providerAttemptTestPolicy())
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.RequestInterrupt(t.Context(), owner.ConversationID, owner.Generation); err != nil {
				t.Fatal(err)
			}
			if kind == PendingIntentSampling {
				err = store.Finish(t.Context(), owner, intentID, testsupport.ResponsesResult(), nil, nil)
			} else {
				err = store.FinishCompaction(t.Context(), owner, intentID, testsupport.ResponsesResult(), original, original, nil)
			}
			var interrupt InterruptPendingError
			if !errors.As(err, &interrupt) {
				t.Fatalf("provider Finish after durable interrupt=%v, want interrupt fence", err)
			}
			state, err := store.ReadProviderFinish(t.Context(), owner, intentID)
			if err != nil || !state.Open || state.Completed {
				t.Fatalf("interrupted provider intent readback=%+v err=%v", state, err)
			}
		})
	}
}

func TestCheckRecoveryAllowsOldProviderIntentButBlocksOldNativeIntent(t *testing.T) {
	store := newTestStore(t)
	providerSession := openSessionForStore(t, store, "")
	providerOwner := claim(t, store, providerSession)
	admitProviderCommand(t, store, providerOwner, providerSession.ID, "old-provider-command", false)
	request, prepare := providerAttemptTestPreparation(PendingIntentSampling)
	providerIntent, _, err := store.Begin(t.Context(), providerOwner, request, prepare, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	expireLease(t, store, providerSession)
	newProviderOwner := claim(t, store, providerSession)
	if err := store.CheckRecovery(t.Context(), newProviderOwner); err != nil {
		t.Fatalf("new owner was blocked by read-only provider intent %s: %v", providerIntent, err)
	}
	current, err := store.CurrentProviderAttempt(t.Context(), newProviderOwner, providerSession.ID)
	if err != nil || current == nil || current.IntentID != providerIntent || current.Generation != providerOwner.Generation {
		t.Fatalf("old-generation provider intent=%+v err=%v", current, err)
	}
	if err := store.AbandonProviderAttempt(t.Context(), newProviderOwner, providerIntent, ProviderAttemptFailure{
		Class: ProviderAttemptTransient, Reason: "previous owner ended before provider completion",
	}); err != nil {
		t.Fatalf("current owner could not fence and settle the old provider request: %v", err)
	}
	setProviderRetryDueNow(t, store, providerIntent)
	newIntent, _, err := store.BeginSamplingRetry(t.Context(), newProviderOwner, providerIntent, providerAttemptTestPolicy())
	if err != nil {
		t.Fatalf("current owner could not continue the same bounded provider step: %v", err)
	}
	next, err := store.CurrentProviderAttempt(t.Context(), newProviderOwner, providerSession.ID)
	if err != nil || next == nil || next.IntentID != newIntent || next.Number != 2 || next.StepID != providerIntent {
		t.Fatalf("recovered provider attempt=%+v err=%v", next, err)
	}
	for _, call := range []struct {
		intentID string
		attempt  int
	}{{providerIntent, 1}, {newIntent, 2}} {
		stepID, attemptNo, err := store.ProviderCall(t.Context(), call.intentID)
		if err != nil || stepID != providerIntent || attemptNo != call.attempt {
			t.Fatalf("ProviderCall(%s) = step %s attempt %d err %v, want step %s attempt %d", call.intentID, stepID, attemptNo, err, providerIntent, call.attempt)
		}
	}

	nativeSession := openSessionForStore(t, store, "")
	nativeOwner := claim(t, store, nativeSession)
	admitProviderCommand(t, store, nativeOwner, nativeSession.ID, "old-native-command", false)
	nativeSampling, _, err := store.Begin(t.Context(), nativeOwner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	nativeItem := responses.Item{Type: responses.ItemCustomToolCall, CallID: "old-native-call", Name: "exec", Input: "text(1)", ID: "old-native-item"}
	if err := store.Finish(t.Context(), nativeOwner, nativeSampling, testsupport.ResponsesResult(), testsupport.NativeResponsesRecords(t, nativeItem), nil); err != nil {
		t.Fatal(err)
	}
	nativeCall := protocol.ToolInvocation{Encoding: protocol.ExecEncodingFreeform, CallID: nativeItem.CallID, Name: nativeItem.Name, Input: nativeItem.Input}
	nativeIntent, _, err := store.Begin(t.Context(), nativeOwner, IntentPayload{Kind: PendingIntentCell, Call: &nativeCall}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	expireLease(t, store, nativeSession)
	newNativeOwner := claim(t, store, nativeSession)
	var unknown *protocol.UnknownEffectError
	if err := store.CheckRecovery(t.Context(), newNativeOwner); !errors.As(err, &unknown) {
		t.Fatalf("new owner was allowed through old native effect %s: %v", nativeIntent, err)
	}
}

func TestFailProviderCommandPreservesUnrelatedLiveCell(t *testing.T) {
	store, session, owner := claimedSession(t)
	const commandID = "provider-permanent-failure"
	admitProviderCommand(t, store, owner, session.ID, commandID, false)
	request, prepare := providerAttemptTestPreparation(PendingIntentSampling)
	intentID, _, err := store.Begin(t.Context(), owner, request, prepare, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	corruptTranscriptContent(t, store, owner)
	current, err := store.CurrentProviderAttempt(t.Context(), owner, session.ID)
	if err != nil || current == nil || current.IntentID != intentID {
		t.Fatalf("current provider attempt=%+v err=%v, want %s", current, err, intentID)
	}
	if err := store.AbandonProviderAttempt(t.Context(), owner, intentID, ProviderAttemptFailure{
		Class: ProviderAttemptTransient, Reason: "first response was unavailable",
	}); err != nil {
		t.Fatal(err)
	}
	frontier, err := store.ProviderRecoveryFrontier(t.Context(), owner, session.ID)
	if err != nil || frontier == nil || frontier.IntentID != intentID {
		t.Fatalf("provider recovery frontier=%+v err=%v, want %s", frontier, err, intentID)
	}
	if err := store.CellResult(t.Context(), owner, "unrelated-live-cell", executionstate.CellLive); err != nil {
		t.Fatal(err)
	}
	if err := store.FailProviderCommand(t.Context(), owner, session.ID, commandID, intentID, "provider route changed before retry"); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetSession(t.Context(), session.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Blocked || got.ActiveCommand != nil || got.ActiveTurn != nil {
		t.Fatalf("provider failure stranded the Session: %+v", got)
	}
	state, err := store.ExecutionState(t.Context(), owner)
	if err != nil || len(state.Cells) != 1 || state.Cells[0].ID != "unrelated-live-cell" {
		t.Fatalf("unrelated live cell state=%+v err=%v", state, err)
	}
	var outcome int32
	var failureReason sql.NullString
	if err := store.DB().QueryRowContext(t.Context(), `SELECT outcome,failure_reason FROM sampler_command WHERE session_id=$1 AND id=$2`, session.ID, commandID).
		Scan(&outcome, &failureReason); err != nil || samplerpb.CommandOutcome(outcome) != samplerpb.CommandOutcome_COMMAND_OUTCOME_FAILED ||
		!failureReason.Valid || failureReason.String != "provider route changed before retry" {
		t.Fatalf("failed provider command outcome=%s reason=%v err=%v", samplerpb.CommandOutcome(outcome), failureReason, err)
	}
	var retryDue bool
	if err := store.DB().QueryRowContext(t.Context(), `SELECT a.retry_not_before IS NOT NULL FROM sampler_provider_attempt a WHERE a.intent_id=$1`, intentID).Scan(&retryDue); err != nil || retryDue {
		t.Fatalf("provider retry due remained after command failure: due=%v err=%v", retryDue, err)
	}
}

func TestFailedCompactionPreservesInFlightCellEffect(t *testing.T) {
	store, session, owner := claimedSession(t)
	ctx := t.Context()
	const commandID = "failed-compaction"
	admitProviderCommand(t, store, owner, session.ID, commandID, false)
	original, err := store.Read(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CellResult(ctx, owner, "live-cell", executionstate.CellLive); err != nil {
		t.Fatal(err)
	}
	request, prepare := providerAttemptTestPreparation(PendingIntentCompaction)
	compaction, _, err := store.BeginCompaction(ctx, owner, request, original.Context(), prepare, providerAttemptTestPolicy())
	if err != nil {
		t.Fatal(err)
	}
	nested, err := store.RecordToolIntent(ctx, owner, &intentrecord.ToolRequest{CellId: "live-cell"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AbandonProviderAttempt(ctx, owner, compaction, ProviderAttemptFailure{
		Class: ProviderAttemptPermanent, Reason: "provider rejected compaction",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.FailProviderCommand(ctx, owner, session.ID, commandID, compaction, "provider rejected compaction"); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishToolIntent(ctx, owner, nested, &intentrecord.ToolResult{Outcome: &intentrecord.ToolResult_Output{Output: []byte(`{"complete":true}`)}}); err != nil {
		t.Fatal(err)
	}
	current, err := store.Read(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if current.Pending != nil || current.Stopped || !sameNativeContext(original.Context(), current.Context()) {
		t.Fatalf("failed compaction changed the prior provider context: %+v", current)
	}
	state, err := store.ExecutionState(ctx, owner)
	if err != nil || len(state.Cells) != 1 || state.Cells[0].ID != "live-cell" {
		t.Fatalf("failed compaction lost a live cell: state=%+v err=%v", state, err)
	}
}

// A step recorded by the previous release, whose recipe is JSON, retries after the roll.
func TestProviderRetryReplaysRequestRecordedAsJSON(t *testing.T) {
	store, session, owner := claimedSession(t)
	admitProviderCommand(t, store, owner, session.ID, "json-recipe-command", false)
	request, prepare := providerAttemptTestPreparation(PendingIntentSampling)
	intentID, originalWire, err := store.Begin(t.Context(), owner, request, prepare, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	stored := storedProviderRequest(t, store, PendingIntentSampling, intentID)
	if stored.RetryCondition == nil {
		t.Fatalf("stored request %+v has no retry condition", stored)
	}
	// The previous release wrote the request's own fields with its retry condition as JSON.
	legacy, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(legacy, &fields); err != nil {
		t.Fatal(err)
	}
	pin := legacySourceControl{PendingEffort: stored.RetryCondition.PendingEffort}
	if snapshot := stored.RetryCondition.ExecutionSnapshot; snapshot != nil {
		pin.ExecutionSnapshot = modelSnapshot(snapshot)
	}
	if fields["source_control"], err = json.Marshal(pin); err != nil {
		t.Fatal(err)
	}
	if fields["source_native_context_id"], err = json.Marshal(stored.RetryCondition.ContextID); err != nil {
		t.Fatal(err)
	}
	legacy, err = json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, store.DB(), `UPDATE sampler_request_recipe SET request_json=$2, request_proto=NULL WHERE recipe_id=$1`, intentID, string(legacy))
	if err := store.AbandonProviderAttempt(t.Context(), owner, intentID, ProviderAttemptFailure{
		Class: ProviderAttemptTransient, Reason: "provider stream stalled",
	}); err != nil {
		t.Fatal(err)
	}
	setProviderRetryDueNow(t, store, intentID)
	_, retryWire, err := store.BeginSamplingRetry(t.Context(), owner, intentID, providerAttemptTestPolicy())
	if err != nil {
		t.Fatalf("retry of a JSON recipe: %v", err)
	}
	if !bytes.Equal(originalWire, retryWire) {
		t.Fatal("retry of a JSON recipe changed the provider body")
	}
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_provider_attempt WHERE recipe_id=$1`, intentID); got != 2 {
		t.Fatalf("the retry did not reuse the JSON recipe: %d attempts link it", got)
	}
}

func TestProviderAttemptRetryPersistsFrontierAndEvidenceAcrossStoreReopen(t *testing.T) {
	store, dsn := newTestStoreWithDSN(t)
	session := openSessionForStore(t, store, "")
	owner := claim(t, store, session)
	const commandID = "durable-provider-command"
	admitProviderCommand(t, store, owner, session.ID, commandID, false)
	request, prepare := providerAttemptTestPreparation(PendingIntentSampling)
	intentID, originalWire, err := store.Begin(t.Context(), owner, request, prepare, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	partialID := "partial-provider-item"
	if err := (&ResponseEvidence{Store: store, Owner: owner, IntentID: intentID, ProgressLease: time.Minute}).Record(t.Context(),
		providerTestFrame{Delta: "partial native provider frame"}, true,
		&eventpb.Event{Observation: &eventpb.Event_ItemStarted{ItemStarted: &eventpb.ItemStarted{ItemId: partialID}}}); err != nil {
		t.Fatal(err)
	}
	for range 16 {
		if err := (&ResponseEvidence{Store: store, Owner: owner, IntentID: intentID}).Record(t.Context(),
			providerTestFrame{Delta: "additional provider frame"}, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.AbandonProviderAttempt(t.Context(), owner, intentID, ProviderAttemptFailure{
		Class: ProviderAttemptTransient, Reason: "provider stream stalled",
	}); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"sampler_intent_source", "sampler_intent_started_item"} {
		if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM `+table+` WHERE intent_id=$1`, intentID); got != 0 {
			t.Fatalf("settled predecessor retained %s rows: %d", table, got)
		}
	}
	if err := (&ResponseEvidence{Store: store, Owner: owner, IntentID: intentID}).Record(t.Context(), providerTestFrame{Delta: "late frame"}, false); !errors.Is(err, protocol.ErrPrecondition) {
		t.Fatalf("late provider evidence after abandon: %v", err)
	}
	if err := store.Finish(t.Context(), owner, intentID, testsupport.ResponsesResult(), nil, nil); !errors.Is(err, protocol.ErrPrecondition) {
		t.Fatalf("Finish after abandon: %v", err)
	}
	var due bool
	if err := store.DB().QueryRowContext(t.Context(), `SELECT retry_not_before IS NOT NULL FROM sampler_provider_attempt WHERE intent_id=$1`, intentID).Scan(&due); err != nil {
		t.Fatal(err)
	}
	if abandoned := intentResultProtoForDB(t, store, intentID, &intentrecord.ProviderResult{}).GetAbandoned(); abandoned.GetFailureReason() != "provider stream stalled" || !due {
		t.Fatalf("stored abandonment=%v due=%v", abandoned, due)
	}
	appendAPBTestJournalThrough(t, store, session.ID, 32)
	packJournalSuffix(t, store, session.ID)
	events, err := store.Events(t.Context(), session.ID, 0, 256)
	if err != nil {
		t.Fatal(err)
	}
	var parsedEvidence, absent bool
	for _, entry := range events {
		event := entry.GetEvent()
		if boundary := event.GetBoundaryRecord(); boundary != nil && boundary.GetCorrelationId() == intentID {
			if boundary.GetMediaType() == "application/json" && string(boundary.GetPayload()) == `{"delta":"partial native provider frame"}` {
				parsedEvidence = true
			}
		}
		if reconciled := event.GetConversationReconciled(); reconciled != nil {
			for _, item := range reconciled.GetItems() {
				absent = absent || (item.GetItemId() == partialID && item.GetDisposition() == eventpb.RecoveryDisposition_RECOVERY_DISPOSITION_ABSENT)
			}
		}
	}
	if !parsedEvidence || !absent {
		t.Fatalf("parsed provider evidence retained=%v partial item ABSENT=%v", parsedEvidence, absent)
	}
	setProviderRetryDueNow(t, store, intentID)
	reopened := reopenProviderAttemptStore(t, store, dsn)
	frontier, err := reopened.ProviderRecoveryFrontier(t.Context(), owner, session.ID)
	if err != nil || frontier == nil || frontier.IntentID != intentID || frontier.Number != 1 || frontier.Budget != 3 || frontier.StepID != intentID || frontier.CommandID != commandID {
		t.Fatalf("reopened retry frontier=%+v err=%v", frontier, err)
	}
	newID, retryWire, err := reopened.BeginSamplingRetry(t.Context(), owner, intentID, providerAttemptTestPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if newID == intentID || !bytes.Equal(originalWire, retryWire) {
		t.Fatalf("retry id reused=%v wire exact=%v", newID == intentID, bytes.Equal(originalWire, retryWire))
	}
	if got := postgres.Count(t, reopened.DB(), `SELECT count(*) FROM sampler_provider_attempt WHERE step_id=$1 AND recipe_id=$1`, intentID); got != 2 {
		t.Fatalf("initial and retry attempts share the original recipe: got %d links", got)
	}
	for _, id := range []string{intentID, newID} {
		stored, err := reopened.LoadProviderRequest(t.Context(), session.ID, session.OwnerKey, id)
		if err != nil {
			t.Fatal(err)
		}
		if stored.RequestID != id || stored.URL != request.URL || !bytes.Equal(stored.Body, originalWire) {
			t.Fatalf("inspection of attempt %s returned id=%s url=%s", id, stored.RequestID, stored.URL)
		}
	}
	var retryTurn sql.NullString
	var retryDispatch sql.NullInt64
	if err := reopened.DB().QueryRowContext(t.Context(), `SELECT dispatch_turn_id,dispatch_sequence FROM sampler_intent WHERE id=$1`, newID).
		Scan(&retryTurn, &retryDispatch); err != nil {
		t.Fatal(err)
	}
	if !retryTurn.Valid || !retryDispatch.Valid {
		t.Fatalf("retry attempt has no independent dispatch projection: turn=%v sequence=%v", retryTurn, retryDispatch)
	}
	current, err := reopened.CurrentProviderAttempt(t.Context(), owner, session.ID)
	if err != nil || current == nil || current.IntentID != newID || current.StepID != intentID || current.PreviousID != intentID ||
		current.Number != 2 || current.Budget != 3 || current.CommandID != commandID {
		t.Fatalf("retried attempt=%+v err=%v", current, err)
	}
	var predecessor, stepID string
	var number, budget int
	if err := reopened.DB().QueryRowContext(t.Context(), `SELECT a.predecessor_id::text,a.step_id::text,a.attempt_no,COALESCE(a.budget_at_retry,s.budget) FROM sampler_provider_attempt a JOIN sampler_model_step s USING (step_id) WHERE a.intent_id=$1`, newID).
		Scan(&predecessor, &stepID, &number, &budget); err != nil {
		t.Fatal(err)
	}
	if predecessor != intentID || stepID != intentID || number != 2 || budget != 3 {
		t.Fatalf("persisted chain prev=%s step=%s number=%d budget=%d", predecessor, stepID, number, budget)
	}
}

func TestTransientRetryWindowSurvivesRestartAndAttemptBudget(t *testing.T) {
	store, dsn := newTestStoreWithDSN(t)
	session := openSessionForStore(t, store, "")
	owner := claim(t, store, session)
	admitProviderCommand(t, store, owner, session.ID, "retry-window-command", false)
	request, prepare := providerAttemptTestPreparation(PendingIntentSampling)
	policy := ProviderAttemptPolicy{Budget: 3, Lease: time.Minute}
	id, _, err := store.Begin(t.Context(), owner, request, prepare, &policy)
	if err != nil {
		t.Fatal(err)
	}
	firstID := id
	for attempt := 1; attempt <= 12; attempt++ {
		reason := "stream timeout"
		if attempt%2 == 0 {
			reason = "model at capacity"
		}
		failure := ProviderAttemptFailure{Class: ProviderAttemptTransient, Reason: reason}
		if err := store.AbandonProviderAttempt(t.Context(), owner, id, failure); err != nil {
			t.Fatal(err)
		}
		if attempt == 5 {
			store = reopenProviderAttemptStore(t, store, dsn)
		}
		frontier, err := store.ProviderRecoveryFrontier(t.Context(), owner, session.ID)
		if err != nil || frontier == nil || !frontier.Retryable {
			t.Fatalf("attempt %d frontier=%+v err=%v", attempt, frontier, err)
		}
		setProviderRetryDueNow(t, store, id)
		policy.Budget = frontier.Budget
		id, _, err = store.BeginSamplingRetry(t.Context(), owner, id, policy)
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.DB().ExecContext(t.Context(), `UPDATE sampler_provider_attempt SET capacity_retry_until=clock_timestamp()-interval '1 second' WHERE intent_id=$1`, firstID); err != nil {
		t.Fatal(err)
	}
	if err := store.AbandonProviderAttempt(t.Context(), owner, id, ProviderAttemptFailure{
		Class: ProviderAttemptTransient, Reason: "timeout",
	}); err != nil {
		t.Fatal(err)
	}
	frontier, err := store.ProviderRecoveryFrontier(t.Context(), owner, session.ID)
	if err != nil || frontier == nil || frontier.Retryable || frontier.Number != 13 {
		t.Fatalf("expired frontier=%+v err=%v", frontier, err)
	}
}

func TestZeroTransientRetryWindowDisablesRetries(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	owner := claim(t, store, session)
	admitProviderCommand(t, store, owner, session.ID, "no-retry-command", false)
	request, prepare := providerAttemptTestPreparation(PendingIntentSampling)
	policy := ProviderAttemptPolicy{Budget: 10, Lease: time.Minute}
	id, _, err := store.Begin(t.Context(), owner, request, prepare, &policy)
	if err != nil {
		t.Fatal(err)
	}
	store.providerRetry.window = 0
	if err := store.AbandonProviderAttempt(t.Context(), owner, id, ProviderAttemptFailure{
		Class: ProviderAttemptTransient, Reason: "timeout",
	}); err != nil {
		t.Fatal(err)
	}
	frontier, err := store.ProviderRecoveryFrontier(t.Context(), owner, session.ID)
	if err != nil || frontier == nil || frontier.Retryable || frontier.Number != 1 {
		t.Fatalf("zero-window frontier=%+v err=%v", frontier, err)
	}
}

func TestProviderRecoveryFrontierPersistsExhaustedFailureAcrossStoreReopen(t *testing.T) {
	store, dsn := newTestStoreWithDSN(t)
	session := openSessionForStore(t, store, "")
	owner := claim(t, store, session)
	const commandID = "exhausted-provider-command"
	admitProviderCommand(t, store, owner, session.ID, commandID, false)
	request, prepare := providerAttemptTestPreparation(PendingIntentSampling)
	policy := ProviderAttemptPolicy{Budget: 1, Lease: time.Minute}
	intentID, _, err := store.Begin(t.Context(), owner, request, prepare, &policy)
	if err != nil {
		t.Fatal(err)
	}
	// A zero window grants no further attempt, so the one-attempt budget stays exhausted.
	store.providerRetry.window = 0
	if err := store.AbandonProviderAttempt(t.Context(), owner, intentID, ProviderAttemptFailure{
		Class: ProviderAttemptTransient, Reason: "one-attempt budget exhausted",
	}); err != nil {
		t.Fatal(err)
	}
	reopened := reopenProviderAttemptStore(t, store, dsn)
	frontier, err := reopened.ProviderRecoveryFrontier(t.Context(), owner, session.ID)
	if err != nil || frontier == nil || frontier.IntentID != intentID || frontier.CommandID != commandID ||
		frontier.FailureClass != ProviderAttemptTransient || frontier.Retryable || frontier.Ready || frontier.Number != 1 || frontier.Budget != 1 {
		t.Fatalf("reopened exhausted provider frontier=%+v err=%v", frontier, err)
	}
	if request := frontier.ProviderRequest; request == nil || request.API != protocol.APIStyleResponses ||
		request.Connection != "fixture-connection" || request.ProviderModel != "fixture-provider-model" ||
		request.URL != "https://provider.example.test/v1/responses" || request.ProfileID == "" ||
		request.RetryCondition == nil || request.RetryCondition.ContextID == "" || request.ProjectionKey == "" {
		t.Fatalf("reopened provider route/reference metadata=%+v", request)
	}
}

func TestProviderEvidenceRaceWithAbandonmentIsFenced(t *testing.T) {
	store, session, owner := claimedSession(t)
	admitProviderCommand(t, store, owner, session.ID, "provider-evidence-race", false)
	request, prepare := providerAttemptTestPreparation(PendingIntentSampling)
	intentID, _, err := store.Begin(t.Context(), owner, request, prepare, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	recordResult := make(chan error, 1)
	abandonResult := make(chan error, 1)
	var racers sync.WaitGroup
	racers.Add(2)
	go func() {
		defer racers.Done()
		<-start
		recordResult <- (&ResponseEvidence{Store: store, Owner: owner, IntentID: intentID, ProgressLease: time.Minute}).Record(t.Context(),
			providerTestFrame{Delta: "frame racing abandonment"}, true,
			&eventpb.Event{Observation: &eventpb.Event_ItemStarted{ItemStarted: &eventpb.ItemStarted{ItemId: "race-item"}}})
	}()
	go func() {
		defer racers.Done()
		<-start
		abandonResult <- store.AbandonProviderAttempt(t.Context(), owner, intentID, ProviderAttemptFailure{
			Class: ProviderAttemptPermanent, Reason: "provider stream abandoned during race",
		})
	}()
	close(start)
	racers.Wait()
	recordErr, abandonErr := <-recordResult, <-abandonResult
	if abandonErr != nil {
		t.Fatalf("abandon race result: %v", abandonErr)
	}
	if recordErr != nil && !errors.Is(recordErr, protocol.ErrPrecondition) {
		t.Fatalf("provider evidence race result: %v", recordErr)
	}
	events, err := store.Events(t.Context(), session.ID, 0, 256)
	if err != nil {
		t.Fatal(err)
	}
	var evidenceSequence, abandonedSequence uint64
	var absent bool
	for _, entry := range events {
		event := entry.GetEvent()
		if boundary := event.GetBoundaryRecord(); boundary != nil && boundary.GetCorrelationId() == intentID {
			if boundary.GetMediaType() == "application/json" && string(boundary.GetPayload()) == `{"delta":"frame racing abandonment"}` {
				evidenceSequence = entry.GetCursor()
			}
		}
		if progress := event.GetExecutionProgress(); progress != nil && progress.GetOperationId() == intentID &&
			progress.GetPhase() == eventpb.ExecutionProgress_PHASE_ABANDONED {
			abandonedSequence = entry.GetCursor()
		}
		if reconciliation := event.GetConversationReconciled(); reconciliation != nil {
			for _, item := range reconciliation.GetItems() {
				absent = absent || item.GetItemId() == "race-item" && item.GetDisposition() == eventpb.RecoveryDisposition_RECOVERY_DISPOSITION_ABSENT
			}
		}
	}
	if recordErr == nil {
		if evidenceSequence == 0 || abandonedSequence <= evidenceSequence || !absent {
			t.Fatalf("accepted pre-abandon evidence was not retained/reconciled: evidence=%d abandoned=%d absent=%v", evidenceSequence, abandonedSequence, absent)
		}
	} else if evidenceSequence != 0 || abandonedSequence == 0 {
		t.Fatalf("rejected late evidence left a record or missing abandonment: evidence=%d abandoned=%d", evidenceSequence, abandonedSequence)
	}
}

func TestCompactionRetryRetainsOriginalNativeContext(t *testing.T) {
	store, session, owner := claimedSession(t)
	const commandID = "durable-compaction-command"
	admitProviderCommand(t, store, owner, session.ID, commandID, true)
	original, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	request, prepare := providerAttemptTestPreparation(PendingIntentCompaction)
	intentID, originalWire, err := store.BeginCompaction(t.Context(), owner, request, original.Context(), prepare, providerAttemptTestPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AbandonProviderAttempt(t.Context(), owner, intentID, ProviderAttemptFailure{
		Class: ProviderAttemptTransient, Reason: "compaction provider stream stalled",
	}); err != nil {
		t.Fatal(err)
	}
	setProviderRetryDueNow(t, store, intentID)
	frontier, err := store.ProviderRecoveryFrontier(t.Context(), owner, session.ID)
	if err != nil || frontier == nil || frontier.Kind != PendingIntentCompaction {
		t.Fatalf("compaction retry frontier=%+v err=%v", frontier, err)
	}
	current, err := store.Read(t.Context(), owner)
	if err != nil || !sameNativeContext(current.Context(), original.Context()) {
		t.Fatalf("abandonment changed original compaction context: err=%v", err)
	}
	newID, retryWire, err := store.BeginCompactionRetry(t.Context(), owner, intentID, original.Context(), providerAttemptTestPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if newID == intentID || !bytes.Equal(originalWire, retryWire) {
		t.Fatalf("compaction retry id reused=%v wire exact=%v", newID == intentID, bytes.Equal(originalWire, retryWire))
	}
	current, err = store.Read(t.Context(), owner)
	if err != nil || !sameNativeContext(current.Context(), original.Context()) {
		t.Fatalf("compaction retry changed original context: err=%v", err)
	}
	if err := store.FinishCompaction(t.Context(), owner, newID, testsupport.ResponsesResult(), original.Context(), current.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, store.DB(), "SELECT count(*) FROM sampler_compaction_adoption") != 1 ||
		postgres.Count(t, store.DB(), "SELECT count(*) FROM sampler_conversation WHERE id=$1 AND current_adoption_id=$2", owner.ConversationID, newID) != 1 {
		t.Fatal("only the successful retry should own the adoption")
	}
}

func TestProviderRetryDistinguishesSourceAndNativeChanges(t *testing.T) {
	for _, tc := range []struct {
		name       string
		kind       PendingIntentKind
		changeWire bool
		wantRetry  bool
	}{
		{name: "sampling accepts origin change", kind: PendingIntentSampling, wantRetry: true},
		{name: "sampling rejects native change", kind: PendingIntentSampling, changeWire: true},
		{name: "compaction rejects origin change", kind: PendingIntentCompaction},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			store, session, owner := claimedSession(t)
			compaction := tc.kind == PendingIntentCompaction
			admitProviderCommand(t, store, owner, session.ID, "source-change-command", compaction)
			before := snapshotFixtureRead(t, store, owner)
			request, prepare := providerAttemptTestPreparation(tc.kind)
			policy := providerAttemptTestPolicy()
			var id string
			var wire []byte
			var err error
			if compaction {
				id, wire, err = store.BeginCompaction(ctx, owner, request, before.Context(), prepare, policy)
			} else {
				id, wire, err = store.Begin(ctx, owner, request, prepare, &policy)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := store.AbandonProviderAttempt(ctx, owner, id, ProviderAttemptFailure{
				Class: ProviderAttemptTransient, Reason: "provider unavailable",
			}); err != nil {
				t.Fatal(err)
			}
			setProviderRetryDueNow(t, store, id)
			if err := store.transaction(ctx, "sampler.test_fixture", func(ctx context.Context, tx *sql.Tx) error {
				current, err := lockOwner(ctx, tx, owner)
				if err != nil {
					return err
				}
				native, err := current.Context().Records()
				if err != nil {
					return err
				}
				replacement := &responses.Context{}
				if err := replacement.AppendRecords(native); err != nil {
					return err
				}
				if tc.changeWire {
					if err := replacement.AppendUser([]protocol.ContentPart{{Type: "input_text", Text: "changed native context"}}, protocol.RecordOrigin{}); err != nil {
						return err
					}
				}
				current.executionSnapshots[replacement] = current.executionSnapshots[current.Context()]
				// Change the model-visible source without rewriting transcript history.
				current.ActiveContext = replacement
				return store.updateConversation(ctx, tx, current)
			}); err != nil {
				t.Fatal(err)
			}
			after := snapshotFixtureRead(t, store, owner)
			if after.nativeContextID() == before.nativeContextID() {
				t.Fatal("fixture did not change the context root")
			}
			var replay []byte
			if compaction {
				// Supply the updated caller view to exercise the persisted source fence.
				_, replay, err = store.BeginCompactionRetry(ctx, owner, id, after.Context(), policy)
			} else {
				_, replay, err = store.BeginSamplingRetry(ctx, owner, id, policy)
			}
			if tc.wantRetry {
				if err != nil || !bytes.Equal(replay, wire) {
					t.Fatalf("retry err=%v, frozen request preserved=%t", err, bytes.Equal(replay, wire))
				}
			} else if !errors.Is(err, protocol.ErrPrecondition) {
				t.Fatalf("retry error = %v, want changed-context precondition", err)
			}
		})
	}
}

func TestProviderRetryDueIsClearedOnHostLossWithoutErasingAncestry(t *testing.T) {
	store, session, owner := claimedSession(t)
	if err := store.StampCodeHostInstance(t.Context(), owner, "00000000-0000-4000-8000-000000000001"); err != nil {
		t.Fatal(err)
	}
	admitProviderCommand(t, store, owner, session.ID, "host-loss-provider-command", false)
	request, prepare := providerAttemptTestPreparation(PendingIntentSampling)
	intentID, _, err := store.Begin(t.Context(), owner, request, prepare, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AbandonProviderAttempt(t.Context(), owner, intentID, ProviderAttemptFailure{
		Class: ProviderAttemptTransient, Reason: "provider\x00stalled",
	}); err != nil {
		t.Fatal(err)
	}
	setProviderRetryDueNow(t, store, intentID)
	changed, err := store.ReconcileCodeHostLoss(t.Context(), owner, "00000000-0000-4000-8000-000000000002", protocol.ExecEncodingFreeform)
	if err != nil || !changed {
		t.Fatalf("host loss changed=%v err=%v", changed, err)
	}
	frontier, err := store.ProviderRecoveryFrontier(t.Context(), owner, session.ID)
	if err != nil || frontier == nil || frontier.IntentID != intentID || frontier.RetrySuppressed != ProviderRetrySuppressionHostLoss || frontier.Retryable || frontier.Ready || frontier.FailureReason != "provider\x00stalled" {
		t.Fatalf("host-loss retry frontier=%+v err=%v", frontier, err)
	}
	var stepID, previous sql.NullString
	var number, budget int
	var retry sql.NullTime
	if err := store.DB().QueryRowContext(t.Context(), `SELECT a.step_id::text,a.predecessor_id::text,a.attempt_no,COALESCE(a.budget_at_retry,s.budget),a.retry_not_before FROM sampler_provider_attempt a JOIN sampler_model_step s USING (step_id) WHERE a.intent_id=$1`, intentID).
		Scan(&stepID, &previous, &number, &budget, &retry); err != nil {
		t.Fatal(err)
	}
	if !stepID.Valid || stepID.String != intentID || number != 1 || budget != 3 || retry.Valid {
		t.Fatalf("host loss changed attempt ancestry step=%v previous=%v number=%d budget=%d due=%v", stepID, previous, number, budget, retry)
	}
}

func TestProviderAttemptAbandonedByHostLossKeepsRecoveryFrontier(t *testing.T) {
	store, session, owner := claimedSession(t)
	if err := store.StampCodeHostInstance(t.Context(), owner, "00000000-0000-4000-8000-000000000001"); err != nil {
		t.Fatal(err)
	}
	admitProviderCommand(t, store, owner, session.ID, "unresolved-host-loss-provider-command", false)
	request, prepare := providerAttemptTestPreparation(PendingIntentSampling)
	intentID, _, err := store.Begin(t.Context(), owner, request, prepare, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	changed, err := store.ReconcileCodeHostLoss(t.Context(), owner, "00000000-0000-4000-8000-000000000002", protocol.ExecEncodingFreeform)
	if err != nil || !changed {
		t.Fatalf("host loss changed=%v err=%v", changed, err)
	}
	frontier, err := store.ProviderRecoveryFrontier(t.Context(), owner, session.ID)
	if err != nil || frontier == nil || frontier.IntentID != intentID || frontier.FailureClass != "" || frontier.RetrySuppressed != ProviderRetrySuppressionHostLoss || frontier.Retryable || frontier.Ready {
		t.Fatalf("unresolved host-loss frontier=%+v err=%v", frontier, err)
	}
	// Budget exhaustion reports the last attempt's reason; a host-loss attempt must carry one.
	if frontier.FailureReason == "" {
		t.Fatal("host-loss attempt recorded no failure reason")
	}
	if abandoned := intentResultProtoForDB(t, store, intentID, &intentrecord.ProviderResult{}).GetAbandoned(); abandoned.GetRetrySuppression() != intentrecord.ProviderRetrySuppression_PROVIDER_RETRY_SUPPRESSION_HOST_LOSS {
		t.Fatalf("host-loss result=%v", abandoned)
	}
}

func TestProviderHostLossSuccessorsPreserveFiniteLineageAndUseFreshContext(t *testing.T) {
	for _, tc := range []struct {
		name    string
		kind    PendingIntentKind
		abandon bool
	}{
		{name: "sampling after transient abandonment", kind: PendingIntentSampling, abandon: true},
		{name: "compaction after unresolved attempt", kind: PendingIntentCompaction},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, session, owner := claimedSession(t)
			if err := store.StampCodeHostInstance(t.Context(), owner, "00000000-0000-4000-8000-000000000001"); err != nil {
				t.Fatal(err)
			}
			commandID := "host-loss-successor-" + string(tc.kind)
			admitProviderCommand(t, store, owner, session.ID, commandID, tc.kind == PendingIntentCompaction)
			request, prepare := providerAttemptTestPreparation(tc.kind)
			var initialID string
			var initialWire []byte
			var original protocol.Context
			var err error
			if tc.kind == PendingIntentSampling {
				initialID, initialWire, err = store.Begin(t.Context(), owner, request, prepare, providerAttemptTestPolicyPointer())
			} else {
				read, readErr := store.Read(t.Context(), owner)
				if readErr != nil {
					t.Fatal(readErr)
				}
				original = read.Context()
				initialID, initialWire, err = store.BeginCompaction(t.Context(), owner, request, original, prepare, providerAttemptTestPolicy())
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.abandon {
				if err := store.AbandonProviderAttempt(t.Context(), owner, initialID, ProviderAttemptFailure{
					Class: ProviderAttemptTransient, Reason: "provider stream stalled",
				}); err != nil {
					t.Fatal(err)
				}
				setProviderRetryDueNow(t, store, initialID)
			}
			changed, err := store.ReconcileCodeHostLoss(t.Context(), owner, "00000000-0000-4000-8000-000000000002", protocol.ExecEncodingFreeform)
			if err != nil || !changed {
				t.Fatalf("host loss changed=%v err=%v", changed, err)
			}
			current, err := store.Read(t.Context(), owner)
			if err != nil {
				t.Fatal(err)
			}
			var successorID string
			var freshWire []byte
			if tc.kind == PendingIntentSampling {
				successorID, freshWire, err = store.BeginSamplingAfterHostLoss(t.Context(), owner, session.ID, initialID, request, prepare, providerAttemptTestPolicy())
			} else {
				successorID, freshWire, err = store.BeginCompactionAfterHostLoss(t.Context(), owner, session.ID, initialID, request, current.Context(), prepare, providerAttemptTestPolicy())
			}
			if err != nil {
				t.Fatalf("prepare fresh-context host-loss successor: %v", err)
			}
			if successorID == initialID || len(freshWire) == 0 || bytes.Equal(initialWire, freshWire) {
				t.Fatalf("host-loss successor reused predecessor request: id_reused=%v wire_changed=%v", successorID == initialID, !bytes.Equal(initialWire, freshWire))
			}
			if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_request_recipe WHERE step_id=$1 AND recipe_id IN ($1,$2)`, initialID, successorID); got != 2 {
				t.Fatalf("host loss created a distinct recipe on the original step: got %d recipes", got)
			}
			retained, err := store.LoadProviderRequest(t.Context(), session.ID, session.OwnerKey, successorID)
			if err != nil || !bytes.Equal(retained.Body, freshWire) {
				t.Fatalf("host-loss request inspection differs from dispatch: %v", err)
			}
			attempt, err := store.CurrentProviderAttempt(t.Context(), owner, session.ID)
			if err != nil || attempt == nil || attempt.IntentID != successorID || attempt.PreviousID != initialID ||
				attempt.StepID != initialID || attempt.Number != 2 || attempt.Budget != 3 || attempt.CommandID != commandID {
				t.Fatalf("host-loss successor lineage=%+v err=%v", attempt, err)
			}
			if attempt.ProviderRequest == nil || attempt.ProviderRequest.RetryCondition == nil ||
				attempt.ProviderRequest.RetryCondition.ContextID != current.nativeContextID() ||
				!attempt.ProviderRequest.RetryCondition.sameState(current.retryCondition()) {
				t.Fatalf("successor retry condition=%+v, post-notice conversation=%v", attempt.ProviderRequest, current.retryCondition())
			}
		})
	}
}

func TestProviderHostLossDoesNotResetExhaustedBudget(t *testing.T) {
	store, session, owner := claimedSession(t)
	if err := store.StampCodeHostInstance(t.Context(), owner, "00000000-0000-4000-8000-000000000001"); err != nil {
		t.Fatal(err)
	}
	const commandID = "host-loss-exhausted-budget"
	admitProviderCommand(t, store, owner, session.ID, commandID, false)
	request, prepare := providerAttemptTestPreparation(PendingIntentSampling)
	policy := ProviderAttemptPolicy{Budget: 1, Lease: time.Minute}
	initialID, _, err := store.Begin(t.Context(), owner, request, prepare, &policy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReconcileCodeHostLoss(t.Context(), owner, "00000000-0000-4000-8000-000000000002", protocol.ExecEncodingFreeform); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.BeginSamplingAfterHostLoss(t.Context(), owner, session.ID, initialID, request, prepare, policy); !errors.Is(err, protocol.ErrPrecondition) {
		t.Fatalf("host loss reset an exhausted provider budget: %v", err)
	}
}

func TestProviderDrainedAttemptResumesAfterHostLossWithoutSpendingBudget(t *testing.T) {
	store, session, owner := claimedSession(t)
	admitProviderCommand(t, store, owner, session.ID, "drained-provider-command", false)
	request, prepare := providerAttemptTestPreparation(PendingIntentSampling)
	policy := ProviderAttemptPolicy{Budget: 1, Lease: time.Minute}
	drainedID, _, err := store.Begin(t.Context(), owner, request, prepare, &policy)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AbandonProviderAttempt(t.Context(), owner, drainedID, ProviderAttemptFailure{
		Class: ProviderAttemptDraining, Reason: "drain deadline expired",
	}); err != nil {
		t.Fatal(err)
	}
	// The draining owner itself must not resume the step.
	frontier, err := store.ProviderRecoveryFrontier(t.Context(), owner, session.ID)
	if err != nil || frontier == nil || frontier.IntentID != drainedID || frontier.FailureClass != ProviderAttemptDraining ||
		frontier.RetrySuppressed != "" || frontier.Number != 1 || frontier.Budget != 2 {
		t.Fatalf("drained frontier=%+v err=%v", frontier, err)
	}
	// No JavaScript host was ever stamped: the successor's takeover alone must claim the attempt.
	if err := store.Release(t.Context(), owner); err != nil {
		t.Fatal(err)
	}
	successor := claim(t, store, session)
	if changed, err := store.ReconcileCodeHostLoss(t.Context(), successor, "00000000-0000-4000-8000-000000000002", protocol.ExecEncodingFreeform); err != nil || !changed {
		t.Fatalf("successor takeover changed=%v err=%v", changed, err)
	}
	if changed, err := store.ReconcileCodeHostLoss(t.Context(), successor, "00000000-0000-4000-8000-000000000002", protocol.ExecEncodingFreeform); err != nil || changed {
		t.Fatalf("repeated takeover changed=%v err=%v", changed, err)
	}
	owner = successor
	frontier, err = store.ProviderRecoveryFrontier(t.Context(), owner, session.ID)
	if err != nil || frontier == nil || frontier.IntentID != drainedID || frontier.RetrySuppressed != ProviderRetrySuppressionHostLoss {
		t.Fatalf("drained frontier after host loss=%+v err=%v", frontier, err)
	}
	successorPolicy := ProviderAttemptPolicy{Budget: frontier.Budget, Lease: time.Minute}
	successorID, _, err := store.BeginSamplingAfterHostLoss(t.Context(), owner, session.ID, drainedID, request, prepare, successorPolicy)
	if err != nil {
		t.Fatalf("successor could not resume a drained attempt with a one-attempt budget: %v", err)
	}
	var number, budget int
	if err := store.DB().QueryRowContext(t.Context(), `SELECT a.attempt_no,COALESCE(a.budget_at_retry,s.budget) FROM sampler_provider_attempt a JOIN sampler_model_step s USING (step_id) WHERE a.intent_id=$1`, successorID).Scan(&number, &budget); err != nil {
		t.Fatal(err)
	}
	if number != 2 || budget != 2 {
		t.Fatalf("successor attempt=%d budget=%d, want 2/2", number, budget)
	}
}

func TestProviderResultEvidenceKeepsOpaqueJSON(t *testing.T) {
	for _, response := range []string{
		`{"output":"before\u0000after"}`,
		`{"output":"before\ud800after"}`,
	} {
		t.Run(response, func(t *testing.T) {
			audit := &intentrecord.ProviderResult{Outcome: &intentrecord.ProviderResult_Responses{
				Responses: &intentrecord.ResponsesResult{Response: []byte(response)},
			}}
			store, session, owner := claimedSession(t)
			admitProviderCommand(t, store, owner, session.ID, "provider-finish", false)
			request, prepare := providerAttemptTestPreparation(PendingIntentSampling)
			intentID, _, err := store.Begin(t.Context(), owner, request, prepare, providerAttemptTestPolicyPointer())
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Finish(t.Context(), owner, intentID, audit, nil, nil); err != nil {
				t.Fatal(err)
			}
			state, err := store.ReadProviderFinish(t.Context(), owner, intentID)
			if err != nil || state.Open || !state.Completed {
				t.Fatalf("provider finish readback=%+v err=%v", state, err)
			}
			var wire []byte
			if err := store.DB().QueryRowContext(t.Context(), `SELECT result_proto FROM sampler_intent WHERE id=$1`, intentID).Scan(&wire); err != nil {
				t.Fatal(err)
			}
			stored := &intentrecord.ProviderResult{}
			if err := proto.Unmarshal(wire, stored); err != nil || string(stored.GetResponses().GetResponse()) != response {
				t.Fatalf("provider result = %v err=%v, want response %q", stored, err, response)
			}
			if err := store.Finish(t.Context(), owner, intentID, audit, nil, nil); !errors.Is(err, protocol.ErrPrecondition) {
				t.Fatalf("settled provider intent finished again: %v", err)
			}
		})
	}
}

func TestProviderBatchPreservesJournalOrderAndSources(t *testing.T) {
	store, session, owner := claimedSession(t)
	id, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	before, err := store.GetSession(t.Context(), session.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	sink := ResponseEvidence{Store: store, Owner: owner, IntentID: id, ProgressLease: time.Minute}
	records := make([]protocol.EvidenceRecord, 100)
	for i := range records {
		delta := &eventpb.TextDelta{ItemId: "item", Text: string(rune('a' + i))}
		records[i] = protocol.EvidenceRecord{
			Payload: providerTestFrame{Delta: fmt.Sprintf("event-%d", i)}, SemanticProgress: i == 50,
			Observations: []*eventpb.Event{{Observation: &eventpb.Event_TextDelta{TextDelta: delta}}},
		}
	}
	if err := sink.RecordBatch(t.Context(), records); err != nil {
		t.Fatal(err)
	}
	entries, err := store.Events(t.Context(), session.ID, before.Cursor, 301)
	if err != nil || len(entries) != 300 {
		t.Fatalf("entries=%d err=%v", len(entries), err)
	}
	for i, r := range records {
		raw, progress, delta := entries[3*i], entries[3*i+1], entries[3*i+2]
		want, err := json.Marshal(r.Payload)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(raw.Event.GetBoundaryRecord().GetPayload(), want) ||
			progress.Event.GetExecutionProgress() == nil ||
			delta.Event.GetTextDelta().GetText() != r.Observations[0].GetTextDelta().GetText() ||
			len(delta.Event.SourceSequences) != 1 || delta.Event.SourceSequences[0] != raw.Cursor ||
			delta.Cursor != before.Cursor+uint64(3*i+3) {
			t.Fatalf("record %d: %v %v %v", i, raw, progress, delta)
		}
	}
}

func TestReadAdvanceSamplingInputs(t *testing.T) {
	store, session, owner := claimedSession(t)
	ctx := t.Context()
	check := func(turn string, notifications, commands bool) {
		t.Helper()
		step, err := store.ReadAdvance(ctx, owner, session.ID, true)
		if err != nil {
			t.Fatal(err)
		}
		want := protocol.SessionAttribution{SessionID: session.ID, ThreadID: session.ID, TurnID: turn}
		if step.Attribution != want || step.NotificationsQueued != notifications || step.CommandsQueued != commands {
			t.Fatalf("attribution=%+v notifications=%t commands=%t", step.Attribution, step.NotificationsQueued, step.CommandsQueued)
		}
	}
	check(session.ID, false, false)
	admitProviderCommand(t, store, owner, session.ID, "turn", false)
	check("turn", false, false)
	admitInput(t, store, session.ID, "steer", "next")
	check("turn", false, true)
	if drained, err := store.DrainSteeringCommands(ctx, owner, session.ID); err != nil || !drained {
		t.Fatalf("drained=%t err=%v", drained, err)
	}
	check("turn", false, false)
	if err := store.QueueNotification(ctx, owner, "call", "cell", "ready"); err != nil {
		t.Fatal(err)
	}
	check("turn", true, false)
	admitInput(t, store, session.ID, "more", "another")
	check("turn", true, true)
}

func TestProviderRetryDelayDoublesUpToTheCap(t *testing.T) {
	retryBackoff := backoff.Backoff{Initial: 2 * time.Second, Max: 7 * time.Second, Multiplier: 2, MaxAttempts: math.MaxInt}
	policy := providerRetryPolicy{backoff: retryBackoff}
	for _, tc := range []struct {
		attempt int
		hint    time.Duration
		want    time.Duration
	}{
		{1, 0, 2 * time.Second},
		{2, 0, 4 * time.Second},
		{2, 6 * time.Second, 6 * time.Second},
		{1, 24 * time.Second, 7 * time.Second},
		{3, 0, 7 * time.Second},
	} {
		if got := policy.delay(tc.attempt, tc.hint); got != tc.want {
			t.Errorf("attempt %d hint %s: delay %s, want %s", tc.attempt, tc.hint, got, tc.want)
		}
	}
	retryBackoff.Initial, retryBackoff.Max = (math.MaxInt32/2+1)*time.Second, math.MaxInt32*time.Second
	policy = providerRetryPolicy{backoff: retryBackoff}
	if got := policy.delay(16, 0); got != retryBackoff.Max {
		t.Fatalf("large delay %s, want the cap %s", got, retryBackoff.Max)
	}
	policy = providerRetryPolicy{backoff: backoff.Backoff{Initial: time.Second, Max: time.Second, Multiplier: 2, MaxAttempts: 2}}
	if !policy.allows(2) || policy.allows(3) {
		t.Fatalf("max_attempts 2: allows(2)=%t allows(3)=%t, want true, false", policy.allows(2), policy.allows(3))
	}
}
