package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"math"

	"github.com/agentydragon/ducktape/agentplane/eventblock"
	"github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/journalproof"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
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
	return s.samplerJournal(ctx, nil, journal, false)
}

// lock takes the same Session lock as Append and maintenance.
func (s *Store) samplerJournal(ctx context.Context, tx *sql.Tx, j SamplerJournal, lock bool) (Protection, error) {
	if !s.isSamplerWriter(j.Writer) || s.readScope != nil {
		return Protection{}, ErrWriterMismatch
	}
	if j.SessionID == uuid.Nil || j.Source == "" || !j.Identity.valid() || j.Executor.Namespace == "" || j.Executor.Name == "" || j.Executor.UID == "" {
		return Protection{}, ErrInvalidArgument
	}
	query := `SELECT last_cursor, feed_state, protected_through, (SELECT store_id FROM history_store)
		FROM session_history WHERE id=$1 AND writer_service_uri=$2 AND source_id=$3
		AND execution_identity_name=$4 AND execution_identity_uid=$5
		AND sandbox_namespace=$6 AND sandbox_name=$7 AND sandbox_uid=$8`
	read := s.db.QueryRowContext
	if tx != nil {
		read = tx.QueryRowContext
	}
	if lock {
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
		p, err = s.samplerJournal(ctx, tx, j, true)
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
	var err error
	through, err = originalThrough(ctx, tx, j.SessionID, after, through)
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
		if !originalSamplerEntry(entry, j.Source) {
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

func originalSamplerEntry(entry *eventlogpb.EventEntry, source string) bool {
	return entry.GetEvent() != nil && entry.GetOrigin().GetSourceId() == source &&
		entry.GetOrigin().GetSequence() == entry.GetCursor() && len(httpBodyBoundary(entry).GetPayload()) == 0
}

func originalThrough(ctx context.Context, tx *sql.Tx, id uuid.UUID, after, through uint64) (uint64, error) {
	// A tombstone is disqualifying even if a faulty repair left a payload too.
	err := tx.QueryRowContext(ctx, `SELECT LEAST($3::bigint, min(first_cursor)-1) FROM (
		SELECT first_cursor FROM session_event_settled_range WHERE session_id=$1 AND last_cursor>$2 AND first_cursor<=$3
		UNION ALL
		SELECT first_cursor FROM session_event_removed_range WHERE session_id=$1 AND last_cursor>$2 AND first_cursor<=$3
	) gaps`, id, after, through).Scan(&through)
	return through, err
}

var ErrJournalDataLoss = errors.New("protected Sampler journal data loss")

// ReadProtectedJournal reads the protected prefix in one snapshot across
// concurrent compaction and protection updates.
func (s *Store) ReadProtectedJournal(ctx context.Context, j SamplerJournal, storeID uuid.UUID, after, through uint64, limit int) ([]*eventlogpb.EventEntry, error) {
	if storeID == uuid.Nil || through <= after || through > math.MaxInt64 || limit <= 0 || limit > eventblock.MaxEntries {
		return nil, ErrInvalidArgument
	}
	var entries []*eventlogpb.EventEntry
	err := postgres.NamedTransaction(ctx, s.db, postgres.SnapshotOptions(), "history.read_protected_journal", func(tx *sql.Tx) error {
		p, err := s.samplerJournal(ctx, tx, j, false)
		if err != nil {
			return err
		}
		if p.StoreID != storeID {
			return fmt.Errorf("%w: History store UUID changed", ErrJournalDataLoss)
		}
		if p.Cursor < through || p.ProtectedThrough < through {
			return fmt.Errorf("%w: requested through %d, History committed through %d and protects through %d",
				ErrJournalDataLoss, through, p.Cursor, p.ProtectedThrough)
		}
		entries, err = readProtectedEntries(ctx, tx, j, after, min(through, after+uint64(limit)))
		return err
	})
	if err != nil {
		return nil, err
	}
	return entries, nil
}

func readProtectedEntries(ctx context.Context, tx *sql.Tx, j SamplerJournal, after, through uint64) ([]*eventlogpb.EventEntry, error) {
	original, err := originalThrough(ctx, tx, j.SessionID, after, through)
	if err != nil {
		return nil, err
	}
	if original < through {
		return nil, fmt.Errorf("%w: settlement or removal intersects cursors %d–%d", ErrJournalDataLoss, after+1, through)
	}
	count := int(through - after)
	refs, err := eventReferences(ctx, tx, j.SessionID, after, through, nil, count+1, false)
	if errors.Is(err, errEventStorageCorrupt) {
		return nil, fmt.Errorf("%w: %v", ErrJournalDataLoss, err)
	}
	if err != nil {
		return nil, err
	}
	var size int
	for i := range count {
		cursor := after + uint64(i) + 1
		if i >= len(refs) || refs[i].cursor != cursor || (i+1 < len(refs) && refs[i+1].cursor == cursor) {
			return nil, fmt.Errorf("%w: missing or overlapping entry at cursor %d", ErrJournalDataLoss, cursor)
		}
		ref := refs[i]
		if ref.size <= 0 || ref.size > eventblock.MaxBytes {
			return nil, fmt.Errorf("%w: invalid protected entry size at cursor %d", ErrJournalDataLoss, cursor)
		}
		if ref.size > eventblock.MaxBytes-size {
			refs = refs[:i]
			break
		}
		size += ref.size
	}
	entries, err := loadEntries(ctx, tx, j.SessionID, refs)
	if errors.Is(err, errEventStorageCorrupt) {
		return nil, fmt.Errorf("%w: %v", ErrJournalDataLoss, err)
	}
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if !originalSamplerEntry(entry, j.Source) {
			return nil, fmt.Errorf("%w: invalid original entry at cursor %d", ErrJournalDataLoss, entry.GetCursor())
		}
	}
	return entries, nil
}
