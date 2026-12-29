package sessionstore

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerrequest"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/google/uuid"
)

type ProviderFinishReadback struct {
	Open         bool
	Completed    bool
	ResultStatus string
}

// lockProviderSession distinguishes a missing Session from a different conversation's
// Session (nil with no error). The caller holds the owner fence. A foreign row never locks.
func lockProviderSession(ctx context.Context, tx *sql.Tx, owner Owner, sessionID string) (*Session, error) {
	session, err := lockSessionForConversation(ctx, tx, sessionID, owner.ConversationID)
	if !errors.Is(err, protocol.ErrMissing) {
		return session, err
	}
	exists, err := sqlcdb.New(tx).SessionExists(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if exists {
		return nil, nil
	}
	return nil, protocol.ErrMissing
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
		finish, err := sqlcdb.New(tx).ProviderFinishState(ctx, intentID, conversation.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return protocol.ErrMissing
		}
		if err != nil {
			return err
		}
		kind, resultStatus, unresolved, hasResultStatus := finish.Kind, finish.ResultStatus, finish.Unresolved, finish.HasResultStatus
		if int(finish.Generation) != owner.Generation {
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
	request IntentPayload, original protocol.Context, preparation *providerrequest.Preparation, policy ProviderAttemptPolicy,
) (string, []byte, error) {
	kind := request.Kind
	if request.ProviderRequest == nil || preparation == nil || policy.validate() != nil ||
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
		session, err := lockProviderSession(ctx, tx, owner, sessionID)
		if err != nil {
			return err
		}
		if session == nil {
			return protocol.ErrPrecondition
		}
		if err := requireResumableProviderCommand(ctx, tx, session); err != nil {
			return err
		}
		row, err := sqlcdb.New(tx).LockHostLossPredecessor(ctx, sqlcdb.LockHostLossPredecessorParams{
			IntentID: previousIntentID, ConversationID: owner.ConversationID, Kind: string(kind), CommandID: *session.ActiveCommand,
		})
		if errors.Is(err, sql.ErrNoRows) {
			return protocol.ErrPrecondition
		}
		if err != nil {
			return err
		}
		// A host-loss successor uses a fresh preparation. Only the predecessor's
		// lineage and retry limits carry over, even if the old payload no longer decodes.
		previous := ProviderAttempt{
			IntentID: row.IntentID, StepID: row.StepID, Number: int(row.AttemptNo),
			Budget: int(row.Budget), FailureClass: ProviderAttemptFailureClass(row.FailureClass),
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
		requestWire, err := request.prepareForInsert(ctx, tx, conversation, preparation, &policy)
		if err != nil {
			return err
		}
		if err := insertProviderAttempt(ctx, tx, id, owner, request.Kind, requestWire, request.ProviderRequest, session, policy, &previous); err != nil {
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
	return s.beginProviderAfterHostLoss(ctx, owner, sessionID, previousIntentID, request, nil, preparation, policy)
}

func (s *Store) BeginCompactionAfterHostLoss(ctx context.Context, owner Owner, sessionID, previousIntentID string,
	request IntentPayload, original protocol.Context, preparation *providerrequest.Preparation, policy ProviderAttemptPolicy,
) (string, []byte, error) {
	if request.Kind != PendingIntentCompaction {
		return "", nil, protocol.ErrInvalid
	}
	return s.beginProviderAfterHostLoss(ctx, owner, sessionID, previousIntentID, request, original, preparation, policy)
}
