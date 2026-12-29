package sessionstore

import (
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/agentydragon/ducktape/agentplane/testing/wakeups"
)

func TestHostActivityWakeupsSkipStreamingText(t *testing.T) {
	store, dsn := newTestStoreWithDSN(t)
	session := openSessionForStore(t, store, "")
	owner := claim(t, store, session)
	observe := wakeups.Observe(t, store.DB(), dsn, OutboxChannel, ActivityChannel)
	queued := observe(func() { admitInput(t, store, session.ID, "input", "hello") })
	if !queued[ActivityChannel] {
		t.Fatal("queued command did not wake the status watch")
	}
	started := observe(func() {
		if _, err := store.NextCommand(t.Context(), owner, session.ID); err != nil {
			t.Fatal(err)
		}
	})
	if !started[ActivityChannel] {
		t.Fatal("turn start did not wake the status watch")
	}
	streamed := observe(func() {
		for _, text := range []string{"hello", " world"} {
			appendAuditEvents(t, store, session.ID, &eventpb.Event{Observation: &eventpb.Event_TextDelta{
				TextDelta: &eventpb.TextDelta{ItemId: "item", Text: text},
			}})
		}
	})
	if !streamed[OutboxChannel] || streamed[ActivityChannel] {
		t.Fatalf("streamed text should wake only History export, got %v", streamed)
	}
	next := observe(func() { admitInput(t, store, session.ID, "next", "continue") })
	if !next[ActivityChannel] {
		t.Fatal("command after streamed text did not wake the status watch")
	}
}

func TestHostActivityWakeupsTrackBlockedProcess(t *testing.T) {
	store, dsn := newTestStoreWithDSN(t)
	session := openSessionForStore(t, store, "")
	owner := claim(t, store, session)
	postgres.Exec(t, store.DB(), `INSERT INTO sampler_process(id,conversation_id,generation,status,tty)
		VALUES('process',$1,$2,'running',false)`, session.ConversationID, owner.Generation)
	seedLegacyBlock(t, store, session)
	observe := wakeups.Observe(t, store.DB(), dsn, ActivityChannel)
	output := observe(func() {
		postgres.Exec(t, store.DB(), `UPDATE sampler_process SET status='running', buffered_output='output' WHERE id='process'`)
	})
	if output[ActivityChannel] {
		t.Fatal("buffered output alone woke the status watch")
	}
	exit := observe(func() {
		postgres.Exec(t, store.DB(), `UPDATE sampler_process SET status='exited', buffered_output='' WHERE id='process'`)
	})
	if !exit[ActivityChannel] {
		t.Fatal("settling a blocking process did not wake the status watch")
	}
}

func TestHostSessionsByID(t *testing.T) {
	store := newTestStore(t)
	first := openSessionForStore(t, store, "")
	other := openSessionForStore(t, store, "")
	last := openSessionForStore(t, store, "")
	ids := []string{first.ID, last.ID}
	rows, err := store.HostSessionsByID(t.Context(), peertls.SessionsURI, ids)
	if err != nil || len(rows) != 2 || rows[0].SessionId == other.ID || rows[1].SessionId == other.ID {
		t.Fatalf("partial status=%v err=%v", rows, err)
	}
	hidden, err := store.HostSessionsByID(t.Context(), peertls.AppURI, ids)
	if err != nil || len(hidden) != 0 {
		t.Fatalf("hidden status=%v err=%v", hidden, err)
	}
}

func TestHostSessionsTracksAdmissionAndSetup(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	admitInput(t, store, session.ID, "input", "hello")
	sessions, err := store.HostSessions(t.Context(), peertls.SessionsURI)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions=%v err=%v", sessions, err)
	}
	if got := sessions[0]; got.GetSessionId() != session.ID || got.GetActiveTurnId() != "" || got.GetPendingCommands() != 1 || got.GetCentralSamplerV1().GetSetup() != sessionpb.SetupState_SETUP_STATE_NOT_REQUIRED || got.GetCentralSamplerV1().GetBlocked() != nil {
		t.Fatalf("admitted status=%v", got)
	}
	hidden, err := store.HostSessions(t.Context(), peertls.AppURI)
	if err != nil || len(hidden) != 0 {
		t.Fatalf("other owner's sessions=%v err=%v", hidden, err)
	}
	owner := claim(t, store, session)
	if _, err := store.NextCommand(t.Context(), owner, session.ID); err != nil {
		t.Fatal(err)
	}
	sessions, err = store.HostSessions(t.Context(), peertls.SessionsURI)
	if err != nil || sessions[0].GetActiveTurnId() != "input" || sessions[0].GetPendingCommands() != 0 {
		t.Fatalf("active sessions=%v err=%v", sessions, err)
	}
	setup := openSessionForStore(t, store, "echo setup")
	setupOwner := claim(t, store, setup)
	if _, err := store.StartSetup(t.Context(), setupOwner, setup.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishSetup(t.Context(), setupOwner, setup.ID, nil); err != nil {
		t.Fatal(err)
	}
	sessions, err = store.HostSessions(t.Context(), peertls.SessionsURI)
	if err != nil {
		t.Fatal(err)
	}
	for _, got := range sessions {
		if got.GetSessionId() == setup.ID && (got.GetCentralSamplerV1().GetSetup() != sessionpb.SetupState_SETUP_STATE_INTERRUPTED || got.GetCentralSamplerV1().GetBlocked() != nil) {
			t.Fatalf("setup status=%v", got)
		}
	}
}

