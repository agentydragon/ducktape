package sessionstore

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/eventblock"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/eventcodec"
)

const insertJournalBlock = `INSERT INTO sampler_event_block(session_id,first_sequence,last_sequence,payload) VALUES($1,$2,$3,$4)`

// Keep the small-tail guard in the same query as the bounded payload read. It
// only skips decoding when stored lengths are exact: uncompressed rows below
// eventcodec's gzip threshold. Unknown/compressed rows fall through to the
// unchanged packer path.
const liveJournalTailQuery = `
	WITH tail AS (
		SELECT sequence,entry,octet_length(entry) AS stored_bytes FROM sampler_event
		WHERE session_id=$1 AND sequence BETWEEN $2 AND $3
		ORDER BY sequence DESC LIMIT $4
	), summary AS (
		SELECT count(*) AS entry_count,min(sequence) AS first_sequence,max(sequence) AS last_sequence,
			sum(stored_bytes+4) AS framed_bytes,
			COALESCE(bool_and(CASE
				WHEN stored_bytes >= $8 THEN FALSE
				ELSE substring(entry FROM 1 FOR octet_length($9::bytea)) <> $9
			END),TRUE) AS known_small_raw
		FROM tail
	), guard AS (
		SELECT CASE WHEN entry_count=0 THEN TRUE ELSE
			entry_count < $6
			AND last_sequence::bigint-first_sequence::bigint+1=entry_count
			AND framed_bytes < $5
			AND known_small_raw
		END AS skip_payload
		FROM summary
	), bounded AS (
		SELECT *,row_number() OVER (ORDER BY sequence DESC) AS ordinal,
			sum(stored_bytes) OVER (ORDER BY sequence DESC ROWS UNBOUNDED PRECEDING) AS cumulative_bytes
		FROM tail
	)
	SELECT bounded.sequence,CASE WHEN bounded.cumulative_bytes<=$7 THEN bounded.entry END
	FROM bounded
	WHERE NOT (SELECT skip_payload FROM guard)
		AND (bounded.cumulative_bytes<=$7 OR bounded.ordinal=1 OR bounded.cumulative_bytes-bounded.stored_bytes<$7)
	ORDER BY bounded.sequence`

func readLiveTail(ctx context.Context, q journalQueryer, sessionID string, through uint64, profile eventblock.Profile) ([]packingEntry, error) {
	rows, err := q.QueryContext(ctx, liveJournalTailQuery,
		sessionID, earliestJournalBlockStart(through), through, eventblock.MaxEntries,
		profile.TargetBytes, profile.TargetEntries, eventblock.MaxStoredBytes, eventcodec.GzipThreshold, []byte(eventcodec.GzipHeader))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var frames []packingEntry
	for rows.Next() {
		var frame packingEntry
		if err := rows.Scan(&frame.sequence, &frame.standaloneWire); err != nil {
			return nil, err
		}
		frame.frame, err = eventcodec.UnpackPackableEntry(frame.standaloneWire)
		if err != nil {
			return nil, fmt.Errorf("unpack live event at cursor %d: %w", frame.sequence, err)
		}
		frames = append(frames, frame)
	}
	return frames, rows.Err()
}

// sealJournalTail evaluates only the bounded live tail. A tail remains in ordinary
// rows until the profile seals it or a cursor gap ends its stream.
func (s *Store) sealJournalTail(ctx context.Context, tx *sql.Tx, sessionID string, through uint64) error {
	profile := s.eventBlockProfile
	if err := profile.Validate(); err != nil {
		return err
	}
	frames, err := readLiveTail(ctx, tx, sessionID, through, profile)
	if err != nil {
		return err
	}
	if len(frames) == 0 {
		return nil
	}
	return s.packLiveJournal(frames, through, func(source []packingEntry, payload []byte) error {
		stored, comparable := standaloneBytes(source)
		if payload == nil || !comparable || len(payload) >= stored {
			return nil
		}
		return insertLiveJournalBlock(ctx, tx, sessionID, source, payload)
	})
}

// Keep one idle encoder per store. An overlapping flush can allocate its own
// instead of waiting for another transaction's block writes.
func (s *Store) packLiveJournal(frames []packingEntry, through uint64, emit func([]packingEntry, []byte) error) error {
	packer := s.idleJournalPacker.Swap(nil)
	if packer == nil || packer.Profile() != s.eventBlockProfile {
		var err error
		packer, err = eventblock.NewPacker(s.eventBlockProfile)
		if err != nil {
			return err
		}
	}
	err := packJournal(frames, packer, through, false, emit)
	s.idleJournalPacker.CompareAndSwap(nil, packer)
	return err
}

func insertLiveJournalBlock(ctx context.Context, tx *sql.Tx, sessionID string, source []packingEntry, payload []byte) error {
	first, last := source[0].sequence, source[len(source)-1].sequence
	if err := verifyJournalBlock(payload, first, last, source); err != nil {
		return err
	}
	deleted, err := tx.ExecContext(ctx, `WITH installed AS (
		`+insertJournalBlock+` RETURNING session_id,first_sequence,last_sequence
	) DELETE FROM sampler_event e USING installed b
	WHERE e.session_id=b.session_id AND e.sequence BETWEEN b.first_sequence AND b.last_sequence`,
		sessionID, first, last, payload)
	if err != nil {
		return err
	}
	count, err := deleted.RowsAffected()
	if err != nil {
		return err
	}
	if count != int64(len(source)) {
		return fmt.Errorf("deleted %d live journal rows while sealing %d–%d", count, first, last)
	}
	return nil
}
