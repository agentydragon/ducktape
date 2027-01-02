package sessionstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

// Commands need the conversation's context references as well as the fenced Session.
func lockCommandSession(ctx context.Context, tx *sql.Tx, owner Owner, sessionID string) (*Conversation, *Session, error) {
	conversation, err := lockOwnerWithContextRefs(ctx, tx, owner)
	if err != nil {
		return nil, nil, err
	}
	session, err := lockSessionForConversation(ctx, tx, sessionID, conversation.ID)
	return conversation, session, err
}

func (s *Store) NextCommand(ctx context.Context, owner Owner, sessionID string) (*Command, error) {
	var next *Command
	var started *Conversation
	err := s.transaction(ctx, "sampler.next_command", func(ctx context.Context, tx *sql.Tx) error {
		conversation, session, err := lockCommandSession(ctx, tx, owner, sessionID)
		if err != nil {
			return err
		}
		if session.Blocked {
			return protocol.ErrPrecondition
		}
		if session.ActiveCommand != nil {
			if err := s.ensureTurnInterrupt(ctx, tx, owner, session); err != nil {
				return err
			}
			next, err = commandFor(ctx, tx, sessionID, *session.ActiveCommand)
			return err
		}
		row, err := sqlcdb.New(tx).NextAcceptedCommand(ctx, sessionID, acceptedOutcome)
		next, err = commandResult(sqlcdb.GetCommandRow(row), err)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		payload := &commandpb.Command{}
		if err := proto.Unmarshal(next.Payload, payload); err != nil {
			return err
		}
		// Polls, active commands, interrupts of ended turns and compaction starts don't use the transcript.
		// A model change reads it to check for unfinished work.
		changesContext := payload.GetSubmitInput() != nil || payload.GetChangeReasoningEffort() != nil
		if changesContext || payload.GetChangeModel() != nil {
			if err := loadConversationItems(ctx, tx, conversation); err != nil {
				return err
			}
		}
		switch {
		case payload.GetSubmitInput() != nil:
			if conversation.Pending != nil {
				return &protocol.UnknownEffectError{Reason: "unresolved intent blocks queued input; automatic replay is unsafe"}
			}
			// Codex records environment updates before the turn's user input.
			objects := newContentDB(ctx, tx)
			if err := s.recordEnvironmentContext(objects, conversation, session, false); err != nil {
				return err
			}
			if err := objects.Save(); err != nil {
				return err
			}
			input := userInput{commandID: next.ID, text: payload.GetSubmitInput().GetText()}
			if err := conversation.appendUserCommand(input.commandID, input.text); err != nil {
				return err
			}
			conversation.Stopped = false
			started = conversation
			session.ActiveTurn = &next.ID
			session.ActiveCommand = &next.ID
			if _, err := s.appendEvent(ctx, tx, session, input.confirmation(next.ID)); err != nil {
				return err
			}
			if _, err := s.appendEvent(ctx, tx, session, &eventpb.Event{Observation: &eventpb.Event_TurnStarted{
				TurnStarted: &eventpb.TurnStarted{TurnId: next.ID, Model: session.Model},
			}}); err != nil {
				return err
			}
		case payload.GetChangeModel() != nil:
			// Admission checks settled work only for an idle Session; a change queued behind other
			// work is checked here, when it applies.
			if !conversation.SettledForModelChange() {
				next.Outcome = samplerpb.CommandOutcome_COMMAND_OUTCOME_FAILED
				reason := "cannot change model while the conversation has unfinished work"
				if err := setCommandOutcome(ctx, tx, sessionID, next.ID, next.Outcome, &reason); err != nil {
					return err
				}
				if _, err := s.appendEvent(ctx, tx, session, &eventpb.Event{Observation: &eventpb.Event_CommandFailed{
					CommandFailed: &eventpb.CommandFailed{CommandId: next.ID, Reason: reason},
				}}); err != nil {
					return err
				}
				break
			}
			next.Outcome = samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED
			if err := s.applyModelChange(ctx, tx, session, next.ID, payload.GetChangeModel().GetModel()); err != nil {
				return err
			}
		case payload.GetChangeReasoningEffort() != nil:
			next.Outcome = samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED
			if err := s.applyEffortChange(ctx, tx, conversation, session, next.ID, payload.GetChangeReasoningEffort().GetEffort()); err != nil {
				return err
			}
		case payload.GetInterruptTurn() != nil:
			next.Outcome = samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED
			if err := setCommandOutcome(ctx, tx, sessionID, next.ID, next.Outcome, nil); err != nil {
				return err
			}
			if _, err := s.appendEvent(ctx, tx, session, &eventpb.Event{Observation: &eventpb.Event_CommandNoop{
				CommandNoop: &eventpb.CommandNoop{CommandId: next.ID, Reason: "target turn has ended"},
			}}); err != nil {
				return err
			}
		case payload.GetCompact() != nil:
			session.ActiveCommand = &next.ID
		default:
			return protocol.ErrInvalid
		}
		if changesContext {
			if err := s.updateConversation(ctx, tx, conversation); err != nil {
				return err
			}
		}
		return persistSession(ctx, tx, session)
	})
	if err == nil && started != nil {
		publishTurnCheckpoint(ctx, started, "input")
	}
	return next, err
}

