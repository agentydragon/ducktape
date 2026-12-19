package sources_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/testlog"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notification_service/migrations"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

var database *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, migrations.Up, &database))
}

var testOwner = subscriptionstore.Owner{Identity: model.Identity{Name: "test-identity", UID: "test-identity-uid"}}

type fakeProvider struct {
	mu     sync.Mutex
	handle func(ctx context.Context, claim subscriptionstore.Claim, due subscriptionstore.DueSubscription) error
}

func (p *fakeProvider) Process(ctx context.Context, claim subscriptionstore.Claim, due subscriptionstore.DueSubscription) error {
	p.mu.Lock()
	handle := p.handle
	p.mu.Unlock()
	if handle != nil {
		return handle(ctx, claim, due)
	}
	return &sources.ProviderDeferred{Until: time.Now().Add(time.Hour), Reason: subscriptionstore.DueLeaseDeferral}
}

func (p *fakeProvider) on(handle func(ctx context.Context, claim subscriptionstore.Claim, due subscriptionstore.DueSubscription) error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.handle = handle
}

func (p *fakeProvider) returns(err error) {
	p.on(func(context.Context, subscriptionstore.Claim, subscriptionstore.DueSubscription) error { return err })
}

// harness is a source Worker over real PostgreSQL with a fake Provider. Each test starts from no subscriptions.
type harness struct {
	db      *sql.DB
	store   *subscriptionstore.Store
	worker  *sources.Worker
	actions *fakeProvider
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	db := postgres.Open(t, database.URL)
	if _, err := db.ExecContext(t.Context(), `TRUNCATE subscription CASCADE`); err != nil {
		t.Fatal(err)
	}
	store := subscriptionstore.New(db, transaction.New(db))
	actions := &fakeProvider{}
	return &harness{
		db: db, store: store, actions: actions,
		worker: &sources.Worker{Store: store, Providers: map[string]sources.Provider{"actions": actions}},
	}
}

