package migrations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
	"github.com/agentydragon/ducktape/agentplane/journal/responsesummary"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/eventcodec"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"
)

// The response summary migrations rewrite journal entries and intent results stored with whole provider
// response objects (agentplane/docs/adr_provider_recording.md) to what today's writers store. They run after
// every writer stores summaries, so no older writer adds a whole object behind a cursor. Standalone entries go
// before blocks: sealing packs standalone entries into a new block, which can land behind the block cursor.
//
// A journal batch holds the lock its Sessions' journal writers and repacking take. Export resumes from the
// cursor History announces, so History never compares a rewritten entry with an exported original.

// journalKey is a sampler_event or sampler_event_block primary key.
type journalKey struct {
	SessionID string `json:"session_id"`
	Sequence  int64  `json:"sequence"`
}

// responseSummaryEvents rewrites standalone journal entries, page keys per batch.
func responseSummaryEvents(page int) background.Batch[journalKey] {
	return func(ctx context.Context, tx *sql.Tx, after *journalKey) (background.Step[journalKey], error) {
		return rewriteJournal(ctx, tx, after, page, `SELECT session_id, sequence FROM sampler_event
			WHERE (session_id, sequence) > ($1, $2) ORDER BY session_id, sequence LIMIT $3`,
			func(key journalKey) (bool, error) {
				var stored []byte
				err := tx.QueryRowContext(ctx, `SELECT entry FROM sampler_event WHERE session_id = $1 AND sequence = $2 FOR UPDATE`,
					key.SessionID, key.Sequence).Scan(&stored)
				if errors.Is(err, sql.ErrNoRows) {
					return false, nil // Sealed into a block since the page was read; the block migration rewrites it.
				}
				if err != nil {
					return false, err
				}
				frame, err := eventcodec.UnpackPackableEntry(stored)
				if err != nil || frame == nil {
					// A nil frame is an entry larger than a block holds: no response event is that large unfragmented.
					return false, err
				}
				frames := [][]byte{frame}
				if !summarizeEntries(key, frames) {
					return false, nil
				}
				encoded, err := eventcodec.Encode(frames[0])
				if err != nil {
					return false, err
				}
				_, err = tx.ExecContext(ctx, `UPDATE sampler_event SET entry = $3 WHERE session_id = $1 AND sequence = $2`,
					key.SessionID, key.Sequence, encoded)
				return err == nil, err
			})
	}
}

// responseSummaryBlocks rewrites journal blocks, page keys per batch.
func responseSummaryBlocks(page int) background.Batch[journalKey] {
	return func(ctx context.Context, tx *sql.Tx, after *journalKey) (background.Step[journalKey], error) {
		// Encode reads only the codec and level from a profile; these are the Sampler's defaults.
		packer, err := eventblock.NewPacker(eventblock.DefaultProfile(eventblock.MaxEntries))
		if err != nil {
			return background.Step[journalKey]{}, err
		}
		return rewriteJournal(ctx, tx, after, page, `SELECT session_id, first_sequence FROM sampler_event_block
			WHERE (session_id, first_sequence) > ($1, $2) ORDER BY session_id, first_sequence LIMIT $3`,
			func(key journalKey) (bool, error) {
				var last int64
				var stored []byte
				err := tx.QueryRowContext(ctx, `SELECT last_sequence, payload FROM sampler_event_block
					WHERE session_id = $1 AND first_sequence = $2 FOR UPDATE`, key.SessionID, key.Sequence).Scan(&last, &stored)
				if errors.Is(err, sql.ErrNoRows) {
					return false, nil // Repacked since the page was read.
				}
				if err != nil {
					return false, err
				}
				frames, err := eventblock.Decode(stored)
				if err != nil {
					return false, fmt.Errorf("decode sampler journal block %+v: %w", key, err)
				}
				if int64(len(frames)) != last-key.Sequence+1 {
					return false, fmt.Errorf("sampler journal block %+v holds %d entries through cursor %d", key, len(frames), last)
				}
				if !summarizeEntries(key, frames) {
					return false, nil
				}
				encoded, err := packer.Encode(frames)
				if err != nil {
					return false, err
				}
				_, err = tx.ExecContext(ctx, `UPDATE sampler_event_block SET payload = $3 WHERE session_id = $1 AND first_sequence = $2`,
					key.SessionID, key.Sequence, encoded)
				return err == nil, err
			})
	}
}

