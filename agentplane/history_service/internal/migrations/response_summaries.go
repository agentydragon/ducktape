package migrations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
	"github.com/agentydragon/ducktape/agentplane/journal/responsesummary"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"
)

// The response summary migrations rewrite the whole provider response objects in the Sampler boundary records
// History stores (agentplane/docs/adr_provider_recording.md) with responsesummary.Record, which also rewrites
// the Sampler's journal, so both journals keep the same payloads. They run after every Sampler writer stores
// summaries. Rows go before blocks: ingress seals rows into a new block, which can land behind the block cursor.
//
// Only boundary-record entries hold responses, so a batch walks Sessions in id order and reads each one's
// entries of that kind through the kind index. It holds the session_history row lock that ingress and
// repacking take.

// sessionKey is a scan position: entries of SessionID after Cursor remain, then every later Session.
type sessionKey struct {
	SessionID uuid.UUID `json:"session_id"`
	Cursor    int64     `json:"cursor"`
}

// boundaryRecords is the session_event and session_event_block kind of boundary-record entries.
var boundaryRecords = int32(historypb.EventKind_EVENT_KIND_BOUNDARY_RECORD)

// sessionsPerBatch bounds the Sessions without boundary records that one batch passes over.
const sessionsPerBatch = 256

// sessionRewrite rewrites up to limit entries of session after cursor, with the Session's lock held. It returns
// the entries it read, the entries it changed and the cursor of the last one read.
type sessionRewrite func(ctx context.Context, tx *sql.Tx, session uuid.UUID, after int64, limit int) (read int, changed int64, last int64, err error)

// responseSummaryRows rewrites session_event rows, up to page per batch.
func responseSummaryRows(page int) background.Batch[sessionKey] {
	return func(ctx context.Context, tx *sql.Tx, after *sessionKey) (background.Step[sessionKey], error) {
		return rewriteSessions(ctx, tx, after, page, `SELECT EXISTS (SELECT FROM session_event
			WHERE session_id = $1 AND kind = $2 AND cursor > $3)`, summarizeRows)
	}
}

// responseSummaryBlocks rewrites session_event_block rows, up to page per batch.
func responseSummaryBlocks(page int) background.Batch[sessionKey] {
	packer, err := eventblock.NewPacker(eventblock.DefaultProfile(eventblock.MaxEntries))
	return func(ctx context.Context, tx *sql.Tx, after *sessionKey) (background.Step[sessionKey], error) {
		if err != nil {
			return background.Step[sessionKey]{}, err
		}
		return rewriteSessions(ctx, tx, after, page, `SELECT EXISTS (SELECT FROM session_event_block
			WHERE session_id = $1 AND kind = $2 AND first_cursor > $3)`, summarizeBlocks(packer))
	}
}

// rewriteSessions runs rewrite on Sessions from after until limit entries are read. A Session another
// transaction has locked ends the batch rather than being skipped, because a skip costs another pass over every
// Session; the batch waits for it, up to the Runner's lock_timeout, only when it has made no progress.
func rewriteSessions(ctx context.Context, tx *sql.Tx, after *sessionKey, limit int, pending string, rewrite sessionRewrite) (background.Step[sessionKey], error) {
	var step background.Step[sessionKey]
	var key sessionKey
	if after != nil {
		key = *after
	}
	for visited := 0; limit > 0 && visited < sessionsPerBatch; visited++ {
		var session uuid.UUID
		err := tx.QueryRowContext(ctx, `SELECT id FROM session_history WHERE id >= $1 ORDER BY id LIMIT 1`, key.SessionID).Scan(&session)
		if errors.Is(err, sql.ErrNoRows) {
			step.Next = nil
			return step, nil
		}
		if err != nil {
			return step, err
		}
		if session != key.SessionID {
			key = sessionKey{SessionID: session}
		}
		var found bool
		if err := tx.QueryRowContext(ctx, pending, session, boundaryRecords, key.Cursor).Scan(&found); err != nil {
			return step, err
		}
		if found {
			lock := `SELECT 1 FROM session_history WHERE id = $1 FOR UPDATE`
			if step.Next != nil {
				lock += ` SKIP LOCKED`
			}
			switch err := tx.QueryRowContext(ctx, lock, session).Scan(new(int)); {
			case errors.Is(err, sql.ErrNoRows) && step.Next != nil:
				return step, nil // Busy: the next batch starts at this Session.
			case errors.Is(err, sql.ErrNoRows):
				found = false // Deleted while waiting.
			case err != nil:
				return step, err
			}
		}
		if found {
			read, changed, last, err := rewrite(ctx, tx, session, key.Cursor, limit)
			if err != nil {
				return step, fmt.Errorf("Session %s after cursor %d: %w", session, key.Cursor, err)
			}
			step.Rows += changed
			limit -= read
			if read > 0 {
				key.Cursor = last
				next := key
				step.Next = &next
			}
			if limit <= 0 {
				return step, nil // The Session may have more.
			}
		}
		var successor uuid.UUID
		err = tx.QueryRowContext(ctx, `SELECT id FROM session_history WHERE id > $1 ORDER BY id LIMIT 1`, session).Scan(&successor)
		if errors.Is(err, sql.ErrNoRows) {
			step.Next = nil
			return step, nil
		}
		if err != nil {
			return step, err
		}
		key = sessionKey{SessionID: successor}
		next := key
		step.Next = &next
	}
	return step, nil
}

