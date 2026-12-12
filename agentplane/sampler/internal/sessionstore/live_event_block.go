package sessionstore

import (
	"bytes"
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

type pendingJournalFrame struct {
	sequence uint64
	wire     []byte
	frame    []byte
}

func readLiveTail(ctx context.Context, q journalQueryer, sessionID string, through uint64, profile eventblock.Profile) ([]pendingJournalFrame, error) {
	rows, err := q.QueryContext(ctx, liveJournalTailQuery,
		sessionID, earliestJournalBlockStart(through), through, eventblock.MaxEntries,
		profile.TargetBytes, profile.TargetEntries, eventblock.MaxStoredBytes, eventcodec.GzipThreshold, []byte(eventcodec.GzipHeader))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var frames []pendingJournalFrame
	for rows.Next() {
		var frame pendingJournalFrame
		if err := rows.Scan(&frame.sequence, &frame.wire); err != nil {
			return nil, err
		}
		frame.frame, err = eventcodec.UnpackPackableEntry(frame.wire)
		if err != nil {
			return nil, fmt.Errorf("unpack live event at cursor %d: %w", frame.sequence, err)
		}
		frames = append(frames, frame)
	}
	return frames, rows.Err()
}

// sealJournalTail evaluates only the bounded live tail. A tail remains in ordinary
// rows until the profile seals it or a cursor gap ends its stream.
func sealJournalTail(ctx context.Context, tx *sql.Tx, sessionID string, through uint64, profile eventblock.Profile) error {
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
	packer, err := eventblock.NewPacker(profile)
	if err != nil {
		return err
	}
	for start := 0; start < len(frames); {
		if !packableJournalFrame(frames[start]) {
			start++
			continue
		}
		end := start + 1
		for end < len(frames) && packableJournalFrame(frames[end]) && frames[end].sequence == frames[end-1].sequence+1 {
			end++
		}
		flushTail := end < len(frames)
		stream := frames[start:end]
		for offset := 0; offset < len(stream); {
			wireFrames := make([][]byte, len(stream)-offset)
			for i := range wireFrames {
				wireFrames[i] = stream[offset+i].frame
			}
			cut := packer.Next(wireFrames, flushTail)
			switch cut.Decision {
			case eventblock.NeedMore:
				offset = len(stream)
			case eventblock.Standalone:
				offset += cut.N
			case eventblock.Seal:
				selected := stream[offset : offset+cut.N]
				payload, err := packer.Encode(wireFrames[:cut.N])
				if err != nil {
					return err
				}
				storedBytes := 0
				for _, frame := range selected {
					storedBytes += len(frame.wire)
				}
				if len(payload) < storedBytes {
					if err := insertLiveJournalBlock(ctx, tx, sessionID, selected, payload); err != nil {
						return err
					}
				}
				offset += cut.N
			default:
				return fmt.Errorf("unknown event block decision %d", cut.Decision)
			}
		}
		start = end
	}
	return nil
}

func packableJournalFrame(frame pendingJournalFrame) bool {
	return len(frame.frame) > 0
}

func insertLiveJournalBlock(ctx context.Context, tx *sql.Tx, sessionID string, source []pendingJournalFrame, payload []byte) error {
	first, last := source[0].sequence, source[len(source)-1].sequence
	if uint64(len(source)) != last-first+1 {
		return fmt.Errorf("noncontiguous live journal block %d–%d", first, last)
	}
	decoded, err := decodeAPBJournalBlock(payload, first, last)
	if err != nil {
		return fmt.Errorf("verify live event block %d–%d: %w", first, last, err)
	}
	for i, original := range source {
		if !bytes.Equal(decoded[i], original.frame) {
			return fmt.Errorf("live event block frame at cursor %d changed during encoding", original.sequence)
		}
	}
	if _, err := tx.ExecContext(ctx, insertJournalBlock, sessionID, first, last, payload); err != nil {
		return err
	}
	deleted, err := tx.ExecContext(ctx, `DELETE FROM sampler_event WHERE session_id=$1 AND sequence BETWEEN $2 AND $3`,
		sessionID, first, last)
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
