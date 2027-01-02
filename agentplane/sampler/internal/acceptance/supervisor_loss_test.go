package acceptance

import (
	"syscall"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

func TestCodeModeSupervisorLossSettlesCellAndKeepsSavedValues(t *testing.T) {
	h := newHarness(t)
	sessionID := h.createSession(t, t.TempDir())
	h.submitInput(t, sessionID, "recover-start", "Start the operation.")
	h.provider.next(t).respond(customToolCall("faulted-cell", "exec", `// @exec: {"yield_time_ms": 1}
await store("fixture-recovery-key", "retained");
text("output before loss");
await new Promise(() => {});`))
	exchange := h.provider.next(t)
	cell := runningCellID(t, exchange.toolOutput(t, "faulted-cell"))
	db := h.store.DB()
	eventually.Within(t, 10*time.Second, func() (bool, string) {
		return postgres.Count(t, db, `SELECT count(*) FROM code_mode_cell c JOIN code_mode_cell_event e USING (session_id, cell_id)
			WHERE c.session_id=$1 AND c.cell_id=$2 AND e.kind='output'`, sessionID, cell) > 0, "the worker did not publish output"
	})
	h.supervisor.stop(t, syscall.SIGKILL)
	// Advance the killed worker's lease; the wait must reconcile the lost claim.
	postgres.Exec(t, db, `UPDATE code_mode_cell SET lease_until=clock_timestamp() WHERE session_id=$1 AND cell_id=$2`, sessionID, cell)
	exchange.respond(functionCall(t, "wait-after-loss", "wait", map[string]any{"cell_id": cell, "yield_time_ms": 5000}))
	exchange = h.provider.next(t)
	assertCellOutput(t, exchange.toolOutput(t, "wait-after-loss"), "wait-after-loss", "Script interrupted: worker lost", "output before loss")

	h.supervisor.start(t)
	exchange.respond(customToolCall("check-durable-state", "exec", `text(await load("fixture-recovery-key"));`))
	exchange = h.provider.next(t)
	assertCellOutput(t, exchange.toolOutput(t, "check-durable-state"), "check-durable-state", "Script completed", "retained")
	exchange.respond(message(t, "continued after the supervisor restarted"))
	h.assertTurnCompleted(t, sessionID, "recover-start")
}
