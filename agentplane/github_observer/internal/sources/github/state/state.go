package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/publication"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notifications/github/model" // Distinguishes GitHub-owned types from common notification model types.
	"github.com/agentydragon/ducktape/agentplane/notifications/model"
	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/google/uuid"
)

// githubIngressLock protects shared observations, grants and subscription boundaries.
// Take it before subscription locks and never hold it across a call to GitHub.
const githubIngressLock = 0x474854504E

func Lock(ctx context.Context, tx transaction.Tx) error {
	started := time.Now()
	err := tx.Queries.LockGitHub(ctx, int64(githubIngressLock))
	if err == nil {
		tx.MarkGitHubLockAcquired()
	}
	recordLockWait(ctx, tx.Operation(), time.Since(started), err)
	return err
}

// Querier is the read-only SQL surface used for source-state reads inside the caller's transaction.
type Querier interface {
	sqlcdb.DBTX
}

// AccessKey names one installation's access to one repository, which is shared by every subscription
// that reads the repository through it.
type AccessKey struct {
	AppID          int64
	InstallationID int64
	RepositoryID   int64
}

// SubjectKey names a subject of a repository as its rows are indexed: by kind and by a key made from the
// subject, which is a decimal number for a pull request or issue, a name for a branch and a SHA for a commit.
type SubjectKey struct {
	RepositoryID int64
	Kind         string
	Key          string
}

// NewSubjectKey applies the same subject bounds to webhook and subscription keys.
func NewSubjectKey(repositoryID int64, subject githubmodel.Subject) (SubjectKey, error) {
	kind, key, err := githubmodel.SubjectIdentity(subject)
	if err != nil {
		return SubjectKey{}, err
	}
	return SubjectKey{RepositoryID: repositoryID, Kind: kind, Key: key}, nil
}

// RefreshKey identifies a shared access, subject, or pull request resource refresh row.
type RefreshKey interface {
	// ResourceName is a bounded category for refresh metrics, never a row identifier.
	ResourceName() string
	// refresh is the table holding the key's row, with the refresh lease's columns, and the row's key values.
	refresh() (lease.Table, []any)
}

func (AccessKey) ResourceName() string           { return "access" }
func (k SubjectKey) ResourceName() string        { return k.Kind }
func (k CommitRefreshKey) ResourceName() string  { return string(k.Event) }
func (ReviewRefreshKey) ResourceName() string    { return string(githubmodel.EventPullRequestReview) }
func (k CommentRefreshKey) ResourceName() string { return string(k.Event) }

// refreshTable is a table of shared refresh rows identified by key; each row's claim/claim_until is a lease.
func refreshTable(name string, key ...string) lease.Table {
	return lease.Table{Name: name, Key: key, Holder: "claim", Until: "claim_until"}
}

var (
	accessRefresh  = refreshTable("github_repository_access", "app_id", "installation_id", "repository_id")
	subjectRefresh = refreshTable("github_subject", "repository_id", "kind", "subject_key")
)

func (k AccessKey) refresh() (lease.Table, []any) {
	return accessRefresh, []any{k.AppID, k.InstallationID, k.RepositoryID}
}

func (k SubjectKey) refresh() (lease.Table, []any) {
	return subjectRefresh, []any{k.RepositoryID, k.Kind, k.Key}
}

// RefreshLease is a claim on refreshing a shared row. Whoever holds it may call GitHub for the row and
// record the outcome, until the claim expires or the row is invalidated.
type RefreshLease struct {
	Key   RefreshKey
	held  lease.Lease
	waits apiWaits
	// Generation is the row's generation when claimed: an invalidating event moves it on.
	Generation int64
	// InstallationGeneration is the installation's generation when claimed, for an access row, and nil for a
	// subject.
	InstallationGeneration *int64
	// A CI refresh also holds the PR subject generation and head SHA it reads. PR webhook and poll changes
	// invalidate this lease even though CI owns an independent freshness row.
	SubjectGeneration *int64
	HeadSHA           string

	// Highest committed receipt still pending before the API read, never a receipt
	// that arrived while the request was running. Only polled entities inherit it.
	pendingThrough int64
	// What a repair read is measured against: whether any receipt was still unapplied when the read was claimed,
	// and whether the row had never been read successfully.
	receiptsQueued bool
	firstRefresh   bool
}