type userInput struct {
	commandID string
	text      string
}

func (input userInput) confirmation(turnID string) *eventpb.Event {
	return &eventpb.Event{Observation: &eventpb.Event_HarnessUserMessageConfirmed{
		HarnessUserMessageConfirmed: &eventpb.HarnessUserMessageConfirmed{
			HarnessMessageId: input.commandID, Text: input.text, OriginCommandIds: []string{input.commandID}, TurnId: turnID,
		},
	}}
}

// steeringCommand is a queued command that joins the active input turn: user input, or a model or reasoning
// effort change.
type steeringCommand struct {
	id      string
	payload *commandpb.Command
}

func steers(payload *commandpb.Command) bool {
	return payload.GetSubmitInput() != nil || payload.GetChangeModel() != nil || payload.GetChangeReasoningEffort() != nil
}

// steeringCommands returns the queued SubmitInput, ChangeModel and ChangeReasoningEffort commands at the head
// of the session's queue, in admission order, that can join its active input turn. Other queued commands keep
// their order: commands admitted after one wait for a later turn. A pending interrupt of the turn takes
// precedence.
func steeringCommands(ctx context.Context, tx *sql.Tx, conversation *Conversation, session *Session) ([]steeringCommand, error) {
	if session.ActiveTurn == nil || session.ActiveCommand == nil || *session.ActiveCommand != *session.ActiveTurn {
		return nil, nil
	}
	interrupting, err := sqlcdb.New(tx).TurnInterruptPending(ctx, conversation.ID, int32(conversation.Generation), *session.ActiveTurn)
	if err != nil || interrupting {
		return nil, err
	}
	queued, err := lockAcceptedCommands(ctx, tx, session.ID)
	if err != nil {
		return nil, err
	}
	var commands []steeringCommand
	for _, command := range queued {
		if command.ID == *session.ActiveCommand {
			continue
		}
		payload := &commandpb.Command{}
		if err := proto.Unmarshal(command.Payload, payload); err != nil {
			return nil, err
		}
		if !steers(payload) {
			break
		}
		commands = append(commands, steeringCommand{id: command.ID, payload: payload})
	}
	return commands, nil
}

