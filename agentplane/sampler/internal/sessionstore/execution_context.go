package sessionstore

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/content"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/conversationstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executionstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

type modelExecutionSnapshot struct {
	Cells     []modelCell    `json:"cells"`
	Processes []modelProcess `json:"processes"`
}
type (
	modelCell struct {
		CellID string                    `json:"cell_id"`
		Status executionstate.CellStatus `json:"status"`
	}
	modelProcess struct {
		SessionID int                          `json:"session_id"`
		Status    executionstate.ProcessStatus `json:"status"`
		TTY       bool                         `json:"tty"`
		ExitCode  *int                         `json:"exit_code"`
	}
)

// modelSnapshot renders a stored snapshot as the model and the content store see it.
func modelSnapshot(stored *conversationstate.ExecutionSnapshot) *modelExecutionSnapshot {
	snapshot := &modelExecutionSnapshot{Cells: []modelCell{}, Processes: []modelProcess{}}
	for _, cell := range stored.GetCells() {
		snapshot.Cells = append(snapshot.Cells, modelCell{CellID: cell.GetCellId(), Status: executionstate.CellStatus(cell.GetStatus())})
	}
	for _, process := range stored.GetProcesses() {
		rendered := modelProcess{
			SessionID: int(process.GetSessionId()), Status: executionstate.ProcessStatus(process.GetStatus()), TTY: process.GetTty(),
		}
		if process.ExitCode != nil {
			rendered.ExitCode = new(int(process.GetExitCode()))
		}
		snapshot.Processes = append(snapshot.Processes, rendered)
	}
	return snapshot
}

// appendExecutionSnapshot records the handles at compaction commit in the replacement
// context. An empty snapshot is meaningful here: a summary can mention retired handles.
func appendExecutionSnapshot(objects content.ContentWriter, conversation *Conversation, native protocol.Context, state *ExecutionState) error {
	stored := &conversationstate.ExecutionSnapshot{}
	for _, cell := range state.Cells {
		stored.Cells = append(stored.Cells, &conversationstate.ExecutionSnapshot_Cell{CellId: cell.ID, Status: string(cell.Status)})
	}
	for _, process := range state.Processes {
		if process.ModelSessionID != nil {
			entry := &conversationstate.ExecutionSnapshot_Process{
				SessionId: int64(*process.ModelSessionID), Status: string(process.Status), Tty: process.TTY,
			}
			if process.ExitCode != nil {
				entry.ExitCode = new(int32(*process.ExitCode))
			}
			stored.Processes = append(stored.Processes, entry)
		}
	}
	slices.SortFunc(stored.Cells, func(a, b *conversationstate.ExecutionSnapshot_Cell) int {
		return strings.Compare(a.GetCellId(), b.GetCellId())
	})
	slices.SortFunc(stored.Processes, func(a, b *conversationstate.ExecutionSnapshot_Process) int {
		return cmp.Compare(a.GetSessionId(), b.GetSessionId())
	})
	snapshot := *modelSnapshot(stored)
	sourceID, err := putRecordObject(objects, ExecutionSnapshotObject{
		ConversationID: conversation.ID, modelExecutionSnapshot: snapshot,
	})
	if err != nil {
		return err
	}
	origin := protocol.RecordOrigin{Kind: protocol.RecordOriginExecutionSnapshot, ObjectID: sourceID}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	if err := native.AppendNotice([]protocol.ContentPart{{Type: "input_text", Text: "Active execution handles: " + string(raw)}}, origin); err != nil {
		return err
	}
	// The context's control keeps the snapshot, so a provider request's source pin covers it.
	conversation.executionSnapshots[native] = stored
	return nil
}
