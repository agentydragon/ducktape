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

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
)

const (
	MailboxNotifyChannel = "agentplane_dispatcher_mailbox"

	mailboxEventKind   = 1
	mailboxMessageKind = 2
)

var (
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

func mailboxEntryFrom(row sqlcdb.MailboxEntry) (*MailboxEntry, error) {
	entry := &MailboxEntry{Cursor: row.Cursor, CreatedAt: row.CreatedAt.UTC()}
	switch row.Kind {
	case mailboxEventKind:
		entry.Content = MailboxEvent{Provider: row.Provider.String, SourceEventKey: row.SourceEventKey.String, SubscriptionIDs: row.SubscriptionIds, Payload: row.Payload}
	case mailboxMessageKind:
		message := MailboxMessage{
			SenderIdentityName: row.SenderIdentityName.String, SenderIdentityUID: row.SenderIdentityUID.String,
			SenderEnvironmentName: row.SenderSandbox.String, IdempotencyKey: row.IdempotencyKey.String,
			FromSession: optionalString(row.FromSession),
		}
		if row.MessageID != nil {
			message.ID = *row.MessageID
		}
		if row.SenderSandboxUID != nil {
			message.SenderEnvironmentUID = *row.SenderSandboxUID
		}
		if row.Body != nil {
			message.Body = *row.Body
		}
		entry.Content = message
	default:
		return nil, fmt.Errorf("mailbox entry %d has unknown kind %d", row.Cursor, row.Kind)
	}
	return entry, nil
}

// lockMailbox locks Session admission before the mailbox row, the same order as notice
// preparation.
func lockMailbox(ctx context.Context, q *sqlcdb.Queries, sessionID string, caller Caller) (*Mailbox, error) {
	if err := sessionLock(ctx, q, sessionID); err != nil {
		return nil, err
	}
	scope := ScopeOf(caller)
	mailbox := &Mailbox{SessionID: sessionID}
	var err error
	mailbox.Closed, err = q.SessionClosedForCaller(ctx, sqlcdb.SessionClosedForCallerParams{
		SessionID: sessionID, Privileged: scope.Privileged, OwnerNames: scope.Names, OwnerUids: scope.UIDs,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	row, err := q.LockSessionMailbox(ctx, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("session %q has no mailbox: %w", sessionID, err)
	}
	if err != nil {
		return nil, err
	}
	if mailbox.ID, err = uuid.Parse(row.MailboxID); err != nil {
		return nil, err
	}
	mailbox.LastCursor, mailbox.Acknowledged, mailbox.Covered = row.LastCursor, row.Acknowledged, row.Covered
	return mailbox, nil
}

func (s *Store) GetMailbox(ctx context.Context, sessionID string, caller Caller) (*Mailbox, error) {
	scope := ScopeOf(caller)
	row, err := s.q.GetMailboxForCaller(ctx, sqlcdb.GetMailboxForCallerParams{
		SessionID: sessionID, Privileged: scope.Privileged, OwnerNames: scope.Names, OwnerUids: scope.UIDs,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	id, err := uuid.Parse(row.MailboxID)
	if err != nil {
		return nil, err
	}
	return &Mailbox{
		SessionID: sessionID, ID: id, LastCursor: row.LastCursor, Acknowledged: row.Acknowledged,
		Covered: row.Covered, Closed: row.Closed,
	}, nil
}

// MailboxEntriesAfter returns up to limit entries with cursor > after, oldest first.
func (s *Store) MailboxEntriesAfter(ctx context.Context, sessionID string, after int64, limit int, caller Caller) (*Mailbox, []*MailboxEntry, error) {
	mailbox, err := s.GetMailbox(ctx, sessionID, caller)
	if err != nil {
		return nil, nil, err
	}
	rows, err := s.q.MailboxEntriesAfter(ctx, sessionID, after, int32(limit))
	if err != nil {
		return nil, nil, err
	}
	var entries []*MailboxEntry
	for _, row := range rows {
		entry, err := mailboxEntryFrom(row)
		if err != nil {
			return nil, nil, err
		}
		entries = append(entries, entry)
	}
	return mailbox, entries, nil
}

// AcknowledgeMailbox moves the acknowledged cursor forward to through. An older cursor changes nothing.
func (s *Store) AcknowledgeMailbox(ctx context.Context, sessionID string, through int64, caller Caller) (*Mailbox, error) {
	var mailbox *Mailbox
	err := s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		var err error
		if mailbox, err = lockMailbox(ctx, q, sessionID, caller); err != nil {
			return err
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
		if err = q.AcknowledgeMailbox(ctx, sessionID, through); err != nil {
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
	return s.appendMailboxEntry(ctx, sessionID, caller, func(ctx context.Context, tx *sql.Tx, q *sqlcdb.Queries, mailbox *Mailbox) (*MailboxEntry, error) {
		return appendMailboxEvent(ctx, tx, q, mailbox, event)
	})
}

func appendMailboxEvent(ctx context.Context, tx *sql.Tx, q *sqlcdb.Queries, mailbox *Mailbox, event MailboxEvent) (*MailboxEntry, error) {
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
	row, err := q.MailboxEventByKey(ctx, sqlcdb.MailboxEventByKeyParams{
		SessionID: mailbox.SessionID, Kind: mailboxEventKind, Provider: event.Provider, SourceEventKey: event.SourceEventKey,
	})
	if err == nil {
		existing, err := mailboxEntryFrom(row)
		if err != nil {
			return nil, err
		}
		stored := existing.Content.(MailboxEvent)
		if !bytes.Equal(stored.Payload, payload) {
			return nil, ErrMailboxEntryConflict
		}
		// Subscriptions that match one event are recorded one at a time, so a replay adds its own.
		merged := sortedUnique(stored.SubscriptionIDs, subscriptions)
		if slices.Equal(merged, sortedUnique(stored.SubscriptionIDs)) {
			return existing, nil
		}
		if err := q.SetMailboxEntrySubscriptions(ctx, merged, mailbox.SessionID, existing.Cursor); err != nil {
			return nil, err
		}
		stored.SubscriptionIDs = merged
		existing.Content = stored
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	return insertMailboxEntry(ctx, tx, q, mailbox, func(cursor int64) error {
		return q.InsertMailboxEvent(ctx, sqlcdb.InsertMailboxEventParams{
			SessionID: mailbox.SessionID, Cursor: cursor, Kind: mailboxEventKind, Provider: event.Provider,
			SourceEventKey: event.SourceEventKey, SubscriptionIds: subscriptions, Payload: payload,
		})
	})
}

// AppendMailboxMessage appends a direct message from a verified sender. A retry under the same
// sender and idempotency key with the same body and label returns the existing entry.
func (s *Store) AppendMailboxMessage(ctx context.Context, sessionID string, message MailboxMessage, limits MailboxLimits, caller Caller) (*MailboxEntry, error) {
	return s.AppendMailboxMessageWithLookup(ctx, sessionID, message, limits, caller, nil)
}

// AppendMailboxMessageWithLookup resolves labels for new service messages only.
// The lookup must be local because it runs under the same lock as replay and quota checks.
// A workload already has both labels from its authenticated credential.
func (s *Store) AppendMailboxMessageWithLookup(ctx context.Context, sessionID string, message MailboxMessage, limits MailboxLimits, caller Caller, lookup func() (string, string, error)) (*MailboxEntry, error) {
	if err := requireServiceCaller(caller); err != nil {
		return nil, err
	}
	if err := limits.validate(); err != nil {
		return nil, err
	}
	if message.SenderIdentityUID == "" || message.IdempotencyKey == "" || (message.SenderEnvironmentName == "" && message.SenderEnvironmentUID == "") {
		return nil, errors.New("mailbox message requires a sender Identity, sender Sandbox and idempotency key")
	}
	if !utf8.ValidString(message.Body) || len(message.Body) < 1 || len(message.Body) > limits.MessageBodyBytes {
		return nil, ErrMailboxMessageBodyInvalid
	}
	return s.appendMailboxEntry(ctx, sessionID, caller, func(ctx context.Context, tx *sql.Tx, q *sqlcdb.Queries, mailbox *Mailbox) (*MailboxEntry, error) {
		rows, err := q.MailboxMessageByKey(ctx, sqlcdb.MailboxMessageByKeyParams{
			SessionID: sessionID, Kind: mailboxMessageKind,
			SenderIdentityUID: message.SenderIdentityUID, IdempotencyKey: message.IdempotencyKey,
		})
		if err != nil {
			return nil, err
		}
		if len(rows) > 1 {
			return nil, ErrMailboxEntryConflict
		}
		if len(rows) == 1 {
			existing, err := mailboxEntryFrom(rows[0])
			if err != nil {
				return nil, err
			}
			stored := existing.Content.(MailboxMessage)
			// Another Environment of the same Identity may retry. A name
			// attached to the original UID must still agree with its label.
			if (message.SenderIdentityName != "" && stored.SenderIdentityName != message.SenderIdentityName) ||
				(message.SenderEnvironmentUID != "" && message.SenderEnvironmentUID == stored.SenderEnvironmentUID &&
					message.SenderEnvironmentName != "" && stored.SenderEnvironmentName != message.SenderEnvironmentName) {
				return nil, ErrMailboxEntryConflict
			}
			if stored.Body != message.Body || (stored.FromSession == nil) != (message.FromSession == nil) ||
				stored.FromSession != nil && *stored.FromSession != *message.FromSession {
				return nil, ErrMailboxEntryConflict
			}
			return existing, nil
		}
		if lookup != nil {
			message.SenderIdentityName, message.SenderEnvironmentName, err = lookup()
			if err != nil {
				return nil, err
			}
		}
		if message.SenderIdentityName == "" || message.SenderEnvironmentName == "" {
			return nil, errors.New("missing verified sender labels")
		}
		pending, err := q.CountPendingSenderMessages(ctx, sqlcdb.CountPendingSenderMessagesParams{
			SessionID: sessionID, Kind: mailboxMessageKind, Acknowledged: mailbox.Acknowledged,
			SenderIdentityUID: message.SenderIdentityUID,
		})
		if err != nil {
			return nil, err
		}
		if pending >= int64(limits.UnacknowledgedMessagesPerSender) {
			return nil, ErrMailboxQuota
		}
		return insertMailboxEntry(ctx, tx, q, mailbox, func(cursor int64) error {
			return q.InsertMailboxMessage(ctx, sqlcdb.InsertMailboxMessageParams{
				SessionID: sessionID, Cursor: cursor, Kind: mailboxMessageKind, MessageID: uuid.NewString(),
				SenderIdentityName: message.SenderIdentityName, SenderIdentityUID: message.SenderIdentityUID,
				SenderSandbox: message.SenderEnvironmentName, IdempotencyKey: message.IdempotencyKey, Body: message.Body,
				FromSession: ptrString(message.FromSession), SenderSandboxUID: message.SenderEnvironmentUID,
			})
		})
	})
}

func (s *Store) appendMailboxEntry(ctx context.Context, sessionID string, caller Caller, build func(context.Context, *sql.Tx, *sqlcdb.Queries, *Mailbox) (*MailboxEntry, error)) (*MailboxEntry, error) {
	var entry *MailboxEntry
	err := s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		mailbox, err := lockMailbox(ctx, q, sessionID, caller)
		if err != nil {
			return err
		}
		if mailbox.Closed {
			return ErrSessionClosed
		}
		entry, err = build(ctx, tx, q, mailbox)
		return err
	})
	return entry, err
}

// insertMailboxEntry assigns the next cursor, stores the row insert writes at it and wakes mailbox
// watchers.
func insertMailboxEntry(ctx context.Context, tx *sql.Tx, q *sqlcdb.Queries, mailbox *Mailbox, insert func(cursor int64) error) (*MailboxEntry, error) {
	cursor := mailbox.LastCursor + 1
	if err := insert(cursor); err != nil {
		return nil, err
	}
	if err := q.SetMailboxLastCursor(ctx, mailbox.SessionID, cursor); err != nil {
		return nil, err
	}
	row, err := q.GetMailboxEntry(ctx, mailbox.SessionID, cursor)
	if err != nil {
		return nil, err
	}
	entry, err := mailboxEntryFrom(row)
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
	var row sqlcdb.GetSentMailboxMessageRow
	var err error
	switch c := caller.(type) {
	case ServiceCaller:
		row, err = s.q.GetSentMailboxMessage(ctx, mailboxMessageKind, id.String())
	case IdentityCaller:
		var sender sqlcdb.GetSentMailboxMessageFromSenderRow
		sender, err = s.q.GetSentMailboxMessageFromSender(ctx, sqlcdb.GetSentMailboxMessageFromSenderParams{
			Kind: mailboxMessageKind, MessageID: id.String(), SenderIdentityName: sql.NullString{String: c.Identity.GetName(), Valid: true},
			SenderIdentityUID: sql.NullString{String: c.Identity.GetUid(), Valid: true},
		})
		row = sqlcdb.GetSentMailboxMessageRow(sender)
	default:
		return nil, ErrNotFound
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &SentMailboxMessage{
		ID: id, SessionID: row.SessionID, IdempotencyKey: row.IdempotencyKey.String, AcceptedAt: row.CreatedAt.UTC(),
		Covered: row.Covered, Acknowledged: row.Acknowledged,
	}, nil
}