func summarizeRows(ctx context.Context, tx *sql.Tx, session uuid.UUID, after int64, limit int) (int, int64, int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT cursor, payload FROM session_event
		WHERE session_id = $1 AND kind = $2 AND cursor > $3 ORDER BY cursor LIMIT $4`, session, boundaryRecords, after, limit)
	if err != nil {
		return 0, 0, 0, err
	}
	defer rows.Close()
	var read int
	var last int64
	var cursors pq.Int64Array
	var payloads pq.ByteaArray
	for rows.Next() {
		var payload []byte
		if err := rows.Scan(&last, &payload); err != nil {
			return 0, 0, 0, err
		}
		read++
		if summary := summarizeEntry(session, last, payload); summary != nil {
			cursors = append(cursors, last)
			payloads = append(payloads, summary)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, 0, 0, err
	}
	if len(cursors) == 0 {
		return read, 0, last, nil
	}
	result, err := tx.ExecContext(ctx, `UPDATE session_event e SET payload = r.payload
		FROM unnest($2::bigint[], $3::bytea[]) AS r(cursor, payload) WHERE e.session_id = $1 AND e.cursor = r.cursor`,
		session, cursors, payloads)
	if err != nil {
		return 0, 0, 0, err
	}
	changed, err := result.RowsAffected()
	return read, changed, last, err
}

// summarizeBlocks rewrites blocks whose cursor and size index agrees with their payload; History checks that
// index when it reads or repacks a block. A rewritten frame's size is its new proto size.
func summarizeBlocks(packer *eventblock.Packer) sessionRewrite {
	return func(ctx context.Context, tx *sql.Tx, session uuid.UUID, after int64, limit int) (int, int64, int64, error) {
		type block struct {
			first   int64
			cursors pq.Int64Array
			sizes   pq.Int32Array
			payload []byte
		}
		rows, err := tx.QueryContext(ctx, `SELECT first_cursor, cursors, sizes, payload FROM session_event_block
			WHERE session_id = $1 AND kind = $2 AND first_cursor > $3 ORDER BY first_cursor LIMIT $4`, session, boundaryRecords, after, limit)
		if err != nil {
			return 0, 0, 0, err
		}
		var blocks []block
		for rows.Next() {
			var b block
			if err := rows.Scan(&b.first, &b.cursors, &b.sizes, &b.payload); err != nil {
				rows.Close()
				return 0, 0, 0, err
			}
			blocks = append(blocks, b)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return 0, 0, 0, err
		}
		var changed int64
		for _, b := range blocks {
			frames, err := eventblock.Decode(b.payload)
			if err != nil || len(frames) != len(b.cursors) || len(frames) != len(b.sizes) {
				slog.WarnContext(ctx, "response summary left an unreadable History block", "session_id", session, "first_cursor", b.first, "error", err)
				continue
			}
			rewritten := false
			for index, frame := range frames {
				if summary := summarizeEntry(session, b.cursors[index], frame); summary != nil {
					frames[index], b.sizes[index] = summary, int32(len(summary))
					rewritten = true
				}
			}
			if !rewritten {
				continue
			}
			payload, err := packer.Encode(frames)
			if err != nil {
				return 0, 0, 0, err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE session_event_block SET sizes = $3, payload = $4
				WHERE session_id = $1 AND first_cursor = $2`, session, b.first, b.sizes, payload); err != nil {
				return 0, 0, 0, err
			}
			changed++
		}
		var last int64
		if len(blocks) > 0 {
			last = blocks[len(blocks)-1].first
		}
		return len(blocks), changed, last, nil
	}
}

// summarizeEntry returns the stored entry with its response summarized, or nil when it holds none. An entry
// that doesn't decode as the boundary record at cursor stays as stored, with a warning.
func summarizeEntry(session uuid.UUID, cursor int64, frame []byte) []byte {
	summary, err := summarize(cursor, frame)
	if err != nil {
		slog.Warn("response summary left a History entry whole", "session_id", session, "cursor", cursor, "error", err)
	}
	return summary
}

func summarize(cursor int64, frame []byte) ([]byte, error) {
	entry := new(eventlogpb.EventEntry)
	if err := proto.Unmarshal(frame, entry); err != nil {
		return nil, err
	}
	record := entry.GetEvent().GetBoundaryRecord()
	if int64(entry.GetCursor()) != cursor || record == nil {
		return nil, errors.New("entry is not the boundary record at its cursor")
	}
	if changed, err := responsesummary.Record(record); err != nil || !changed {
		return nil, err
	}
	return proto.MarshalOptions{Deterministic: true}.Marshal(entry)
}
