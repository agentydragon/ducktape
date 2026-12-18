package sessionstore

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/google/uuid"
	"github.com/lib/pq"
)

func (s *Store) Read(ctx context.Context, owner Owner) (*Conversation, error) {
	var result *Conversation
	err := s.transaction(ctx, "sampler.read", func(ctx context.Context, tx *sql.Tx) error {
		var err error
		result, err = lockOwner(ctx, tx, owner)
		return err
	})
	return result, err
}

func (s *Store) Create(ctx context.Context, api protocol.APIStyle, prompt string, instructions *string) (string, error) {
	if prompt == "" {
		return "", protocol.ErrInvalid
	}
	id := uuid.NewString()
	transcript, err := newNativeContext(api)
	if err != nil {
		return "", err
	}
	if err := transcript.AppendUser([]protocol.ContentPart{{Type: "input_text", Text: prompt}}, protocol.RecordOrigin{}); err != nil {
		return "", err
	}
	err = s.transaction(ctx, "sampler.create", func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sampler_conversation(id,generation,owner,lease_until,stopped,
   executor_session,instructions,context_tokens,api) VALUES($1,0,NULL,NULL,FALSE,NULL,$2,NULL,$3)`, id, nullableString(instructions), api); err != nil {
			return err
		}
		return s.updateConversation(ctx, tx, &Conversation{ID: id, API: api, Transcript: transcript})
	})
	return id, err
}

func (s *Store) Status(ctx context.Context, conversationID string) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	conversation, err := scanConversation(s.db.QueryRowContext(ctx, `SELECT `+conversationColumns+` FROM sampler_conversation WHERE id=$1`, conversationID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, protocol.ErrMissing
	}
	if err != nil {
		return nil, err
	}
	interrupts, err := s.interrupts(ctx, `WHERE conversation_id=$1 ORDER BY generation,id`, conversationID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"generation": conversation.Generation, "owner": conversation.Owner,
		"pending": conversation.Pending, "stopped": conversation.Stopped, "interrupts": interrupts,
	}, nil
}

func (s *Store) ProviderMetadata(ctx context.Context, owner Owner) (protocol.SessionAttribution, error) {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	var sessionID string
	var activeTurn sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT id,active_turn FROM sampler_session WHERE conversation_id=$1`, owner.ConversationID).Scan(&sessionID, &activeTurn); err != nil {
		return protocol.SessionAttribution{}, err
	}
	return providerAttribution(sessionID, activeTurn), nil
}

func providerAttribution(sessionID string, activeTurn sql.NullString) protocol.SessionAttribution {
	turn := sessionID
	if activeTurn.Valid {
		turn = activeTurn.String
	}
	return protocol.SessionAttribution{SessionID: sessionID, ThreadID: sessionID, TurnID: turn}
}

func (s *Store) pgError(err error) error {
	var pgErr *pq.Error
	if errors.As(err, &pgErr) && string(pgErr.Code) == "23505" {
		return ErrConflict
	}
	return err
}

func setConversationStopped(ctx context.Context, tx *sql.Tx, conversationID string, stopped bool) error {
	_, err := tx.ExecContext(ctx, `UPDATE sampler_conversation SET stopped=$2 WHERE id=$1`, conversationID, stopped)
	return err
}

func persistConversationStatus(ctx context.Context, tx *sql.Tx, conversation *Conversation) error {
	pendingID, pendingKind := pendingIntentValues(conversation.Pending)
	_, err := tx.ExecContext(ctx, `UPDATE sampler_conversation SET pending_intent_id=$2,pending_intent_kind=$3,stopped=$4 WHERE id=$1`,
		conversation.ID, pendingID, pendingKind, conversation.Stopped)
	return err
}

// persistConversationAfterStatusChange also checkpoints native changes made by a
// handoff or recovery when that path loaded the conversation contexts.
func (s *Store) persistConversationAfterStatusChange(ctx context.Context, tx *sql.Tx, conversation *Conversation) error {
	if conversation.Transcript == nil {
		return persistConversationStatus(ctx, tx, conversation)
	}
	return s.updateConversation(ctx, tx, conversation)
}

func pendingIntentValues(pending *PendingIntent) (any, any) {
	if pending == nil {
		return nil, nil
	}
	return pending.ID, pending.Kind
}

func (s *Store) updateConversation(ctx context.Context, tx *sql.Tx, conversation *Conversation) error {
	// A pre-upgrade compacted conversation has no boundary. Establish one
	// on its first settled write, using the history we already had to read.
	bootstrap := conversation.boundary.Head == "" && len(conversation.activeControl) != 0 && conversation.ActiveContext != nil
	if err := s.checkpointConversationContexts(ctx, tx, conversation); err != nil {
		return err
	}
	if bootstrap && conversation.Transcript.CheckSettled() == nil && conversation.ActiveContext.CheckSettled() == nil {
		if err := conversation.sealTranscript(ctx, tx); err != nil {
			return err
		}
	}
	if err := persistPendingToolRecords(ctx, tx, conversation); err != nil {
		return err
	}
	return persistConversationWithContextRefs(ctx, tx, conversation)
}

func persistConversationWithContextRefs(ctx context.Context, tx *sql.Tx, conversation *Conversation) error {
	var activeControl any
	if len(conversation.activeControl) != 0 {
		activeControl = []byte(conversation.activeControl)
	}
	pendingID, pendingKind := pendingIntentValues(conversation.Pending)
	var contextTokens any
	if conversation.ContextTokens != nil {
		contextTokens = *conversation.ContextTokens
	}
	environment, err := marshal(conversation.EnvironmentContext)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE sampler_conversation SET pending_intent_id=$2,pending_intent_kind=$3,stopped=$4,executor_session=$5,
		transcript_context_id=$6,active_context_id=$7,transcript_control=$8,active_control=$9,
		context_tokens=$10,executor_shell=$11,environment_context=$12 WHERE id=$1`, conversation.ID,
		pendingID, pendingKind, conversation.Stopped, nullableString(conversation.ExecutorSession), nullableContextID(conversation.transcriptContextID), nullableContextID(conversation.activeContextID), []byte(conversation.transcriptControl), activeControl, contextTokens,
		nullableString(conversation.ExecutorShell), nullableJSON(environment))
	return err
}

func (s *Store) checkpointConversationContexts(ctx context.Context, tx *sql.Tx, conversation *Conversation) error {
	store := newContentDB(ctx, tx)
	transcriptID, err := conversation.storeContext(store, conversation.Transcript, s.contextSourceWrites)
	if err != nil {
		return err
	}
	transcriptControl, err := conversation.checkpointControl(conversation.Transcript, transcriptID)
	if err != nil {
		return err
	}
	var activeControl []byte
	var activeID string
	if conversation.ActiveContext != nil {
		activeID, err = conversation.storeContext(store, conversation.ActiveContext, s.contextSourceWrites)
		if err != nil {
			return err
		}
		activeControl, err = conversation.checkpointControl(conversation.ActiveContext, activeID)
		if err != nil {
			return err
		}
	}
	conversation.transcriptContextID, conversation.transcriptControl = transcriptID, transcriptControl
	conversation.activeContextID, conversation.activeControl = activeID, activeControl
	return nil
}

func nullableJSON(value string) any {
	if value == "" || value == "null" {
		return nil
	}
	return value
}
