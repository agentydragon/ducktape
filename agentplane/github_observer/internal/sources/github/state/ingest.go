package state

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/facts"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notifications/github/model" // Distinguishes GitHub-owned types from common notification model types.
	"github.com/agentydragon/ducktape/agentplane/notifications/model"
	"github.com/google/uuid"
)

// ErrDeliveryReused is a delivery ID the App already received with different content.
var ErrDeliveryReused = errors.New("GitHub delivery ID reused with different content")

// PRReviewObservation ties a normalized review to its pull request.
type PRReviewObservation struct {
	PullRequestNumber int64
	Review            githubmodel.ReviewObservation
}

// Ingest is a validated webhook delivery as it is stored.
type Ingest struct {
	AppID          int64
	DeliveryID     uuid.UUID
	InstallationID int64
	Event          string
	// Digest identifies the delivery's content: SHA-256 over the event name, a NUL byte and the raw body.
	Digest []byte
	// Payload is the raw body, a JSON object.
	Payload json.RawMessage
	// Fact is the event-specific notification projection; it never duplicates the entire body.
	Fact   json.RawMessage
	Action *string
	Projection
}

// Projection is the durable work absent from the receipt columns. It must remain
// readable across rolls and independent of optional raw body retention.
type Projection struct {
	// Repository is nil for an installation event that names none.
	Repository *githubmodel.Repository
	// HeadSHA is the commit the event is about, if it is about one.
	HeadSHA *string
	// Subjects are the subjects the event refers to, all in Repository.
	Subjects []SubjectKey
	// CheckRun and CommitStatus are native facts extracted from complete webhook payloads. Incomplete payloads
	// remain raw deliveries and do not claim normalized coverage.
	CheckRun     *githubmodel.CheckRun
	CommitStatus *githubmodel.CommitStatus
	// Review and Lifecycle are complete PR state facts from the shared webhook normalizer.
	Review    *PRReviewObservation
	Lifecycle *githubmodel.PRLifecycleObservation
}

// receiptLock serializes position allocation through commit across receivers. A
// transaction needing both locks must take the shared GitHub state lock first.
const receiptLock = 0x4748524350

// ReceiveTx returns whether a new receipt was stored and whether it needs a worker.
// During rollout an inline writer joins an existing queue rather than overtaking it.
func ReceiveTx(ctx context.Context, tx transaction.Tx, ingest Ingest, async bool) (bool, bool, error) {
	if len(ingest.Fact) == 0 {
		fact, err := facts.Project(ingest.Event, ingest.Payload)
		if err != nil {
			return false, false, err
		}
		ingest.Fact = fact
	}
	if !json.Valid(ingest.Fact) {
		return false, false, errors.New("GitHub delivery fact is not valid JSON")
	}
	fence := facts.IsInstallationEvent(ingest.Event)
	if !async || fence {
		if err := Lock(ctx, tx); err != nil {
			return false, false, err
		}
	}
	if err := tx.Queries.LockReceipt(ctx, int64(receiptLock)); err != nil {
		return false, false, err
	}
	if !async {
		hasAsyncRow, err := tx.Queries.HasAsync(ctx)
		async = hasAsyncRow
		if err != nil {
			return false, false, err
		}
	}
	var projection *string
	if async {
		// The queue must still reject invalid SQL keys before reserving
		// the delivery ID. Check names, however, are stored as bytes.
		if ingest.HeadSHA != nil && strings.IndexByte(*ingest.HeadSHA, 0) >= 0 {
			return false, false, errors.New("GitHub delivery head SHA contains NUL")
		}
		data, err := json.Marshal(ingest.Projection)
		if err != nil {
			return false, false, err
		}
		projection = new(string(data))
	}
	var repositoryID *int64
	if ingest.Repository != nil {
		repositoryID = &ingest.Repository.ID
	}
	var rawPayload []byte
	if len(ingest.Payload) != 0 {
		rawPayload = ingest.Payload
	}

	// Take the statement snapshot after acquiring receiptLock so a waiting
	// redelivery sees the previous commit. Only a new receipt can produce work.
	// Keep the signed body opaque, including fields outside the projection.
	var position int64
	var receivedAt time.Time
	var priorDigest []byte
	receiveRow, err := tx.Queries.Receive(ctx, sqlcdb.ReceiveParams{
		AppID:          int64(ingest.AppID),
		DeliveryID:     ingest.DeliveryID,
		InstallationID: int64(ingest.InstallationID),
		RepositoryID:   optionalInt64(repositoryID),
		Event:          ingest.Event,
		Action:         optionalString(ingest.Action),
		Digest:         ingest.Digest,
		Column8:        rawPayload,
		Column9:        ingest.Fact,
		Projection:     projection,
	})
	position = receiveRow.Position
	receivedAt = receiveRow.ReceivedAt
	priorDigest = receiveRow.Digest
	if err != nil {
		return false, false, err
	}
	if priorDigest != nil {
		if !bytes.Equal(priorDigest, ingest.Digest) {
			return false, false, ErrDeliveryReused
		}
		return false, false, nil
	}
	// Revocation must fence cached grants and in-flight refreshes before HTTP 202.
	if fence {
		if err := invalidateInstallation(ctx, tx, ingest.AppID, ingest.InstallationID); err != nil {
			return false, false, err
		}
	}
	if async {
		return true, true, nil
	}
	return true, false, applyDelivery(ctx, tx, position, ingest, receivedAt)
}

