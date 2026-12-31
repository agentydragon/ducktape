package migrations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/storagecodec"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/lib/pq"
)

const deliveryMigration = "delivery_fact_proto"

func deliveryBatch(ctx context.Context, tx *sql.Tx, after *int64) (background.Step[int64], error) {
	// Page before filtering. A pass over already converted rows is still bounded.
	return convertDeliveries(ctx, tx, `SELECT position FROM github_delivery WHERE position > $1 ORDER BY position LIMIT 256`, after, false)
}

// DrainOverlap converts a page of receipts written by old replicas, even if
// the Runner already finished. Queue entries disappear in the same commit.
// CLEANUP(added 2026-12-31): remove with github_delivery_overlap once
// all replicas write protos, the Runner finished and the queue is empty.
func DrainOverlap(ctx context.Context, db *sql.DB) error {
	return postgres.Transaction(ctx, db, sql.TxOptions{}, func(tx *sql.Tx) error {
		_, err := convertDeliveries(ctx, tx, `SELECT position FROM github_delivery_overlap WHERE position > $1 ORDER BY position LIMIT 256`, nil, true)
		return err
	})
}

func convertDeliveries(ctx context.Context, tx *sql.Tx, page string, after *int64, overlap bool) (background.Step[int64], error) {
	var step background.Step[int64]
	var start int64
	if after != nil {
		start = *after
	}
	rows, err := tx.QueryContext(ctx, `WITH page AS MATERIALIZED (`+page+`),
 locked AS MATERIALIZED (
 SELECT position,event,fact_json,fact_proto IS NULL AND json_typeof(fact_json)<>'null' AS pending
 FROM github_delivery WHERE position IN (SELECT position FROM page)
 FOR UPDATE SKIP LOCKED)
 SELECT page.position,locked.position IS NULL,coalesce(pending,false),coalesce(event,''),
 CASE WHEN pending THEN fact_json END FROM page LEFT JOIN locked USING(position) ORDER BY page.position`, start)
	if err != nil {
		return step, err
	}
	var positions, processed pq.Int64Array
	var wires pq.ByteaArray
	var replay, replayOnly int
	var refs, heads, times []sql.NullString
	for rows.Next() {
		var position int64
		var skipped, pending bool
		var event string
		var payload []byte
		if err := rows.Scan(&position, &skipped, &pending, &event, &payload); err != nil {
			rows.Close()
			return step, err
		}
		step.Next = &position
		if skipped {
			step.Skipped++
			continue
		}
		if overlap {
			processed = append(processed, position)
		}
		if !pending {
			continue
		}
		stored, wire, err := storagecodec.EncodeFact(payload)
		if err != nil {
			rows.Close()
			return step, fmt.Errorf("decode delivery %d: %w", position, err)
		}
		positions = append(positions, position)
		wires = append(wires, wire)
		if stored.Replay != nil {
			replay++
		}
		var ref, head, updated sql.NullString
		if fact := stored.Fact; fact != nil {
			ref = sql.NullString{String: fact.GetRef(), Valid: fact.Ref != nil}
			head = sql.NullString{String: fact.GetAfter(), Valid: fact.After != nil}
			if at := storagecodec.UpdatedAt(event, fact); at != nil {
				updated = sql.NullString{String: *storagecodec.Timestamp(*at), Valid: true}
			}
		} else {
			replayOnly++
		}
		refs = append(refs, ref)
		heads = append(heads, head)
		times = append(times, updated)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return step, err
	}
	if len(positions) > 0 {
		result, err := tx.ExecContext(ctx, `UPDATE github_delivery d
 SET fact_proto=b.wire,push_ref=b.ref,push_after=b.head,provider_updated_at=b.updated
 FROM unnest($1::bigint[],$2::bytea[],$3::text[],$4::text[],$5::timestamptz[])
 AS b(position,wire,ref,head,updated) WHERE d.position=b.position`, positions, wires, pq.Array(refs), pq.Array(heads), pq.Array(times))
		if err != nil {
			return step, err
		}
		step.Rows, err = result.RowsAffected()
		if err != nil {
			return step, err
		}
		slog.InfoContext(ctx, "GitHub fact backfill batch", "overlap", overlap, "rows", step.Rows, "replay", replay, "replay_only", replayOnly)
	}
	if len(processed) > 0 {
		_, err = tx.ExecContext(ctx, "DELETE FROM github_delivery_overlap WHERE position = ANY($1)", processed)
	}
	return step, err
}
