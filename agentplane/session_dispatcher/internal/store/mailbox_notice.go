package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	"github.com/google/uuid"
)

// NoticeDebounce sets when unannounced entries are announced to the Session. Reads are never delayed.
type NoticeDebounce struct {
	// Quiet is the wait after the newest unannounced entry before a notice is prepared.
	Quiet time.Duration
	// MaxWait caps the wait from the oldest unannounced entry, however busy the mailbox is.
	MaxWait time.Duration
}

func (d NoticeDebounce) validate() error {
	if d.Quiet < 0 || d.MaxWait <= 0 {
		return errors.New("notice debounce needs a nonnegative quiet wait and a positive maximum wait")
	}
	return nil
}

// due is when entries first created at oldest and last created at newest become due for a notice.
func (d NoticeDebounce) due(oldest, newest time.Time) time.Time {
	return minTime(newest.Add(d.Quiet), oldest.Add(d.MaxWait))
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// noticeText is the text of a notice command. Preparation fixes it once, with the cursors at that
// moment, so a retry replays the same command.
func noticeText(mailboxID uuid.UUID, acknowledged, through int64) string {
	return fmt.Sprintf(`Agentplane inbox notice: {"inbox_id":"%s","acknowledged_at_preparation":%d,"through_at_preparation":%d}`,
		mailboxID, acknowledged, through)
}

// terminal is whether a dispatch can no longer change its delivery outcome.
func terminal(state int32) bool {
	switch state {
	case int32(AdmittedState), int32(FailedState), int32(CancelledState), int32(UnknownState):
		return true
	}
	return false
}

// PrepareDueMailboxNotices prepares a notice, as an ordinary SubmitInput command from caller, for every
// mailbox of an open Session with a live environment whose unannounced entries have outlived debounce,
// and no notice is still being delivered. It returns when the earliest remaining mailbox becomes due, zero
// if none waits on the clock. A mailbox it could not prepare is reported in err together with the others'
// outcomes and is retried by the next call.
func (s *Store) PrepareDueMailboxNotices(ctx context.Context, now time.Time, debounce NoticeDebounce, caller Caller) (time.Time, error) {
	if err := debounce.validate(); err != nil {
		return time.Time{}, err
	}
	// The deletion fence refuses a notice to a deleted environment, so its entries stay unannounced.
	rows, err := s.DB.QueryContext(ctx, `SELECT m.session_id, min(e.created_at), max(e.created_at)
		FROM session_mailbox m JOIN mailbox_entry e ON e.session_id = m.session_id AND e.cursor > greatest(m.covered, m.acknowledged)
		JOIN session s ON s.session_id = m.session_id AND s.closed_at IS NULL AND s.environment_deleted_at IS NULL
		GROUP BY m.session_id ORDER BY min(e.created_at) LIMIT 1000`)
	if err != nil {
		return time.Time{}, err
	}
	type candidate struct {
		sessionID      string
		oldest, newest time.Time
	}
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.sessionID, &c.oldest, &c.newest); err != nil {
			rows.Close()
			return time.Time{}, err
		}
		candidates = append(candidates, c)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return time.Time{}, err
	}
	var next time.Time
	var failures []error
	for _, c := range candidates {
		if due := debounce.due(c.oldest, c.newest); due.After(now) {
			if next.IsZero() || due.Before(next) {
				next = due
			}
			continue
		}
		if err := s.prepareMailboxNotice(ctx, c.sessionID, caller); err != nil {
			failures = append(failures, fmt.Errorf("session %s: %w", c.sessionID, err))
		}
	}
	return next, errors.Join(failures...)
}

