package projection

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/agentydragon/ducktape/agentplane/history_service/internal/sqlcdb"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/sessionfold"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/settledcursors"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/google/uuid"
)

// stalledMessage is the only diagnostic a stalled projection shows its readers: backend and raw event text
// stay out of them.
const stalledMessage = "Session history projection stalled; retained events and the last verified view are unchanged."

var errCheckpointAdvanced = errors.New("projection checkpoint advanced during fetch; retry from checkpoint")

// permanentError marks an unfoldable prefix after its failure was retained under the lease.
// Without a materialized checkpoint, the journal writer's diagnostic is the only failure surface.
type permanentError struct{ cause error }

func (e *permanentError) Error() string { return e.cause.Error() }
func (e *permanentError) Unwrap() error { return e.cause }

// Progress is how far a batch folded a Session, and how far its history is committed.
type Progress struct{ ThroughCursor, CommittedCursor uint64 }

// Projector folds at most PageSize entries of History per transaction into DB's fold tables.
type Projector struct {
	DB       *sql.DB
	History  *storage.Store
	Epoch    string
	PageSize int
}

// ProjectBatch resumes from the fold's checkpoint. A failed fold leaves that checkpoint unchanged, and
// history the fold cannot apply is retained as the feed's failed operational state.
func (p *Projector) ProjectBatch(ctx context.Context, sessionID uuid.UUID, lease Lease) (Progress, error) {
	after, err := checkpointCursor(ctx, p.DB, sessionID)
	if err != nil {
		return Progress{}, err
	}
	progress, err := p.projectPrefix(ctx, sessionID, lease, after)
	if err != nil && isUnfoldable(err) {
		if retained := p.recordFailure(ctx, sessionID, lease, after, err); retained != nil {
			return progress, errors.Join(err, fmt.Errorf("retain projection failure: %w", retained))
		}
		return progress, &permanentError{cause: err}
	}
	return progress, err
}

// isUnfoldable reports whether err says the stored history cannot be folded, as opposed to a lost lease or
// a database failure that a retry may clear.
func isUnfoldable(err error) bool {
	var replicationError *ReplicationError
	var notUnderstood *sessionfold.ObservationNotUnderstoodError
	var contractError *sessionfold.ContractError
	return errors.As(err, &replicationError) || errors.As(err, &notUnderstood) || errors.As(err, &contractError) ||
		errors.Is(err, ErrInconsistentFold) || errors.Is(err, storage.ErrInvalidArgument)
}

