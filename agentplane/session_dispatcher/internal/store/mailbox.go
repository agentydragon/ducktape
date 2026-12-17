package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
	"github.com/lib/pq"
)

const (
	MailboxNotifyChannel = "agentplane_dispatcher_mailbox"

	mailboxEventKind   = 1
	mailboxMessageKind = 2
)

var (
	// ErrNoMailbox is a Session with no mailbox row: it predates mailboxes and awaits backfill.
	ErrNoMailbox                 = errors.New("session has no mailbox")
	ErrMailboxEntryConflict      = errors.New("mailbox entry key was used for other content")
	ErrMailboxQuota              = errors.New("sender has too many unacknowledged messages")
	ErrMailboxAcknowledgeTooFar  = errors.New("acknowledgement is beyond the last entry")
	ErrMailboxServiceCallerOnly  = errors.New("only a Dispatcher service may append to a mailbox")
	ErrMailboxMessageBodyInvalid = errors.New("message body must be non-empty UTF-8 within the configured limit")
)

// MailboxLimits bounds direct messages. Both fields are required and positive.
type MailboxLimits struct {
	// MessageBodyBytes is the most UTF-8 bytes a message body may hold.
	MessageBodyBytes int
	// UnacknowledgedMessagesPerSender is the most unacknowledged messages one sender Identity may
	// hold in a mailbox.
	UnacknowledgedMessagesPerSender int
}

func (l MailboxLimits) validate() error {
	if l.MessageBodyBytes < 1 || l.UnacknowledgedMessagesPerSender < 1 {
		return errors.New("mailbox limits must be positive")
	}
	return nil
}

// Mailbox is a Session's durable inbox. Entries are numbered 1..LastCursor without gaps.
type Mailbox struct {
	SessionID    string
	ID           uuid.UUID
	LastCursor   int64
	Acknowledged int64
	Covered      int64
	// Closed is whether the Session's admission is closed: the mailbox stays readable but takes no appends or acknowledgements.
	Closed bool
}

// MailboxContent is a MailboxEvent or a MailboxMessage.
type MailboxContent interface{ mailboxContent() }

// MailboxEvent is an immutable provider payload with the provider's own key for the event. Replaying
// the same key and content is a no-op; the same key with other content conflicts.
type MailboxEvent struct {
	Provider        string
	SourceEventKey  string
	SubscriptionIDs []string
	Payload         []byte
}

func (MailboxEvent) mailboxContent() {}

// MailboxMessage is a direct message from a verified sender Identity. The sender's idempotency key
// is unique per sender and mailbox.
type MailboxMessage struct {
	ID                    uuid.UUID
	SenderIdentityName    string
	SenderIdentityUID     string
	SenderEnvironmentName string
	SenderEnvironmentUID  string
	IdempotencyKey        string
	Body                  string
	// FromSession is the sender's own unverified label.
	FromSession *string
}

func (MailboxMessage) mailboxContent() {}

type MailboxEntry struct {
	Cursor    int64
	CreatedAt time.Time
	Content   MailboxContent
}

const mailboxEntryColumns = `cursor, created_at, kind, provider, source_event_key, subscription_ids, payload,
	message_id, sender_identity_name, sender_identity_uid, sender_sandbox, sender_sandbox_uid, idempotency_key, body, from_session`

func scanMailboxEntry(row interface{ Scan(...any) error }) (*MailboxEntry, error) {
	var entry MailboxEntry
	var kind int
	var provider, eventKey, senderName, senderUID, senderSandbox, senderSandboxUID, idempotencyKey, body, fromSession sql.NullString
	var subscriptions pq.StringArray
	var payload []byte
	var messageID uuid.NullUUID
	if err := row.Scan(&entry.Cursor, &entry.CreatedAt, &kind, &provider, &eventKey, &subscriptions, &payload,
		&messageID, &senderName, &senderUID, &senderSandbox, &senderSandboxUID, &idempotencyKey, &body, &fromSession); err != nil {
		return nil, err
	}
	entry.CreatedAt = entry.CreatedAt.UTC()
	switch kind {
	case mailboxEventKind:
		entry.Content = MailboxEvent{Provider: provider.String, SourceEventKey: eventKey.String, SubscriptionIDs: subscriptions, Payload: payload}
	case mailboxMessageKind:
		message := MailboxMessage{
			ID: messageID.UUID, SenderIdentityName: senderName.String, SenderIdentityUID: senderUID.String,
			SenderEnvironmentName: senderSandbox.String, SenderEnvironmentUID: senderSandboxUID.String, IdempotencyKey: idempotencyKey.String, Body: body.String,
		}
		if fromSession.Valid {
			message.FromSession = &fromSession.String
		}
		entry.Content = message
	default:
		return nil, fmt.Errorf("mailbox entry %d has unknown kind %d", entry.Cursor, kind)
	}
	return &entry, nil
}

