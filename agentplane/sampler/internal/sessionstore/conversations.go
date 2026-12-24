package sessionstore

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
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
		if err := sqlcdb.New(tx).InsertConversation(ctx, id, instructions, string(api)); err != nil {
			return err
		}
		return s.updateConversation(ctx, tx, &Conversation{ID: id, API: api, Transcript: transcript})
	})
	return id, err
}

func (s *Store) Status(ctx context.Context, conversationID string) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	conversation, err := conversationResult(sqlcdb.New(s.db).GetConversation(ctx, conversationID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, protocol.ErrMissing
	}
	if err != nil {
		return nil, err
	}
	interrupts, err := s.interrupts(ctx, conversationID)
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
	row, err := sqlcdb.New(s.db).SessionActiveTurn(ctx, owner.ConversationID)
	if err != nil {
		return protocol.SessionAttribution{}, err
	}
	return providerAttribution(row.ID, row.ActiveTurn), nil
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
	return sqlcdb.New(tx).SetConversationStopped(ctx, stopped, conversationID)
}

func persistConversationStatus(ctx context.Context, tx *sql.Tx, conversation *Conversation) error {
	pendingID, pendingKind := pendingIntentValues(conversation.Pending)
	return sqlcdb.New(tx).SetConversationStatus(ctx, sqlcdb.SetConversationStatusParams{
		PendingIntentID: pendingID, PendingIntentKind: pendingKind, Stopped: conversation.Stopped, ConversationID: conversation.ID,
	})
}

// persistConversationAfterStatusChange also checkpoints native changes made by a
// handoff or recovery when that path loaded the conversation contexts.
func (s *Store) persistConversationAfterStatusChange(ctx context.Context, tx *sql.Tx, conversation *Conversation) error {
	if conversation.Transcript == nil {
		return persistConversationStatus(ctx, tx, conversation)
	}
	return s.updateConversation(ctx, tx, conversation)
}

func pendingIntentValues(pending *PendingIntent) (*string, *string) {
	if pending == nil {
		return nil, nil
	}
	kind := string(pending.Kind)
	return &pending.ID, &kind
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
	return persistConversationWithContextRefs(ctx, tx, conversation)
}

func persistConversationWithContextRefs(ctx context.Context, tx *sql.Tx, conversation *Conversation) error {
	if err := persistPendingToolRecords(ctx, tx, conversation); err != nil {
		return err
	}
	var activeControl []byte
	if len(conversation.activeControl) != 0 {
		activeControl = []byte(conversation.activeControl)
	}
	pendingID, pendingKind := pendingIntentValues(conversation.Pending)
	var contextTokens sql.NullInt32
	if conversation.ContextTokens != nil {
		contextTokens = sql.NullInt32{Int32: int32(*conversation.ContextTokens), Valid: true}
	}
	environment, err := marshal(conversation.EnvironmentContext)
	if err != nil {
		return err
	}
	return sqlcdb.New(tx).UpdateConversation(ctx, sqlcdb.UpdateConversationParams{
		PendingIntentID: pendingID, PendingIntentKind: pendingKind, Stopped: conversation.Stopped,
		ExecutorSession: nullString(conversation.ExecutorSession), TranscriptContextID: optionalID(conversation.transcriptContextID),
		ActiveContextID: optionalID(conversation.activeContextID), TranscriptControl: []byte(conversation.transcriptControl),
		ActiveControl: activeControl, ContextTokens: contextTokens, ExecutorShell: nullString(conversation.ExecutorShell),
		EnvironmentContext: optionalJSON(environment), ConversationID: conversation.ID,
	})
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

// optionalJSON stores an absent value as SQL NULL.
func optionalJSON(value string) []byte {
	if value == "" || value == "null" {
		return nil
	}
	return []byte(value)
}