func (p *Projector) recordFailure(ctx context.Context, sessionID uuid.UUID, lease Lease, after uint64, cause error) error {
	return postgres.Transaction(ctx, p.DB, sql.TxOptions{}, func(tx *sql.Tx) error {
		if err := FenceLease(ctx, tx, lease, sessionID); err != nil {
			return err
		}
		checkpoint, err := lockCheckpoint(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		if checkpoint == nil {
			return nil // no materialized view to mark failed
		}
		if checkpoint.throughCursor != after {
			return errCheckpointAdvanced
		}
		var errorCursor *uint64
		var replicationError *ReplicationError
		if errors.As(cause, &replicationError) {
			errorCursor = replicationError.Cursor
		}
		message := stalledMessage
		if _, err := SetOperational(ctx, tx, sessionID, historypb.SessionViewFeedStatus_SESSION_VIEW_FEED_STATUS_FAILED, &message, errorCursor); err != nil {
			return err
		}
		return notify(ctx, tx, ChannelSummaries)
	})
}

func (p *Projector) projectPrefix(ctx context.Context, sessionID uuid.UUID, lease Lease, after uint64) (Progress, error) {
	page, err := p.History.ReadFoldPage(ctx, sessionID, after, p.PageSize)
	if err != nil {
		return Progress{}, err
	}
	// Cursors a settlement or a cleanup removed are covered by their ranges, not missing.
	unstored := settledcursors.Unstored(page)
	expected := after
	for _, entry := range page.GetEntries() {
		expected = settledcursors.NextStored(expected, unstored)
		if entry.GetCursor() != expected || entry.GetOrigin().GetSequence() != entry.GetCursor() ||
			entry.GetOrigin().GetSourceId() == "" {
			return Progress{}, replication(nil, "invalid stored history page")
		}
	}
	// An empty page short of the committed prefix is valid only when a cleanup removed every cursor in
	// between; a fold with no entry yet has no source to carry over them.
	removedSuffix := len(page.GetEntries()) == 0 && after < page.GetLastCursor()
	if removedSuffix && (after == 0 || settledcursors.NextStored(after, unstored) <= page.GetLastCursor()) {
		return Progress{}, replication(nil, "stored history omitted entries from its committed prefix")
	}
	environments, err := p.requestedEnvironments(ctx, sessionID, page.GetEntries())
	if err != nil {
		return Progress{}, err
	}
	var progress Progress
	err = postgres.Transaction(ctx, p.DB, sql.TxOptions{}, func(tx *sql.Tx) error {
		// Serializes with other writes under this lease, including a delayed batch from an old owner. The
		// fence is not held over the page read.
		if err := FenceLease(ctx, tx, lease, sessionID); err != nil {
			return err
		}
		current, err := checkpointCursor(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		if current != after {
			return errCheckpointAdvanced
		}
		summary, err := loadSummary(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		if summary == nil {
			return replication(nil, "missing fold summary")
		}
		if len(page.GetEntries()) == 0 {
			progress, err = p.projectEmptyPage(ctx, tx, sessionID, summary, page, after, removedSuffix)
		} else {
			progress, err = p.projectEntries(ctx, tx, sessionID, summary, page, environments)
		}
		return err
	})
	return progress, err
}

func (p *Projector) projectEmptyPage(
	ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, summary *summary, page *historypb.ReadSessionEventsResponse,
	after uint64, removedSuffix bool,
) (Progress, error) {
	// Admission can precede every native Event. Only the authenticated retained attachment establishes this
	// empty view; a catalog row alone proves no admission.
	initialized := false
	if after == 0 && page.GetFeedState().GetAttached() != nil {
		var err error
		if initialized, err = RecordEmptySessionFold(ctx, tx, sessionID, p.Epoch); err != nil {
			return Progress{}, err
		}
	}
	through := after
	if removedSuffix {
		through = page.GetLastCursor()
		if err := SkipRemovedSuffix(ctx, tx, sessionID, through); err != nil {
			return Progress{}, err
		}
	}
	changed, err := projectLifecycle(ctx, tx, sessionID, summary, page, through)
	if err != nil {
		return Progress{}, err
	}
	if changed {
		if err := summary.store(ctx, tx, sessionID); err != nil {
			return Progress{}, err
		}
	}
	if initialized || changed || removedSuffix {
		if err := notify(ctx, tx, ChannelSummaries); err != nil {
			return Progress{}, err
		}
	}
	return Progress{ThroughCursor: through, CommittedCursor: page.GetLastCursor()}, nil
}

func (p *Projector) projectEntries(
	ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, summary *summary, page *historypb.ReadSessionEventsResponse, environments []uuid.UUID,
) (Progress, error) {
	entries := page.GetEntries()
	sourceID := entries[0].GetOrigin().GetSourceId()
	for _, entry := range entries {
		if entry.GetOrigin().GetSourceId() != sourceID {
			return Progress{}, replication(nil, "mixed source identities in projection page")
		}
	}
	if err := RecordSessionFold(ctx, tx, sessionID, sourceID, page, p.Epoch); err != nil {
		return Progress{}, err
	}
	if err := recordModelActivity(ctx, tx, sessionID, entries); err != nil {
		return Progress{}, err
	}
	for _, entry := range entries {
		at := eventTime(entry.GetEvent())
		if entry.GetCursor() == 1 {
			summary.FirstEventAt = sql.NullTime{Time: at, Valid: true}
		}
		if !summary.LastEventAt.Valid || at.After(summary.LastEventAt.Time) {
			summary.LastEventAt = sql.NullTime{Time: at, Valid: true}
		}
		if completed := entry.GetEvent().GetTurnCompleted(); completed != nil {
			summary.LastTurnStatus = sql.NullInt64{Int64: int64(completed.GetStatus()), Valid: true}
		}
		summary.IdleSince = nextIdleSince(summary.IdleSince, entry.GetEvent())
	}
	for _, uid := range environments {
		if !slices.Contains(summary.ExecutorEnvironmentUIDs, uid) {
			summary.ExecutorEnvironmentUIDs = append(summary.ExecutorEnvironmentUIDs, uid)
		}
	}
	last := entries[len(entries)-1].GetCursor()
	if _, err := projectLifecycle(ctx, tx, sessionID, summary, page, last); err != nil {
		return Progress{}, err
	}
	if err := summary.store(ctx, tx, sessionID); err != nil {
		return Progress{}, err
	}
	if err := notify(ctx, tx, ChannelSummaries); err != nil {
		return Progress{}, err
	}
	return Progress{ThroughCursor: last, CommittedCursor: page.GetLastCursor()}, nil
}

// querier is the read side database/sql shares between a pool and a transaction.
type querier interface {
	sqlcdb.DBTX
}

// checkpointCursor is how far the fold has folded the Session; zero before its first batch.
func checkpointCursor(ctx context.Context, db querier, sessionID uuid.UUID) (uint64, error) {
	checkpointCursorRow, err := sqlcdb.New(db).CheckpointCursor(ctx, sessionID)
	through := uint64(checkpointCursorRow)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return through, err
}

// eventTime is when an Event happened, at the microseconds the database keeps.
func eventTime(event *eventpb.Event) time.Time {
	return event.GetAt().AsTime().Truncate(time.Microsecond)
}
