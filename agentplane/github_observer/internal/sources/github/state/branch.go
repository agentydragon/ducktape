package state

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

var (
	branchObservationCounterOnce sync.Once
	branchObservationCounter     metric.Int64Counter
)

func countBranchObservation(ctx context.Context, seen *bool) {
	branchObservationCounterOnce.Do(func() {
		var err error
		branchObservationCounter, err = otel.Meter("agentplane/github_observer/github").Int64Counter(
			"agentplane_notifications_github_branch_observations_total",
			metric.WithDescription("Committed branch-head observations by webhook visibility at observation time"),
		)
		if err != nil {
			slog.Warn("cannot create branch observation metric", "error", err)
		}
	})
	if branchObservationCounter == nil {
		return
	}
	outcome := "unknown"
	if seen != nil {
		outcome = "not_seen_at_poll"
		if *seen {
			outcome = "seen"
		}
	}
	branchObservationCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("webhook", outcome)))
}

// BranchObservation is a successful GitHub branch read, including a confirmed absent branch.
type BranchObservation struct {
	Found bool
	SHA   string
}

type branchChange struct {
	repository  string
	branch      string
	previous    *string
	head        *string
	webhookSeen *bool
}

func branchLogValue[T any](value *T) any {
	if value == nil {
		return nil
	}
	return *value
}

// observeBranch stores the latest state rather than a history of polls. Version changes on every observed
// transition, including A -> B -> A. The subject refresh lease and GitHub lock serialize these writes.
func observeBranch(ctx context.Context, tx transaction.Tx, subject SubjectKey, access AccessKey, observation BranchObservation, at time.Time) (*branchChange, error) {
	if observation.Found && observation.SHA == "" {
		return nil, fmt.Errorf("a present branch must have a head SHA")
	}
	branchObservationRow, err := tx.Queries.BranchObservation(ctx, int64(subject.RepositoryID), subject.Key)
	repository := branchObservationRow.FullName
	if err != nil {
		return nil, err
	}
	var head *string
	if observation.Found {
		head = &observation.SHA
	}
	previousHead := branchObservationRow.HeadSha
	headChanged := (previousHead != nil) != observation.Found || (previousHead != nil && *previousHead != observation.SHA)
	if branchObservationRow.ObservedAt.Valid && stringValue(branchObservationRow.RepositoryName) == repository && branchObservationRow.AppID.Int64 == access.AppID && !headChanged {
		err := tx.Queries.CheckBranch(ctx, sqlcdb.CheckBranchParams{
			RepositoryID: int64(subject.RepositoryID),
			BranchName:   subject.Key,
			CheckedAt:    at,
		})
		return nil, err
	}
	var webhookSeen *bool
	if branchObservationRow.ObservedAt.Valid && branchObservationRow.AppID.Int64 == access.AppID && headChanged {
		after := observation.SHA
		if !observation.Found {
			after = "0000000000000000000000000000000000000000"
		}
		seen, err := tx.Queries.HasDelivery(ctx, sqlcdb.HasDeliveryParams{
			AppID:          int64(access.AppID),
			RepositoryID:   &subject.RepositoryID,
			InstallationID: int64(access.InstallationID),
			ReceivedAt:     branchObservationRow.CheckedAt.Time,
			Column5:        "refs/heads/" + subject.Key,
			Column6:        after,
		})
		if err != nil {
			return nil, err
		}
		webhookSeen = &seen
	}
	err = tx.Queries.StoreBranch(ctx, sqlcdb.StoreBranchParams{
		RepositoryID:    int64(subject.RepositoryID),
		AppID:           int64(access.AppID),
		RepositoryName:  repository,
		BranchName:      subject.Key,
		HeadSha:         head,
		PreviousHeadSha: previousHead,
		ObservedAt:      at,
		WebhookSeen:     webhookSeen,
	})
	if err != nil {
		return nil, err
	}
	return &branchChange{repository: repository, branch: subject.Key, previous: previousHead, head: head, webhookSeen: webhookSeen}, nil
}