func needsReceiptBoundary(key RefreshKey) bool {
	switch k := key.(type) {
	case CommitRefreshKey:
		return k.Event == githubmodel.EventCheckRun
	case SubjectKey:
		return k.Kind == "pull_request"
	case ReviewRefreshKey:
		return true
	}
	return false
}

// AccessFence is the validated access a result was read under. It holds only while the grant is
// unchanged and still valid.
type AccessFence struct {
	// A page read under this grant must finish before its original expiry, even if another worker renews it.
	ValidUntil             time.Time
	Key                    AccessKey
	Generation             int64
	InstallationGeneration int64
}

// RefreshDeferredError is a refresh that cannot go on now. The shared row owns the diagnostic.
type RefreshDeferredError struct {
	Until time.Time
	// Set only on a budget denial. Zero identifies App discovery.
	budgetInstallation *int64
}

func (e *RefreshDeferredError) Error() string { return "GitHub shared refresh deferred" }

// BudgetDenial says the PR API budget, not another worker's lease, deferred the refresh.
func (e *RefreshDeferredError) BudgetDenial() bool { return e.budgetInstallation != nil }

// refreshRow is the state both kinds of shared row keep.
type refreshRow struct {
	generation      int64
	lastSuccessAt   sql.NullTime
	errorKind       sql.NullString
	errorMessage    sql.NullString
	errorSince      sql.NullTime
	errorObservedAt sql.NullTime
	nextAttempt     sql.NullTime
	claim           uuid.NullUUID
	claimUntil      sql.NullTime
	waits           apiWaits

	// Read the current installation generation alongside the grant it validates.
	installationGeneration          int64
	validatedInstallationGeneration sql.NullInt64
	checkedAt                       sql.NullTime
	validUntil                      sql.NullTime
}

func loadRefresh(ctx context.Context, q Querier, key RefreshKey) (refreshRow, error) {
	return readRefresh(ctx, q, key, false)
}

// readRefresh can require a resource and its PR parent to exist in the same snapshot.
func readRefresh(ctx context.Context, db Querier, key RefreshKey, requireResourceParent bool) (refreshRow, error) {
	q := sqlcdb.New(db)
	switch k := key.(type) {
	case AccessKey:
		r, err := q.LoadAccessRefresh(ctx, sqlcdb.LoadAccessRefreshParams{AppID: k.AppID, InstallationID: k.InstallationID, RepositoryID: k.RepositoryID})
		if err != nil {
			return refreshRow{}, fmt.Errorf("github_repository_access %+v: %w", key, err)
		}
		return accessRow(r), nil
	case SubjectKey:
		r, err := q.LoadSubjectRefresh(ctx, sqlcdb.LoadSubjectRefreshParams{RepositoryID: k.RepositoryID, Kind: k.Kind, SubjectKey: k.Key})
		if err != nil {
			return refreshRow{}, fmt.Errorf("github_subject %+v: %w", key, err)
		}
		return sharedRow(sqlcdb.LoadSubjectRefreshRow(r)), nil
	case ReviewRefreshKey:
		r, err := q.LoadReviewRefresh(ctx, sqlcdb.LoadReviewRefreshParams{AppID: k.AppID, InstallationID: k.InstallationID, RepositoryID: k.Subject.RepositoryID, SubjectKind: k.Subject.Kind, SubjectKey: k.Subject.Key, RequireParent: requireResourceParent})
		if err != nil {
			return refreshRow{}, fmt.Errorf("github_review_refresh %+v: %w", key, err)
		}
		return sharedRow(sqlcdb.LoadSubjectRefreshRow(r)), nil
	case CommentRefreshKey:
		r, err := q.LoadCommentRefresh(ctx, sqlcdb.LoadCommentRefreshParams{AppID: k.AppID, InstallationID: k.InstallationID, RepositoryID: k.Subject.RepositoryID, SubjectKind: k.Subject.Kind, SubjectKey: k.Subject.Key, Event: string(k.Event), RequireParent: requireResourceParent})
		if err != nil {
			return refreshRow{}, fmt.Errorf("github_comment_refresh %+v: %w", key, err)
		}
		return sharedRow(sqlcdb.LoadSubjectRefreshRow(r)), nil
	case CommitRefreshKey:
		r, err := q.LoadCommitRefresh(ctx, sqlcdb.LoadCommitRefreshParams{AppID: k.AppID, InstallationID: k.InstallationID, RepositoryID: k.Subject.RepositoryID, SubjectKind: k.Subject.Kind, SubjectKey: k.Subject.Key, Event: string(k.Event), RequireParent: requireResourceParent})
		if err != nil {
			return refreshRow{}, fmt.Errorf("github_commit_refresh %+v: %w", key, err)
		}
		return sharedRow(sqlcdb.LoadSubjectRefreshRow(r)), nil
	}
	panic("unknown refresh key")
}

