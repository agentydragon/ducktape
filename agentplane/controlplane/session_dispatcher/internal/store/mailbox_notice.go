package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/sqlcdb"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	"github.com/google/uuid"
)

// NoticeDebounce sets when unannounced entries are announced to the Session. Reads are never delayed.
type NoticeDebounce struct {
	// Quiet and BatchableQuiet apply independently to the newest pending entry of each class.
	Quiet          time.Duration
	BatchableQuiet time.Duration
	// Each maximum wait starts at the oldest pending entry in its class.
	MaxWait          time.Duration
	BatchableMaxWait time.Duration
}

func (d NoticeDebounce) validate() error {
	if d.Quiet < 0 || d.BatchableQuiet < 0 || d.MaxWait <= 0 || d.BatchableMaxWait <= 0 {
		return errors.New("notice debounce needs a nonnegative quiet wait and a positive maximum wait")
	}
	return nil
}

// Fold each class into a single mailbox deadline. The earliest deadline wins.
func (d NoticeDebounce) deadline(current, oldest, newest time.Time, batchable bool) time.Time {
	quiet, maxWait := d.Quiet, d.MaxWait
	if batchable {
		quiet, maxWait = d.BatchableQuiet, d.BatchableMaxWait
	}
	due := minTime(newest.Add(quiet), oldest.Add(maxWait))
	if current.IsZero() {
		return due
	}
	return minTime(current, due)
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
	candidates, err := s.q.MailboxesWithUnannouncedEntries(ctx)
	if err != nil {
		return time.Time{}, err
	}
	deadlines := make(map[string]time.Time)
	for _, c := range candidates {
		deadlines[c.SessionID] = debounce.deadline(deadlines[c.SessionID], c.Oldest, c.Newest, c.Batchable)
	}
	var next time.Time
	var failures []error
	for sessionID, due := range deadlines {
		if due.After(now) {
			if next.IsZero() || due.Before(next) {
				next = due
			}
			continue
		}
		if err := s.prepareMailboxNotice(ctx, sessionID, caller); err != nil {
			failures = append(failures, fmt.Errorf("session %s: %w", sessionID, err))
		}
	}
	return next, errors.Join(failures...)
}

// prepareMailboxNotice names every unannounced entry in one notice, unless the mailbox's previous notice
// is still being delivered or the Session acknowledged the entries meanwhile.
func (s *Store) prepareMailboxNotice(ctx context.Context, sessionID string, caller Caller) error {
	environmentUID, err := s.q.SessionPlacement(ctx, sessionID)
	if err != nil {
		return err
	}
	return s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		if environmentUID != "" {
			if err := s.lockLiveEnvironment(ctx, q, environmentUID); err != nil {
				return err
			}
		}
		if err := sessionLock(ctx, q, sessionID); err != nil {
			return err
		}
		// A closed Session is told about its entries once it reopens.
		if closed, err := q.SessionClosed(ctx, sessionID); err != nil || closed {
			return err
		}
		mailbox, err := q.LockSessionMailbox(ctx, sessionID)
		if err != nil {
			return err
		}
		mailboxID, err := uuid.Parse(mailbox.MailboxID)
		if err != nil {
			return err
		}
		last, covered, acknowledged := mailbox.LastCursor, mailbox.Covered, mailbox.Acknowledged
		if max(covered, acknowledged) >= last {
			return nil
		}
		if mailbox.NoticeCommandID.Valid {
			state, err := q.DispatchState(ctx, mailbox.NoticeCommandID.String)
			if err == nil && !terminal(state) {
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
		if _, err := s.enqueueLocked(ctx, tx, q, sessionID, environmentUID, command, op, data, wakeAssessment, caller); err != nil {
			return err
		}
		return q.RecordMailboxNotice(ctx, last, command.GetCommandId(), sessionID)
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
	row, err := s.q.LatestMailboxNotice(ctx, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &MailboxNotice{
		CommandID: row.NoticeCommandID, ThroughCursor: row.NoticeThrough, State: row.StateValue.Int32,
		Reason: optionalString(row.Reason),
	}, nil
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
	times, err := s.q.UnannouncedEntryTimes(ctx, sessionID, max(mailbox.Covered, mailbox.Acknowledged))
	if err != nil {
		return nil, err
	}
	var due time.Time
	for _, t := range times {
		due = debounce.deadline(due, t.Oldest, t.Newest, t.Batchable)
	}
	due = due.UTC()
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
