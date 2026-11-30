package inbox

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/google/uuid"
)

// Debounce is when entries are announced to the agent: a quiet window after the newest entry no notice covers,
// but never more than MaxWait after the oldest.
type Debounce struct {
	Quiet, MaxWait time.Duration
}

// Window is when the entries of EntryTimes become due for a notice, and the deadlines that set it.
type Window struct {
	QuietUntil, MaxWaitAt time.Time
	// Due is the earlier of the two deadlines.
	Due time.Time
}

// Window is when entries committed at `times` become due for a notice.
func (d Debounce) Window(times EntryTimes) Window {
	window := Window{QuietUntil: times.Last.Add(d.Quiet), MaxWaitAt: times.First.Add(d.MaxWait)}
	window.Due = window.QuietUntil
	if window.MaxWaitAt.Before(window.Due) {
		window.Due = window.MaxWaitAt
	}
	return window
}

// entriesBeyond is the commit times and the number of the inbox's entries with a cursor after `after`, with nil
// times when there are none.
func entriesBeyond(ctx context.Context, tx transaction.Tx, inboxID uuid.UUID, after int64) (*EntryTimes, int64, error) {
	var first, last sql.NullTime
	var count int64
	if err := tx.QueryRowContext(ctx,
		`SELECT min(created_at), max(created_at), count(*) FROM entry WHERE inbox_id = $1 AND cursor > $2`,
		inboxID, after).Scan(&first, &last, &count); err != nil || count == 0 {
		return nil, 0, err
	}
	return &EntryTimes{First: first.Time.UTC(), Last: last.Time.UTC()}, count, nil
}

// SessionSubscriptions reads the subscriptions of the one inbox for a Session, with the time they were read at.
// The service database scopes the operator; a workload is additionally scoped by its exact execution Identity.
// A missing or unauthorized inbox has none.
func (s *Store) SessionSubscriptions(ctx context.Context, sessionID string, owner *Owner) ([]Subscription, time.Time, error) {
	observed := now()
	var result []Subscription
	err := s.transaction(ctx, func(tx transaction.Tx) error {
		query := `SELECT session_id FROM inbox WHERE session_id = $1`
		args := []any{sessionID}
		if owner != nil {
			predicate, ownerArgs := ownerPredicate(*owner, "", 2)
			query += ` AND ` + predicate
			args = append(args, ownerArgs...)
		}
		var found string
		if err := tx.QueryRowContext(ctx, query, args...).Scan(&found); errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx,
			`SELECT `+subscriptionColumns+` FROM subscription s WHERE s.session_id = $1 ORDER BY s.id`, found)
		if err != nil {
			return err
		}
		result, err = readSubscriptions(ctx, tx, rows, observed)
		return err
	})
	return result, observed, err
}