func (row refreshRow) accessValid(at time.Time) bool {
	return !row.errorMessage.Valid && row.validUntil.Valid && row.validUntil.Time.After(at) &&
		row.validatedInstallationGeneration.Valid && row.validatedInstallationGeneration.Int64 == row.installationGeneration
}

// ValidTx checks that the repository grant is still valid at the original generations.
func (f AccessFence) ValidTx(ctx context.Context, q transaction.Tx) (bool, error) {
	row, err := loadRefresh(ctx, q, f.Key)
	if err != nil {
		return false, err
	}
	return row.generation == f.Generation && row.installationGeneration == f.InstallationGeneration && row.accessValid(now()), nil
}

// AddRevisionTx associates a subject with a commit in its repository.
func AddRevisionTx(ctx context.Context, tx transaction.Tx, key SubjectKey, sha string) (bool, error) {
	result, err := tx.Queries.AddRevision(ctx, sqlcdb.AddRevisionParams{
		RepositoryID: int64(key.RepositoryID),
		Kind:         key.Kind,
		SubjectKey:   key.Key,
		Sha:          sha,
	})
	if err != nil {
		return false, err
	}
	return result > 0, nil
}

// State is the refresh state shared by every subscription that reads the same repository access or
// subject: one lease at a time per row, so GitHub is called once however many subscriptions need the answer.
type State struct {
	db     *sql.DB
	runner *transaction.Runner
	// freshness is how long a validation or a subject refresh stays good.
	freshness    time.Duration
	mergeability protosettings.Backoff
	publication  publication.Adapter
}

func New(db *sql.DB, runner *transaction.Runner, freshness time.Duration, mergeability protosettings.Backoff, publication publication.Adapter) *State {
	return &State{db: db, runner: runner, freshness: freshness, mergeability: mergeability, publication: publication}
}

// Freshness is the lifetime of a shared observation. Branch followers schedule
// their next read when the cached head expires.
func (g *State) Freshness() time.Duration { return g.freshness }

func now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }

func utc(at time.Time) *time.Time {
	value := at.UTC()
	return &value
}

// refreshLease is how long a claim holds a row.
const refreshLease = 30 * time.Second

func (g *State) refreshFresh(key RefreshKey, row refreshRow, at time.Time) bool {
	if _, ok := key.(AccessKey); ok {
		return row.accessValid(at)
	}
	return !row.errorMessage.Valid && row.lastSuccessAt.Valid && row.lastSuccessAt.Time.Add(g.freshness).After(at) &&
		(!row.nextAttempt.Valid || row.nextAttempt.Time.After(at))
}

