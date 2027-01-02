package sessionstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executionstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executorintent"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/outputbuffer"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

func (s *Store) RegisterProcess(ctx context.Context, owner Owner, processID string, tty bool) error {
	if processID == "" {
		return protocol.ErrInvalid
	}
	return s.transaction(ctx, "sampler.register_process", func(ctx context.Context, tx *sql.Tx) error {
		if _, err := lockOwnerHeader(ctx, tx, owner); err != nil {
			return err
		}
		return s.pgError(sqlcdb.New(tx).InsertProcess(ctx, sqlcdb.InsertProcessParams{
			ProcessID: processID, ConversationID: owner.ConversationID, Generation: int32(owner.Generation), Tty: tty,
		}))
	})
}

// RegisterModelProcess records a model-visible process under a unified exec session number. It
// returns ErrConflict while another unreleased process of the conversation holds that number; the
// number is released when its process is recorded as exited.
func (s *Store) RegisterModelProcess(ctx context.Context, owner Owner, processID string, sessionID int, tty bool) error {
	if processID == "" {
		return protocol.ErrInvalid
	}
	return s.transaction(ctx, "sampler.register_model_process", func(ctx context.Context, tx *sql.Tx) error {
		if _, err := lockOwnerHeader(ctx, tx, owner); err != nil {
			return err
		}
		return s.pgError(sqlcdb.New(tx).InsertProcess(ctx, sqlcdb.InsertProcessParams{
			ProcessID: processID, ConversationID: owner.ConversationID, Generation: int32(owner.Generation), Tty: tty,
			ModelSessionID: nullInt(&sessionID),
		}))
	})
}

func (s *Store) Process(ctx context.Context, owner Owner, processID string) (*RemoteProcess, error) {
	var process *RemoteProcess
	err := s.transaction(ctx, "sampler.process", func(ctx context.Context, tx *sql.Tx) error {
		if _, err := lockOwnerHeader(ctx, tx, owner); err != nil {
			return err
		}
		var err error
		process, err = processResult(sqlcdb.New(tx).GetProcess(ctx, processID, owner.ConversationID))
		if errors.Is(err, sql.ErrNoRows) {
			return protocol.ErrMissing
		}
		return err
	})
	return process, err
}

// ProcessByModelSession resolves an unreleased model-facing session number.
func (s *Store) ProcessByModelSession(ctx context.Context, owner Owner, sessionID int) (*RemoteProcess, error) {
	var process *RemoteProcess
	err := s.transaction(ctx, "sampler.process_by_model_session", func(ctx context.Context, tx *sql.Tx) error {
		if _, err := lockOwnerHeader(ctx, tx, owner); err != nil {
			return err
		}
		var err error
		process, err = processResult(sqlcdb.New(tx).ProcessByModelSession(ctx, owner.ConversationID, int32(sessionID)))
		if errors.Is(err, sql.ErrNoRows) {
			return protocol.ErrMissing
		}
		return err
	})
	return process, err
}

// CLEANUP(added 2027-01-02): Use sqlcdb.SamplerProcess once the migration
// drops sampler_process.environment_uid and sqlc generates one shared row.
func processResult(row struct {
	ID             string
	ConversationID string
	Generation     int32
	AfterSeq       sql.NullInt32
	Status         string
	Tty            bool
	ExitCode       sql.NullInt32
	BufferedOutput []byte
	ModelSessionID sql.NullInt32
	OmittedBytes   int64
}, err error,
) (*RemoteProcess, error) {
	if err != nil {
		return nil, err
	}
	status, err := executionstate.ParseProcessStatus(row.Status)
	if err != nil {
		return nil, err
	}
	process := RemoteProcess{
		ID: row.ID, ConversationID: row.ConversationID, Generation: int(row.Generation), Status: status, TTY: row.Tty,
		ExitCode: optionalInt(row.ExitCode), BufferedOutput: row.BufferedOutput, OmittedBytes: int(row.OmittedBytes),
		ModelSessionID: optionalInt(row.ModelSessionID),
	}
	if row.AfterSeq.Valid {
		value := uint64(row.AfterSeq.Int32)
		process.AfterSequence = &value
	}
	return &process, nil
}