// prepareMailboxNotice names every unannounced entry in one notice, unless the mailbox's previous notice
// is still being delivered or the Session acknowledged the entries meanwhile.
func (s *Store) prepareMailboxNotice(ctx context.Context, sessionID string, caller Caller) error {
	var sandboxName, sandboxUID string
	if err := s.DB.QueryRowContext(ctx, "SELECT sandbox_name, sandbox_uid::text FROM session WHERE session_id = $1", sessionID).
		Scan(&sandboxName, &sandboxUID); err != nil {
		return err
	}
	return transaction(ctx, s.DB, func(tx *sql.Tx) error {
		if err := lockLiveSandbox(ctx, tx, sandboxUID, s.SharedEnvironments); err != nil {
			return err
		}
		if err := sessionLock(ctx, tx, sessionID); err != nil {
			return err
		}
		// A closed Session is told about its entries once it reopens.
		var closed bool
		if err := tx.QueryRowContext(ctx, "SELECT closed_at IS NOT NULL FROM session WHERE session_id = $1", sessionID).Scan(&closed); err != nil || closed {
			return err
		}
		var mailboxID uuid.UUID
		var last, covered, acknowledged int64
		var noticeCommand sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT mailbox_id, last_cursor, covered, acknowledged, notice_command_id
			FROM session_mailbox WHERE session_id = $1 FOR UPDATE`, sessionID).
			Scan(&mailboxID, &last, &covered, &acknowledged, &noticeCommand); err != nil {
			return err
		}
		if max(covered, acknowledged) >= last {
			return nil
		}
		if noticeCommand.Valid {
			var state sql.NullInt32
			err := tx.QueryRowContext(ctx, "SELECT state_value FROM dispatch WHERE command_id = $1", noticeCommand.String).Scan(&state)
			if err == nil && !terminal(state.Int32) {
				return nil
			}
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		command := &commandpb.Command{CommandId: uuid.NewString(), Operation: &commandpb.Command_SubmitInput{
			SubmitInput: &commandpb.SubmitInput{Text: noticeText(mailboxID, acknowledged, last)},
		}}
		op, err := operation(command)
		if err != nil {
			return err
		}
		data, err := Wire(command)
		if err != nil {
			return err
		}
		wakeAssessment, err := Wire(initialWakeAssessment())
		if err != nil {
			return err
		}
		if _, err := s.enqueueLocked(ctx, tx, sessionID, sandboxName, sandboxUID, command, op, data, wakeAssessment, caller); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE session_mailbox SET covered = $2, notice_command_id = $3, notice_through = $2
			WHERE session_id = $1`, sessionID, last, command.GetCommandId())
		return err
	})
}

// MailboxNotice is the latest notice of a mailbox and where its command is.
type MailboxNotice struct {
	CommandID string
	// ThroughCursor is the last entry the notice names.
	ThroughCursor int64
	// State is the command's delivery state; zero when its dispatch row no longer exists.
	State int32
	// Reason is the dispatch's reason for its state, nil when it has none.
	Reason *string
}

// LatestMailboxNotice returns the mailbox's latest notice, or nil before the first.
func (s *Store) LatestMailboxNotice(ctx context.Context, sessionID string) (*MailboxNotice, error) {
	var notice MailboxNotice
	var state sql.NullInt32
	var reason sql.NullString
	err := s.DB.QueryRowContext(ctx, `SELECT m.notice_command_id, m.notice_through, d.state_value, d.reason
		FROM session_mailbox m LEFT JOIN dispatch d ON d.command_id = m.notice_command_id
		WHERE m.session_id = $1 AND m.notice_command_id IS NOT NULL`, sessionID).Scan(&notice.CommandID, &notice.ThroughCursor, &state, &reason)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	notice.State = state.Int32
	if reason.Valid {
		notice.Reason = &reason.String
	}
	return &notice, nil
}

// NoticeWait is why the next inbox notice has not been sent.
type NoticeWait int

const (
	NoticeWaitNone NoticeWait = iota + 1
	NoticeWaitDebounce
	NoticeWaitNoticeInFlight
	NoticeWaitDue
)

// MailboxStatus is a mailbox's counters and notice delivery state.
type MailboxStatus struct {
	Mailbox      *Mailbox
	LatestNotice *MailboxNotice
	// Unannounced counts entries beyond the covered and acknowledged cursors.
	Unannounced int64
	// Unacknowledged counts entries beyond the acknowledged cursor.
	Unacknowledged int64
	// NoticeDueAt is when the unannounced entries become due for a notice, nil when there are none.
	NoticeDueAt *time.Time
	Wait        NoticeWait
}

// GetMailboxStatus reads the status of a mailbox caller may read. now decides debounce versus due.
func (s *Store) GetMailboxStatus(ctx context.Context, sessionID string, now time.Time, debounce NoticeDebounce, caller Caller) (*MailboxStatus, error) {
	if err := debounce.validate(); err != nil {
		return nil, err
	}
	mailbox, err := s.GetMailbox(ctx, sessionID, caller)
	if err != nil {
		return nil, err
	}
	notice, err := s.LatestMailboxNotice(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	status := &MailboxStatus{
		Mailbox: mailbox, LatestNotice: notice, Wait: NoticeWaitNone,
		Unannounced:    max(mailbox.LastCursor-max(mailbox.Covered, mailbox.Acknowledged), 0),
		Unacknowledged: mailbox.LastCursor - mailbox.Acknowledged,
	}
	if status.Unannounced == 0 {
		return status, nil
	}
	var oldest, newest time.Time
	if err := s.DB.QueryRowContext(ctx, `SELECT min(created_at), max(created_at) FROM mailbox_entry
		WHERE session_id = $1 AND cursor > $2`, sessionID, max(mailbox.Covered, mailbox.Acknowledged)).Scan(&oldest, &newest); err != nil {
		return nil, err
	}
	due := debounce.due(oldest, newest).UTC()
	status.NoticeDueAt = &due
	switch {
	case notice != nil && !terminal(notice.State):
		status.Wait = NoticeWaitNoticeInFlight
	case due.After(now):
		status.Wait = NoticeWaitDebounce
	default:
		status.Wait = NoticeWaitDue
	}
	return status, nil
}
