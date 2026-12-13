package subscriptionstore

import (
	"context"
	"log/slog"

	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Never export arbitrary provider failure text as a metric dimension.
var mailboxReasons = map[string]string{
	model.MailboxSessionClosed: "session_closed",
	model.MailboxMissing:       "no_mailbox",
	model.MailboxError:         "other",
}

func (s *Store) recordMailboxRetry(ctx context.Context, provider, message string) {
	reason, ok := mailboxReasons[message]
	if !ok || s.mailboxRetries == nil {
		return
	}
	switch provider {
	case "actions", "github":
	default:
		provider = "other"
	}
	s.mailboxRetries.Add(context.WithoutCancel(ctx), 1, metric.WithAttributes(
		attribute.String("provider", provider), attribute.String("reason", reason)))
}

// RegisterMailboxRetryMetrics runs before workers start. The counter is local to this replica.
// The gauges sample the same durable state on each replica, so aggregate them with max.
func (s *Store) RegisterMailboxRetryMetrics(meter metric.Meter) (metric.Registration, error) {
	retries, err := meter.Int64Counter("agentplane_notifications_mailbox_retries_total",
		metric.WithDescription("Committed subscription retries after a mailbox refusal by provider and reason"))
	if err != nil {
		return nil, err
	}
	subscriptions, err := meter.Int64ObservableGauge("agentplane_notifications_mailbox_retry_subscriptions",
		metric.WithDescription("Active subscriptions scheduled to retry after a mailbox refusal by last reason"))
	if err != nil {
		return nil, err
	}
	sessions, err := meter.Int64ObservableGauge("agentplane_notifications_mailbox_retry_sessions",
		metric.WithDescription("Distinct destination Sessions with mailbox retries by last reason across all providers"))
	if err != nil {
		return nil, err
	}
	registration, err := meter.RegisterCallback(func(ctx context.Context, observer metric.Observer) error {
		byMessage, err := s.mailboxRetryCounts(ctx)
		if err != nil {
			// A callback error would also prevent the periodic reader from exporting unrelated metrics.
			slog.WarnContext(ctx, "cannot sample mailbox retry counts", "error", err)
			return nil
		}
		// Emit explicit zeroes on recovery, but never on a failed read.
		for message, reason := range mailboxReasons {
			attrs := metric.WithAttributes(attribute.String("reason", reason))
			observer.ObserveInt64(subscriptions, byMessage[message].subscriptions, attrs)
			observer.ObserveInt64(sessions, byMessage[message].sessions, attrs)
		}
		return nil
	}, subscriptions, sessions)
	if err != nil {
		return nil, err
	}
	s.mailboxRetries = retries
	return registration, nil
}

type mailboxCounts struct{ subscriptions, sessions int64 }

func (s *Store) mailboxRetryCounts(ctx context.Context) (map[string]mailboxCounts, error) {
	// One read per export. Include retries in backoff, exclude expired or cancelled subscriptions.
	rows, err := s.db.QueryContext(ctx, `
			SELECT error, count(*), count(DISTINCT session_id) FROM subscription
			WHERE NOT cancelled AND expires_at > now() AND next_attempt IS NOT NULL
			  AND error_kind = $1 AND error IN ($2, $3, $4)
			GROUP BY error`, model.FailureProcessingError, model.MailboxSessionClosed, model.MailboxMissing, model.MailboxError)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byMessage := make(map[string]mailboxCounts)
	for rows.Next() {
		var message string
		var c mailboxCounts
		if err := rows.Scan(&message, &c.subscriptions, &c.sessions); err != nil {
			return nil, err
		}
		byMessage[message] = c
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return byMessage, nil
}
