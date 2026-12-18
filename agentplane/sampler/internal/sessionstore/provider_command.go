package sessionstore

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"google.golang.org/protobuf/proto"
)

// FailProviderCommand settles a terminal provider-only failure while leaving unrelated live
// execution handles and the Session itself usable.
func (s *Store) FailProviderCommand(ctx context.Context, owner Owner, sessionID, commandID, intentID, reason string) error {
	reason = strings.TrimSpace(reason)
	if commandID == "" || intentID == "" || reason == "" || len(reason) > 4096 {
		return protocol.ErrInvalid
	}
	return s.transaction(ctx, "sampler.fail_provider_command", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwnerHeader(ctx, tx, owner)
		if err != nil {
			return err
		}
		session, err := lockProviderSession(ctx, tx, owner, sessionID)
		if err != nil {
			return err
		}
		if session == nil || session.ActiveCommand == nil || *session.ActiveCommand != commandID ||
			conversation.Pending != nil || conversation.Stopped || session.Blocked ||
			(session.ActiveTurn != nil && *session.ActiveTurn != commandID) {
			return protocol.ErrPrecondition
		}
		if err := checkInterrupt(ctx, tx, owner); err != nil {
			return err
		}
		command, err := commandFor(ctx, tx, session.ID, commandID)
		if err != nil {
			return err
		}
		if command.Outcome != samplerpb.CommandOutcome_COMMAND_OUTCOME_ACCEPTED {
			return protocol.ErrPrecondition
		}
		payload := &commandpb.Command{}
		if err := proto.Unmarshal(command.Payload, payload); err != nil {
			return err
		}
		if payload.GetSubmitInput() == nil && payload.GetCompact() == nil {
			return protocol.ErrPrecondition
		}
		confirmedInput := payload.GetSubmitInput() != nil
		if confirmedInput && session.ActiveTurn == nil {
			return protocol.ErrPrecondition
		}

		var status, failureClass, suppressed string
		var kind PendingIntentKind
		var attemptNo, budget int
		var providerCommand sql.NullString
		err = tx.QueryRowContext(ctx, `SELECT step.kind,a.result_status,COALESCE(a.failure_class,''),
			COALESCE(a.retry_suppression,''),a.attempt_no,step.budget,step.command_id
			FROM `+providerAttemptRows+` WHERE i.id=$1 AND step.conversation_id=$2
				AND a.result_status='abandoned' AND NOT EXISTS(SELECT 1 FROM sampler_provider_attempt n WHERE n.predecessor_id=a.intent_id)
			FOR UPDATE OF i`, intentID, owner.ConversationID).Scan(&kind, &status, &failureClass, &suppressed, &attemptNo, &budget, &providerCommand)
		if errors.Is(err, sql.ErrNoRows) {
			return protocol.ErrPrecondition
		}
		if err != nil {
			return err
		}
		if status != string(IntentResultAbandoned) || !providerCommand.Valid || providerCommand.String != commandID || attemptNo <= 0 || budget < attemptNo {
			return protocol.ErrPrecondition
		}
		// This method is called only after the runtime has a permanent provider-level reason
		// to stop this command. That reason can include a changed route after a transient
		// attempt; preserve the predecessor's result and evidence while clearing its due time.
		if suppressed == string(ProviderRetrySuppressionInterrupted) ||
			failureClass == string(ProviderAttemptInterrupted) ||
			failureClass == string(ProviderAttemptDraining) && suppressed != string(ProviderRetrySuppressionHostLoss) ||
			failureClass != "" && failureClass != string(ProviderAttemptPermanent) && failureClass != string(ProviderAttemptTransient) &&
				failureClass != string(ProviderAttemptDraining) {
			return protocol.ErrPrecondition
		}
		var unresolved bool
		if kind == PendingIntentCompaction {
			unresolved, err = hasCompactionBlockingWork(ctx, tx, owner)
		} else {
			unresolved, err = hasUnresolvedIntent(ctx, tx, conversation.ID, "")
		}
		if err != nil {
			return err
		}
		if unresolved {
			return protocol.ErrPrecondition
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sampler_provider_attempt SET retry_not_before=NULL WHERE intent_id=$1`, intentID); err != nil {
			return err
		}

		if err := setCommandOutcome(ctx, tx, session.ID, commandID, samplerpb.CommandOutcome_COMMAND_OUTCOME_FAILED, &reason); err != nil {
			return err
		}
		// Input confirmation has already settled the command as effected in History.
		// Preserve that receipt while failing the sampler run and its turn.
		if !confirmedInput {
			if _, err := s.appendEvent(ctx, tx, session, &eventpb.Event{Observation: &eventpb.Event_CommandFailed{
				CommandFailed: &eventpb.CommandFailed{CommandId: commandID, Reason: reason},
			}}); err != nil {
				return err
			}
		}
		if session.ActiveTurn != nil {
			if err := settleTurnInterrupts(ctx, tx, session, TurnFailed); err != nil {
				return err
			}
			if _, err := s.appendEvent(ctx, tx, session, &eventpb.Event{Observation: &eventpb.Event_TurnCompleted{
				TurnCompleted: &eventpb.TurnCompleted{TurnId: commandID, Status: eventpb.TurnStatus_TURN_STATUS_FAILED, Error: reason},
			}}); err != nil {
				return err
			}
			session.ActiveTurn = nil
		} else if err := s.appendProgress(ctx, tx, session, &eventpb.ExecutionProgress{
			OperationId: commandID, Kind: eventpb.ExecutionProgress_KIND_COMMAND, Phase: eventpb.ExecutionProgress_PHASE_FAILED,
		}); err != nil {
			return err
		}
		session.ActiveCommand = nil
		return persistSession(ctx, tx, session)
	})
}
