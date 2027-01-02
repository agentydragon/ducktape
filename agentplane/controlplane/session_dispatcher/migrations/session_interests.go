package migrations

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/subscriptions/api/notificationspb"
	"google.golang.org/protobuf/proto"
)

// Walk the Session sources in UUID order, closing each page before updating
// on the same transaction. Only source_spec changes; existing subscriptions
// retain their IDs, decision, expiration, history and observation checkpoint.
func backfillSessionInterests(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, "SET LOCAL lock_timeout = '1s'"); err != nil {
		return err
	}
	var after *string
	for {
		rows, err := tx.QueryContext(ctx, `
			SELECT subscription_id::text, source_spec
			FROM mailbox_subscription
			WHERE provider = 'sessions' AND ($1::uuid IS NULL OR subscription_id > $1::uuid)
			ORDER BY subscription_id
			LIMIT 256`, after)
		if err != nil {
			return err
		}
		type storedSource struct {
			id   string
			wire []byte
		}
		page, err := func() ([]storedSource, error) {
			defer rows.Close()
			var sources []storedSource
			for rows.Next() {
				var source storedSource
				if err := rows.Scan(&source.id, &source.wire); err != nil {
					return nil, err
				}
				sources = append(sources, source)
			}
			return sources, rows.Err()
		}()
		if err != nil {
			return err
		}
		if len(page) == 0 {
			return nil
		}
		for _, row := range page {
			source := new(notificationspb.Source)
			if err := proto.Unmarshal(row.wire, source); err != nil {
				return fmt.Errorf("decode Session subscription %s: %w", row.id, err)
			}
			session := source.GetSession()
			if session == nil {
				return fmt.Errorf("subscription %s has provider sessions but no Session source", row.id)
			}
			if len(session.GetEvents()) != 0 {
				continue
			}
			session.Events = []notificationspb.SessionEventName{notificationspb.SessionEventName_SESSION_EVENT_NAME_STATUS_CHANGED}
			wire, err := proto.Marshal(source)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE mailbox_subscription SET source_spec = $1 WHERE subscription_id = $2`, wire, row.id); err != nil {
				return fmt.Errorf("update Session subscription %s: %w", row.id, err)
			}
		}
		after = &page[len(page)-1].id
	}
}
