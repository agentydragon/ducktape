package subscriptionstore

import (
	"context"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestMailboxRetryMetricsCountCommittedRetriesAndActiveDestinations(t *testing.T) {
	f := newClaimFixture(t)
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	registration, err := f.RegisterMailboxRetryMetrics(provider.Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	defer registration.Unregister()

	collect := func() map[string]int64 {
		t.Helper()
		var metrics metricdata.ResourceMetrics
		if err := reader.Collect(t.Context(), &metrics); err != nil {
			t.Fatal(err)
		}
		got := map[string]int64{}
		for _, scope := range metrics.ScopeMetrics {
			for _, m := range scope.Metrics {
				var points []metricdata.DataPoint[int64]
				switch data := m.Data.(type) {
				case metricdata.Gauge[int64]:
					points = data.DataPoints
				case metricdata.Sum[int64]:
					points = data.DataPoints
				default:
					t.Fatalf("unexpected %s data %T", m.Name, m.Data)
				}
				for _, point := range points {
					reason, _ := point.Attributes.Value("reason")
					provider, _ := point.Attributes.Value("provider")
					if point.Attributes.Len() != 1 && !(point.Attributes.Len() == 2 && provider.AsString() != "") {
						t.Fatalf("unexpected metric labels: %v", point.Attributes)
					}
					key := m.Name + "/" + reason.AsString()
					if provider.AsString() != "" {
						key += "/" + provider.AsString()
					}
					got[key] = point.Value
				}
			}
		}
		return got
	}
	fail := func(key, message string, cancel bool) Subscription {
		t.Helper()
		sub := f.subscribe(t, f.body(key))
		claim := f.sourceClaim(t)
		due := f.source(t, claim)
		if cancel {
			f.cancel(t, sub.ID)
		}
		if err := f.SourceFailed(t.Context(), claim, due.Subscription, model.FailureProcessingError, message, time.Minute); err != nil {
			t.Fatal(err)
		}
		if err := f.ReleaseSource(t.Context(), claim); err != nil {
			t.Fatal(err)
		}
		return sub
	}
	first := fail("first", model.MailboxSessionClosed, false)
	second := fail("second", model.MailboxSessionClosed, false)
	missing := fail("missing", model.MailboxMissing, false)
	fail("old dispatcher", model.MailboxError, false)
	fail("unrelated", "unbounded source error", false)
	fail("cancelled mid-read", model.MailboxSessionClosed, true)
	want := map[string]int64{
		"agentplane_notifications_mailbox_retries_total/session_closed/actions": 2,
		"agentplane_notifications_mailbox_retries_total/no_mailbox/actions":     1,
		"agentplane_notifications_mailbox_retries_total/other/actions":          1,
		"agentplane_notifications_mailbox_retry_subscriptions/session_closed":   2,
		"agentplane_notifications_mailbox_retry_subscriptions/no_mailbox":       1,
		"agentplane_notifications_mailbox_retry_subscriptions/other":            1,
		"agentplane_notifications_mailbox_retry_sessions/session_closed":        1,
		"agentplane_notifications_mailbox_retry_sessions/no_mailbox":            1,
		"agentplane_notifications_mailbox_retry_sessions/other":                 1,
	}
	requireEqual(t, collect(), want)

	f.cancel(t, first.ID)
	postgres.Exec(t, f.db, "UPDATE subscription SET expires_at = now() WHERE id = $1", missing.ID)
	f.makeDue(t, second.ID)
	claim := f.sourceClaim(t)
	if err := f.RecordActionProgress(t.Context(), claim, *f.source(t, claim), 1); err != nil {
		t.Fatal(err)
	}
	for _, reason := range []string{"session_closed", "no_mailbox"} {
		want["agentplane_notifications_mailbox_retry_subscriptions/"+reason] = 0
		want["agentplane_notifications_mailbox_retry_sessions/"+reason] = 0
	}
	requireEqual(t, collect(), want)

	// The counter remains available when the database cannot supply a new gauge sample.
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	requireEqual(t, collect(), map[string]int64{
		"agentplane_notifications_mailbox_retries_total/session_closed/actions": 2,
		"agentplane_notifications_mailbox_retries_total/no_mailbox/actions":     1,
		"agentplane_notifications_mailbox_retries_total/other/actions":          1,
	})
}