// Acquire claims the row for a refresh, or returns a nil lease when the row is fresh and needs none. It fails
// with *RefreshDeferredError, naming when to try again, while another claim is live or a failure's backoff has
// not passed.
func (g *State) Acquire(ctx context.Context, key RefreshKey) (*RefreshLease, error) {
	if resource, ok := key.(ResourceKey); ok {
		if err := resource.validate(); err != nil {
			return nil, err
		}
	}
	row, err := readRefresh(ctx, g.db, key, true)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err == nil {
		at := now()
		if g.refreshFresh(key, row, at) {
			return nil, nil
		}
		// A deferral changes nothing, so answer it without queueing for the GitHub lock. The locked path below
		// still decides every claim.
		if err := deferUnlocked(ctx, g.db, key, row, at); err != nil {
			return nil, err
		}
	}

	var acquired *RefreshLease
	err = g.runner.RunNamed(ctx, transaction.OperationRefreshAcquire, func(tx transaction.Tx) error {
		if err := Lock(ctx, tx); err != nil {
			return err
		}
		var commitGeneration *int64
		var commitHeadSHA string
		if commit, ok := key.(CommitRefreshKey); ok {
			if err := ensureGitHubCommitRefresh(ctx, tx, commit); err != nil {
				return err
			}
			generation, headSHA, err := githubCommitParent(ctx, tx, commit)
			if err != nil {
				return err
			}
			if headSHA == "" {
				return nil
			}
			commitGeneration = &generation
			commitHeadSHA = headSHA
		}
		var reviewGeneration *int64
		if review, ok := key.(feedbackResource); ok {
			if err := review.ensure(ctx, tx); err != nil {
				return err
			}
			generation, exists, err := githubReviewParent(ctx, tx, review.parent())
			if err != nil {
				return err
			}
			if !exists {
				return nil
			}
			reviewGeneration = &generation
		}
		row, err := loadRefresh(ctx, tx, key)
		if err != nil {
			return err
		}
		at := now()
		if g.refreshFresh(key, row, at) {
			return nil
		}
		if row.nextAttempt.Valid && row.nextAttempt.Time.After(at) {
			return deferRefreshBackoff(ctx, tx, key, row)
		}
		table, args := key.refresh()
		held, err := table.Acquire(ctx, tx, args, refreshLease)
		var busy *lease.HeldError
		if errors.As(err, &busy) {
			return &RefreshDeferredError{Until: busy.Until.UTC()}
		}
		if err != nil {
			return err
		}
		acquired = &RefreshLease{
			Key: key, held: held, Generation: row.generation, waits: row.waits,
			SubjectGeneration: commitGeneration, HeadSHA: commitHeadSHA, firstRefresh: !row.lastSuccessAt.Valid,
		}
		if _, ok := key.(AccessKey); ok {
			acquired.InstallationGeneration = &row.installationGeneration
		}
		if reviewGeneration != nil {
			acquired.SubjectGeneration = reviewGeneration
		}
		// Receipt positions are allocated in commit order. A snapshot of the queue
		// tail suffices because applied receipts cannot be applied again.
		var tail int64
		lastDeliveryRow, err := tx.Queries.LastDelivery(ctx)
		tail = lastDeliveryRow
		if err != nil {
			return err
		}
		acquired.receiptsQueued = tail > 0
		if needsReceiptBoundary(key) {
			acquired.pendingThrough = tail
		}
		return nil
	})
	return acquired, err
}

