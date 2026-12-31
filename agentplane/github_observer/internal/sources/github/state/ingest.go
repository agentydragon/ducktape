package state

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/storagecodec"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/observation"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/facts"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model" // Distinguishes GitHub-owned types from common subscription model types.
	"github.com/agentydragon/ducktape/agentplane/subscriptions/model"
	"github.com/google/uuid"
)

// ErrDeliveryReused is a delivery ID the App already received with different content.
var ErrDeliveryReused = errors.New("GitHub delivery ID reused with different content")

// PRReviewObservation ties a normalized review to its pull request.
type PRReviewObservation struct {
	PullRequestNumber int64
	Review            observation.Review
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
	Repository *observation.Repository
	// HeadSHA is the commit the event is about, if it is about one.
	HeadSHA *string
	// Subjects are the subjects the event refers to, all in Repository.
	Subjects []SubjectKey
	// CheckRun and CommitStatus are native facts extracted from complete webhook payloads. Incomplete payloads
	// remain raw deliveries and do not claim normalized coverage.
	CheckRun     *observation.CheckRun
	CommitStatus *observation.CommitStatus
	// Review and Lifecycle are complete PR state facts from the shared webhook normalizer.
	Review    *PRReviewObservation
	Lifecycle *observation.PRLifecycle
}

// receiptLock serializes position allocation through commit across receivers. A
// transaction needing both locks must take the shared GitHub state lock first.
const receiptLock = 0x4748524350

// ReceiveTx stores a receipt and its work together and reports whether the receipt is new.
func ReceiveTx(ctx context.Context, tx transaction.Tx, ingest Ingest) (bool, error) {
	if len(ingest.Fact) == 0 {
		fact, err := facts.Project(ingest.Event, ingest.Payload)
		if err != nil {
			return false, err
		}
		ingest.Fact = fact
	}
	if !json.Valid(ingest.Fact) {
		return false, errors.New("GitHub delivery fact is not valid JSON")
	}
	stored, wire, err := storagecodec.EncodeFact(ingest.Fact)
	if err != nil {
		return false, err
	}
	work, err := ingest.Projection.Encode()
	if err != nil {
		return false, err
	}
	fence := facts.IsInstallationEvent(ingest.Event)
	if fence {
		if err := Lock(ctx, tx); err != nil {
			return false, err
		}
	}
	if err := tx.Queries.AdvisoryLock(ctx, int64(receiptLock)); err != nil {
		return false, err
	}
	// Reject invalid SQL keys before reserving the delivery ID. Check names are stored as bytes.
	if ingest.HeadSHA != nil && strings.IndexByte(*ingest.HeadSHA, 0) >= 0 {
		return false, errors.New("GitHub delivery head SHA contains NUL")
	}
	// CLEANUP(added 2026-12-31): drop this write and the JSON read below after
	// the last JSON-only receipt worker is gone. Its encoding/json reader
	// matches the native Go field names case-insensitively.
	projection, err := json.Marshal(ingest.Projection)
	if err != nil {
		return false, err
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
	params := sqlcdb.ReceiveParams{
		AppID:           int64(ingest.AppID),
		DeliveryID:      ingest.DeliveryID,
		InstallationID:  int64(ingest.InstallationID),
		RepositoryID:    repositoryID,
		Event:           ingest.Event,
		Action:          ingest.Action,
		Digest:          ingest.Digest,
		RawPayload:      rawPayload,
		Fact:            ingest.Fact,
		Projection:      projection,
		ProjectionProto: work,
		FactProto:       wire,
	}
	if fact := stored.Fact; fact != nil {
		params.PushRef = fact.Ref
		params.PushAfter = fact.After
		params.ProviderUpdatedAt = storagecodec.UpdatedAt(ingest.Event, fact)
	}
	priorDigest, err := tx.Queries.Receive(ctx, params)
	if err != nil {
		return false, err
	}
	if priorDigest != nil {
		if !bytes.Equal(priorDigest, ingest.Digest) {
			return false, ErrDeliveryReused
		}
		return false, nil
	}
	if stored.Fact == nil {
		slog.WarnContext(ctx, "Retained replay-only GitHub fact", "event", ingest.Event)
	}
	// Revocation must fence cached grants and in-flight refreshes before HTTP 202.
	if fence {
		if err := invalidateInstallation(ctx, tx, ingest.AppID, ingest.InstallationID); err != nil {
			return false, err
		}
	}
	return true, nil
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
	pending, err := tx.Queries.HasPending(ctx)
	if err != nil || !pending {
		return nil, err
	}
	if err := Lock(ctx, tx); err != nil {
		return nil, err
	}
	var d Ingest
	nextDeliveryRow, err := tx.Queries.NextDelivery(ctx)
	d.AppID = nextDeliveryRow.AppID
	d.InstallationID = nextDeliveryRow.InstallationID
	d.Event = nextDeliveryRow.Event
	d.Action = nextDeliveryRow.Action
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	d.Fact, err = storagecodec.ReadFact(nextDeliveryRow.CommentProto, nextDeliveryRow.CommentFact)
	if err != nil {
		return nil, err
	}
	if nextDeliveryRow.ProjectionProto == nil {
		err = json.Unmarshal(nextDeliveryRow.Projection, &d.Projection)
	} else {
		err = d.Projection.decode(nextDeliveryRow.ProjectionProto)
	}
	if err != nil {
		return nil, err
	}
	if err := applyDelivery(ctx, tx, nextDeliveryRow.DeliveryPosition, d, nextDeliveryRow.ReceivedAt); err != nil {
		return nil, err
	}
	err = tx.Queries.DeleteWork(ctx, int64(nextDeliveryRow.DeliveryPosition))
	return &QueuedReceipt{Delivery: d, ReceivedAt: nextDeliveryRow.ReceivedAt}, err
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
		if err := tx.Queries.InsertSubject(ctx, int64(key.RepositoryID), key.Kind, key.Key); err != nil {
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
		Position:              position,
		HeadSha:               ingest.HeadSHA,
		CommitNormalized:      commitNormalized,
		PrNormalized:          prNormalized,
		PrNormalizedAction:    prNormalizedAction,
		CommentCoveredThrough: covered,
	}); err != nil {
		return err
	}
	for _, key := range ingest.Subjects {
		if err := tx.Queries.InsertDeliverySubject(ctx, sqlcdb.InsertDeliverySubjectParams{
			DeliveryPosition: position,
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
	if err := tx.Queries.InsertInstallation(ctx, appID, installationID); err != nil {
		return err
	}
	if err := tx.Queries.InvalidateSubjects(ctx, appID, installationID); err != nil {
		return err
	}
	err := tx.Queries.InvalidateAccess(ctx, appID, installationID)
	if err != nil {
		return err
	}
	if err := tx.Queries.InvalidateCommitGrants(ctx, appID, installationID); err != nil {
		return err
	}
	if err := tx.Queries.InvalidateReviewGrants(ctx, appID, installationID); err != nil {
		return err
	}
	// Force a fresh read under the next valid grant, but keep the incremental
	// cursor. Resetting it would replay older versions after retention expires.
	return tx.Queries.InvalidateComments(ctx, appID, installationID)
}