func (h *harness) subscribe(t *testing.T) subscriptionstore.Subscription {
	t.Helper()
	id := uuid.New()
	source := sourceadapter.WrapActionsSource(model.ActionsSource{RequestID: uuid.New()})
	if err := h.store.Follow(t.Context(), id, testOwner, source, sourceadapter.ActionsAuthorization{}, time.Now().Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	return h.subscription(t, id)
}

func (h *harness) subscription(t *testing.T, id uuid.UUID) subscriptionstore.Subscription {
	t.Helper()
	subscription, err := h.store.ProviderSubscription(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if subscription == nil {
		t.Fatal("missing Dispatcher watch")
	}
	return *subscription
}

func (h *harness) sourceClaim(t *testing.T) subscriptionstore.Claim {
	t.Helper()
	claim, err := h.store.ClaimSource(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if claim == nil {
		t.Fatal("no source was due")
	}
	return *claim
}

func (h *harness) requireNoSourceDue(t *testing.T) {
	t.Helper()
	claim, err := h.store.ClaimSource(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if claim != nil {
		t.Fatalf("subscription %s has due source work", claim.SubscriptionID)
	}
}

func requireEqual(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

func requireWithin(t *testing.T, name string, got *time.Time, earliest, latest time.Time) {
	t.Helper()
	const tolerance = 2 * time.Millisecond
	if got == nil || got.Before(earliest.Add(-tolerance)) || got.After(latest.Add(tolerance)) {
		t.Fatalf("%s = %v, want between %s and %s", name, got, earliest, latest)
	}
}

func TestProviderFailuresAreShownOnTheSubscriptionAndRetried(t *testing.T) {
	for _, c := range []struct {
		name    string
		failure error
		kind    model.SourceFailureKind
		message string
		retry   time.Duration
	}{
		{
			"default retry", &sources.ProviderError{Kind: model.FailureUnavailable, Message: "Actions Service unavailable"},
			model.FailureUnavailable, "Actions Service unavailable", sources.DefaultRetry,
		},
		{
			"retry the Provider asks for", &sources.ProviderError{Kind: model.FailureRateLimited, Message: "rate limited", RetryAfter: 10 * time.Second},
			model.FailureRateLimited, "rate limited", 10 * time.Second,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			subscription := h.subscribe(t)
			h.actions.returns(c.failure)

			before := time.Now()
			worked, err := h.worker.ProcessOne(t.Context())
			if err != nil || !worked {
				t.Fatalf("source step = %v, %v", worked, err)
			}
			after := time.Now()

			shown := h.subscription(t, subscription.ID)
			if shown.Failure == nil {
				t.Fatal("the subscription shows no failure")
			}
			requireEqual(t, [2]any{shown.Failure.Kind, shown.Failure.Message}, [2]any{c.kind, c.message})
			requireWithin(t, "retry", shown.RetryAt, before.Add(c.retry), after.Add(c.retry))
			h.requireNoSourceDue(t)
		})
	}
}

func TestADeferredSourceShowsNoFailureAndWaitsForItsTime(t *testing.T) {
	h := newHarness(t)
	subscription := h.subscribe(t)
	until := time.Now().Add(2 * time.Hour).Truncate(time.Microsecond)
	h.actions.returns(&sources.ProviderDeferred{Until: until, Reason: subscriptionstore.DueLeaseDeferral})

	worked, err := h.worker.ProcessOne(t.Context())
	if err != nil || !worked {
		t.Fatalf("source step = %v, %v", worked, err)
	}

	shown := h.subscription(t, subscription.ID)
	requireEqual(t, [2]any{shown.Failure, shown.RetryAt}, [2]any{(*model.SourceFailure)(nil), (*time.Time)(nil)})
	next, err := h.store.NextSourceWorkAt(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	requireWithin(t, "next work", next, until, until)
	h.requireNoSourceDue(t)
}

func TestAProviderBreakingItsContractIsReturnedAfterTheSubscriptionIsReleased(t *testing.T) {
	h := newHarness(t)
	subscription := h.subscribe(t)
	bug := errors.New("provider bug")
	h.actions.returns(bug)

	worked, err := h.worker.ProcessOne(t.Context())

	var unclassified *sources.UnclassifiedProviderError
	if !worked || !errors.As(err, &unclassified) || unclassified.SubscriptionID != subscription.ID || !errors.Is(err, bug) {
		t.Fatalf("step = %v, %v; want the Provider's error for subscription %s", worked, err, subscription.ID)
	}
	// It is not shown as a source failure, and the subscription is not held until its lease runs out.
	requireEqual(t, h.subscription(t, subscription.ID).Failure, (*model.SourceFailure)(nil))
	requireEqual(t, h.sourceClaim(t).SubscriptionID, subscription.ID)
}

func TestAProviderWhoseClaimWasLostLeavesTheSubscriptionToItsNewOwner(t *testing.T) {
	h := newHarness(t)
	subscription := h.subscribe(t)
	h.actions.on(func(_ context.Context, claim subscriptionstore.Claim, _ subscriptionstore.DueSubscription) error {
		if _, err := h.db.ExecContext(t.Context(),
			`UPDATE subscription SET claim = $2, claim_until = now() + interval '1 hour' WHERE id = $1`, claim.SubscriptionID, uuid.New()); err != nil {
			t.Error(err)
		}
		return subscriptionstore.ErrClaimLost
	})

	worked, err := h.worker.ProcessOne(t.Context())
	if err != nil || !worked {
		t.Fatalf("source step = %v, %v", worked, err)
	}

	requireEqual(t, h.subscription(t, subscription.ID).Failure, (*model.SourceFailure)(nil))
	// Nothing was released on the new owner's behalf.
	h.requireNoSourceDue(t)
}

func TestShuttingDownWhileReadingASourceGivesTheSubscriptionBackWithoutShowingTheInterruption(t *testing.T) {
	h := newHarness(t)
	subscription := h.subscribe(t)
	started := make(chan struct{})
	h.actions.on(func(ctx context.Context, _ subscriptionstore.Claim, _ subscriptionstore.DueSubscription) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := h.worker.ProcessOne(ctx)
		done <- err
	}()
	<-started
	cancel()

	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("step = %v, want context.Canceled", err)
	}
	// The interrupted claim is released promptly instead of waiting for its lease to expire.
	next, err := h.store.NextSourceWorkAt(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	requireWithin(t, "next work", next, time.Time{}, time.Now().Add(5*time.Second))
	requireEqual(t, h.subscription(t, subscription.ID).Failure, (*model.SourceFailure)(nil))
}

func TestExpiryDuringProviderReadDoesNotAnnounceARetry(t *testing.T) {
	h := newHarness(t)
	sub := h.subscribe(t)
	h.actions.on(func(ctx context.Context, _ subscriptionstore.Claim, _ subscriptionstore.DueSubscription) error {
		if _, err := h.db.ExecContext(ctx, "UPDATE subscription SET expires_at = now() - interval '1 second' WHERE id = $1", sub.ID); err != nil {
			t.Fatal(err)
		}
		return &sources.ProviderError{Kind: model.FailureUnavailable, Message: "source unavailable"}
	})
	logs := testlog.Capture(t)
	if worked, err := h.worker.ProcessOne(t.Context()); err != nil || !worked {
		t.Fatalf("source step = %v, %v", worked, err)
	}
	h.requireNoSourceDue(t)
	if retries := logs.Records(t, "msg", "notification source retry"); len(retries) != 0 {
		t.Fatalf("expired subscription announced a retry: %v", retries)
	}
}
