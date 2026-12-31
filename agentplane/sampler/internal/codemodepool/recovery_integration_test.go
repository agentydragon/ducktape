package codemodepool

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codestore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/migrations"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/durationpb"
)

var database *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, migrations.Up, &database))
}

func TestObserverRecoversAnExpiredClaimAndReturnsPartialOutput(t *testing.T) {
	dsn := database.Clone(t)
	db := postgres.Open(t, dsn)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	const session = "fixture-observer-session"
	var conversation string
	if err := db.QueryRowContext(ctx, `WITH c AS (
		INSERT INTO sampler_conversation(id,api) VALUES (gen_random_uuid(),'responses') RETURNING id
	) INSERT INTO sampler_session(id,conversation_id,service_spiffe_id,configuration,model,effort,source_id)
	SELECT $1,id,'spiffe://agentplane/fixture-sessions','','fixture-model','medium','fixture-source' FROM c
	RETURNING conversation_id`, session).Scan(&conversation); err != nil {
		t.Fatal(err)
	}

	hub, err := wakeups.Listen(ctx, dsn, ActivityChannel)
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()

	ownerStore := sessionstore.New(db, time.Second, &samplersettings.Settings{Settings: testsupport.Settings()})
	owner, err := ownerStore.Claim(ctx, conversation, time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	const cellID = "fixture-lost-while-waiting"
	var origin string
	if err := db.QueryRowContext(ctx, `INSERT INTO sampler_intent
		(id, conversation_id, generation, effect_kind, request_proto, result_proto)
		VALUES (gen_random_uuid(), $1, $2, 'cell', '', '') RETURNING id`, owner.ConversationID, owner.Generation).Scan(&origin); err != nil {
		t.Fatal(err)
	}
	if err := ownerStore.ScheduleCodeModeCell(ctx, owner, cellID, origin, &codemodepb.CellStart{
		Source: "text('fixture partial output')",
		Limits: &codemodepb.CellLimits{
			HeapBytes: 1024, ExternalBytes: 1024, RunTime: durationpb.New(time.Minute),
			UnreadOutputBytes: 512, StoreValueBytes: 64, StoreSessionKeys: 4, StoreSessionBytes: 128, CallResultBytes: 512,
		},
	}, []byte("[]")); err != nil {
		t.Fatal(err)
	}

	workerStore := codestore.New(db)
	claim, err := workerStore.Claim(ctx, uuid.New(), 1, 1, time.Minute)
	if err != nil || claim == nil {
		t.Fatalf("claim = %v, %v", claim, err)
	}
	const partial = "fixture partial output"
	_, err = workerStore.Append(ctx, claim, []*codemodepb.CellEvent{{Payload: &codemodepb.CellEvent_Output{
		Output: &codemodepb.Output{Content: &codemodepb.Output_Text{Text: partial}},
	}}}, 512)
	if err != nil {
		t.Fatal(err)
	}

	observer := NewObserver(ownerStore, hub, 2)
	req := WaitRequest{CellID: cellID, MaxEvents: 4}
	live, err := observer.Wait(ctx, owner, req)
	if err != nil || live.Finished || len(live.Events) != 1 || live.Events[0].GetOutput().GetText() != partial {
		t.Fatalf("live window = %+v, %v", live, err)
	}

	// Model the lease state after a supervisor dies; don't sleep out the lease.
	postgres.Exec(t, db, `UPDATE code_mode_cell SET lease_until=clock_timestamp()-interval '1 second'
		WHERE session_id=$1 AND cell_id=$2`, session, cellID)

	req.Timeout = time.Nanosecond
	lost, err := observer.Wait(ctx, owner, req)
	if err != nil || !lost.Finished || len(lost.Events) != 2 || lost.Events[0].GetOutput().GetText() != partial ||
		lost.Events[1].GetFinished().GetInterruptionReason() != codemodepb.Finished_INTERRUPTION_REASON_WORKER_LOST ||
		lost.Cursor == nil || lost.Cursor.AfterSeq != 0 || lost.Cursor.ThroughSeq != 2 {
		t.Fatalf("lost window = %+v, %v", lost, err)
	}
}
