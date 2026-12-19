package subscriptionstore

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestMailboxRetryMetricsCountCommittedRetriesAndActiveDestinations(t *testing.T) {
	f := newClaimFixture(t)
	provider, reader := metrics.New(t)
	registration, err := f.RegisterMailboxRetryMetrics(provider.Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	defer registration.Unregister()

	collect := func() map[string]int64 {
		t.Helper()
		got := map[string]int64{}
		for _, m := range metrics.Collect(t, reader) {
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
		return got
	}
	fail := func(message string, expire bool) Subscription {
		t.Helper()
		sub := f.follow(t, actionsSource())
		claim := f.sourceClaim(t)
		due := f.source(t, claim)
		if expire {
			f.expire(t, sub.ID)
		}
		if err := f.SourceFailed(t.Context(), claim, due.Subscription, model.FailureProcessingError, message, time.Minute); err != nil {
			t.Fatal(err)
		}
		if err := f.ReleaseSource(t.Context(), claim); err != nil {
			t.Fatal(err)
		}
		return sub
	}
	first := fail(model.MailboxSessionClosed, false)
	second := fail(model.MailboxSessionClosed, false)
	missing := fail(model.MailboxMissing, false)
	fail(model.MailboxError, false)
	fail("unbounded source error", false)
	// Expired mid-read.
	fail(model.MailboxSessionClosed, true)
	// Each Dispatcher watch has its own scheduling key, so the sessions gauge counts every watch as a destination.
	want := map[string]int64{
		"agentplane_notifications_mailbox_retries_total/session_closed/actions": 2,
		"agentplane_notifications_mailbox_retries_total/no_mailbox/actions":     1,
		"agentplane_notifications_mailbox_retries_total/other/actions":          1,
		"agentplane_notifications_mailbox_retry_subscriptions/session_closed":   2,
		"agentplane_notifications_mailbox_retry_subscriptions/no_mailbox":       1,
		"agentplane_notifications_mailbox_retry_subscriptions/other":            1,
		"agentplane_notifications_mailbox_retry_sessions/session_closed":        2,
		"agentplane_notifications_mailbox_retry_sessions/no_mailbox":            1,
		"agentplane_notifications_mailbox_retry_sessions/other":                 1,
	}
	requireEqual(t, collect(), want)

	f.expire(t, first.ID)
	f.expire(t, missing.ID)
	// Simulate recovery independently of the provider that clears the failure.
	postgres.Exec(t, f.db, "UPDATE subscription SET error=NULL, error_kind=NULL, error_since=NULL, error_observed_at=NULL WHERE id=$1", second.ID)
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
