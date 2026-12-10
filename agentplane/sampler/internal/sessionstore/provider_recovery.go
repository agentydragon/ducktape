package sessionstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerrequest"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/google/uuid"
)

type ProviderFinishReadback struct {
	Open         bool
	Completed    bool
	ResultStatus string
}

// ReadProviderFinish reads the exact provider intent under the current owner fence after an
// ambiguous Finish result. Open permits persistence-only retry using the already received result;
// Completed confirms the transaction committed. Other states remain unresolved to the caller.
func (s *Store) ReadProviderFinish(ctx context.Context, owner Owner, intentID string) (ProviderFinishReadback, error) {
	var state ProviderFinishReadback
	err := s.transaction(ctx, "sampler.read_provider_finish", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwnerHeader(ctx, tx, owner)
		if err != nil {
			return err
		}
		var kind, resultStatus string
		var generation int
		var hasResultStatus bool
		var unresolved bool
		err = tx.QueryRowContext(ctx, `SELECT effect_kind,generation,result_json IS NULL,COALESCE(provider_result_status,''),COALESCE(provider_has_result_status,FALSE)
			FROM sampler_intent WHERE id=$1 AND conversation_id=$2 AND effect_kind IN ('sampling','compaction')`,
			intentID, conversation.ID).Scan(&kind, &generation, &unresolved, &resultStatus, &hasResultStatus)
		if errors.Is(err, sql.ErrNoRows) {
			return protocol.ErrMissing
		}
		if err != nil {
			return err
		}
		if generation != owner.Generation {
			return &LostOwnershipError{Reason: "provider intent belongs to another owner generation"}
		}
		state.ResultStatus = resultStatus
		pending := pendingMatches(conversation.Pending, intentID, PendingIntentKind(kind))
		state.Open = unresolved && pending
		// Finish stores the provider audit directly (which may contain nested provider status
		// fields), while every sampler-owned rejection/abandonment has a top-level status key.
		// Presence, rather than a non-empty value, keeps malformed or future terminal markers
		// from being mistaken for a successful commit.
		state.Completed = !unresolved && !hasResultStatus && !pending
		return nil
	})
	return state, err
}

func (s *Store) beginProviderAfterHostLoss(ctx context.Context, owner Owner, sessionID, previousIntentID string,
	request IntentPayload, original protocol.Context, prepare requestPreparation, policy ProviderAttemptPolicy,
) (string, []byte, error) {
	kind := request.Kind
	if request.ProviderRequest == nil || prepare == nil || policy.validate() != nil ||
		(kind != PendingIntentSampling && kind != PendingIntentCompaction) ||
		(kind == PendingIntentCompaction && original == nil) || (kind == PendingIntentSampling && original != nil) {
		return "", nil, protocol.ErrInvalid
	}
	id := uuid.NewString()
	err := s.transaction(ctx, "sampler.begin_provider_after_host_loss", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockProviderResumption(ctx, tx, owner, kind, original)
		if err != nil {
			return err
		}
		_, session, err := lockSession(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		if session.ConversationID != owner.ConversationID || session.ActiveCommand == nil || session.Blocked {
			return protocol.ErrPrecondition
		}
		command, err := commandFor(ctx, tx, session.ID, *session.ActiveCommand)
		if err != nil {
			return err
		}
		if command.Outcome != samplerpb.CommandOutcome_COMMAND_OUTCOME_ACCEPTED {
			return protocol.ErrPrecondition
		}
		var previous *ProviderAttempt
		previous, err = scanProviderAttempt(tx.QueryRowContext(ctx, `SELECT `+providerAttemptColumns+`
			FROM sampler_intent i WHERE i.id=$1 AND i.conversation_id=$2 AND i.effect_kind=$3
				AND i.provider_result_status='abandoned' AND i.provider_retry_suppression='host_loss'
				AND i.provider_command_id=$4 AND NOT EXISTS(SELECT 1 FROM sampler_intent n WHERE n.previous_provider_intent_id=i.id)
			FOR UPDATE`, previousIntentID, owner.ConversationID, string(kind), *session.ActiveCommand))
		if errors.Is(err, sql.ErrNoRows) {
			return protocol.ErrPrecondition
		}
		if err != nil {
			return err
		}
		if previous.Number >= previous.Budget || previous.Budget != policy.Budget ||
			previous.FailureClass != "" && previous.FailureClass != ProviderAttemptTransient && previous.FailureClass != ProviderAttemptDraining {
			return protocol.ErrPrecondition
		}
		if kind == PendingIntentCompaction {
			liveCell, err := hasLiveCell(ctx, tx, conversation.ID)
			if err != nil {
				return err
			}
			unresolved, err := hasUnresolvedIntent(ctx, tx, conversation.ID, "")
			if err != nil {
				return err
			}
			if liveCell || unresolved {
				return protocol.ErrPrecondition
			}
		}
		prepared, err := prepare(ctx, tx, newContentDB(ctx, tx), conversation, *request.ProviderRequest)
		if err != nil {
			return err
		}
		request.ProviderRequest = &prepared
		request.ProviderRequest.SourceNativeContextID = conversation.nativeContextID()
		request.ProviderRequest.SourceControl, err = conversation.contextControl(conversation.Context())
		if err != nil {
			return err
		}
		requestWire, err := json.Marshal(request)
		if err != nil {
			return err
		}
		previousID := previous.IntentID
		if err := insertProviderAttempt(ctx, tx, id, owner, request.Kind, string(requestWire), session, policy, previous.StepID, &previousID, previous.Number+1, previous.Budget); err != nil {
			return err
		}
		return s.publishIntent(ctx, tx, conversation, session, id, request)
	})
	if err != nil {
		return "", nil, err
	}
	return s.renderStartedProviderRequest(ctx, owner, id, request.ProviderRequest)
}

func (s *Store) BeginSamplingAfterHostLoss(ctx context.Context, owner Owner, sessionID, previousIntentID string,
	request IntentPayload, preparation *providerrequest.Preparation, policy ProviderAttemptPolicy,
) (string, []byte, error) {
	if request.Kind != PendingIntentSampling {
		return "", nil, protocol.ErrInvalid
	}
	return s.beginProviderAfterHostLoss(ctx, owner, sessionID, previousIntentID, request, nil, requestPreparationFor(preparation), policy)
}

func (s *Store) BeginCompactionAfterHostLoss(ctx context.Context, owner Owner, sessionID, previousIntentID string,
	request IntentPayload, original protocol.Context, preparation *providerrequest.Preparation, policy ProviderAttemptPolicy,
) (string, []byte, error) {
	if request.Kind != PendingIntentCompaction {
		return "", nil, protocol.ErrInvalid
	}
	return s.beginProviderAfterHostLoss(ctx, owner, sessionID, previousIntentID, request, original, requestPreparationFor(preparation), policy)
}
