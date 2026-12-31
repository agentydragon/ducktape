package sessionstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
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
		q := sqlcdb.New(tx)
		existing, err := q.CommandRecord(ctx, id, command.CommandId)
		if err == nil {
			admitted, err := commandAdmissionEntry(existing)
			if err != nil {
				return err
			}
			if !proto.Equal(admitted.GetEvent().GetCommandAdmitted().GetCommand(), command) {
				return ErrConflict
			}
			admission = admitted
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
			payloads, err := q.AcceptedCommandPayloads(ctx, id, acceptedOutcome)
			if err != nil {
				return err
			}
			for _, wire := range payloads {
				hasQueuedCommands = true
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
			if err := q.InsertTurnInterrupt(ctx, sqlcdb.InsertTurnInterruptParams{
				InterruptID: uuid.NewString(), ConversationID: conversation.ID, Generation: int32(conversation.Generation),
				TurnID: interrupt.GetTurnId(),
			}); err != nil {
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
		if err := q.InsertCommand(ctx, sqlcdb.InsertCommandParams{
			SessionID: id, CommandID: command.CommandId, Payload: wire, Admission: int32(admission.Cursor),
			OriginSourceID: admission.GetOrigin().GetSourceId(), EventAtSeconds: eventTime.GetSeconds(), EventAtNanos: eventTime.GetNanos(),
			Outcome: acceptedOutcome,
		}); err != nil {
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
	row, err := sqlcdb.New(s.db).CommandRecord(ctx, id, commandID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, protocol.ErrMissing
	}
	if err != nil {
		return nil, err
	}
	entry, err := commandAdmissionEntry(row)
	if err != nil {
		return nil, err
	}
	return &CommandStatus{Admission: entry, Outcome: samplerpb.CommandOutcome(row.Outcome), FailureReason: row.FailureReason.String}, nil
}

// commandAdmissionEntry reconstructs the stable admission response from the indexed command row.
func commandAdmissionEntry(row sqlcdb.CommandRecordRow) (*eventlogpb.EventEntry, error) {
	sequence, originSourceID := uint64(row.Admission), row.AdmissionOriginSourceID
	at := &timestamppb.Timestamp{Seconds: row.AdmissionEventAtSeconds, Nanos: row.AdmissionEventAtNanos}
	command := &commandpb.Command{}
	if err := proto.Unmarshal(row.Payload, command); err != nil {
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
	cursor, err := sqlcdb.New(s.db).ExportCheckpoint(ctx, id, target)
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
	err := sqlcdb.New(s.db).CommitExportCheckpoint(ctx, id, target, int32(cursor))
	var violation *pq.Error
	if errors.As(err, &violation) && violation.Constraint == "sampler_export_checkpoint_session_id_fkey" && violation.Code == "23503" {
		return protocol.ErrMissing
	}
	return err
}
