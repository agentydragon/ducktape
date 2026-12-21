package subscriptionstore

import (
	"context"
	"log/slog"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// RegisterWatchMetrics runs before workers start. Every replica samples the same rows, so aggregate with max.
func (s *Store) RegisterWatchMetrics(meter metric.Meter) (metric.Registration, error) {
	live, err := meter.Int64ObservableGauge("agentplane_notifications_subscriptions",
		metric.WithDescription("Unexpired subscriptions by source provider, GitHub subject kind and last seen PR state"))
	if err != nil {
		return nil, err
	}
	expired, err := meter.Int64ObservableGauge("agentplane_notifications_expired_subscriptions",
		metric.WithDescription("Expired subscription rows still stored, by source provider"))
	if err != nil {
		return nil, err
	}
	return meter.RegisterCallback(func(ctx context.Context, observer metric.Observer) error {
		counts, err := s.watchCounts(ctx)
		if err != nil {
			// A callback error would also prevent the periodic reader from exporting unrelated metrics.
			slog.WarnContext(ctx, "cannot sample subscription counts", "error", err)
			return nil
		}
		for key, n := range counts {
			if key.live {
				observer.ObserveInt64(live, n, metric.WithAttributes(attribute.String("provider", key.provider),
					attribute.String("subject_kind", key.subjectKind), attribute.String("pr_state", key.prState)))
			} else {
				observer.ObserveInt64(expired, n, metric.WithAttributes(attribute.String("provider", key.provider)))
			}
		}
		return nil
	}, live, expired)
}

type watchKey struct {
	provider, subjectKind, prState string
	live                           bool
}

// watchCounts reads one snapshot. pr_state is the state last stored for the PR, unknown before its first read,
// and empty for other subjects.
func (s *Store) watchCounts(ctx context.Context) (map[watchKey]int64, error) {
	rows, err := sqlcdb.New(s.db).WatchCounts(ctx)
	if err != nil {
		return nil, err
	}

	counts := map[watchKey]int64{}
	for _, watchCountsRow := range rows {
		var key watchKey
		var n int64
		key.provider = watchCountsRow.SourceProvider
		key.subjectKind = watchCountsRow.GithubSubjectKind
		key.prState = watchCountsRow.Column3
		key.live = watchCountsRow.Column4
		n = watchCountsRow.Count
		// Labels stay bounded even when a newer release stores a value this one does not know.
		key.provider = bounded(key.provider, "actions", "github")
		key.subjectKind = bounded(key.subjectKind, "", "pull_request", "commit", "branch")
		key.prState = bounded(key.prState, "", "open", "closed", "merged", "unknown")
		if !key.live {
			key.subjectKind, key.prState = "", ""
		}
		counts[key] += n
	}
	return counts, nil
}

func bounded(value string, known ...string) string {
	if slices.Contains(known, value) {
		return value
	}
	return "other"
}