func optionalInt(value sql.NullInt32) *int {
	if !value.Valid {
		return nil
	}
	result := int(value.Int32)
	return &result
}

func nullInt(value *int) sql.NullInt32 {
	if value == nil {
		return sql.NullInt32{}
	}
	return sql.NullInt32{Int32: int32(*value), Valid: true}
}

func nullSequence(value *uint64) sql.NullInt32 {
	if value == nil {
		return sql.NullInt32{}
	}
	return sql.NullInt32{Int32: int32(*value), Valid: true}
}

func updateProcess(ctx context.Context, tx *sql.Tx, owner Owner, process *RemoteProcess) error {
	return sqlcdb.New(tx).UpdateProcess(ctx, sqlcdb.UpdateProcessParams{
		AfterSeq: nullSequence(process.AfterSequence), Status: string(process.Status), ExitCode: nullInt(process.ExitCode),
		BufferedOutput: process.BufferedOutput, OmittedBytes: int64(process.OmittedBytes),
		ProcessID: process.ID, ConversationID: owner.ConversationID,
	})
}

func lockOwnedProcess(ctx context.Context, tx *sql.Tx, owner Owner, processID string) (*Conversation, *RemoteProcess, error) {
	conversation, err := lockOwnerHeader(ctx, tx, owner)
	if err != nil {
		return nil, nil, err
	}
	process, err := processResult(sqlcdb.New(tx).LockProcess(ctx, processID, owner.ConversationID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, protocol.ErrMissing
	}
	return conversation, process, err
}

func (s *Store) ProcessResult(ctx context.Context, owner Owner, processID string, afterSequence *uint64, status executionstate.ProcessStatus, exitCode *int, consumeOutput bool) error {
	if !status.Valid() {
		return protocol.ErrInvalid
	}
	return s.transaction(ctx, "sampler.process_result", func(ctx context.Context, tx *sql.Tx) error {
		conversation, process, err := lockOwnedProcess(ctx, tx, owner, processID)
		if err != nil {
			return err
		}
		// Consuming an observed terminal result is local; it remains readable after takeover.
		if process.Generation != owner.Generation && !(consumeOutput && process.Status == executionstate.ProcessExitedUnread && status == executionstate.ProcessExited) {
			return &LostOwnershipError{Reason: "process belongs to another owner generation"}
		}
		process.AfterSequence, process.Status, process.ExitCode = afterSequence, status, exitCode
		if consumeOutput {
			process.BufferedOutput, process.OmittedBytes = nil, 0
		}
		if err := updateProcess(ctx, tx, owner, process); err != nil {
			return err
		}
		session, err := sessionForConversation(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		payload := map[string]any{"after_seq": afterSequence, "exit_code": exitCode}
		return s.recordEvidence(ctx, tx, conversation, session, processID, eventpb.ExecutionProgress_KIND_PROCESS, processPhase(status), payload)
	})
}

// AbandonProcess stops scheduling a remote handle whose remote outcome is unknown while
// retaining every observed byte and exit code for inspection. It never records a remote exit.
func (s *Store) AbandonProcess(ctx context.Context, owner Owner, processID string, afterSequence *uint64, output *outputbuffer.Buffer, remoteOutcome executorintent.Outcome, executorSessionID string) error {
	if remoteOutcome != executorintent.Outcome_OUTCOME_UNKNOWN && remoteOutcome != executorintent.Outcome_OUTCOME_NOT_DISPATCHED {
		return protocol.ErrInvalid
	}
	return s.transaction(ctx, "sampler.abandon_process", func(ctx context.Context, tx *sql.Tx) error {
		conversation, process, err := lockOwnedProcess(ctx, tx, owner, processID)
		if err != nil {
			return err
		}
		if process.Generation != owner.Generation {
			return &LostOwnershipError{Reason: "process belongs to another owner generation"}
		}
		if process.Status == executionstate.ProcessAbandoned {
			// Session retirement can abandon this handle while its caller still holds newer
			// observed output. Retain that snapshot without reviving the handle or regressing
			// a cursor already recorded by another settlement.
			if output == nil || process.AfterSequence != nil && (afterSequence == nil || *afterSequence < *process.AfterSequence) {
				return nil
			}
		}
		if process.Status == executionstate.ProcessExited {
			return protocol.ErrPrecondition
		}
		if afterSequence == nil {
			afterSequence = process.AfterSequence
		}
		buffered, omitted := process.BufferedOutput, process.OmittedBytes
		if output != nil {
			buffered, omitted = output.RetainedBytes(), output.OmittedBytes()
		}
		abandoned := *process
		abandoned.AfterSequence, abandoned.Status, abandoned.BufferedOutput, abandoned.OmittedBytes =
			afterSequence, executionstate.ProcessAbandoned, buffered, omitted
		if err := updateProcess(ctx, tx, owner, &abandoned); err != nil {
			return err
		}
		session, err := sessionForConversation(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		return s.recordEvidence(ctx, tx, conversation, session, processID, eventpb.ExecutionProgress_KIND_PROCESS, eventpb.ExecutionProgress_PHASE_ABANDONED, map[string]any{
			"after_seq": afterSequence, "exit_code": process.ExitCode, "remote_outcome": remoteOutcome.String(),
			"automatic_replay": false, "buffered_bytes": len(buffered), "omitted_bytes": omitted,
			"executor_session_id": executorSessionID,
		})
	})
}

func (s *Store) RetainProcessOutput(ctx context.Context, owner Owner, processID string, afterSequence uint64, output []byte, exited bool, exitCode *int) error {
	return s.transaction(ctx, "sampler.retain_process_output", func(ctx context.Context, tx *sql.Tx) error {
		conversation, process, err := lockOwnedProcess(ctx, tx, owner, processID)
		if err != nil {
			return err
		}
		if process.Generation != owner.Generation {
			return &LostOwnershipError{Reason: "process belongs to another owner generation"}
		}
		// Unread output keeps its head and tail, as upstream's pending buffer does.
		buffer, err := outputbuffer.Restore(outputbuffer.MaxBytes, process.BufferedOutput, process.OmittedBytes)
		if err != nil {
			return err
		}
		buffer.Append(output)
		status := process.Status
		if exited {
			status = executionstate.ProcessExitedUnread
		}
		process.AfterSequence, process.Status, process.ExitCode = &afterSequence, status, exitCode
		process.BufferedOutput, process.OmittedBytes = buffer.RetainedBytes(), buffer.OmittedBytes()
		if err := updateProcess(ctx, tx, owner, process); err != nil {
			return err
		}
		session, err := sessionForConversation(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		payload := map[string]any{"after_seq": afterSequence, "exit_code": exitCode, "unread_bytes": buffer.TotalBytes()}
		return s.recordEvidence(ctx, tx, conversation, session, processID, eventpb.ExecutionProgress_KIND_PROCESS, processPhase(status), payload)
	})
}

func (s *Store) CellResult(ctx context.Context, owner Owner, cellID string, status executionstate.CellStatus) error {
	if cellID == "" || !status.Valid() {
		return protocol.ErrInvalid
	}
	return s.transaction(ctx, "sampler.cell_result", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwnerHeader(ctx, tx, owner)
		if err != nil {
			return err
		}
		if err := sqlcdb.New(tx).UpsertCell(ctx, sqlcdb.UpsertCellParams{
			CellID: cellID, ConversationID: owner.ConversationID, Generation: int32(owner.Generation), Status: string(status),
		}); err != nil {
			return err
		}
		if err := linkCellToToolCall(ctx, tx, owner, cellID); err != nil {
			return err
		}
		session, err := sessionForConversation(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		return s.recordEvidence(ctx, tx, conversation, session, cellID, eventpb.ExecutionProgress_KIND_CELL, cellPhase(status), map[string]any{})
	})
}

func (s *Store) ExecutionState(ctx context.Context, owner Owner) (*ExecutionState, error) {
	var state *ExecutionState
	err := s.transaction(ctx, "sampler.execution_state", func(ctx context.Context, tx *sql.Tx) error {
		if _, err := lockOwnerHeader(ctx, tx, owner); err != nil {
			return err
		}
		var err error
		state, err = readExecutionState(ctx, tx, owner.ConversationID)
		return err
	})
	return state, err
}

// The caller holds the conversation owner lock.
func readExecutionState(ctx context.Context, tx *sql.Tx, conversationID string) (*ExecutionState, error) {
	q := sqlcdb.New(tx)
	state := &ExecutionState{}
	processes, err := q.SnapshotProcesses(ctx, conversationID)
	if err != nil {
		return nil, err
	}
	for _, row := range processes {
		status, err := executionstate.ParseProcessStatus(row.Status)
		if err != nil {
			return nil, err
		}
		state.Processes = append(state.Processes, ExecutionProcess{
			ID: row.ID, Status: status, TTY: row.Tty, ExitCode: optionalInt(row.ExitCode), ModelSessionID: optionalInt(row.ModelSessionID),
		})
	}
	cells, err := q.LiveCells(ctx, conversationID)
	if err != nil {
		return nil, err
	}
	for _, row := range cells {
		status, err := executionstate.ParseCellStatus(row.Status)
		if err != nil {
			return nil, err
		}
		state.Cells = append(state.Cells, LiveCell{ID: row.ID, ConversationID: row.ConversationID, Generation: int(row.Generation), Status: status})
	}
	return state, nil
}

// LiveWork counts the handles and intents that a successor on another host would block on.
type LiveWork struct {
	LiveCells         int
	LiveProcesses     int
	UnresolvedIntents int
	// Pending reports an unresolved provider, compaction or cell intent pointer.
	Pending bool
}

// KeepsOwner reports whether a draining owner must keep serving: an effect in flight always, a
// live cell or process handle only while the turn that can settle it is active.
func (w LiveWork) KeepsOwner(turnActive bool) bool {
	return w.UnresolvedIntents > 0 || w.Pending || turnActive && (w.LiveCells > 0 || w.LiveProcesses > 0)
}

func (s *Store) LiveWork(ctx context.Context, owner Owner) (LiveWork, error) {
	var work LiveWork
	err := s.transaction(ctx, "sampler.live_work", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwnerHeader(ctx, tx, owner)
		if err != nil {
			return err
		}
		counts, err := sqlcdb.New(tx).LiveWork(ctx, conversation.ID)
		work = LiveWork{
			LiveCells: int(counts.LiveCells), LiveProcesses: int(counts.LiveProcesses), UnresolvedIntents: int(counts.UnresolvedIntents),
			Pending: conversation.Pending != nil,
		}
		return err
	})
	return work, err
}

func (s *Store) CheckLiveCells(ctx context.Context, owner Owner, runtimeAvailable bool) error {
	state, err := s.ExecutionState(ctx, owner)
	if err != nil {
		return err
	}
	for _, cell := range state.Cells {
		if !runtimeAvailable || cell.Generation != owner.Generation {
			return &protocol.UnknownEffectError{Reason: "live JavaScript cell lost its host; automatic replay and V8 recovery are unsafe"}
		}
	}
	return nil
}

func (s *Store) RequestInterrupt(ctx context.Context, conversationID string, generation int) (string, error) {
	id := uuid.NewString()
	err := s.transaction(ctx, "sampler.request_interrupt", func(ctx context.Context, tx *sql.Tx) error {
		q := sqlcdb.New(tx)
		locked, err := q.LockConversation(ctx, conversationID)
		conversation, err := conversationResult(sqlcdb.GetConversationRow(locked), err)
		if errors.Is(err, sql.ErrNoRows) {
			return protocol.ErrMissing
		}
		if err != nil {
			return err
		}
		active, err := q.ConversationOwnerActive(ctx, int32(generation), conversationID)
		if err != nil {
			return err
		}
		if !active || conversation.Owner == nil {
			return &LostOwnershipError{Reason: "interrupt target is not the active owner generation"}
		}
		return q.InsertInterrupt(ctx, id, conversationID, int32(generation))
	})
	return id, err
}

func pendingInterrupts(ctx context.Context, tx *sql.Tx, owner Owner) ([]string, error) {
	return sqlcdb.New(tx).PendingInterrupts(ctx, owner.ConversationID, int32(owner.Generation))
}

func (s *Store) PendingInterrupts(ctx context.Context, owner Owner) ([]string, error) {
	var ids []string
	err := s.transaction(ctx, "sampler.pending_interrupts", func(ctx context.Context, tx *sql.Tx) error {
		if err := fenceOwner(ctx, tx, owner); err != nil {
			return err
		}
		var err error
		ids, err = pendingInterrupts(ctx, tx, owner)
		return err
	})
	return ids, err
}

func (s *Store) AcknowledgeInterrupt(ctx context.Context, owner Owner, requestIDs []string, result *intentrecord.InterruptResult) error {
	if len(requestIDs) == 0 || result == nil {
		return protocol.ErrInvalid
	}
	cleanupComplete := result.CleanupComplete
	applied, err := proto.MarshalOptions{Deterministic: true}.Marshal(&intentrecord.TurnInterruptResult{
		Outcome: &intentrecord.TurnInterruptResult_Applied{Applied: result},
	})
	if err != nil {
		return err
	}
	return s.transaction(ctx, "sampler.acknowledge_interrupt", func(ctx context.Context, tx *sql.Tx) error {
		lock := lockOwnerHeader
		if cleanupComplete {
			lock = lockOwnerWithContextRefs
		}
		conversation, err := lock(ctx, tx, owner)
		if err != nil {
			return err
		}
		session, err := sessionForConversation(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		// A user interrupt ends the current command's retry chain. Keep its attempt
		// ancestry and failure evidence, but never leave transient retry work runnable.
		q := sqlcdb.New(tx)
		if session.ActiveCommand != nil {
			if err := q.SuppressCommandRetries(ctx, conversation.ID, *session.ActiveCommand); err != nil {
				return err
			}
		}
		for _, requestID := range requestIDs {
			rowsAffected, err := q.SetInterruptResult(ctx, sqlcdb.SetInterruptResultParams{
				Result: applied, InterruptID: requestID, ConversationID: owner.ConversationID, Generation: int32(owner.Generation),
			})
			if err != nil {
				return err
			}
			if rowsAffected != 1 {
				return protocol.ErrMissing
			}
		}
		activeCall := ""
		if conversation.Pending != nil {
			pendingID := conversation.Pending.ID
			intent, err := intentFor(ctx, tx, pendingID)
			if err != nil {
				return err
			}
			activeCall = intent.CallID
			interrupted := &intentrecord.Interrupted{Turn: result}
			switch intent.Kind {
			case IntentSampling, IntentCompaction:
				err = writeProviderIntentResult(ctx, tx, pendingID, &intentrecord.ProviderResult{
					Outcome: &intentrecord.ProviderResult_Interrupted{Interrupted: interrupted},
				}, true)
			case IntentCell:
				err = setIntentResult(ctx, tx, pendingID, &intentrecord.CellResult{Outcome: &intentrecord.CellResult_Interrupted{Interrupted: interrupted}})
			case IntentInterrupt:
				err = setIntentResult(ctx, tx, pendingID, result)
			default:
				err = fmt.Errorf("pending intent %s has kind %s", pendingID, intent.Kind)
			}
			if err != nil {
				return err
			}
			if intent.Kind == IntentSampling {
				if err := deleteSamplingRecoveryProjection(ctx, tx, pendingID); err != nil {
					return err
				}
			}
			if cleanupComplete {
				conversation.Pending = nil
			}
		} else if !cleanupComplete {
			id := uuid.NewString()
			requestWire, err := proto.Marshal(&intentrecord.InterruptRequest{InterruptIds: requestIDs})
			if err != nil {
				return err
			}
			resultWire, err := proto.Marshal(result)
			if err != nil {
				return err
			}
			if err := q.InsertInterruptIntent(ctx, sqlcdb.InsertInterruptIntentParams{
				IntentID: id, ConversationID: conversation.ID, Generation: int32(owner.Generation), Request: requestWire, Result: resultWire,
			}); err != nil {
				return err
			}
			conversation.Pending = &PendingIntent{ID: id, Kind: PendingIntentInterrupt}
		}
		if cleanupComplete {
			if err := loadConversationItems(ctx, tx, conversation); err != nil {
				return err
			}
			if _, err := settlePendingCalls(conversation, func(call protocol.ToolInvocation) string {
				if call.CallID == activeCall {
					return "Interrupted by user. Partial effects may have occurred."
				}
				return "Not started because user interrupted the turn."
			}); err != nil {
				return err
			}
			unresolved, err := q.UnresolvedIntents(ctx, conversation.ID, int32(owner.Generation))
			if err != nil {
				return err
			}
			for _, intent := range unresolved {
				if conversation.Pending != nil && intent.ID == conversation.Pending.ID {
					continue
				}
				if intent.EffectKind == nil {
					return fmt.Errorf("intent %s has no effect kind", intent.ID)
				}
				kind := IntentKind(*intent.EffectKind)
				interrupted, err := interruptedResult(kind)
				if err != nil {
					return err
				}
				if err := settleIntent(ctx, tx, intent.ID, kind, interrupted); err != nil {
					return err
				}
				if kind == IntentSampling {
					if err := deleteSamplingRecoveryProjection(ctx, tx, intent.ID); err != nil {
						return err
					}
				}
			}
		}
		conversation.Stopped = true
		if err := s.persistConversationAfterStatusChange(ctx, tx, conversation); err != nil {
			return err
		}
		return s.recordEvidence(ctx, tx, conversation, session, requestIDs[0], eventpb.ExecutionProgress_KIND_INTERRUPT, eventpb.ExecutionProgress_PHASE_RESULT, result)
	})
}

func (s *Store) AppendInput(ctx context.Context, owner Owner, prompt string) error {
	return s.transaction(ctx, "sampler.append_input", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwner(ctx, tx, owner)
		if err != nil {
			return err
		}
		if conversation.Pending != nil {
			return &protocol.UnknownEffectError{Reason: "unresolved intent blocks new input; automatic replay is unsafe"}
		}
		if err := conversation.apply(func(state protocol.Context) error {
			return state.AppendUser([]protocol.ContentPart{{Type: "input_text", Text: prompt}}, protocol.RecordOrigin{})
		}); err != nil {
			return err
		}
		conversation.Stopped = false
		return s.updateConversation(ctx, tx, conversation)
	})
}

func checkInterrupt(ctx context.Context, tx *sql.Tx, owner Owner) error {
	pending, err := sqlcdb.New(tx).HasPendingInterrupt(ctx, owner.ConversationID, int32(owner.Generation))
	if err != nil || !pending {
		return err
	}
	return InterruptPendingError{}
}

func hasLiveCell(ctx context.Context, tx *sql.Tx, conversationID string) (bool, error) {
	return sqlcdb.New(tx).HasLiveCell(ctx, conversationID)
}

func hasLiveProcess(ctx context.Context, tx *sql.Tx, conversationID string) (bool, error) {
	return sqlcdb.New(tx).HasLiveProcess(ctx, conversationID)
}
