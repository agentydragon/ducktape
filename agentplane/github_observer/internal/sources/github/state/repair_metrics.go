package state

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/observation"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	repairObservationsMetric = "agentplane_github_observer_repair_observations_total"
	repairChangeAgeMetric    = "agentplane_github_observer_repair_change_age_seconds"
)

// Repair outcomes. A change is a stored state the read found but no applied receipt had recorded.
const (
	repairUnchanged = "unchanged"
	// The resource's first successful read records what already existed; it is a baseline, not a miss.
	repairFirstRefresh = "first_refresh"
	// No receipt was waiting when the read was claimed, so no webhook for this change had arrived by then.
	// GitHub may still deliver it later.
	repairNotSeenAtPoll = "changed_not_seen_at_poll"
	// Receipts were still unapplied when the read was claimed; one of them may carry this change.
	repairReceiptsPending = "changed_receipts_pending"
)

// repairInstruments reads the current global meter on each use; the SDK caches identical instruments, and
// repairs are rare enough that the lookup costs nothing measurable.
func repairInstruments() (metric.Int64Counter, metric.Float64Histogram, error) {
	meter := otel.Meter("agentplane/github_observer/github")
	count, err := meter.Int64Counter(repairObservationsMetric,
		metric.WithDescription("Entities returned by committed GitHub repair reads, by whether a receipt had already recorded them"))
	if err != nil {
		return nil, nil, err
	}
	age, err := meter.Float64Histogram(repairChangeAgeMetric,
		metric.WithDescription("Age, by GitHub's own timestamp, of changes a repair read found before any webhook had arrived"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(1, 5, 15, 30, 60, 120, 300, 600, 900, 1800, 3600, 7200, 21600, 86400))
	return count, age, err
}

// repairTally counts what one repair read found, to record once its transaction commits.
type repairTally struct {
	resource        string
	prState         string
	first           bool
	queued          bool
	unchanged       int64
	changed         int64
	ages            []time.Duration
	mergeabilityLag *time.Duration
}

func newRepairTally(ctx context.Context, tx transaction.Tx, resource string, lease RefreshLease, app, installation int64, subject SubjectKey) (repairTally, error) {
	state, err := pullRequestStateTx(ctx, tx, app, installation, subject)
	return repairTally{resource: resource, prState: state, first: lease.firstRefresh, queued: lease.receiptsQueued}, err
}

// observe counts one returned entity. changedAt is GitHub's timestamp for the change, when the entity has one.
func (t *repairTally) observe(changed bool, changedAt *time.Time, at time.Time) {
	if !changed {
		t.unchanged++
		return
	}
	t.changed++
	if changedAt != nil {
		t.ages = append(t.ages, max(at.Sub(*changedAt), 0))
	}
}

func (t repairTally) record(ctx context.Context) {
	if t.mergeabilityLag != nil {
		lag, err := otel.Meter("agentplane/github_observer/github").Float64Histogram(
			"agentplane_github_observer_mergeability_lag_seconds",
			metric.WithDescription("Time from observing an open PR base/head pair to its first conclusive mergeability result"),
			metric.WithUnit("s"),
			metric.WithExplicitBucketBoundaries(0, 1, 2, 5, 10, 15, 30, 60, 120, 300, 600, 1800, 3600, 21600, 86400))
		if err != nil {
			slog.WarnContext(ctx, "cannot create mergeability lag histogram", "error", err)
		} else {
			lag.Record(ctx, t.mergeabilityLag.Seconds())
		}
	}
	count, age, err := repairInstruments()
	if err != nil {
		slog.WarnContext(ctx, "cannot create repair observation metrics", "error", err)
		return
	}
	add := func(outcome string, n int64) {
		if n > 0 {
			count.Add(ctx, n, metric.WithAttributes(attribute.String("resource", t.resource),
				attribute.String("outcome", outcome), attribute.String("pr_state", t.prState)))
		}
	}
	if t.first {
		add(repairFirstRefresh, t.unchanged+t.changed)
		return
	}
	add(repairUnchanged, t.unchanged)
	if t.queued {
		add(repairReceiptsPending, t.changed)
		return
	}
	add(repairNotSeenAtPoll, t.changed)
	for _, changeAge := range t.ages {
		age.Record(ctx, changeAge.Seconds(), metric.WithAttributes(attribute.String("resource", t.resource),
			attribute.String("pr_state", t.prState)))
	}
}

// pullRequestStateTx is "open" or "closed" (merged included) from the stored lifecycle, "unknown" before the PR
// was first read, and "none" for a subject that is not a pull request.
func pullRequestStateTx(ctx context.Context, tx transaction.Tx, app, installation int64, subject SubjectKey) (string, error) {
	if subject.Kind != "pull_request" {
		return "none", nil
	}
	pullRequestStateRow, err := tx.Queries.PullRequestState(ctx, sqlcdb.PullRequestStateParams{
		AppID:             app,
		InstallationID:    installation,
		RepositoryID:      int64(subject.RepositoryID),
		PullRequestNumber: int64(PRNumber(subject)),
	})
	state := observation.PullRequestState(stringValue(pullRequestStateRow))
	if errors.Is(err, sql.ErrNoRows) {
		return "unknown", nil
	}
	if err != nil {
		return "", err
	}
	return pullRequestStateLabel(state), nil
}

func pullRequestStateLabel(state observation.PullRequestState) string {
	if state == observation.PullRequestOpen {
		return "open"
	}
	return "closed"
}
