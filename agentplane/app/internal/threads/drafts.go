package threads

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/app/internal/sqlcdb"

	"github.com/google/uuid"
)

type Draft struct {
	RevisionID uuid.UUID
	Text       string
	UpdatedAt  time.Time
}

// DraftThreads lists only the caller's Threads with a nonblank visible revision.
func (s *Store) DraftThreads(ctx context.Context, operator Operator) ([]string, error) {
	return sqlcdb.New(s.db).DraftThreads(ctx, sqlcdb.DraftThreadsParams{
		OperatorIssuer:  operator.Issuer,
		OperatorSubject: operator.Subject,
	})
}

func (s *Store) ListDrafts(ctx context.Context, scope OperatorScope) ([]Draft, error) {
	rows, err := sqlcdb.New(s.db).ListDrafts(ctx, sqlcdb.ListDraftsParams{
		ThreadID:        scope.ThreadID,
		OperatorIssuer:  scope.Issuer,
		OperatorSubject: scope.Subject,
	})
	if err != nil {
		return nil, err
	}
	var drafts []Draft
	for _, row := range rows {
		drafts = append(drafts, Draft{RevisionID: row.RevisionID, Text: *row.Body, UpdatedAt: row.UpdatedAt})
	}
	return drafts, nil
}

// WriteDraft inserts a successor before retiring its parent, within one transaction. An
// already-retired parent produces a separate draft. A replay never mutates either revision.
func (s *Store) WriteDraft(ctx context.Context, scope OperatorScope, base, revision uuid.UUID, text string) (bool, error) {
	return s.writeDraft(ctx, scope, base, uuid.Nil, revision, text)
}

// WriteDraftSequence commits a linear edit chain. The reply reports whether the
// first edit forked. Its successors all replace their direct, then-live parents.
func (s *Store) WriteDraftSequence(ctx context.Context, scope OperatorScope, base, first, last uuid.UUID, text string) (bool, error) {
	if text == "" || first.Version() != 8 || !bytes.Equal(first[:12], last[:12]) ||
		bytes.Compare(first[:], last[:]) >= 0 || (bytes.Compare(base[:], first[:]) >= 0 && bytes.Compare(base[:], last[:]) <= 0) {
		return false, ErrDraftSequenceInvalid
	}
	return s.writeDraft(ctx, scope, base, first, last, text)
}

func (s *Store) writeDraft(ctx context.Context, scope OperatorScope, base, first, revision uuid.UUID, text string) (bool, error) {
	if text == "" {
		_, err := sqlcdb.New(s.db).RetireDraft(ctx, sqlcdb.RetireDraftParams{
			ThreadID:        scope.ThreadID,
			OperatorIssuer:  scope.Issuer,
			OperatorSubject: scope.Subject,
			RevisionID:      base,
		})
		return false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	count, err := sqlcdb.New(tx).InsertDraft(ctx, sqlcdb.InsertDraftParams{
		ThreadID:        scope.ThreadID,
		OperatorIssuer:  scope.Issuer,
		OperatorSubject: scope.Subject,
		RevisionID:      revision,
		Body:            &text,
	})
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
		overlap, err = sqlcdb.New(tx).DraftRangeUsed(ctx, sqlcdb.DraftRangeUsedParams{
			ThreadID:        scope.ThreadID,
			OperatorIssuer:  scope.Issuer,
			OperatorSubject: scope.Subject,
			FirstRevision:   first,
			LastRevision:    revision,
		})
		if err != nil {
			return false, err
		}
		if overlap {
			return false, ErrDraftSequenceOverlap
		}
	}
	var separated bool
	if count == 0 {
		separated, err = sqlcdb.New(tx).DraftSeparated(ctx, sqlcdb.DraftSeparatedParams{
			ThreadID:        scope.ThreadID,
			OperatorIssuer:  scope.Issuer,
			OperatorSubject: scope.Subject,
			RevisionID:      revision,
		})
		return separated, err
	}
	if base != uuid.Nil {
		count, err := sqlcdb.New(tx).RetireDraft(ctx, sqlcdb.RetireDraftParams{
			ThreadID:        scope.ThreadID,
			OperatorIssuer:  scope.Issuer,
			OperatorSubject: scope.Subject,
			RevisionID:      base,
		})
		if err != nil {
			return false, err
		}

		separated = count == 0
		if separated {
			// An unknown base is different from a retired one: a queued child cannot race ahead
			// of its parent and leave both visible. The client retries in parent-first order.

			_, err := sqlcdb.New(tx).SeparateDraft(ctx, sqlcdb.SeparateDraftParams{
				ThreadID:        scope.ThreadID,
				OperatorIssuer:  scope.Issuer,
				OperatorSubject: scope.Subject,
				RevisionID:      revision,
				DraftReplay:     base,
				Separated:       first == uuid.Nil,
			})
			if errors.Is(err, sql.ErrNoRows) {
				return false, ErrDraftBaseUnknown
			}
			if err != nil {
				return false, err
			}
		}
	}
	if first != uuid.Nil {
		err = sqlcdb.New(tx).SaveReplay(ctx, sqlcdb.SaveReplayParams{
			ThreadID:        scope.ThreadID,
			OperatorIssuer:  scope.Issuer,
			OperatorSubject: scope.Subject,
			FirstRevision:   first,
			LastRevision:    revision,
			Separated:       separated,
		})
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
