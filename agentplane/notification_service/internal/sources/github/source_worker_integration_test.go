package github

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources"
)

func TestSourceJobsPublishWithoutADestinationAndWaitForTheirDeadline(t *testing.T) {
	h := newHarness(t)
	subscription := h.follow(pullRequestSource(7), "follow")
	w := sources.Worker{Store: h.store, Providers: map[string]sources.Provider{"github": h.provider}}
	if worked, err := w.ProcessOne(t.Context()); err != nil || !worked {
		t.Fatalf("bootstrap = %v, %v; want one processed source job", worked, err)
	}
	// The first revision association may reveal older CI facts. Drain that generation once.
	beforeDrain := h.fake.Total()
	if worked, err := w.ProcessOne(t.Context()); err != nil || !worked || h.fake.Total() != beforeDrain {
		t.Fatalf("drain of initial revision = %v, %v, want a cached pass", worked, err)
	}
	if next := h.subscription(subscription.ID).NextSourceCheckAt; next == nil || !next.After(time.Now()) {
		t.Fatalf("next repair = %v; want a durably scheduled future deadline", next)
	}
	// Aging cached state alone leaves the persisted deadline in the future.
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
		t.Fatalf("after webhook = %v, %v; want no work before the next deadline", worked, err)
	}
}