// rewriteJournal pages journal keys and rewrites each key's storage under its Session's lock. A Session a serving
// writer holds ends the page before its first key, so the next batch resumes there. Only a page that would make no
// progress waits for the lock, bounded by the Runner's lock timeout: a skipped key would cost a whole new pass
// over the journal.
func rewriteJournal(ctx context.Context, tx *sql.Tx, after *journalKey, page int, pageQuery string, rewrite func(journalKey) (bool, error)) (background.Step[journalKey], error) {
	var step background.Step[journalKey]
	var start journalKey // Sequences are positive, so the zero key precedes every row.
	if after != nil {
		start = *after
	}
	keys, err := journalPage(ctx, tx, pageQuery, start, page)
	if err != nil || len(keys) == 0 {
		return step, err
	}
	locked := map[string]bool{}
	for _, key := range keys {
		if !locked[key.SessionID] {
			query := `SELECT id FROM sampler_session WHERE id = $1 FOR UPDATE SKIP LOCKED`
			if step.Next == nil {
				query = `SELECT id FROM sampler_session WHERE id = $1 FOR UPDATE`
			}
			var id string
			if err := tx.QueryRowContext(ctx, query, key.SessionID).Scan(&id); errors.Is(err, sql.ErrNoRows) && step.Next != nil {
				break // A writer holds this Session; the next batch starts at it.
			} else if err != nil {
				return step, err
			}
			locked[key.SessionID] = true
		}
		changed, err := rewrite(key)
		if err != nil {
			return step, err
		}
		if changed {
			step.Rows++
		}
		next := key
		step.Next = &next
	}
	return step, nil
}

func journalPage(ctx context.Context, tx *sql.Tx, query string, start journalKey, page int) ([]journalKey, error) {
	rows, err := tx.QueryContext(ctx, query, start.SessionID, start.Sequence, page)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []journalKey
	for rows.Next() {
		var key journalKey
		if err := rows.Scan(&key.SessionID, &key.Sequence); err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}

// summarizeEntries rewrites the entries among frames that hold a whole response object, and reports whether any
// did. frames hold consecutive cursors from key.Sequence.
func summarizeEntries(key journalKey, frames [][]byte) bool {
	changed := false
	for index, frame := range frames {
		cursor := key.Sequence + int64(index)
		entry := new(eventlogpb.EventEntry)
		if err := proto.Unmarshal(frame, entry); err != nil || entry.GetCursor() != uint64(cursor) {
			// Readers reject the same entry; this migration leaves it for them to report.
			slog.Warn("leaving an undecodable sampler journal entry", "session_id", key.SessionID, "cursor", cursor, "error", err)
			continue
		}
		summarized, err := responsesummary.Record(entry.GetEvent().GetBoundaryRecord())
		if err != nil {
			slog.Warn("leaving a sampler journal record that is not a JSON object", "session_id", key.SessionID, "cursor", cursor, "error", err)
			continue
		}
		if !summarized {
			continue
		}
		wire, err := proto.MarshalOptions{Deterministic: true}.Marshal(entry)
		if err != nil {
			slog.Warn("leaving a sampler journal entry that does not re-encode", "session_id", key.SessionID, "cursor", cursor, "error", err)
			continue
		}
		frames[index] = wire
		changed = true
	}
	return changed
}

// intentKey is a sampler_intent primary key.
type intentKey struct {
	ID uuid.UUID `json:"id"`
}

// responseSummaryIntents rewrites settled sampling and compaction results, page intent keys per batch. Writers
// set a result once, so a settled row is locked only briefly by readers.
func responseSummaryIntents(page int) background.Batch[intentKey] {
	return func(ctx context.Context, tx *sql.Tx, after *intentKey) (background.Step[intentKey], error) {
		var step background.Step[intentKey]
		var start intentKey // The nil UUID precedes every intent ID.
		if after != nil {
			start = *after
		}
		keys, err := intentPage(ctx, tx, start.ID, page)
		if err != nil || len(keys) == 0 {
			return step, err
		}
		last, err := uuid.Parse(keys[len(keys)-1])
		if err != nil {
			return step, err
		}
		step.Next = &intentKey{ID: last}
		rows, err := tx.QueryContext(ctx, `SELECT id, result_json::text FROM sampler_intent
			WHERE id = ANY($1::uuid[]) AND effect_kind IN ('sampling', 'compaction') AND result_json IS NOT NULL
			FOR UPDATE`, keys)
		if err != nil {
			return step, err
		}
		results := map[uuid.UUID][]byte{}
		for rows.Next() {
			var id uuid.UUID
			var result []byte
			if err := rows.Scan(&id, &result); err != nil {
				rows.Close()
				return step, err
			}
			results[id] = result
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return step, err
		}
		var ids pq.StringArray
		var summaries pq.StringArray
		for id, result := range results {
			summary, err := responsesummary.ResultJSON(result)
			if err != nil {
				slog.Warn("leaving a sampler intent result that is not a JSON object", "intent_id", id, "error", err)
				continue
			}
			if summary != nil {
				ids = append(ids, id.String())
				summaries = append(summaries, string(summary))
			}
		}
		if len(ids) == 0 {
			return step, nil
		}
		updated, err := tx.ExecContext(ctx, `UPDATE sampler_intent i SET result_json = r.result::json
			FROM unnest($1::uuid[], $2::text[]) AS r(id, result) WHERE i.id = r.id`, ids, summaries)
		if err != nil {
			return step, err
		}
		step.Rows, err = updated.RowsAffected()
		return step, err
	}
}

func intentPage(ctx context.Context, tx *sql.Tx, after uuid.UUID, page int) (pq.StringArray, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM sampler_intent WHERE id > $1 ORDER BY id LIMIT $2`, after, page)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids pq.StringArray
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