// lockMailbox locks Session admission before the mailbox row, the same order as notice
// preparation. A Session predating mailboxes has none: its ID stays uuid.Nil.
func lockMailbox(ctx context.Context, tx *sql.Tx, sessionID string, caller Caller) (*Mailbox, error) {
	if err := sessionLock(ctx, tx, sessionID); err != nil {
		return nil, err
	}
	scope, args := OwnerScope(caller, "", 2)
	mailbox := &Mailbox{SessionID: sessionID}
	err := tx.QueryRowContext(ctx, "SELECT closed_at IS NOT NULL FROM session WHERE session_id = $1 AND "+scope,
		append([]any{sessionID}, args...)...).Scan(&mailbox.Closed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	err = tx.QueryRowContext(ctx, "SELECT mailbox_id, last_cursor, acknowledged, covered FROM session_mailbox WHERE session_id = $1 FOR UPDATE", sessionID).
		Scan(&mailbox.ID, &mailbox.LastCursor, &mailbox.Acknowledged, &mailbox.Covered)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	return mailbox, nil
}

func (s *Store) GetMailbox(ctx context.Context, sessionID string, caller Caller) (*Mailbox, error) {
	scope, args := OwnerScope(caller, "s.", 2)
	mailbox := &Mailbox{SessionID: sessionID}
	var id uuid.NullUUID
	err := s.DB.QueryRowContext(ctx, `SELECT m.mailbox_id, coalesce(m.last_cursor, 0), coalesce(m.acknowledged, 0), coalesce(m.covered, 0), s.closed_at IS NOT NULL
		FROM session s LEFT JOIN session_mailbox m ON m.session_id = s.session_id
		WHERE s.session_id = $1 AND `+scope, append([]any{sessionID}, args...)...).
		Scan(&id, &mailbox.LastCursor, &mailbox.Acknowledged, &mailbox.Covered, &mailbox.Closed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if id.UUID == uuid.Nil {
		return nil, ErrNoMailbox
	}
	mailbox.ID = id.UUID
	return mailbox, nil
}

// MailboxEntriesAfter returns up to limit entries with cursor > after, oldest first.
func (s *Store) MailboxEntriesAfter(ctx context.Context, sessionID string, after int64, limit int, caller Caller) (*Mailbox, []*MailboxEntry, error) {
	mailbox, err := s.GetMailbox(ctx, sessionID, caller)
	if err != nil {
		return nil, nil, err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT `+mailboxEntryColumns+` FROM mailbox_entry
		WHERE session_id = $1 AND cursor > $2 ORDER BY cursor LIMIT $3`, sessionID, after, limit)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var entries []*MailboxEntry
	for rows.Next() {
		entry, err := scanMailboxEntry(rows)
		if err != nil {
			return nil, nil, err
		}
		entries = append(entries, entry)
	}
	return mailbox, entries, rows.Err()
}

// AcknowledgeMailbox moves the acknowledged cursor forward to through. An older cursor changes nothing.
func (s *Store) AcknowledgeMailbox(ctx context.Context, sessionID string, through int64, caller Caller) (*Mailbox, error) {
	var mailbox *Mailbox
	err := transaction(ctx, s.DB, func(tx *sql.Tx) error {
		var err error
		if mailbox, err = lockMailbox(ctx, tx, sessionID, caller); err != nil {
			return err
		}
		if mailbox.ID == uuid.Nil {
			return ErrNoMailbox
		}
		if mailbox.Closed {
			return ErrSessionClosed
		}
		if through > mailbox.LastCursor {
			return ErrMailboxAcknowledgeTooFar
		}
		if through <= mailbox.Acknowledged {
			return nil
		}
		mailbox.Acknowledged = through
		if _, err = tx.ExecContext(ctx, "UPDATE session_mailbox SET acknowledged = $2 WHERE session_id = $1", sessionID, through); err != nil {
			return err
		}
		return postgres.Notify(ctx, tx, MailboxNotifyChannel, sessionID)
	})
	return mailbox, err
}

// AppendMailboxEvent appends a provider event. A replay of the same provider and key with the same
// payload returns the existing entry, with the replay's subscriptions added to it; another payload under
// that key conflicts.
func (s *Store) AppendMailboxEvent(ctx context.Context, sessionID string, event MailboxEvent, caller Caller) (*MailboxEntry, error) {
	if err := requireServiceCaller(caller); err != nil {
		return nil, err
	}
	return s.appendMailboxEntry(ctx, sessionID, caller, func(ctx context.Context, tx *sql.Tx, mailbox *Mailbox) (*MailboxEntry, error) {
		return appendMailboxEvent(ctx, tx, mailbox, event)
	})
}

func appendMailboxEvent(ctx context.Context, tx *sql.Tx, mailbox *Mailbox, event MailboxEvent) (*MailboxEntry, error) {
	if event.Provider == "" || event.SourceEventKey == "" {
		return nil, errors.New("mailbox event requires a provider and source event key")
	}
	subscriptions := sortedUnique(event.SubscriptionIDs)
	if subscriptions == nil {
		// The column is never NULL: an event no subscription named stores an empty list.
		subscriptions = []string{}
	}
	payload := event.Payload
	if payload == nil {
		payload = []byte{}
	}
	existing, err := scanMailboxEntry(tx.QueryRowContext(ctx, `SELECT `+mailboxEntryColumns+` FROM mailbox_entry
			WHERE session_id = $1 AND kind = $2 AND provider = $3 AND source_event_key = $4`,
		mailbox.SessionID, mailboxEventKind, event.Provider, event.SourceEventKey))
	if err == nil {
		stored := existing.Content.(MailboxEvent)
		if !bytes.Equal(stored.Payload, payload) {
			return nil, ErrMailboxEntryConflict
		}
		// Subscriptions that match one event are recorded one at a time, so a replay adds its own.
		merged := sortedUnique(stored.SubscriptionIDs, subscriptions)
		if slices.Equal(merged, sortedUnique(stored.SubscriptionIDs)) {
			return existing, nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE mailbox_entry SET subscription_ids = $3 WHERE session_id = $1 AND cursor = $2`,
			mailbox.SessionID, existing.Cursor, pq.Array(merged)); err != nil {
			return nil, err
		}
		stored.SubscriptionIDs = merged
		existing.Content = stored
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	return insertMailboxEntry(ctx, tx, mailbox, `INSERT INTO mailbox_entry
			(session_id, cursor, kind, provider, source_event_key, subscription_ids, payload)
			VALUES ($1, $2, `+fmt.Sprint(mailboxEventKind)+`, $3, $4, $5, $6)`,
		event.Provider, event.SourceEventKey, pq.Array(subscriptions), payload)
}

// AppendMailboxMessage appends a direct message from a verified sender. A retry under the same
// sender and idempotency key with the same body and label returns the existing entry.
func (s *Store) AppendMailboxMessage(ctx context.Context, sessionID string, message MailboxMessage, limits MailboxLimits, caller Caller) (*MailboxEntry, error) {
	if err := requireServiceCaller(caller); err != nil {
		return nil, err
	}
	if err := limits.validate(); err != nil {
		return nil, err
	}
	if message.SenderIdentityName == "" || message.SenderIdentityUID == "" || message.SenderEnvironmentName == "" || message.IdempotencyKey == "" {
		return nil, errors.New("mailbox message requires a sender Identity, sender Sandbox and idempotency key")
	}
	if !utf8.ValidString(message.Body) || len(message.Body) < 1 || len(message.Body) > limits.MessageBodyBytes {
		return nil, ErrMailboxMessageBodyInvalid
	}
	return s.appendMailboxEntry(ctx, sessionID, caller, func(ctx context.Context, tx *sql.Tx, mailbox *Mailbox) (*MailboxEntry, error) {
		existing, err := scanMailboxEntry(tx.QueryRowContext(ctx, `SELECT `+mailboxEntryColumns+` FROM mailbox_entry
			WHERE session_id = $1 AND kind = $2 AND sender_identity_name = $3 AND sender_identity_uid = $4 AND idempotency_key = $5`,
			sessionID, mailboxMessageKind, message.SenderIdentityName, message.SenderIdentityUID, message.IdempotencyKey))
		if err == nil {
			stored := existing.Content.(MailboxMessage)
			if stored.Body != message.Body || (stored.FromSession == nil) != (message.FromSession == nil) ||
				stored.FromSession != nil && *stored.FromSession != *message.FromSession {
				return nil, ErrMailboxEntryConflict
			}
			return existing, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		var pending int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM mailbox_entry
			WHERE session_id = $1 AND kind = $2 AND cursor > $3 AND sender_identity_name = $4 AND sender_identity_uid = $5`,
			sessionID, mailboxMessageKind, mailbox.Acknowledged, message.SenderIdentityName, message.SenderIdentityUID).Scan(&pending); err != nil {
			return nil, err
		}
		if pending >= limits.UnacknowledgedMessagesPerSender {
			return nil, ErrMailboxQuota
		}
		return insertMailboxEntry(ctx, tx, mailbox, `INSERT INTO mailbox_entry
			(session_id, cursor, kind, message_id, sender_identity_name, sender_identity_uid, sender_sandbox, idempotency_key, body, from_session, sender_sandbox_uid)
			VALUES ($1, $2, `+fmt.Sprint(mailboxMessageKind)+`, $3, $4, $5, $6, $7, $8, $9, NULLIF($10, ''))`,
			uuid.New(), message.SenderIdentityName, message.SenderIdentityUID, message.SenderEnvironmentName,
			message.IdempotencyKey, message.Body, message.FromSession, message.SenderEnvironmentUID)
	})
}

func (s *Store) appendMailboxEntry(ctx context.Context, sessionID string, caller Caller, build func(context.Context, *sql.Tx, *Mailbox) (*MailboxEntry, error)) (*MailboxEntry, error) {
	var entry *MailboxEntry
	err := transaction(ctx, s.DB, func(tx *sql.Tx) error {
		mailbox, err := lockMailbox(ctx, tx, sessionID, caller)
		if err != nil {
			return err
		}
		if mailbox.ID == uuid.Nil {
			return ErrNoMailbox
		}
		if mailbox.Closed {
			return ErrSessionClosed
		}
		entry, err = build(ctx, tx, mailbox)
		return err
	})
	return entry, err
}

// insertMailboxEntry assigns the next cursor, stores the row from statement (whose first two
// arguments are the session and the cursor) and wakes mailbox watchers.
func insertMailboxEntry(ctx context.Context, tx *sql.Tx, mailbox *Mailbox, statement string, arguments ...any) (*MailboxEntry, error) {
	cursor := mailbox.LastCursor + 1
	if _, err := tx.ExecContext(ctx, statement, append([]any{mailbox.SessionID, cursor}, arguments...)...); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE session_mailbox SET last_cursor = $2 WHERE session_id = $1", mailbox.SessionID, cursor); err != nil {
		return nil, err
	}
	entry, err := scanMailboxEntry(tx.QueryRowContext(ctx, `SELECT `+mailboxEntryColumns+` FROM mailbox_entry
		WHERE session_id = $1 AND cursor = $2`, mailbox.SessionID, cursor))
	if err != nil {
		return nil, err
	}
	return entry, postgres.Notify(ctx, tx, MailboxNotifyChannel, mailbox.SessionID)
}

func requireServiceCaller(caller Caller) error {
	if !Privileged(caller) {
		return ErrMailboxServiceCallerOnly
	}
	return nil
}

func sortedUnique(groups ...[]string) []string {
	sorted := slices.Concat(groups...)
	slices.Sort(sorted)
	return slices.Compact(sorted)
}

// SentMailboxMessage is a message as its sender sees it.
type SentMailboxMessage struct {
	ID             uuid.UUID
	SessionID      string
	IdempotencyKey string
	AcceptedAt     time.Time
	Covered        bool
	Acknowledged   bool
}

// GetSentMailboxMessage returns a message to the Identity that sent it, or to a Dispatcher service. Another
// caller, an unknown ID and a message whose mailbox is gone are all ErrNotFound.
func (s *Store) GetSentMailboxMessage(ctx context.Context, id uuid.UUID, caller Caller) (*SentMailboxMessage, error) {
	query := `SELECT e.session_id, e.idempotency_key, e.created_at, e.cursor <= m.covered, e.cursor <= m.acknowledged
		FROM mailbox_entry e JOIN session_mailbox m ON m.session_id = e.session_id
		WHERE e.kind = $1 AND e.message_id = $2`
	arguments := []any{mailboxMessageKind, id}
	switch c := caller.(type) {
	case ServiceCaller:
	case IdentityCaller:
		query += " AND e.sender_identity_name = $3 AND e.sender_identity_uid = $4"
		arguments = append(arguments, c.Identity.GetName(), c.Identity.GetUid())
	default:
		return nil, ErrNotFound
	}
	sent := &SentMailboxMessage{ID: id}
	err := s.DB.QueryRowContext(ctx, query, arguments...).Scan(&sent.SessionID, &sent.IdempotencyKey, &sent.AcceptedAt, &sent.Covered, &sent.Acknowledged)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	sent.AcceptedAt = sent.AcceptedAt.UTC()
	return sent, nil
}
