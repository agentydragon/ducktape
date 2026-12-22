package sessionstore

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"

	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var (
	ErrSessionBlocked        = fmt.Errorf("session is blocked: %w", protocol.ErrPrecondition)
	ErrInterruptTurnInactive = fmt.Errorf("interrupt target is not the active turn: %w", protocol.ErrPrecondition)
	ErrInterruptOwnerMissing = fmt.Errorf("interrupt target has no sampler owner: %w", protocol.ErrPrecondition)
)

// AdmissionState holds the projected session and conversation header read under its admission lock.
// LoadConversation and ProviderRoutes are only valid during the validation callback.
type AdmissionState struct {
	Session           *Session
	Conversation      *Conversation
	HasQueuedCommands bool
	// InterimModels are the models the Session can sample on before this command applies: its applied
	// model, then each queued model change's.
	InterimModels    []string
	LoadConversation func() (*Conversation, error)
	ProviderRoutes   func() ([]ProviderRequest, error)
}

func (s *Store) Admit(ctx context.Context, id string, command *commandpb.Command, ownerKey string, validate func(AdmissionState) error) (*eventlogpb.EventEntry, error) {
	if command == nil || command.GetCommandId() == "" || ownerKey == "" {
		return nil, protocol.ErrInvalid
	}
	wire, err := proto.MarshalOptions{Deterministic: true}.Marshal(command)
	if err != nil {
		return nil, err
	}
	var admission *eventlogpb.EventEntry
	err = s.transaction(ctx, "sampler.admit", func(ctx context.Context, tx *sql.Tx) error {
		conversation, session, err := lockSessionHeader(ctx, tx, id)
		if err != nil {
			return err
		}
		if session.OwnerKey != ownerKey {
			return ErrForbidden
		}
		var payload []byte
		var sequence uint64
		var originSourceID string
		var admittedAt timestamppb.Timestamp
		err = tx.QueryRowContext(ctx, `SELECT payload,admission,admission_origin_source_id,admission_event_at_seconds,admission_event_at_nanos
			FROM sampler_command WHERE session_id=$1 AND id=$2`, id, command.CommandId).
			Scan(&payload, &sequence, &originSourceID, &admittedAt.Seconds, &admittedAt.Nanos)
		if err == nil {
			if !bytes.Equal(payload, wire) {
				return ErrConflict
			}
			admission, err = commandAdmissionEntry(payload, sequence, originSourceID, &admittedAt)
			if err != nil {
				return err
			}
			return notifyWork(ctx, tx)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if session.Blocked {
			return ErrSessionBlocked
		}
		if validate != nil {
			// Validate against the state after earlier commands, under the admission lock.
			projected := *session
			hasQueuedCommands := false
			interimModels := []string{session.Model}
			rows, err := tx.QueryContext(ctx, `SELECT payload FROM sampler_command
                WHERE session_id=$1 AND outcome=$2 ORDER BY admission`, id,
				int32(samplerpb.CommandOutcome_COMMAND_OUTCOME_ACCEPTED))
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				hasQueuedCommands = true
				var wire []byte
				if err := rows.Scan(&wire); err != nil {
					return err
				}
				queued := &commandpb.Command{}
				if err := proto.Unmarshal(wire, queued); err != nil {
					return err
				}
				if model := queued.GetChangeModel(); model != nil {
					projected.Model = model.GetModel()
					interimModels = append(interimModels, projected.Model)
				}
				if effort := queued.GetChangeReasoningEffort(); effort != nil {
					projected.Effort = effort.GetEffort()
				}
			}
			if err := rows.Err(); err != nil {
				return err
			}
			rows.Close()
			conversationLoaded := false
			loadConversation := func() (*Conversation, error) {
				if !conversationLoaded {
					if err := loadConversationItems(ctx, tx, conversation); err != nil {
						return nil, err
					}
					conversationLoaded = true
				}
				return conversation, nil
			}
			if err := validate(AdmissionState{
				Session:           &projected,
				Conversation:      conversation,
				HasQueuedCommands: hasQueuedCommands,
				InterimModels:     interimModels,
				LoadConversation:  loadConversation,
				ProviderRoutes: func() ([]ProviderRequest, error) {
					return providerRoutes(ctx, tx, conversation.ID)
				},
			}); err != nil {
				return err
			}
		}
		if interrupt := command.GetInterruptTurn(); interrupt != nil {
			if session.ActiveTurn == nil || *session.ActiveTurn != interrupt.GetTurnId() {
				return ErrInterruptTurnInactive
			}
			if conversation.Owner == nil {
				return ErrInterruptOwnerMissing
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO sampler_interrupt(id,conversation_id,generation,target_turn)
				VALUES($1,$2,$3,$4)`, uuid.New(), conversation.ID, conversation.Generation, interrupt.GetTurnId()); err != nil {
				return err
			}
		}
		admission, err = s.appendEvent(ctx, tx, session, &eventpb.Event{Observation: &eventpb.Event_CommandAdmitted{
			CommandAdmitted: &eventpb.CommandAdmitted{Command: command},
		}})
		if err != nil {
			return err
		}
		eventTime := admission.GetEvent().GetAt()
		_, err = tx.ExecContext(ctx, `INSERT INTO sampler_command(session_id,id,payload,admission,admission_origin_source_id,
			admission_event_at_seconds,admission_event_at_nanos,outcome,failure_reason)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,NULL)`, id, command.CommandId, wire, admission.Cursor,
			admission.GetOrigin().GetSourceId(), eventTime.GetSeconds(), eventTime.GetNanos(),
			int32(samplerpb.CommandOutcome_COMMAND_OUTCOME_ACCEPTED))
		if err != nil {
			return err
		}
		return notifyWork(ctx, tx)
	})
	return admission, err
}

// CommandStatus is the durable command admission and outcome read by Go callers.
type CommandStatus struct {
	Admission     *eventlogpb.EventEntry
	Outcome       samplerpb.CommandOutcome
	FailureReason string
}

func (s *Store) GetCommand(ctx context.Context, id, commandID string) (*CommandStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	var outcome int32
	var failure sql.NullString
	var payload []byte
	var sequence uint64
	var originSourceID string
	var admittedAt timestamppb.Timestamp
	if err := s.db.QueryRowContext(ctx, `SELECT payload,admission,admission_origin_source_id,admission_event_at_seconds,
		admission_event_at_nanos,outcome,failure_reason FROM sampler_command WHERE session_id=$1 AND id=$2`, id, commandID).
		Scan(&payload, &sequence, &originSourceID, &admittedAt.Seconds, &admittedAt.Nanos, &outcome, &failure); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, protocol.ErrMissing
		}
		return nil, err
	}
	entry, err := commandAdmissionEntry(payload, sequence, originSourceID, &admittedAt)
	if err != nil {
		return nil, err
	}
	response := &CommandStatus{Admission: entry, Outcome: samplerpb.CommandOutcome(outcome)}
	if failure.Valid {
		response.FailureReason = failure.String
	}
	return response, nil
}

// commandAdmissionEntry reconstructs the stable admission response from the indexed command row.
func commandAdmissionEntry(payload []byte, sequence uint64, originSourceID string, at *timestamppb.Timestamp) (*eventlogpb.EventEntry, error) {
	command := &commandpb.Command{}
	if err := proto.Unmarshal(payload, command); err != nil {
		return nil, fmt.Errorf("decode sampler command admission payload: %w", err)
	}
	if err := at.CheckValid(); err != nil {
		return nil, fmt.Errorf("invalid sampler command admission timestamp: %w", err)
	}
	return &eventlogpb.EventEntry{
		Cursor: sequence,
		Origin: &eventlogpb.EventOrigin{SourceId: originSourceID, Sequence: sequence},
		Event: &eventpb.Event{
			At:          at,
			Observation: &eventpb.Event_CommandAdmitted{CommandAdmitted: &eventpb.CommandAdmitted{Command: command}},
		},
	}, nil
}

// Checkpoint is the last snapshot whose entries and metadata completed export to target.
func (s *Store) Checkpoint(ctx context.Context, id, target string) (*uint64, error) {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	var cursor int64
	err := s.db.QueryRowContext(ctx, `SELECT cursor FROM sampler_export_checkpoint WHERE session_id=$1 AND destination=$2`, id, target).Scan(&cursor)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	value := uint64(cursor)
	return &value, nil
}

func (s *Store) CommitCheckpoint(ctx context.Context, id, target string, cursor uint64) error {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	_, err := s.db.ExecContext(ctx, `INSERT INTO sampler_export_checkpoint(session_id,destination,cursor) VALUES($1,$2,$3)
		ON CONFLICT(session_id,destination) DO UPDATE SET cursor=GREATEST(sampler_export_checkpoint.cursor,EXCLUDED.cursor)`, id, target, cursor)
	var violation *pq.Error
	if errors.As(err, &violation) && violation.Constraint == "sampler_export_checkpoint_session_id_fkey" && violation.Code == "23503" {
		return protocol.ErrMissing
	}
	return err
}
