package threads

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
)

type Draft struct {
	RevisionID uuid.UUID
	Text       string
	UpdatedAt  time.Time
}

// DraftThreads lists only the caller's Threads with a nonblank visible revision.
func (s *Store) DraftThreads(ctx context.Context, issuer, subject string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT thread_id FROM thread_draft_revision WHERE operator_issuer=$1 AND operator_subject=$2 AND body ~ '[^[:space:]]'`, issuer, subject)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) ListDrafts(ctx context.Context, scope NoticeScope) ([]Draft, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT revision_id, body, updated_at
		FROM thread_draft_revision WHERE thread_id=$1 AND operator_issuer=$2
		AND operator_subject=$3 AND body IS NOT NULL ORDER BY updated_at DESC, revision_id`,
		scope.ThreadID, scope.Issuer, scope.Subject)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var drafts []Draft
	for rows.Next() {
		var draft Draft
		if err := rows.Scan(&draft.RevisionID, &draft.Text, &draft.UpdatedAt); err != nil {
			return nil, err
		}
		drafts = append(drafts, draft)
	}
	return drafts, rows.Err()
}

// WriteDraft inserts a successor before retiring its parent, within one transaction. An
// already-retired parent produces a separate draft. A replay never mutates either revision.
func (s *Store) WriteDraft(ctx context.Context, scope NoticeScope, base, revision uuid.UUID, text string) (bool, error) {
	return s.writeDraft(ctx, scope, base, uuid.Nil, revision, text)
}

// WriteDraftSequence commits a linear edit chain. The reply reports whether the
// first edit forked. Its successors all replace their direct, then-live parents.
func (s *Store) WriteDraftSequence(ctx context.Context, scope NoticeScope, base, first, last uuid.UUID, text string) (bool, error) {
	if text == "" || first.Version() != 8 || !bytes.Equal(first[:12], last[:12]) ||
		bytes.Compare(first[:], last[:]) >= 0 || (bytes.Compare(base[:], first[:]) >= 0 && bytes.Compare(base[:], last[:]) <= 0) {
		return false, ErrDraftSequenceInvalid
	}
	return s.writeDraft(ctx, scope, base, first, last, text)
}

func (s *Store) writeDraft(ctx context.Context, scope NoticeScope, base, first, revision uuid.UUID, text string) (bool, error) {
	const retire = `UPDATE thread_draft_revision SET body=NULL WHERE thread_id=$1 AND operator_issuer=$2
		AND operator_subject=$3 AND revision_id=$4 AND body IS NOT NULL`
	if text == "" {
		_, err := s.db.ExecContext(ctx, retire, scope.ThreadID, scope.Issuer, scope.Subject, base)
		return false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `INSERT INTO thread_draft_revision
		(thread_id, operator_issuer, operator_subject, revision_id, body)
		SELECT $1,$2,$3,$4,$5 WHERE draft_replay($1,$2,$3,$4) IS NULL
		ON CONFLICT DO NOTHING`, scope.ThreadID, scope.Issuer, scope.Subject, revision, text)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if first != uuid.Nil {
		// The tip insert holds the writer lock. Check both representations in
		// one snapshot, since a concurrent retirement can move a live row.
		if count == 0 {
			return false, ErrDraftSequenceOverlap
		}
		var overlap bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM thread_draft_revision WHERE thread_id=$1 AND operator_issuer=$2
				AND operator_subject=$3 AND revision_id >= $4 AND revision_id < $5
			UNION ALL
			SELECT 1 FROM thread_draft_replay WHERE thread_id=$1 AND operator_issuer=$2
				AND operator_subject=$3 AND writer=substring(uuid_send($4) FOR 12)
				AND retired && int8range(draft_ordinal($4), draft_ordinal($5))
		)`, scope.ThreadID, scope.Issuer, scope.Subject, first, revision).Scan(&overlap)
		if err != nil {
			return false, err
		}
		if overlap {
			return false, ErrDraftSequenceOverlap
		}
	}
	var separated bool
	if count == 0 {
		err = tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT separated FROM thread_draft_revision WHERE thread_id=$1
			AND operator_issuer=$2 AND operator_subject=$3 AND revision_id=$4),
			draft_replay($1,$2,$3,$4), legacy_draft_replay($1,$2,$3,$4))`,
			scope.ThreadID, scope.Issuer, scope.Subject, revision).Scan(&separated)
		return separated, err
	}
	if base != uuid.Nil {
		result, err := tx.ExecContext(ctx, retire, scope.ThreadID, scope.Issuer, scope.Subject, base)
		if err != nil {
			return false, err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return false, err
		}
		separated = count == 0
		if separated {
			// An unknown base is different from a retired one: a queued child cannot race ahead
			// of its parent and leave both visible. The client retries in parent-first order.
			var known bool
			err := tx.QueryRowContext(ctx, `UPDATE thread_draft_revision SET separated=$6 WHERE thread_id=$1
				AND operator_issuer=$2 AND operator_subject=$3 AND revision_id=$4
				AND (draft_replay($1,$2,$3,$5) IS NOT NULL OR legacy_draft_replay($1,$2,$3,$5) IS NOT NULL OR EXISTS (
					SELECT 1 FROM thread_draft_revision WHERE thread_id=$1 AND operator_issuer=$2
					AND operator_subject=$3 AND revision_id=$5
				)) RETURNING separated`, scope.ThreadID, scope.Issuer, scope.Subject, revision, base, first == uuid.Nil).Scan(&known)
			if errors.Is(err, sql.ErrNoRows) {
				return false, ErrDraftBaseUnknown
			}
			if err != nil {
				return false, err
			}
		}
	}
	if first != uuid.Nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO thread_draft_replay AS r
			(thread_id, operator_issuer, operator_subject, writer, retired, separated)
			VALUES ($1,$2,$3,substring(uuid_send($4) FOR 12),
				int8multirange(int8range(draft_ordinal($4), draft_ordinal($5))),
				CASE WHEN $6 THEN int8multirange(int8range(draft_ordinal($4), draft_ordinal($4), '[]'))
					ELSE '{}'::int8multirange END)
			ON CONFLICT (thread_id, operator_issuer, operator_subject, writer) DO UPDATE
				SET retired = r.retired + excluded.retired, separated = r.separated + excluded.separated`,
			scope.ThreadID, scope.Issuer, scope.Subject, first, revision, separated)
		if err != nil {
			return false, err
		}
	}
	return separated, tx.Commit()
}

var ErrDraftBaseUnknown = errors.New("base draft revision is unknown")

var (
	ErrDraftSequenceInvalid = errors.New("invalid draft revision sequence")
	ErrDraftSequenceOverlap = errors.New("draft sequence already partially or fully saved")
)
