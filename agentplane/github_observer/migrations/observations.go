package migrations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/storagecodec"
	"github.com/lib/pq"
)

// Convert the small tables inside Goose. Use physical row addresses only
// within this transaction, with the rows locked until the update commits.
func observations(ctx context.Context, tx *sql.Tx) error {
	for _, table := range []string{
		"github_commit_current", "github_commit_event", "github_commit_subscription_snapshot",
		"github_pr_state_current", "github_pr_state_event", "github_pr_state_subscription_snapshot",
		"github_mergeability_event", "github_comment_event", "github_delivery_work",
	} {
		if err := convertTable(ctx, tx, table); err != nil {
			return fmt.Errorf("convert %s: %w", table, err)
		}
	}
	return nil
}

func convertTable(ctx context.Context, tx *sql.Tx, table string) error {
	event, source, destination := "event", "payload_json", "payload_proto"
	switch table {
	case "github_delivery_work":
		event, source, destination = "'work'", "projection", "projection_proto"
	case "github_comment_event":
		source = "payload"
	case "github_mergeability_event":
		event = "'mergeability'"
	}
	// A server cursor keeps large comments out of memory between batches.
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`DECLARE payloads NO SCROLL CURSOR FOR
 SELECT ctid::text,%s,%s FROM %s WHERE %s IS NULL AND %s IS NOT NULL FOR UPDATE`, event, source, table, destination, source)); err != nil {
		return err
	}
	for {
		rows, err := tx.QueryContext(ctx, "FETCH 256 FROM payloads")
		if err != nil {
			return err
		}
		var ids pq.StringArray
		var messages pq.ByteaArray
		for rows.Next() {
			var id, kind string
			var raw []byte
			if err := rows.Scan(&id, &kind, &raw); err != nil {
				rows.Close()
				return err
			}
			var wire []byte
			if kind == "work" {
				var work state.Projection
				if err := json.Unmarshal(raw, &work); err != nil {
					rows.Close()
					return err
				}
				wire, err = work.Encode()
			} else {
				wire, err = storagecodec.MigrateObservation(kind, raw)
			}
			if err != nil {
				rows.Close()
				return fmt.Errorf("%s row %s: %w", kind, id, err)
			}
			ids = append(ids, id)
			messages = append(messages, wire)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		if len(ids) == 0 {
			break
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`UPDATE %s t SET %s=b.wire
 FROM unnest($1::text[], $2::bytea[]) AS b(id,wire) WHERE t.ctid=b.id::tid`, table, destination), ids, messages); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, "CLOSE payloads")
	return err
}