// QueuedReceipt carries the original receipt timestamp through the publication transaction.
type QueuedReceipt struct {
	Delivery   Ingest
	ReceivedAt time.Time
}

// ApplyNextTx serializes workers before selecting the oldest receipt. The caller
// publishes subscription wakes in this same transaction, so rollback restores work.
func ApplyNextTx(ctx context.Context, tx transaction.Tx) (*QueuedReceipt, error) {
	// A stale or coalesced wake need not queue behind refreshes.
	var pending bool
	hasPendingRow, err := tx.Queries.HasPending(ctx)
	pending = hasPendingRow
	if err != nil || !pending {
		return nil, err
	}
	if err := Lock(ctx, tx); err != nil {
		return nil, err
	}
	var position int64
	var at time.Time
	var raw, fact []byte
	var d Ingest
	nextDeliveryRow, err := tx.Queries.NextDelivery(ctx)
	position = nextDeliveryRow.DeliveryPosition
	raw = nextDeliveryRow.Projection
	d.AppID = nextDeliveryRow.AppID
	d.InstallationID = nextDeliveryRow.InstallationID
	d.Event = nextDeliveryRow.Event
	d.Action = actionPointer(nextDeliveryRow.Action)
	at = nextDeliveryRow.ReceivedAt
	fact = nextDeliveryRow.CommentFact
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	d.Fact = fact
	if err := json.Unmarshal(raw, &d.Projection); err != nil {
		return nil, err
	}
	if err := applyDelivery(ctx, tx, position, d, at); err != nil {
		return nil, err
	}
	err = tx.Queries.DeleteWork(ctx, int64(position))
	return &QueuedReceipt{Delivery: d, ReceivedAt: at}, err
}

// A matching action also covers duplicate webhooks, except edits that can
// change descriptive fields without changing the tracked PR state.
func (r prObservation) coverage(action *string) (bool, *string) {
	if action != nil && r.action != "" && r.action == *action && (r.changed || *action != "edited") {
		return true, action
	}
	return r.changed, nil
}