func TestHostSessionsUsesRecoveryCausePrecedence(t *testing.T) {
	for _, scenario := range []string{"pending", "intent", "cell", "process", "effects"} {
		t.Run(scenario, func(t *testing.T) {
			store, session, owner := claimedSession(t)
			// Seed all lower-priority blockers too, so the assertion verifies precedence.
			if scenario != "effects" {
				if _, err := store.DB().ExecContext(t.Context(), `INSERT INTO sampler_process(id,conversation_id,generation,status,tty) VALUES('process',$1,$2,'running',false)`, session.ConversationID, owner.Generation); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "cell" || scenario == "intent" || scenario == "pending" {
				if _, err := store.DB().ExecContext(t.Context(), `INSERT INTO sampler_cell(id,conversation_id,generation,status) VALUES('cell',$1,$2,'live')`, session.ConversationID, owner.Generation); err != nil {
					t.Fatal(err)
				}
			}
			intentID := "00000000-0000-4000-8000-000000000001"
			if scenario == "intent" || scenario == "pending" {
				if _, err := store.DB().ExecContext(t.Context(), `INSERT INTO sampler_intent(id,conversation_id,generation,effect_kind,request_json) VALUES($1,$2,$3,'tool','{"kind":"tool"}')`, intentID, session.ConversationID, owner.Generation); err != nil {
					t.Fatal(err)
				}
			}
			pendingID := "00000000-0000-4000-8000-000000000002"
			if scenario == "pending" {
				// Settled, so only the conversation's pending pointer can name it ahead of the unresolved tool intent.
				if _, err := store.DB().ExecContext(t.Context(), `INSERT INTO sampler_intent(id,conversation_id,generation,effect_kind,request_json,result_json) VALUES($1,$2,$3,'interrupt','{"kind":"interrupt"}','{}')`, pendingID, session.ConversationID, owner.Generation); err != nil {
					t.Fatal(err)
				}
				if _, err := store.DB().ExecContext(t.Context(), `UPDATE sampler_conversation SET pending_intent_id=$2, pending_intent_kind='interrupt' WHERE id=$1`, session.ConversationID, pendingID); err != nil {
					t.Fatal(err)
				}
			}
			seedLegacyBlock(t, store, session)
			sessions, err := store.HostSessions(t.Context(), peertls.SessionsURI)
			if err != nil || len(sessions) != 1 {
				t.Fatalf("sessions=%v err=%v", sessions, err)
			}
			blocked := sessions[0].GetCentralSamplerV1().GetBlocked()
			if blocked == nil || !strings.Contains(blocked.GetDetail(), "driver failed at boundary") {
				t.Fatalf("blocked=%v", blocked)
			}
			switch scenario {
			case "pending":
				if got := blocked.GetUnresolvedIntent(); got.GetIntentId() != pendingID || got.GetKind() != "interrupt" {
					t.Fatalf("cause=%v", blocked)
				}
			case "intent":
				if got := blocked.GetUnresolvedIntent(); got.GetIntentId() != intentID || got.GetKind() != "tool" {
					t.Fatalf("cause=%v", blocked)
				}
			case "cell":
				if blocked.GetOrphanedCell().GetCellId() != "cell" {
					t.Fatalf("cause=%v", blocked)
				}
			case "process":
				if blocked.GetUnsettledProcess().GetProcessId() != "process" {
					t.Fatalf("cause=%v", blocked)
				}
			case "effects":
				if blocked.GetUnconfirmedEffects() == nil {
					t.Fatalf("cause=%v", blocked)
				}
			}
		})
	}
}
