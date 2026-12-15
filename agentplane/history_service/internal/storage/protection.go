package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"math"

	"github.com/agentydragon/ducktape/agentplane/eventblock"
	"github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/journalproof"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
)

type SamplerJournal struct {
	SessionID uuid.UUID
	Writer    ServiceWriter
	Source    string
	Identity  Identity
	Executor  Sandbox
}

type Protection struct {
	Checkpoint
	StoreID          uuid.UUID
	ProtectedThrough uint64
}

// SamplerJournalStatus checks the retained binding in one snapshot, even if the
// original Identity has retired. No maintenance lookup may call bindWriter.
func (s *Store) SamplerJournalStatus(ctx context.Context, journal SamplerJournal) (Protection, error) {
	return s.samplerJournal(ctx, nil, journal)
}

// A non-nil transaction takes the same Session lock as Append and maintenance.
func (s *Store) samplerJournal(ctx context.Context, tx *sql.Tx, j SamplerJournal) (Protection, error) {
	if !s.isSamplerWriter(j.Writer) || s.readScope != nil {
		return Protection{}, ErrWriterMismatch
	}
	if j.SessionID == uuid.Nil || j.Source == "" || !j.Identity.valid() || j.Executor.Namespace == "" || j.Executor.Name == "" || j.Executor.UID == "" {
		return Protection{}, ErrInvalidArgument
	}
	query := `SELECT last_cursor, feed_state, protected_through, (SELECT store_id FROM history_store)
		FROM session_history WHERE id=$1 AND writer_service_uri=$2 AND source_id=$3
		AND execution_identity_name=$4 AND execution_identity_uid=$5
		AND sandbox_namespace=$6 AND environment_name=$7 AND environment_uid=$8`
	read := s.db.QueryRowContext
	if tx != nil {
		read = tx.QueryRowContext
		query += " FOR UPDATE"
	}
	var row historyRow
	var p Protection
	err := read(ctx, query, j.SessionID, j.Writer.SPIFFEID, j.Source, j.Identity.Name, j.Identity.UID,
		j.Executor.Namespace, j.Executor.Name, j.Executor.UID).Scan(&row.lastCursor, &row.feedState, &p.ProtectedThrough, &p.StoreID)
	if errors.Is(err, sql.ErrNoRows) {
		return Protection{}, ErrNotFound
	}
	if err != nil {
		return Protection{}, err
	}
	p.Checkpoint, err = row.checkpoint()
	return p, err
}

// ProtectPrefix rechecks even an already-protected page. A competing call can
// advance the durable watermark beyond what this caller actually verified.
func (s *Store) ProtectPrefix(ctx context.Context, j SamplerJournal, storeID uuid.UUID, after uint64, digests [][]byte) (Protection, uint64, error) {
	if storeID == uuid.Nil || len(digests) == 0 || len(digests) > eventblock.MaxEntries || after > math.MaxInt64-uint64(len(digests)) {
		return Protection{}, 0, ErrInvalidArgument
	}
	for _, digest := range digests {
		if len(digest) != sha256.Size {
			return Protection{}, 0, ErrInvalidArgument
		}
	}
	var p Protection
	var verified uint64
	err := postgres.NamedTransaction(ctx, s.db, sql.TxOptions{}, "history.protect_prefix", func(tx *sql.Tx) error {
		var err error
		p, err = s.samplerJournal(ctx, tx, j)
		if err != nil {
			return err
		}
		if p.StoreID != storeID || p.Seal != nil || after > p.ProtectedThrough {
			return conflict("destination changed, Session sealed or unprotected gap")
		}
		verified, err = verifyPrefix(ctx, tx, j, after, min(p.Cursor, after+uint64(len(digests))), digests)
		if err != nil || verified <= p.ProtectedThrough {
			return err
		}
		p.ProtectedThrough = verified
		_, err = tx.ExecContext(ctx, "UPDATE session_history SET protected_through=$2 WHERE id=$1", j.SessionID, verified)
		return err
	})
	if err != nil {
		return Protection{}, 0, err
	}
	return p, verified, nil
}

func verifyPrefix(ctx context.Context, tx *sql.Tx, j SamplerJournal, after, through uint64, digests [][]byte) (uint64, error) {
	// A tombstone is disqualifying even if a faulty repair left a payload too.
	err := tx.QueryRowContext(ctx, `SELECT LEAST($3::bigint, min(first_cursor)-1) FROM (
		SELECT first_cursor FROM session_event_settled_range WHERE session_id=$1 AND last_cursor>$2 AND first_cursor<=$3
		UNION ALL
		SELECT first_cursor FROM session_event_removed_range WHERE session_id=$1 AND last_cursor>$2 AND first_cursor<=$3
	) gaps`, j.SessionID, after, through).Scan(&through)
	if err != nil {
		return 0, err
	}
	// Seek one extra reference so a duplicate at the page end cannot pass.
	refs, err := eventReferences(ctx, tx, j.SessionID, after, through, nil, len(digests)+1, false)
	if err != nil {
		return 0, err
	}
	var size int
	for i, ref := range refs {
		if ref.cursor != after+uint64(i)+1 || (i+1 < len(refs) && refs[i+1].cursor == ref.cursor) ||
			ref.size <= 0 || ref.size > eventblock.MaxBytes-size {
			refs = refs[:i]
			break
		}
		size += ref.size
	}
	entries, err := loadEntries(ctx, tx, j.SessionID, refs)
	if err != nil {
		return 0, err
	}
	verified := after
	for i, entry := range entries {
		// Inline diagnostics are eligible for a later destructive policy change.
		// Only protect the immutable journal representation after detachment.
		if entry.GetEvent() == nil || entry.GetOrigin().GetSourceId() != j.Source ||
			entry.GetOrigin().GetSequence() != entry.Cursor || len(httpBodyBoundary(entry).GetPayload()) != 0 {
			break
		}
		digest, err := journalproof.DigestV1(entry)
		if err != nil {
			return 0, err
		}
		if !bytes.Equal(digest, digests[i]) {
			break
		}
		verified = entry.Cursor
	}
	return verified, nil
}
