package github

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources"
)

func TestSourceJobsPublishWithoutADestinationAndStayIdleAfterCacheExpiry(t *testing.T) {
	h := newHarness(t)
	subscription := h.follow(pullRequestSource(7), "follow")
	w := sources.Worker{Store: h.store, Providers: map[string]sources.Provider{"github": h.provider}}
	if worked, err := w.ProcessOne(t.Context()); err != nil || !worked {
		t.Fatalf("bootstrap = %v, %v; want one processed source job", worked, err)
	}
	// Cached access and observations becoming stale does not create new source work.
	postgres.Exec(h.t, h.db, `UPDATE github_repository_access SET valid_until = now() - interval '1 second'`)
	postgres.Exec(h.t, h.db, `UPDATE github_subject SET last_success_at = now() - interval '1 day'`)
	requests := h.fake.Total()
	if worked, err := w.ProcessOne(t.Context()); err != nil || worked {
		t.Fatalf("idle = %v, %v; want no source job", worked, err)
	}
	if got := h.fake.Total(); got != requests {
		t.Fatalf("idle source made %d GitHub requests", got-requests)
	}

	// No Sandbox, Dispatcher, History or delivery worker exists in this fixture. A webhook still
	// publishes its durable mailbox entry, after renewing stale access for that actual pending work.
	h.ingest("issue_comment", comment(7))
	if worked, err := w.ProcessOne(t.Context()); err != nil || !worked {
		t.Fatalf("webhook = %v, %v; want one processed source job", worked, err)
	}
	entries := h.entries(subscription.SessionID)
	if len(entries) != 1 {
		t.Fatalf("webhook mailbox = %+v; want one durable event before delivery", entries)
	}
	if worked, err := w.ProcessOne(t.Context()); err != nil || worked {
		t.Fatalf("after webhook = %v, %v; want source idle", worked, err)
	}
}