// HasSteeringInput snapshots the live owner, active turn, pending interrupt and queued commands in one
// statement, and reports whether the steering commands at the head of the queue include input. A running
// cell's unresolved intent does not hide input, so foreground observation can yield; a model or effort
// change alone gives the model nothing new to read. The result is advisory; DrainSteeringCommands rechecks
// and applies under the write lock.
func (s *Store) HasSteeringInput(ctx context.Context, owner Owner, sessionID string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	lease, err := owner.lease()
	if err != nil {
		return false, err
	}
	snapshot, err := sqlcdb.New(s.db).SteeringSnapshot(ctx, sqlcdb.SteeringSnapshotParams{
		Holder: lease.Holder.String(), Generation: int32(lease.Generation), SessionID: sessionID, AcceptedOutcome: acceptedOutcome,
		ConversationID: owner.ConversationID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return false, &LostOwnershipError{Reason: "conversation no longer exists"}
	}
	if err != nil {
		return false, err
	}
	if !snapshot.OwnerActive {
		return false, &LostOwnershipError{}
	}
	if !snapshot.SessionExists {
		return false, protocol.ErrMissing
	}
	for _, wire := range snapshot.Payloads {
		payload := &commandpb.Command{}
		if err := proto.Unmarshal(wire, payload); err != nil {
			return false, err
		}
		if !steers(payload) {
			break
		}
		if payload.GetSubmitInput() != nil {
			return true, nil
		}
	}
	return false, nil
}

// DrainSteeringCommands applies the queued steering commands to the active turn: it records user input and
// switches the model and reasoning effort for the turn's next step.
//
// Codex rust-v0.162.1 core/src/session/turn.rs run_turn: input submitted while a turn runs is
// pending input, recorded at the start of the next sampling step; pending input also keeps a turn
// that would otherwise end sampling.
func (s *Store) DrainSteeringCommands(ctx context.Context, owner Owner, sessionID string) (bool, error) {
	var updated *Conversation
	var applied bool
	err := s.transaction(ctx, "sampler.drain_steering_commands", func(ctx context.Context, tx *sql.Tx) error {
		conversation, session, err := lockCommandSession(ctx, tx, owner, sessionID)
		if err != nil {
			return err
		}
		// Steering joins only at a step boundary, never between an intent and its outcome.
		if conversation.Pending != nil {
			return nil
		}
		commands, err := steeringCommands(ctx, tx, conversation, session)
		if err != nil || len(commands) == 0 {
			return err
		}
		if err := loadConversationItems(ctx, tx, conversation); err != nil {
			return err
		}
		for _, command := range commands {
			if model := command.payload.GetChangeModel(); model != nil {
				// An unsettled change waits for NextCommand, which fails it if the work is still unfinished.
				if !conversation.SettledForModelChange() {
					break
				}
				if err := s.applyModelChange(ctx, tx, session, command.id, model.GetModel()); err != nil {
					return err
				}
				applied = true
				continue
			}
			if effort := command.payload.GetChangeReasoningEffort(); effort != nil {
				// A turn that would end here has no next step; NextCommand applies the change after it.
				if conversation.TurnComplete() {
					break
				}
				if err := s.applyEffortChange(ctx, tx, conversation, session, command.id, effort.GetEffort()); err != nil {
					return err
				}
				applied = true
				updated = conversation
				continue
			}
			input := userInput{commandID: command.id, text: command.payload.GetSubmitInput().GetText()}
			if err := conversation.appendUserCommand(input.commandID, input.text); err != nil {
				return err
			}
			if err := setCommandOutcome(ctx, tx, sessionID, input.commandID, samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED, nil); err != nil {
				return err
			}
			if _, err := s.appendEvent(ctx, tx, session, input.confirmation(*session.ActiveTurn)); err != nil {
				return err
			}
			applied = true
			updated = conversation
		}
		if !applied {
			return nil
		}
		if updated != nil {
			if err := s.updateConversation(ctx, tx, conversation); err != nil {
				return err
			}
		}
		return persistSession(ctx, tx, session)
	})
	if err != nil {
		return false, err
	}
	if updated != nil {
		publishTurnCheckpoint(ctx, updated, "steering")
	}
	return applied, nil
}

// applyEffortChange sets the Session's reasoning effort and records the change in its context, for routes
// that carry effort in messages.
func (s *Store) applyEffortChange(ctx context.Context, tx *sql.Tx, conversation *Conversation, session *Session, commandID, effort string) error {
	previous := session.Effort
	session.Effort = effort
	providerEffort := samplersettings.ProviderEffort(s.models[session.Model], effort)
	if err := conversation.apply(func(state protocol.Context) error { return state.ChangeEffort(providerEffort) }); err != nil {
		return err
	}
	if err := setCommandOutcome(ctx, tx, session.ID, commandID, samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED, nil); err != nil {
		return err
	}
	_, err := s.appendEvent(ctx, tx, session, &eventpb.Event{Observation: &eventpb.Event_ReasoningEffortChanged{
		ReasoningEffortChanged: &eventpb.ReasoningEffortChanged{CommandId: commandID, PreviousEffort: previous, Effort: effort},
	}})
	return err
}

// applyModelChange switches the Session's model for its next provider request.
func (s *Store) applyModelChange(ctx context.Context, tx *sql.Tx, session *Session, commandID, model string) error {
	previous := session.Model
	session.Model = model
	if err := setCommandOutcome(ctx, tx, session.ID, commandID, samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED, nil); err != nil {
		return err
	}
	_, err := s.appendEvent(ctx, tx, session, &eventpb.Event{Observation: &eventpb.Event_ModelChanged{
		ModelChanged: &eventpb.ModelChanged{CommandId: commandID, PreviousModel: previous, Model: model},
	}})
	return err
}

const acceptedOutcome = int32(samplerpb.CommandOutcome_COMMAND_OUTCOME_ACCEPTED)

// lockAcceptedCommands locks the Session's accepted commands in admission order.
func lockAcceptedCommands(ctx context.Context, tx *sql.Tx, sessionID string) ([]*Command, error) {
	rows, err := sqlcdb.New(tx).LockAcceptedCommands(ctx, sessionID, acceptedOutcome)
	if err != nil {
		return nil, err
	}
	var commands []*Command
	for _, row := range rows {
		command, _ := commandResult(sqlcdb.GetCommandRow(row), nil)
		commands = append(commands, command)
	}
	return commands, nil
}

func commandResult(row sqlcdb.GetCommandRow, err error) (*Command, error) {
	if err != nil {
		return nil, err
	}
	return &Command{ID: row.ID, Payload: row.Payload, Outcome: samplerpb.CommandOutcome(row.Outcome)}, nil
}

func (s *Store) ensureTurnInterrupt(ctx context.Context, tx *sql.Tx, owner Owner, session *Session) error {
	if session.ActiveTurn == nil {
		return nil
	}
	q := sqlcdb.New(tx)
	payloads, err := q.AcceptedCommandPayloads(ctx, session.ID, acceptedOutcome)
	if err != nil {
		return err
	}
	found := false
	for _, raw := range payloads {
		candidate := &commandpb.Command{}
		if err := proto.Unmarshal(raw, candidate); err != nil {
			return err
		}
		if interrupt := candidate.GetInterruptTurn(); interrupt != nil && interrupt.GetTurnId() == *session.ActiveTurn {
			found = true
			break
		}
	}
	if !found {
		return nil
	}
	pending, err := q.TurnInterruptPending(ctx, owner.ConversationID, int32(owner.Generation), *session.ActiveTurn)
	if err != nil || pending {
		return err
	}
	return q.InsertTurnInterrupt(ctx, sqlcdb.InsertTurnInterruptParams{
		InterruptID: uuid.NewString(), ConversationID: owner.ConversationID, Generation: int32(owner.Generation), TurnID: *session.ActiveTurn,
	})
}

func (s *Store) FinishCommand(ctx context.Context, owner Owner, sessionID, commandID string, result TurnResult) error {
	if !result.finishesCommand() {
		return fmt.Errorf("%w: turn result %q does not finish a command", protocol.ErrInvalid, result)
	}
	return s.transaction(ctx, "sampler.finish_command", func(ctx context.Context, tx *sql.Tx) error {
		conversation, session, err := lockCommandSession(ctx, tx, owner, sessionID)
		if err != nil {
			return err
		}
		accepted, err := commandAccepted(ctx, tx, sessionID, commandID)
		if err != nil || !accepted {
			return err
		}
		if result == TurnEffectsUnknown && (session.Blocked || session.ActiveCommand == nil || *session.ActiveCommand != commandID) {
			return protocol.ErrPrecondition
		}
		session.ActiveCommand = nil
		// Codex records pending turn input when a turn finishes and clears it when the turn aborts.
		recorded, err := s.settleNotifications(ctx, tx, conversation, session, result == TurnDone)
		if err != nil {
			return err
		}
		outcome := result.Outcome()
		if err := setCommandOutcome(ctx, tx, sessionID, commandID, outcome, nil); err != nil {
			return err
		}
		session.Blocked = false
		if result == TurnEffectsUnknown {
			recovered, err := s.recoverExecution(ctx, tx, conversation, session, true)
			if err != nil {
				return err
			}
			session.Blocked = !recovered
			recorded = recorded || recovered
		}
		session.BlockedReason = nil
		if session.Blocked {
			reason, err := blockedReason(ctx, tx, conversation, "the command ended with an unknown effect outcome")
			if err != nil {
				return err
			}
			session.BlockedReason = &reason
		}
		if session.ActiveTurn != nil && *session.ActiveTurn == commandID {
			if err := settleTurnInterrupts(ctx, tx, session, result); err != nil {
				return err
			}
			interrupts, err := acceptedInterruptIDsForTurn(ctx, tx, sessionID, commandID)
			if err != nil {
				return err
			}
			interruptID := ""
			for _, id := range interrupts {
				if err := setCommandOutcome(ctx, tx, sessionID, id, outcome, nil); err != nil {
					return err
				}
				if result == TurnDone {
					if _, err := s.appendEvent(ctx, tx, session, &eventpb.Event{Observation: &eventpb.Event_CommandNoop{
						CommandNoop: &eventpb.CommandNoop{CommandId: id, Reason: "turn completed before interrupt was applied"},
					}}); err != nil {
						return err
					}
				} else {
					interruptID = id
				}
			}
			turnStatus := eventpb.TurnStatus_TURN_STATUS_INTERRUPTED
			if result == TurnDone {
				turnStatus = eventpb.TurnStatus_TURN_STATUS_COMPLETED
				if session.awaitingNativeRecoveryTurn {
					if err := sqlcdb.New(tx).CountSuccessfulRecoveryTurn(ctx); err != nil {
						return err
					}
					session.awaitingNativeRecoveryTurn = false
				}
			}
			if _, err := s.appendEvent(ctx, tx, session, &eventpb.Event{Observation: &eventpb.Event_TurnCompleted{
				TurnCompleted: &eventpb.TurnCompleted{TurnId: commandID, Status: turnStatus, InterruptedByCommandId: interruptID},
			}}); err != nil {
				return err
			}
			session.ActiveTurn = nil
		} else if err := s.appendProgress(ctx, tx, session, &eventpb.ExecutionProgress{OperationId: commandID, Kind: eventpb.ExecutionProgress_KIND_COMMAND, Phase: eventpb.ExecutionProgress_PHASE_COMPLETED}); err != nil {
			return err
		}
		if session.Blocked {
			if err := s.blockQueue(ctx, tx, session, *session.BlockedReason); err != nil {
				return err
			}
		}
		if recorded {
			if err := s.persistRecoveryConversation(ctx, tx, conversation); err != nil {
				return err
			}
		}
		return persistSession(ctx, tx, session)
	})
}

// acceptedInterruptIDsForTurn locks the Session's accepted commands and returns
// matching IDs in admission order. It closes the result set before callers update those rows.
func acceptedInterruptIDsForTurn(ctx context.Context, tx *sql.Tx, sessionID, turnID string) ([]string, error) {
	commands, err := lockAcceptedCommands(ctx, tx, sessionID)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, command := range commands {
		payload := &commandpb.Command{}
		if err := proto.Unmarshal(command.Payload, payload); err != nil {
			return nil, err
		}
		if interrupt := payload.GetInterruptTurn(); interrupt != nil && interrupt.GetTurnId() == turnID {
			ids = append(ids, command.ID)
		}
	}
	return ids, nil
}

func settleTurnInterrupts(ctx context.Context, tx *sql.Tx, session *Session, result TurnResult) error {
	if session.ActiveTurn == nil {
		return nil
	}
	ended, ok := endedTurnResults[result]
	if !ok {
		return fmt.Errorf("turn result %q does not end a turn", result)
	}
	wire, err := proto.Marshal(&intentrecord.TurnInterruptResult{Outcome: &intentrecord.TurnInterruptResult_TargetTurnEnded{TargetTurnEnded: ended}})
	if err != nil {
		return err
	}
	return sqlcdb.New(tx).SettleTurnInterrupts(ctx, wire, session.ConversationID, *session.ActiveTurn)
}

var endedTurnResults = map[TurnResult]intentrecord.TurnResult{
	TurnDone:           intentrecord.TurnResult_TURN_RESULT_DONE,
	TurnInterrupted:    intentrecord.TurnResult_TURN_RESULT_INTERRUPTED,
	TurnEffectsUnknown: intentrecord.TurnResult_TURN_RESULT_EFFECTS_UNKNOWN,
	TurnCompact:        intentrecord.TurnResult_TURN_RESULT_COMPACT,
	TurnFailed:         intentrecord.TurnResult_TURN_RESULT_FAILED,
}

func (s *Store) blockQueue(ctx context.Context, tx *sql.Tx, session *Session, reason string) error {
	queued, err := lockAcceptedCommands(ctx, tx, session.ID)
	if err != nil {
		return err
	}
	for _, command := range queued {
		payload := &commandpb.Command{}
		if err := proto.Unmarshal(command.Payload, payload); err != nil {
			return err
		}
		outcome := samplerpb.CommandOutcome_COMMAND_OUTCOME_FAILED
		if payload.GetInterruptTurn() != nil {
			outcome = samplerpb.CommandOutcome_COMMAND_OUTCOME_UNKNOWN
		}
		if err := setCommandOutcome(ctx, tx, session.ID, command.ID, outcome, &reason); err != nil {
			return err
		}
		if _, err := s.appendEvent(ctx, tx, session, &eventpb.Event{Observation: &eventpb.Event_CommandFailed{
			CommandFailed: &eventpb.CommandFailed{CommandId: command.ID, Reason: reason},
		}}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) FailExecution(ctx context.Context, owner Owner, sessionID string, commandID *string, failure error) (err error) {
	defer func() {
		recordRecoveryOperationFailure(ctx, samplermetrics.FailExecution, err)
	}()
	return s.transaction(ctx, "sampler.fail_execution", func(ctx context.Context, tx *sql.Tx) error {
		conversation, session, err := lockCommandSession(ctx, tx, owner, sessionID)
		if err != nil {
			return err
		}
		if commandID == nil {
			// execute can fail before NextCommand returns the durable active command (for
			// example, while reconciling a lost code host during successor startup).
			// Settle that command from Session state so an already-confirmed input is not
			// failed again by blockQueue.
			commandID = session.ActiveCommand
		}
		return s.settleFailure(ctx, tx, conversation, session, commandID, failure)
	})
}

// blockingCause is shared by retained recovery prose and HarnessHost's typed status.
// Its precedence is part of the Session status contract.
type blockingCause struct {
	kind       string
	id         string
	intentKind string
}

func findBlockingCause(ctx context.Context, tx *sql.Tx, conversation *Conversation) (blockingCause, error) {
	if conversation.Pending != nil {
		return blockingCause{kind: "intent", id: conversation.Pending.ID, intentKind: string(conversation.Pending.Kind)}, nil
	}
	q := sqlcdb.New(tx)
	intent, err := q.FirstUnresolvedIntent(ctx, conversation.ID)
	if err == nil {
		return blockingCause{kind: "intent", id: intent.ID, intentKind: deref(intent.EffectKind)}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return blockingCause{}, err
	}
	id, err := q.FirstLiveCell(ctx, conversation.ID)
	if err == nil {
		return blockingCause{kind: "cell", id: id}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return blockingCause{}, err
	}
	id, err = q.FirstLiveProcess(ctx, conversation.ID)
	if err == nil {
		return blockingCause{kind: "process", id: id}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return blockingCause{}, err
	}
	return blockingCause{kind: "effects"}, nil
}

func blockedReason(ctx context.Context, tx *sql.Tx, conversation *Conversation, summary string) (string, error) {
	cause, err := findBlockingCause(ctx, tx, conversation)
	if err != nil {
		return "", err
	}
	description := "the execution ended before its external effects could be confirmed"
	switch cause.kind {
	case "intent":
		description = fmt.Sprintf("%s intent %s has an unresolved outcome", cause.intentKind, cause.id)
	case "cell":
		description = fmt.Sprintf("JavaScript cell %s has no live host", cause.id)
	case "process":
		description = fmt.Sprintf("executor process %s has no confirmed terminal result", cause.id)
	}
	return fmt.Sprintf("%s; session is blocked because %s. Inspect the linked boundary evidence and reconcile external effects before manual recovery. Automatic effect replay is disabled.", summary, description), nil
}

func (s *Store) settleFailure(ctx context.Context, tx *sql.Tx, conversation *Conversation, session *Session,
	commandID *string, failure error,
) error {
	if session.Blocked || (session.ActiveCommand != nil && (commandID == nil || *session.ActiveCommand != *commandID)) {
		return protocol.ErrPrecondition
	}
	var command *Command
	confirmedInput := false
	if commandID != nil {
		var err error
		command, err = commandFor(ctx, tx, session.ID, *commandID)
		if err != nil && !errors.Is(err, protocol.ErrMissing) {
			return err
		}
		if command != nil && command.Outcome != samplerpb.CommandOutcome_COMMAND_OUTCOME_ACCEPTED {
			return nil
		}
		if command != nil && session.ActiveTurn != nil && *session.ActiveTurn == command.ID {
			payload := &commandpb.Command{}
			if err := proto.Unmarshal(command.Payload, payload); err != nil {
				return err
			}
			confirmedInput = payload.GetSubmitInput() != nil
		}
	}
	unresolved, err := hasUnresolvedIntent(ctx, tx, conversation.ID, "")
	if err != nil {
		return err
	}
	liveCell, err := hasLiveCell(ctx, tx, conversation.ID)
	if err != nil {
		return err
	}
	liveProcess, err := hasLiveProcess(ctx, tx, conversation.ID)
	if err != nil {
		return err
	}
	var knownFailure *protocol.KnownFailureError
	known := errors.As(failure, &knownFailure) && knownFailure != nil
	// Preserve the command's unknown outcome even when recovery makes the
	// Session safe for new input. Provider-only failures use FailProviderCommand.
	uncertain := !known || conversation.Pending != nil || unresolved || liveCell || liveProcess
	session.Blocked = uncertain
	session.ActiveCommand = nil
	// Deviation: Codex records pending input after a failed turn; a failed turn here may still hold
	// an unresolved intent whose output must precede it, so queued notify() outputs are discarded.
	if _, err := s.settleNotifications(ctx, tx, conversation, session, false); err != nil {
		return err
	}
	reason := "execution stopped; inspect durable boundary evidence"
	if failure != nil {
		reason = protocol.DisplayText(failure.Error())
	}
	conversation.Stopped = true
	recovered := false
	if uncertain {
		recovered, err = s.recoverExecution(ctx, tx, conversation, session, false)
		if err != nil {
			return err
		}
		session.Blocked = !recovered
	}
	session.BlockedReason = nil
	if session.Blocked {
		reason, err = blockedReason(ctx, tx, conversation, reason)
		if err != nil {
			return err
		}
		session.BlockedReason = &reason
	}
	if command != nil {
		outcome := samplerpb.CommandOutcome_COMMAND_OUTCOME_FAILED
		if uncertain {
			outcome = samplerpb.CommandOutcome_COMMAND_OUTCOME_UNKNOWN
		}
		if err := setCommandOutcome(ctx, tx, session.ID, command.ID, outcome, &reason); err != nil {
			return err
		}
		// Confirmation already settles this command in History; retain only the sampler's run outcome.
		if !confirmedInput {
			if _, err := s.appendEvent(ctx, tx, session, &eventpb.Event{Observation: &eventpb.Event_CommandFailed{
				CommandFailed: &eventpb.CommandFailed{CommandId: command.ID, Reason: reason},
			}}); err != nil {
				return err
			}
		}
	}
	phase := eventpb.ExecutionProgress_PHASE_FAILED
	if session.Blocked {
		phase = eventpb.ExecutionProgress_PHASE_BLOCKED
	}
	if err := s.appendProgress(ctx, tx, session, &eventpb.ExecutionProgress{
		OperationId: session.ID, Kind: eventpb.ExecutionProgress_KIND_SESSION, Phase: phase,
		Detail: &eventpb.ExecutionProgress_SessionStopped_{SessionStopped: &eventpb.ExecutionProgress_SessionStopped{Reason: reason}},
	}); err != nil {
		return err
	}
	if session.ActiveTurn != nil {
		if err := settleTurnInterrupts(ctx, tx, session, TurnFailed); err != nil {
			return err
		}
		interrupts, err := acceptedInterruptIDsForTurn(ctx, tx, session.ID, *session.ActiveTurn)
		if err != nil {
			return err
		}
		for _, id := range interrupts {
			if err := setCommandOutcome(ctx, tx, session.ID, id, samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED, nil); err != nil {
				return err
			}
			if _, err := s.appendEvent(ctx, tx, session, &eventpb.Event{Observation: &eventpb.Event_CommandNoop{
				CommandNoop: &eventpb.CommandNoop{CommandId: id, Reason: "target turn failed"},
			}}); err != nil {
				return err
			}
		}
		if _, err := s.appendEvent(ctx, tx, session, &eventpb.Event{Observation: &eventpb.Event_TurnCompleted{
			TurnCompleted: &eventpb.TurnCompleted{TurnId: *session.ActiveTurn, Status: eventpb.TurnStatus_TURN_STATUS_FAILED, Error: reason},
		}}); err != nil {
			return err
		}
		session.ActiveTurn = nil
	}
	if session.Blocked {
		if err := s.blockQueue(ctx, tx, session, "session blocked by unresolved effects"); err != nil {
			return err
		}
	}
	persist := s.persistConversationAfterStatusChange
	if recovered {
		persist = s.persistRecoveryConversation
	}
	if err := persist(ctx, tx, conversation); err != nil {
		return err
	}
	return persistSession(ctx, tx, session)
}

func commandFor(ctx context.Context, tx *sql.Tx, sessionID, commandID string) (*Command, error) {
	command, err := commandResult(sqlcdb.New(tx).GetCommand(ctx, sessionID, commandID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, protocol.ErrMissing
	}
	return command, err
}

// An absent command is distinct from one that has already finished.
func commandAccepted(ctx context.Context, tx *sql.Tx, sessionID, commandID string) (bool, error) {
	outcome, err := sqlcdb.New(tx).CommandOutcome(ctx, sessionID, commandID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, protocol.ErrMissing
	}
	return outcome == acceptedOutcome, err
}

func setCommandOutcome(ctx context.Context, tx *sql.Tx, sessionID, commandID string, outcome samplerpb.CommandOutcome, reason *string) error {
	return sqlcdb.New(tx).SetCommandOutcome(ctx, sqlcdb.SetCommandOutcomeParams{
		Outcome: int32(outcome), FailureReason: nullString(reason), SessionID: sessionID, CommandID: commandID,
	})
}
