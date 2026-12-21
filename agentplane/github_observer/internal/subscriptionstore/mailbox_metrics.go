package subscriptionstore

import (
	"context"
	"database/sql"
	"log/slog"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/notifications/model"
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
// The gauge samples the same durable state on each replica, so aggregate it with max.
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
			observer.ObserveInt64(subscriptions, byMessage[message], attrs)
		}
		return nil
	}, subscriptions)
	if err != nil {
		return nil, err
	}
	s.mailboxRetries = retries
	return registration, nil
}

func (s *Store) mailboxRetryCounts(ctx context.Context) (map[string]int64, error) {
	// One read per export. Include retries in backoff, exclude expired subscriptions.
	rows, err := sqlcdb.New(s.db).MailboxRetryCounts(ctx, sqlcdb.MailboxRetryCountsParams{
		ErrorKind: sql.NullString{String: string(model.FailureProcessingError), Valid: true},
		Error:     sql.NullString{String: string(model.MailboxSessionClosed), Valid: true},
		Error_2:   sql.NullString{String: string(model.MailboxMissing), Valid: true},
		Error_3:   sql.NullString{String: string(model.MailboxError), Valid: true},
	})
	if err != nil {
		return nil, err
	}

	byMessage := make(map[string]int64)
	for _, mailboxRetryCountsRow := range rows {
		var message string
		var count int64
		message = mailboxRetryCountsRow.Error.String
		count = mailboxRetryCountsRow.Count
		byMessage[message] = count
	}

	return byMessage, nil
}
