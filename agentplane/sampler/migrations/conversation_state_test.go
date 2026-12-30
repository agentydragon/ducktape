package migrations

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/conversationstate"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/protobuf/proto"
)

func TestConversationStateConvertsJSON(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 89); err != nil {
		t.Fatal(err)
	}
	const compacted, fresh = "00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002"
	postgres.Exec(t, db, `INSERT INTO sampler_conversation(id,api,environment_context,transcript_control,active_control)
		VALUES ($1,'anthropic_messages',$2,$3,$4), ($5,'responses',NULL,'{}',NULL)`,
		compacted,
		`{"cwd":"/fixture","shell":"bash","current_date":"2026-01-02"}`,
		`{"boundary":{"head":"fixture-head","count":7,"turn_complete":true,"late_calls":["fixture-call"]},"settled_head":"fixture-head"}`,
		`{"pending_effort":"high","execution_snapshot":{"cells":[{"cell_id":"fixture-cell","status":"live"}],`+
			`"processes":[{"session_id":3,"status":"exited","tty":false,"exit_code":0},{"session_id":4,"status":"running","tty":true,"exit_code":null}]},`+
			`"settled_head":"fixture-active-head"}`,
		fresh)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}

	read := func(id string) (environment, transcript, active []byte) {
		if err := db.QueryRowContext(t.Context(), `SELECT environment_context_proto, transcript_control_proto, active_control_proto
			FROM sampler_conversation WHERE id=$1`, id).Scan(&environment, &transcript, &active); err != nil {
			t.Fatal(err)
		}
		return environment, transcript, active
	}
	expect := func(wire []byte, message, want proto.Message) {
		t.Helper()
		if err := proto.Unmarshal(wire, message); err != nil || !proto.Equal(message, want) {
			t.Fatalf("converted %v (%v), want %v", message, err, want)
		}
	}
	environment, transcript, active := read(compacted)
	expect(environment, &conversationstate.EnvironmentContext{}, &conversationstate.EnvironmentContext{
		Cwd: "/fixture", Shell: new("bash"), CurrentDate: "2026-01-02",
	})
	expect(transcript, &conversationstate.ContextControl{}, &conversationstate.ContextControl{
		Boundary: &conversationstate.TranscriptBoundary{
			Head: "fixture-head", Count: 7, TurnComplete: true, LateCalls: []string{"fixture-call"},
		},
		SettledHead: "fixture-head",
	})
	expect(active, &conversationstate.ContextControl{}, &conversationstate.ContextControl{
		PendingEffort: new("high"),
		ExecutionSnapshot: &conversationstate.ExecutionSnapshot{
			Cells: []*conversationstate.ExecutionSnapshot_Cell{{CellId: "fixture-cell", Status: "live"}},
			Processes: []*conversationstate.ExecutionSnapshot_Process{
				{SessionId: 3, Status: "exited", ExitCode: new(int32(0))},
				{SessionId: 4, Status: "running", Tty: true},
			},
		},
		SettledHead: "fixture-active-head",
	})

	// An empty control is stored as zero bytes; an absent one stays NULL.
	environment, transcript, active = read(fresh)
	if environment != nil || transcript == nil || len(transcript) != 0 || active != nil {
		t.Fatalf("fresh conversation converted to environment=%v transcript=%v active=%v", environment, transcript, active)
	}
}
