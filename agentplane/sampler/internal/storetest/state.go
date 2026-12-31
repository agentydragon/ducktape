package storetest

import (
	"database/sql"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executionstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"k8s.io/apimachinery/pkg/util/sets"
)

// ResidentGeneration is the lease generation of the Session's conversation while an owner holds it
// between turns; ok is false when no owner holds it or a turn is running.
func ResidentGeneration(t *testing.T, store *sessionstore.Store, sessionID string) (generation int, ok bool) {
	t.Helper()
	postgres.Scan(t, store.DB(), func(rows *sql.Rows) error {
		ok = true
		return rows.Scan(&generation)
	}, `SELECT c.generation FROM sampler_conversation c JOIN sampler_session s ON s.conversation_id=c.id
		WHERE s.id=$1 AND s.active_turn IS NULL AND c.owner IS NOT NULL AND c.lease_until>clock_timestamp()`, sessionID)
	return generation, ok
}

// ModelProcess is a process as the Sampler retains it.
type ModelProcess struct {
	Status         executionstate.ProcessStatus
	BufferedOutput []byte
}

// ModelProcessState is the conversation's process that the model knows by unified exec session number.
func ModelProcessState(t *testing.T, store *sessionstore.Store, conversationID string, modelSessionID int) ModelProcess {
	t.Helper()
	var processes []ModelProcess
	postgres.Scan(t, store.DB(), func(rows *sql.Rows) error {
		var status string
		var process ModelProcess
		if err := rows.Scan(&status, &process.BufferedOutput); err != nil {
			return err
		}
		parsed, err := executionstate.ParseProcessStatus(status)
		process.Status = parsed
		processes = append(processes, process)
		return err
	}, "SELECT status, buffered_output FROM sampler_process WHERE conversation_id=$1 AND model_session_id=$2", conversationID, modelSessionID)
	if len(processes) != 1 {
		t.Fatalf("processes with model session %d=%d, want 1", modelSessionID, len(processes))
	}
	return processes[0]
}

// QueuedNotifications are the conversation's notify() texts not yet delivered to the model, in order.
func QueuedNotifications(t *testing.T, store *sessionstore.Store, conversationID string) []string {
	t.Helper()
	var texts []string
	postgres.Scan(t, store.DB(), func(rows *sql.Rows) error {
		var text string
		if err := rows.Scan(&text); err != nil {
			return err
		}
		texts = append(texts, text)
		return nil
	}, "SELECT text FROM sampler_notification WHERE conversation_id=$1 ORDER BY sequence", conversationID)
	return texts
}

// Intent is a stored intent of any kind, its payloads as stored.
type Intent struct {
	Kind     string
	Resolved bool
	// Payloads are the request and result as stored, JSON or protobuf.
	Payloads [][]byte
}

// Intents returns a conversation's intents of every kind, in no particular order.
func Intents(t *testing.T, store *sessionstore.Store, conversationID string) []Intent {
	t.Helper()
	var intents []Intent
	postgres.Scan(t, store.DB(), func(rows *sql.Rows) error {
		var intent Intent
		var requestJSON, resultJSON, requestProto, resultProto []byte
		if err := rows.Scan(&intent.Kind, &requestJSON, &resultJSON, &requestProto, &resultProto); err != nil {
			return err
		}
		intent.Resolved = resultJSON != nil || resultProto != nil
		intent.Payloads = [][]byte{requestJSON, resultJSON, requestProto, resultProto}
		intents = append(intents, intent)
		return nil
	}, "SELECT effect_kind, request_json::text, result_json::text, request_proto, result_proto FROM sampler_intent WHERE conversation_id=$1", conversationID)
	return intents
}

// LiveCell reports whether a conversation has a live JavaScript cell.
func LiveCell(t *testing.T, store *sessionstore.Store, conversationID string) bool {
	t.Helper()
	var live bool
	if err := store.DB().QueryRowContext(t.Context(), "SELECT EXISTS(SELECT 1 FROM sampler_cell WHERE conversation_id=$1 AND status='live')", conversationID).Scan(&live); err != nil {
		t.Fatal(err)
	}
	return live
}

// CellToolExecutionKinds returns the effect kinds that ran inside cells for the model's tool call callID.
func CellToolExecutionKinds(t *testing.T, store *sessionstore.Store, conversationID, callID string) sets.Set[string] {
	t.Helper()
	kinds := sets.New[string]()
	postgres.Scan(t, store.DB(), func(rows *sql.Rows) error {
		var kind string
		if err := rows.Scan(&kind); err != nil {
			return err
		}
		kinds.Insert(kind)
		return nil
	}, "SELECT effect_kind FROM sampler_tool_execution WHERE conversation_id=$1 AND call_id=$2 AND cell_id IS NOT NULL", conversationID, []byte(callID))
	return kinds
}