// deferUnlocked returns the *RefreshDeferredError the locked path of Acquire would return for row: a backoff that
// has not passed, or another holder's live lease. It returns nil whenever the locked path must decide, including
// when a commit or review parent check would end that path before the row is consulted.
func deferUnlocked(ctx context.Context, q Querier, key RefreshKey, row refreshRow, at time.Time) error {
	backoff := row.nextAttempt.Valid && row.nextAttempt.Time.After(at)
	if !backoff && !row.claimUntil.Valid {
		return nil
	}
	switch k := key.(type) {
	case CommitRefreshKey:
		_, headSHA, err := githubCommitParent(ctx, q, k)
		if errors.Is(err, sql.ErrNoRows) || err == nil && headSHA == "" {
			return nil
		}
		if err != nil {
			return err
		}
	case feedbackResource:
		_, exists, err := githubReviewParent(ctx, q, k.parent())
		if errors.Is(err, sql.ErrNoRows) || err == nil && !exists {
			return nil
		}
		if err != nil {
			return err
		}
	}
	if backoff {
		return deferRefreshBackoff(ctx, q, key, row)
	}
	until, err := refreshDeadline(ctx, sqlcdb.New(q), key, time.Time{}, false)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return &RefreshDeferredError{Until: until.UTC()}
}

func deferRefreshBackoff(ctx context.Context, tx Querier, key RefreshKey, row refreshRow) error {
	until := row.nextAttempt.Time
	if row.claimUntil.Valid {
		// A live lease takes precedence over backoff and is timed by the database clock.
		var err error
		until, err = refreshDeadline(ctx, sqlcdb.New(tx), key, until, true)
		if err != nil {
			return err
		}
	}
	return &RefreshDeferredError{Until: until.UTC()}
}

// Fence is the fence of an access that is valid now, or fails with *RefreshDeferredError, naming now, if it is
// not.
func (g *State) Fence(ctx context.Context, key AccessKey) (AccessFence, error) {
	row, err := loadRefresh(ctx, g.db, key)
	if err != nil {
		return AccessFence{}, err
	}
	at := now()
	if !row.accessValid(at) {
		return AccessFence{}, &RefreshDeferredError{Until: at}
	}
	return AccessFence{
		Key: key, Generation: row.generation, InstallationGeneration: row.installationGeneration,
		ValidUntil: row.validUntil.Time,
	}, nil
}

// leased loads the row, failing with *RefreshDeferredError at once unless the lease is still the row's: the
// claim live, and neither the row nor its installation invalidated since.
func leased(ctx context.Context, tx transaction.Tx, refresh RefreshLease) (refreshRow, error) {
	if err := fenceRefreshLease(ctx, tx, refresh); err != nil {
		return refreshRow{}, err
	}
	row, err := loadRefresh(ctx, tx, refresh.Key)
	if err != nil {
		return refreshRow{}, err
	}
	at := now()
	current := row.generation == refresh.Generation
	if _, ok := refresh.Key.(AccessKey); ok && current {
		current = refresh.InstallationGeneration != nil && row.installationGeneration == *refresh.InstallationGeneration
	}
	if commit, ok := refresh.Key.(CommitRefreshKey); ok && current {
		generation, headSHA, err := githubCommitParent(ctx, tx, commit)
		if err != nil {
			return refreshRow{}, err
		}
		current = refresh.SubjectGeneration != nil && generation == *refresh.SubjectGeneration && headSHA == refresh.HeadSHA
	}
	if review, ok := refresh.Key.(feedbackResource); ok && current {
		generation, exists, err := githubReviewParent(ctx, tx, review.parent())
		if err != nil {
			return refreshRow{}, err
		}
		current = exists && refresh.SubjectGeneration != nil && generation == *refresh.SubjectGeneration
	}
	if !current {
		return refreshRow{}, &RefreshDeferredError{Until: at}
	}
	return row, nil
}

func fenceRefreshLease(ctx context.Context, tx transaction.Tx, refresh RefreshLease) error {
	table, _ := refresh.Key.refresh()
	if err := table.Fence(ctx, tx, refresh.held); errors.Is(err, lease.ErrLost) {
		return &RefreshDeferredError{Until: now()}
	} else if err != nil {
		return err
	}
	return nil
}

