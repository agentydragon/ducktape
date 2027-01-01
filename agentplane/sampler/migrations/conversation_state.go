package migrations

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/conversationstate"
	"google.golang.org/protobuf/proto"
)

// legacyEnvironmentContext and legacyContextControl are the JSON that migration 90 converts.
type legacyEnvironmentContext struct {
	Cwd         string  `json:"cwd"`
	Shell       *string `json:"shell"`
	CurrentDate string  `json:"current_date"`
}

type legacyContextControl struct {
	Boundary *struct {
		Head         string   `json:"head"`
		Count        int64    `json:"count"`
		TurnComplete bool     `json:"turn_complete"`
		LateCalls    []string `json:"late_calls"`
	} `json:"boundary"`
	PendingEffort     *string                  `json:"pending_effort"`
	ExecutionSnapshot *legacyExecutionSnapshot `json:"execution_snapshot"`
	SettledHead       string                   `json:"settled_head"`
}

type legacyExecutionSnapshot struct {
	Cells []struct {
		CellID string `json:"cell_id"`
		Status string `json:"status"`
	} `json:"cells"`
	Processes []struct {
		SessionID int64  `json:"session_id"`
		Status    string `json:"status"`
		TTY       bool   `json:"tty"`
		ExitCode  *int32 `json:"exit_code"`
	} `json:"processes"`
}

type convertedConversation struct {
	id                              string
	environment, transcript, active []byte
}

// convertConversationState fills the binary columns migration 89 added from each conversation's JSON.
// Absent JSON stays absent, except that a transcript control is always stored.
func convertConversationState(ctx context.Context, tx *sql.Tx) error {
	conversions, err := readConversationState(ctx, tx)
	if err != nil {
		return err
	}
	for _, c := range conversions {
		if _, err := tx.ExecContext(ctx, `UPDATE sampler_conversation
			SET environment_context_proto = $2, transcript_control_proto = $3, active_control_proto = $4 WHERE id = $1`,
			c.id, c.environment, c.transcript, c.active); err != nil {
			return err
		}
	}
	return nil
}

func readConversationState(ctx context.Context, tx *sql.Tx) ([]convertedConversation, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, environment_context::text, transcript_control::text, active_control::text
		FROM sampler_conversation`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var conversions []convertedConversation
	for rows.Next() {
		var c convertedConversation
		var environment, transcript, active sql.NullString
		if err := rows.Scan(&c.id, &environment, &transcript, &active); err != nil {
			return nil, err
		}
		if c.environment, err = convertEnvironmentContext(environment); err != nil {
			return nil, fmt.Errorf("convert sampler conversation %s: %w", c.id, err)
		}
		if c.transcript, err = convertContextControl(transcript); err != nil {
			return nil, fmt.Errorf("convert sampler conversation %s: %w", c.id, err)
		}
		if c.transcript == nil {
			c.transcript = []byte{}
		}
		if c.active, err = convertContextControl(active); err != nil {
			return nil, fmt.Errorf("convert sampler conversation %s: %w", c.id, err)
		}
		conversions = append(conversions, c)
	}
	return conversions, rows.Err()
}

func decodeStrict(wire string, value any) error {
	decoder := json.NewDecoder(strings.NewReader(wire))
	decoder.DisallowUnknownFields()
	return decoder.Decode(value)
}

func convertEnvironmentContext(wire sql.NullString) ([]byte, error) {
	if !wire.Valid || wire.String == "null" {
		return nil, nil
	}
	var legacy legacyEnvironmentContext
	if err := decodeStrict(wire.String, &legacy); err != nil {
		return nil, fmt.Errorf("environment context: %w", err)
	}
	return proto.MarshalOptions{}.MarshalAppend([]byte{}, &conversationstate.EnvironmentContext{
		Cwd: legacy.Cwd, Shell: legacy.Shell, CurrentDate: legacy.CurrentDate,
	})
}

func convertContextControl(wire sql.NullString) ([]byte, error) {
	if !wire.Valid || wire.String == "null" {
		return nil, nil
	}
	var legacy legacyContextControl
	if err := decodeStrict(wire.String, &legacy); err != nil {
		return nil, fmt.Errorf("context control: %w", err)
	}
	control := &conversationstate.ContextControl{
		PendingEffort: legacy.PendingEffort, ExecutionSnapshot: legacy.ExecutionSnapshot.proto(), SettledHead: legacy.SettledHead,
	}
	if b := legacy.Boundary; b != nil {
		control.Boundary = &conversationstate.TranscriptBoundary{
			Head: b.Head, Count: b.Count, TurnComplete: b.TurnComplete, LateCalls: b.LateCalls,
		}
	}
	return proto.MarshalOptions{}.MarshalAppend([]byte{}, control)
}

func (snapshot *legacyExecutionSnapshot) proto() *conversationstate.ExecutionSnapshot {
	if snapshot == nil {
		return nil
	}
	stored := &conversationstate.ExecutionSnapshot{}
	for _, cell := range snapshot.Cells {
		stored.Cells = append(stored.Cells, &conversationstate.ExecutionSnapshot_Cell{CellId: cell.CellID, Status: cell.Status})
	}
	for _, process := range snapshot.Processes {
		stored.Processes = append(stored.Processes, &conversationstate.ExecutionSnapshot_Process{
			SessionId: process.SessionID, Status: process.Status, Tty: process.TTY, ExitCode: process.ExitCode,
		})
	}
	return stored
}