func applyDelivery(ctx context.Context, tx transaction.Tx, position int64, ingest Ingest, at time.Time) error {
	// Installation changes already created or advanced the installation at receipt.
	if !facts.IsInstallationEvent(ingest.Event) {
		if err := ensureInstallation(ctx, tx, ingest.AppID, ingest.InstallationID); err != nil {
			return err
		}
	}
	if ingest.Repository != nil {
		if err := ensureRepository(ctx, tx, ingest.Repository.ID, ingest.Repository.Name); err != nil {
			return err
		}
	}
	for _, key := range ingest.Subjects {
		if err := tx.Queries.InsertDeliverySubjectKey(ctx, sqlcdb.InsertDeliverySubjectKeyParams{
			RepositoryID: int64(key.RepositoryID),
			Kind:         key.Kind,
			SubjectKey:   key.Key,
		}); err != nil {
			return err
		}
		if ingest.HeadSHA != nil {
			if _, err := AddRevisionTx(ctx, tx, key, *ingest.HeadSHA); err != nil {
				return err
			}
		}
	}
	if err := invalidateChangedSubjects(ctx, tx, ingest); err != nil {
		return err
	}
	commitNormalized := false
	prNormalized := false
	var prNormalizedAction *string
	if ingest.Review != nil {
		if ingest.Repository == nil || ingest.Event != string(githubmodel.EventPullRequestReview) {
			return errors.New("a normalized review delivery needs its repository and pull_request_review event")
		}
		if ingest.Review.PullRequestNumber <= 0 {
			return model.Invalid("a normalized review delivery needs a positive pull request number")
		}
		reviewObservation := ingest.Review.Review
		if reviewObservation.Action == nil {
			reviewObservation.Action = ingest.Action
		}
		result, err := observeGitHubPRReview(ctx, tx, ingest.AppID, ingest.InstallationID, ingest.Repository.ID,
			ingest.Review.PullRequestNumber, reviewObservation, at, position)
		if err != nil {
			return err
		}
		if result.changed {
			if err := invalidateGitHubReviewForPullRequest(ctx, tx, ingest.Repository.ID,
				ingest.Review.PullRequestNumber); err != nil {
				return err
			}
		}
		if ingest.Action == nil || *ingest.Action == "submitted" || *ingest.Action == "dismissed" {
			prNormalized, prNormalizedAction = result.coverage(ingest.Action)
		}
	}
	if ingest.Lifecycle != nil {
		if ingest.Repository == nil || ingest.Event != string(githubmodel.EventPullRequest) {
			return errors.New("a normalized lifecycle delivery needs its repository and pull_request event")
		}
		if ingest.Lifecycle.PullRequestNumber <= 0 {
			return model.Invalid("a normalized lifecycle delivery needs a positive pull request number")
		}
		lifecycle := *ingest.Lifecycle
		if lifecycle.Action == nil {
			lifecycle.Action = ingest.Action
		}
		result, err := observeGitHubPRLifecycle(ctx, tx, ingest.AppID, ingest.InstallationID,
			ingest.Repository.ID, lifecycle, at, position)
		if err != nil {
			return err
		}
		prNormalized, prNormalizedAction = result.coverage(ingest.Action)
	}
	if run := ingest.CheckRun; run != nil {
		if ingest.Repository == nil {
			return errors.New("a normalized check-run delivery needs its repository")
		}
		if run.RepositoryID == 0 {
			run.RepositoryID = ingest.Repository.ID
		}
		changed, err := observeGitHubCheckRun(ctx, tx, ingest.AppID, ingest.InstallationID, *run, at, position)
		if err != nil {
			return err
		}
		commitNormalized = true
		if changed {
			if err := invalidateGitHubCommitForRevision(ctx, tx, ingest.AppID, run.RepositoryID, run.HeadSHA, githubmodel.EventCheckRun); err != nil {
				return err
			}
		}
	}
	if status := ingest.CommitStatus; status != nil {
		if ingest.Repository == nil {
			return errors.New("a normalized commit-status delivery needs its repository")
		}
		if status.RepositoryID == 0 {
			status.RepositoryID = ingest.Repository.ID
		}
		changed, err := observeGitHubCommitStatus(ctx, tx, ingest.AppID, ingest.InstallationID, *status, at, position)
		if err != nil {
			return err
		}
		commitNormalized = true
		if changed {
			if err := invalidateGitHubCommitForRevision(ctx, tx, ingest.AppID, status.RepositoryID, status.SHA, githubmodel.EventStatus); err != nil {
				return err
			}
		}
	}
	var covered *time.Time
	switch githubmodel.EventName(ingest.Event) {
	case githubmodel.EventIssueComment, githubmodel.EventPullRequestReviewComment:
		var err error
		covered, err = recordCommentWebhook(ctx, tx, ingest)
		if err != nil {
			return err
		}
	}
	if err := tx.Queries.SetHead(ctx, sqlcdb.SetHeadParams{
		Position:              int64(position),
		HeadSha:               optionalString(ingest.HeadSHA),
		CommitNormalized:      commitNormalized,
		PrNormalized:          prNormalized,
		PrNormalizedAction:    optionalString(prNormalizedAction),
		CommentCoveredThrough: optionalTime(covered),
	}); err != nil {
		return err
	}
	for _, key := range ingest.Subjects {
		if err := tx.Queries.InsertDeliverySubject(ctx, sqlcdb.InsertDeliverySubjectParams{
			DeliveryPosition: int64(position),
			RepositoryID:     int64(key.RepositoryID),
			Kind:             key.Kind,
			SubjectKey:       key.Key,
		}); err != nil {
			return err
		}
	}
	return nil
}

// invalidateInstallation moves on the generation of an installation and of everything validated or refreshed
// under it, and drops the leases on them, so that a refresh in flight records nothing.
func invalidateInstallation(ctx context.Context, tx transaction.Tx, appID, installationID int64) error {
	if err := tx.Queries.InsertInstallation(ctx, sqlcdb.InsertInstallationParams{
		AppID:          int64(appID),
		InstallationID: int64(installationID),
	}); err != nil {
		return err
	}
	if err := tx.Queries.InvalidateSubjects(ctx, sqlcdb.InvalidateSubjectsParams{
		AppID:          int64(appID),
		InstallationID: int64(installationID),
	}); err != nil {
		return err
	}
	err := tx.Queries.InvalidateAccess(ctx, sqlcdb.InvalidateAccessParams{
		AppID:          int64(appID),
		InstallationID: int64(installationID),
	})
	if err != nil {
		return err
	}
	if err := tx.Queries.InvalidateCommitGrants(ctx, sqlcdb.InvalidateCommitGrantsParams{AppID: appID, InstallationID: installationID}); err != nil {
		return err
	}
	if err := tx.Queries.InvalidateReviewGrants(ctx, sqlcdb.InvalidateReviewGrantsParams{AppID: appID, InstallationID: installationID}); err != nil {
		return err
	}
	// Force a fresh read under the next valid grant, but keep the incremental
	// cursor. Resetting it would replay older versions after retention expires.
	err = tx.Queries.InvalidateComments(ctx, sqlcdb.InvalidateCommentsParams{
		AppID:          int64(appID),
		InstallationID: int64(installationID),
	})
	return err
}