// Fail records a failed refresh and releases the lease, and returns when the row may be refreshed again: retry's
// delay for how long it has failed this way. An access row stops being valid. It fails with *RefreshDeferredError,
// recording nothing, if the lease no longer holds.
func (g *State) Fail(ctx context.Context, lease RefreshLease, kind model.SourceFailureKind, message string, retry protosettings.Backoff) (time.Time, error) {
	var next time.Time
	err := g.runner.RunNamed(ctx, transaction.OperationRefreshComplete, func(tx transaction.Tx) error {
		if err := Lock(ctx, tx); err != nil {
			return err
		}
		row, err := leased(ctx, tx, lease)
		if err != nil {
			return err
		}
		at := now()
		since := at
		if row.errorKind.Valid && row.errorKind.String == string(kind) && row.errorSince.Valid {
			since = row.errorSince.Time
		}
		next = at.Add(retry.AfterWait(at.Sub(since)))
		if err := failRefresh(ctx, tx.Queries, lease.Key, string(kind), message, since, at, next); err != nil {
			return err
		}
		return releaseRefresh(ctx, tx, lease)
	})
	return next, err
}

// releaseRefresh gives back the refresh lease on its row.
func releaseRefresh(ctx context.Context, tx transaction.Tx, refresh RefreshLease) error {
	table, _ := refresh.Key.refresh()
	return table.Release(ctx, tx, refresh.held)
}

func stringValue(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func actionPointer(x sql.NullString) *string {
	if !x.Valid {
		return nil
	}
	return &x.String
}

func optionalTime(p *time.Time) sql.NullTime {
	if p == nil {
		return sql.NullTime{}
	}
	return sql.NullTime{Time: *p, Valid: true}
}

func optionalBool(p *bool) sql.NullBool {
	if p == nil {
		return sql.NullBool{}
	}
	return sql.NullBool{Bool: *p, Valid: true}
}

func optionalInt64(p *int64) sql.NullInt64 {
	if p == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *p, Valid: true}
}

func optionalString(p *string) sql.NullString {
	if p == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *p, Valid: true}
}

func accessRow(r sqlcdb.LoadAccessRefreshRow) refreshRow {
	row := refreshRow{generation: r.Generation, lastSuccessAt: r.LastSuccessAt, errorKind: r.ErrorKind, errorMessage: r.Error, errorSince: r.ErrorSince, errorObservedAt: r.ErrorObservedAt, nextAttempt: r.NextAttempt, claim: nullableClaim(r.Claim), claimUntil: r.ClaimUntil, waits: apiWaits{installation: r.ApiWaitSince}}
	row.waits.app = r.AppApiWaitSince
	row.validatedInstallationGeneration = r.ValidatedInstallationGeneration
	row.checkedAt = r.CheckedAt
	row.validUntil = r.ValidUntil
	row.installationGeneration = r.InstallationGeneration
	return row
}

func sharedRow(r sqlcdb.LoadSubjectRefreshRow) refreshRow {
	row := refreshRow{generation: r.Generation, lastSuccessAt: r.LastSuccessAt, errorKind: r.ErrorKind, errorMessage: r.Error, errorSince: r.ErrorSince, errorObservedAt: r.ErrorObservedAt, nextAttempt: r.NextAttempt, claim: nullableClaim(r.Claim), claimUntil: r.ClaimUntil, waits: apiWaits{installation: r.ApiWaitSince}}
	return row
}

