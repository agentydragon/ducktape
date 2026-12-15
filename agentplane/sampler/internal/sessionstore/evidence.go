package sessionstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/httpbody"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executionstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/google/uuid"
)

const BoundaryBytes = httpbody.MaxBytes

func (s *Store) ProtocolEvent(ctx context.Context, owner Owner, operationID string, kind eventpb.ExecutionProgress_Kind,
	phase eventpb.ExecutionProgress_Phase, payload map[string]any,
) error {
	var timing samplermetrics.SendTiming
	timing.Start = time.Now()
	err := s.transactionWithTiming(ctx, "sampler.protocol_event", &timing.Flushed, nil, func(ctx context.Context, tx *sql.Tx) error {
		timing.Begun = time.Now()
		conversation, err := lockOwnerHeader(ctx, tx, owner)
		if err != nil {
			return err
		}
		timing.OwnerLocked = time.Now()
		session, err := sessionForConversation(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		timing.SessionLocked = time.Now()
		err = s.recordEvidence(ctx, tx, conversation, session, operationID, kind, phase, payload)
		timing.Encoded = time.Now()
		return err
	})
	if kind == eventpb.ExecutionProgress_KIND_JAVASCRIPT && phase == eventpb.ExecutionProgress_PHASE_SEND {
		timing.Finished = time.Now()
		samplermetrics.JavaScriptSendJournal(ctx, payload, timing.Finished.Sub(timing.Start), err)
		if err == nil {
			timing.Record(ctx, payload)
		}
	}
	return err
}

func sessionForConversation(ctx context.Context, tx *sql.Tx, conversationID string) (*Session, error) {
	if err := flushPendingJournalBeforeConversationRead(ctx, tx, conversationID); err != nil {
		return nil, err
	}
	session, err := scanSession(tx.QueryRowContext(ctx, `SELECT id,conversation_id,COALESCE(service_spiffe_id,account_uid),configuration,model,effort,source_id,cursor,
		active_turn,active_command,workspace_prepared,setup_state,setup_started,blocked,blocked_reason FROM sampler_session WHERE conversation_id=$1 FOR UPDATE`, conversationID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, protocol.ErrMissing
	}
	return session, err
}

func (s *Store) recordEvidence(ctx context.Context, tx *sql.Tx, conversation *Conversation, session *Session,
	operationID string, kind eventpb.ExecutionProgress_Kind, phase eventpb.ExecutionProgress_Phase, payload any,
) error {
	_, err := s.recordEvidenceWithSources(ctx, tx, conversation, session, operationID, kind, phase, payload)
	return err
}

// boundaryPayload preserves arbitrary provider bytes, including partial UTF-8
// sequences, directly in the protobuf bytes field. Other evidence stays JSON.
func boundaryPayload(payload any) ([]byte, string, error) {
	switch wire := payload.(type) {
	case protocol.WireBytes:
		return wire.Bytes, "application/octet-stream", nil
	case *protocol.WireBytes:
		return wire.Bytes, "application/octet-stream", nil
	default:
		encoded, err := marshal(payload)
		return []byte(encoded), "application/json", err
	}
}

func (s *Store) recordEvidenceWithSources(ctx context.Context, tx *sql.Tx, conversation *Conversation, session *Session,
	operationID string, kind eventpb.ExecutionProgress_Kind, phase eventpb.ExecutionProgress_Phase, payload any,
) ([]uint64, error) {
	if (kind == eventpb.ExecutionProgress_KIND_CELL || kind == eventpb.ExecutionProgress_KIND_SAMPLING) && (phase == eventpb.ExecutionProgress_PHASE_DISPATCH || phase == eventpb.ExecutionProgress_PHASE_RESULT) {
		samplermetrics.Boundary(ctx, operationID, kind == eventpb.ExecutionProgress_KIND_SAMPLING, phase == eventpb.ExecutionProgress_PHASE_RESULT)
	}
	parent := ""
	payloadMap, isMap := payload.(map[string]any)
	if cellID, ok := payloadMap["cell_id"]; isMap && ok && cellID != nil && fmt.Sprint(cellID) != "" {
		parent = fmt.Sprint(cellID)
	} else if conversation.Pending != nil && (kind == eventpb.ExecutionProgress_KIND_JAVASCRIPT || kind == eventpb.ExecutionProgress_KIND_EXECUTOR || kind == eventpb.ExecutionProgress_KIND_TOOL) {
		parent = conversation.Pending.ID
	} else if session.ActiveTurn != nil {
		parent = *session.ActiveTurn
	}

	encoded, mediaType, err := boundaryPayload(payload)
	if err != nil {
		return nil, err
	}
	count := (len(encoded) + BoundaryBytes - 1) / BoundaryBytes
	if count == 0 {
		count = 1
	}
	recordID := uuid.NewString()
	sources := make([]uint64, 0, count)
	for index := 0; index < count; index++ {
		start, end := index*BoundaryBytes, (index+1)*BoundaryBytes
		if end > len(encoded) {
			end = len(encoded)
		}
		fragment := encoded[start:end]
		boundary := &eventpb.BoundaryRecord{
			Boundary: boundaryName(kind.String(), "KIND_"), Direction: boundaryName(phase.String(), "PHASE_"), Payload: fragment,
			MediaType: mediaType, CorrelationId: operationID, ParentId: parent,
			RecordId: recordID, FragmentIndex: uint32(index), FragmentCount: uint32(count),
		}
		// Only raw provider reads are disposable. Parsed observations and request recipes
		// remain in their original form, including when they share a block with a read.
		var storedFragment []byte
		if s.httpBodyReleaseTarget != "" && kind == eventpb.ExecutionProgress_KIND_PROVIDER_WIRE && phase == eventpb.ExecutionProgress_PHASE_RECEIVED {
			digest := sha256.Sum256(fragment)
			boundary.HttpBodySha256, boundary.Payload = digest[:], nil
			storedFragment, err = httpbody.Encode(fragment)
			if err != nil {
				return nil, err
			}
		}
		entry, err := s.appendEvent(ctx, tx, session, &eventpb.Event{Observation: &eventpb.Event_BoundaryRecord{BoundaryRecord: boundary}})
		if err != nil {
			return nil, err
		}
		if boundary.HttpBodySha256 != nil {
			if _, err := tx.ExecContext(ctx, `INSERT INTO sampler_http_body(session_id,sequence,destination,payload,payload_format,original_bytes)
				VALUES($1,$2,$3,$4,$5,$6)`, session.ID, entry.GetCursor(), s.httpBodyReleaseTarget, storedFragment, httpbody.Zstd, len(fragment)); err != nil {
				return nil, err
			}
		}
		sources = append(sources, entry.GetOrigin().GetSequence())
	}
	if _, err := s.appendEvent(ctx, tx, session, &eventpb.Event{
		SourceSequences: sources,
		Observation: &eventpb.Event_ExecutionProgress{ExecutionProgress: &eventpb.ExecutionProgress{
			OperationId: operationID, ParentId: parent, Kind: kind, Phase: phase,
		}},
	}); err != nil {
		return nil, err
	}

	if result, ok := payload.(cellResult); ok && kind == eventpb.ExecutionProgress_KIND_CELL && phase == eventpb.ExecutionProgress_PHASE_RESULT {
		succeeded := result.Success == nil || *result.Success
		if err := s.appendToolCompletion(ctx, tx, session, result.CallID, result.Output, succeeded, sources); err != nil {
			return nil, err
		}
	}
	return sources, nil
}

func (s *Store) appendToolCompletion(ctx context.Context, tx *sql.Tx, session *Session, callID string, output []protocol.ContentPart, succeeded bool, sources []uint64) error {
	encoded, err := json.Marshal(output)
	if err != nil {
		return err
	}
	tool := &eventpb.ToolResult{Output: protocol.DisplayText(string(encoded)), Succeeded: succeeded}
	_, err = s.appendEvent(ctx, tx, session, &eventpb.Event{
		SourceSequences: sources,
		Observation: &eventpb.Event_ItemCompleted{ItemCompleted: &eventpb.ItemCompleted{
			ItemId: callID, Outcome: &eventpb.ItemCompleted_Tool{Tool: tool},
		}},
	})
	return err
}

// boundaryName is the BoundaryRecord spelling of a progress kind or phase: its lowercased value name.
func boundaryName(valueName, prefix string) string {
	return strings.ToLower(strings.TrimPrefix(valueName, prefix))
}

func (kind IntentKind) progressKind() eventpb.ExecutionProgress_Kind {
	switch kind {
	case IntentCell:
		return eventpb.ExecutionProgress_KIND_CELL
	case IntentSampling:
		return eventpb.ExecutionProgress_KIND_SAMPLING
	case IntentCompaction:
		return eventpb.ExecutionProgress_KIND_COMPACTION
	case IntentInterrupt:
		return eventpb.ExecutionProgress_KIND_INTERRUPT
	case IntentTool:
		return eventpb.ExecutionProgress_KIND_TOOL
	case IntentExecutor:
		return eventpb.ExecutionProgress_KIND_EXECUTOR
	case IntentInterruptProcess:
		return eventpb.ExecutionProgress_KIND_INTERRUPT_PROCESS
	default:
		panic(fmt.Sprintf("unvalidated intent kind %q", string(kind)))
	}
}

func processPhase(status executionstate.ProcessStatus) eventpb.ExecutionProgress_Phase {
	switch status {
	case executionstate.ProcessStarting:
		return eventpb.ExecutionProgress_PHASE_STARTING
	case executionstate.ProcessRunning:
		return eventpb.ExecutionProgress_PHASE_RUNNING
	case executionstate.ProcessExited:
		return eventpb.ExecutionProgress_PHASE_EXITED
	case executionstate.ProcessExitedUnread:
		return eventpb.ExecutionProgress_PHASE_EXITED_UNREAD
	case executionstate.ProcessAbandoned:
		return eventpb.ExecutionProgress_PHASE_ABANDONED
	case executionstate.ProcessUnknown:
		return eventpb.ExecutionProgress_PHASE_UNKNOWN
	default:
		panic(fmt.Sprintf("unvalidated process status %q", string(status)))
	}
}

func cellPhase(status executionstate.CellStatus) eventpb.ExecutionProgress_Phase {
	switch status {
	case executionstate.CellLive:
		return eventpb.ExecutionProgress_PHASE_LIVE
	case executionstate.CellCompleted:
		return eventpb.ExecutionProgress_PHASE_COMPLETED
	case executionstate.CellTerminated:
		return eventpb.ExecutionProgress_PHASE_TERMINATED
	case executionstate.CellAbandoned:
		return eventpb.ExecutionProgress_PHASE_ABANDONED
	default:
		panic(fmt.Sprintf("unvalidated cell status %q", string(status)))
	}
}