func refreshDeadline(ctx context.Context, q *sqlcdb.Queries, key RefreshKey, fallback time.Time, useFallback bool) (time.Time, error) {
	switch k := key.(type) {
	case AccessKey:
		return q.DeadlineAccessRefresh(ctx, sqlcdb.DeadlineAccessRefreshParams{AppID: k.AppID, InstallationID: k.InstallationID, RepositoryID: k.RepositoryID, Fallback: fallback, UseFallback: useFallback})
	case SubjectKey:
		return q.DeadlineSubjectRefresh(ctx, sqlcdb.DeadlineSubjectRefreshParams{RepositoryID: k.RepositoryID, Kind: k.Kind, SubjectKey: k.Key, Fallback: fallback, UseFallback: useFallback})
	case ReviewRefreshKey:
		return q.DeadlineReviewRefresh(ctx, sqlcdb.DeadlineReviewRefreshParams{AppID: k.AppID, InstallationID: k.InstallationID, RepositoryID: k.Subject.RepositoryID, SubjectKind: k.Subject.Kind, SubjectKey: k.Subject.Key, Fallback: fallback, UseFallback: useFallback})
	case CommentRefreshKey:
		return q.DeadlineCommentRefresh(ctx, sqlcdb.DeadlineCommentRefreshParams{AppID: k.AppID, InstallationID: k.InstallationID, RepositoryID: k.Subject.RepositoryID, SubjectKind: k.Subject.Kind, SubjectKey: k.Subject.Key, Event: string(k.Event), Fallback: fallback, UseFallback: useFallback})
	case CommitRefreshKey:
		return q.DeadlineCommitRefresh(ctx, sqlcdb.DeadlineCommitRefreshParams{AppID: k.AppID, InstallationID: k.InstallationID, RepositoryID: k.Subject.RepositoryID, SubjectKind: k.Subject.Kind, SubjectKey: k.Subject.Key, Event: string(k.Event), Fallback: fallback, UseFallback: useFallback})
	}
	panic("unknown refresh key")
}

func failRefresh(ctx context.Context, q *sqlcdb.Queries, key RefreshKey, failure, message string, since, at, next time.Time) error {
	switch k := key.(type) {
	case AccessKey:
		return q.FailAccessRefresh(ctx, sqlcdb.FailAccessRefreshParams{AppID: k.AppID, InstallationID: k.InstallationID, RepositoryID: k.RepositoryID, Failure: failure, Message: message, Since: since, Observed: optionalTime(&at), RetryAt: next})
	case SubjectKey:
		return q.FailSubjectRefresh(ctx, sqlcdb.FailSubjectRefreshParams{RepositoryID: k.RepositoryID, Kind: k.Kind, SubjectKey: k.Key, Failure: failure, Message: message, Since: since, Observed: at, RetryAt: next})
	case ReviewRefreshKey:
		return q.FailReviewRefresh(ctx, sqlcdb.FailReviewRefreshParams{AppID: k.AppID, InstallationID: k.InstallationID, RepositoryID: k.Subject.RepositoryID, SubjectKind: k.Subject.Kind, SubjectKey: k.Subject.Key, Failure: failure, Message: message, Since: since, Observed: at, RetryAt: next})
	case CommentRefreshKey:
		return q.FailCommentRefresh(ctx, sqlcdb.FailCommentRefreshParams{AppID: k.AppID, InstallationID: k.InstallationID, RepositoryID: k.Subject.RepositoryID, SubjectKind: k.Subject.Kind, SubjectKey: k.Subject.Key, Event: string(k.Event), Failure: failure, Message: message, Since: since, Observed: at, RetryAt: next})
	case CommitRefreshKey:
		return q.FailCommitRefresh(ctx, sqlcdb.FailCommitRefreshParams{AppID: k.AppID, InstallationID: k.InstallationID, RepositoryID: k.Subject.RepositoryID, SubjectKind: k.Subject.Kind, SubjectKey: k.Subject.Key, Event: string(k.Event), Failure: failure, Message: message, Since: since, Observed: at, RetryAt: next})
	}
	panic("unknown refresh key")
}

func nullableClaim(p *uuid.UUID) uuid.NullUUID {
	if p == nil {
		return uuid.NullUUID{}
	}
	return uuid.NullUUID{UUID: *p, Valid: true}
}
