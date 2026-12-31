package fanout

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/storagecodec"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/facts"
	githubstate "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state/statetest"
	githubfixture "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/testing" // Golden vector loader shared with webhook tests.
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/wakeup"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model" // Distinguishes GitHub-owned types from common subscription model types.
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/jsonassert"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"

	"github.com/google/uuid"
)

type storedDelivery struct {
	installation int64
	repository   sql.NullInt64
	event        string
	action       sql.NullString
	headSHA      sql.NullString
	digest       string
	payload      []byte
}

func (g githubFixture) storedDelivery(t *testing.T, app int64, deliveryID uuid.UUID) (storedDelivery, int64) {
	t.Helper()
	var stored storedDelivery
	var position int64
	if err := g.db.QueryRowContext(t.Context(), `
		SELECT position, installation_id, repository_id, event, action, head_sha, encode(digest, 'hex'), raw_body
		FROM github_delivery WHERE app_id = $1 AND delivery_id = $2`, app, deliveryID).
		Scan(&position, &stored.installation, &stored.repository, &stored.event, &stored.action, &stored.headSHA, &stored.digest, &stored.payload); err != nil {
		t.Fatal(err)
	}
	return stored, position
}

// links are the subjects a delivery is stored against, as "repository/kind/key".
func (g githubFixture) links(t *testing.T, position int64) []string {
	t.Helper()
	rows, err := g.db.QueryContext(t.Context(),
		`SELECT repository_id, kind, subject_key FROM github_delivery_subject WHERE delivery_position = $1`, position)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var links []string
	for rows.Next() {
		var repository int64
		var kind, key string
		if err := rows.Scan(&repository, &kind, &key); err != nil {
			t.Fatal(err)
		}
		links = append(links, fmt.Sprintf("%d/%s/%s", repository, kind, key))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(links)
	return links
}

func (g githubFixture) deliveries(t *testing.T) int {
	t.Helper()
	return postgres.Count(t, g.db, `SELECT count(*) FROM github_delivery WHERE app_id = $1`, g.app)
}

func TestSignedBodyRetainsOpaqueBytesUntilExpiry(t *testing.T) {
	g := newGitHubFixture(t)
	d := g.delivery("issue_comment", onPullRequest(7))
	d.Payload = []byte(`{ "unused": "a\u0000b\ud800" }`)
	d.Fact = []byte("{}")
	if !g.ingest(t, d) || g.ingest(t, d) {
		t.Fatal("expected one receipt across redelivery")
	}
	var got []byte
	if err := g.db.QueryRowContext(t.Context(), "SELECT raw_body FROM github_delivery WHERE delivery_id=$1", d.DeliveryID).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, d.Payload) {
		t.Fatalf("retained body = %q, want %q", got, d.Payload)
	}
	if err := g.coordinator.CleanupPayloads(t.Context(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, g.db, "SELECT count(*) FROM github_delivery WHERE delivery_id=$1 AND raw_body IS NULL AND fact_proto IS NOT NULL", d.DeliveryID) != 1 || g.ingest(t, d) {
		t.Fatal("expiry must remove the body while preserving the receipt and fact")
	}
}

func TestUnmodelledFactSurvivesIngestAndRedelivery(t *testing.T) {
	g := newGitHubFixture(t)
	d := g.delivery("pull_request", withAction("opened"), onPullRequest(7))
	d.Fact = []byte(`{"ref":"test","after":"test","pull_request":{"updated_at":"2026-01-01T00:00:00Z","number":1.5}}`)
	if !g.ingest(t, d) || g.ingest(t, d) {
		t.Fatal("expected one receipt across redelivery")
	}
	if postgres.Count(t, g.db, `SELECT count(*) FROM github_delivery WHERE delivery_id=$1 AND fact_proto IS NOT NULL
 AND push_ref IS NULL AND push_after IS NULL AND provider_updated_at IS NULL`, d.DeliveryID) != 1 {
		t.Fatal("partial fact published derived columns")
	}
}

func TestRedeliveryStoresNothingAndReusedIDIsRefused(t *testing.T) {
	g := newGitHubFixture(t)
	first := g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7))

	if g.ingest(t, first) {
		t.Error("a redelivery was stored again")
	}
	if got := g.deliveries(t); got != 1 {
		t.Errorf("%d deliveries, want 1", got)
	}
	changed := first
	digest := sha256.Sum256([]byte("other content"))
	changed.Digest = digest[:]
	if _, err := g.coordinator.Receive(t.Context(), changed); !errors.Is(err, githubstate.ErrDeliveryReused) {
		t.Errorf("error = %v, want githubstate.ErrDeliveryReused", err)
	}
	if got := g.deliveries(t); got != 1 {
		t.Errorf("%d deliveries after a refused one, want 1", got)
	}
	// The same ID is another delivery under another App.
	other := first
	other.AppID++
	if !g.ingest(t, other) {
		t.Error("a delivery of another App was taken for a redelivery")
	}
}

func TestConcurrentRetriesQueueOneReceipt(t *testing.T) {
	g := newGitHubFixture(t)
	d := g.delivery("issue_comment", onPullRequest(7))
	type result struct {
		created bool
		err     error
	}
	start := make(chan struct{})
	results := make(chan result, 8)
	for range cap(results) {
		go func() {
			<-start
			created, err := g.coordinator.Receive(t.Context(), d)
			results <- result{created, err}
		}()
	}
	close(start)
	var created int
	for range cap(results) {
		r := <-results
		if r.err != nil {
			t.Error(r.err)
		}
		if r.created {
			created++
		}
	}
	if created != 1 || g.deliveries(t) != 1 {
		t.Fatalf("%d requests reported a new receipt, %d stored", created, g.deliveries(t))
	}
	for _, want := range []bool{true, false} {
		if applied, err := g.coordinator.ApplyNextReceipt(t.Context()); err != nil || applied != want {
			t.Fatalf("apply = %t, %v, want %t", applied, err, want)
		}
	}
}

func TestUnstorableWorkDoesNotReserveDeliveryID(t *testing.T) {
	g := newGitHubFixture(t)
	d := g.delivery("issue_comment", onPullRequest(7))
	d.Payload = nil
	d.Fact = []byte("{}")
	d.HeadSHA = new("bad\x00value")
	if created, err := g.coordinator.Receive(t.Context(), d); err == nil || created {
		t.Fatalf("unpublishable work accepted = %t, %v", created, err)
	}
	if got := g.deliveries(t); got != 0 {
		t.Fatalf("%d receipts left after queue failure", got)
	}
	d.HeadSHA = nil
	if created, err := g.coordinator.Receive(t.Context(), d); err != nil || !created {
		t.Fatalf("retry = %t, %v", created, err)
	}
}

func TestBodyExpirySkipsLockedReceiptWhileIngressHoldsGitHubLock(t *testing.T) {
	g := newGitHubFixture(t)
	first := g.deliver(t, "issue_comment", onPullRequest(7), labelled("first"))
	second := g.deliver(t, "issue_comment", onPullRequest(7), labelled("second"))
	cutoff := time.Now().Add(-time.Hour)
	postgres.Exec(t, g.db, `UPDATE github_delivery SET received_at = now() - interval '2 hours'`)
	// Simulate fact cleanup holding the GitHub lock and deleting one of the two receipts.
	err := g.runner.Run(t.Context(), func(tx transaction.Tx) error {
		if err := githubstate.Lock(t.Context(), tx); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `DELETE FROM github_delivery WHERE delivery_id = $1`, first.DeliveryID); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		return g.coordinator.CleanupPayloads(ctx, cutoff)
	})
	if err != nil {
		t.Fatal(err)
	}
	stored, _ := g.storedDelivery(t, g.app, second.DeliveryID)
	if stored.payload != nil || g.deliveries(t) != 1 || g.ingest(t, second) {
		t.Fatal("expiry must clear only the surviving body and preserve duplicate detection")
	}
}

func TestLegacyReceiptIsSkippedButRetainedThroughBodyExpiry(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	ingest := g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7), labelled("temporary"))
	raw := []byte(fmt.Sprintf(
		`{"action":"created","repository":{"id":%d,"full_name":%q,"private":true},"issue":{"number":7,"title":"Question","pull_request":{"url":"https://github.test/pr/7"}},"comment":{"id":99,"body":"original comment text","html_url":"https://github.test/comment/99","user":{"id":3,"login":"alice","email":"omit"}},"private_data":"omit"}`,
		g.repository, testRepositoryName,
	))
	postgres.Exec(t, g.db, `UPDATE github_delivery SET raw_body = convert_to($2::text, 'UTF8'), fact_proto = NULL WHERE app_id = $1 AND delivery_id = $3`,
		g.app, string(raw), ingest.DeliveryID)
	var originalPosition int64
	var originalDigest []byte
	if err := g.db.QueryRowContext(t.Context(), `SELECT position, digest FROM github_delivery WHERE app_id = $1 AND delivery_id = $2`,
		g.app, ingest.DeliveryID).Scan(&originalPosition, &originalDigest); err != nil {
		t.Fatal(err)
	}
	originalSubjects := postgres.Count(t, g.db, `SELECT count(*) FROM github_delivery_subject WHERE delivery_position = $1`, originalPosition)

	if err := g.reconcile(t, g.claimSubscription(t, sub.ID), sub); err != nil {
		t.Fatal("reconcile legacy receipt:", err)
	}
	if got := len(g.entries(t, sub.SessionID)); got != 0 {
		t.Fatalf("legacy receipt produced %d mailbox entries, want none", got)
	}

	var fact, retainedBody, digest []byte
	var position int64
	if err := g.db.QueryRowContext(t.Context(), `
		SELECT position, fact_proto, raw_body, digest FROM github_delivery WHERE app_id = $1 AND delivery_id = $2`,
		g.app, ingest.DeliveryID).Scan(&position, &fact, &retainedBody, &digest); err != nil {
		t.Fatal(err)
	}
	if position != originalPosition || !bytes.Equal(digest, originalDigest) || len(digest) == 0 {
		t.Fatalf("matching changed receipt identity: position=%d (before %d), digest=%x (before %x)",
			position, originalPosition, digest, originalDigest)
	}
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_delivery_subject WHERE delivery_position = $1`, position); got != originalSubjects {
		t.Fatalf("matching changed subject links: got %d, want %d", got, originalSubjects)
	}
	jsonassert.RequireEqual(t, retainedBody, raw)
	if fact != nil {
		t.Fatalf("legacy fact marker = %s, want SQL NULL", fact)
	}
	if _, err := g.db.ExecContext(t.Context(), `UPDATE github_delivery SET received_at = now() - interval '4 days' WHERE position = $1`, position); err != nil {
		t.Fatal(err)
	}
	if err := g.coordinator.CleanupPayloads(t.Context(), time.Now().Add(-3*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var bodyExpired bool
	var cleanupPosition int64
	var cleanupDigest []byte
	var retainedFact []byte
	if err := g.db.QueryRowContext(t.Context(), `SELECT position, digest, raw_body IS NULL, fact_proto FROM github_delivery WHERE position = $1`, position).
		Scan(&cleanupPosition, &cleanupDigest, &bodyExpired, &retainedFact); err != nil {
		t.Fatal(err)
	}
	if !bodyExpired {
		t.Fatal("expired raw body was retained")
	}
	if cleanupPosition != originalPosition || !bytes.Equal(cleanupDigest, originalDigest) {
		t.Fatalf("body cleanup changed receipt identity: position=%d (before %d), digest=%x (before %x)",
			cleanupPosition, originalPosition, cleanupDigest, originalDigest)
	}
	if retainedFact != nil {
		t.Fatal("body cleanup created a fact")
	}
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_delivery_subject WHERE delivery_position = $1`, position); got != originalSubjects {
		t.Fatalf("body cleanup changed subject links: got %d, want %d", got, originalSubjects)
	}
}

func TestDeliveryIsStoredAgainstTheSubjectsOfItsRepositoryAndNothingElse(t *testing.T) {
	g := newGitHubFixture(t)
	shaless := g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7))
	elsewhere := g.repository + 1
	other := g.deliver(t, "issue_comment", withAction("created"), inRepository(elsewhere, "test-fork-owner/test-repo"), onPullRequest(7))

	stored, position := g.storedDelivery(t, g.app, shaless.DeliveryID)
	if stored.headSHA.Valid {
		t.Errorf("head_sha = %q, want none for an event about no commit", stored.headSHA.String)
	}
	if got, want := g.links(t, position), []string{fmt.Sprintf("%d/pull_request/7", g.repository)}; !slices.Equal(got, want) {
		t.Errorf("links = %v, want %v", got, want)
	}
	_, otherPosition := g.storedDelivery(t, g.app, other.DeliveryID)
	if got, want := g.links(t, otherPosition), []string{fmt.Sprintf("%d/pull_request/7", elsewhere)}; !slices.Equal(got, want) {
		t.Errorf("links = %v, want %v", got, want)
	}

	// A delivery cannot be linked to a subject of a repository it is not in.
	postgres.RejectWrite(t, g.db, `
		INSERT INTO github_delivery_subject (delivery_position, repository_id, kind, subject_key) VALUES ($1, $2, 'pull_request', '7')`,
		position, elsewhere)
}

func TestSubjectKeepsEveryCommitItHasBeenSeenAt(t *testing.T) {
	g := newGitHubFixture(t)
	g.deliver(t, "pull_request", withAction("synchronize"), onPullRequest(7), atCommit(commitB))
	// A delayed, older observation does not replace the newer one.
	g.deliver(t, "pull_request", withAction("synchronize"), onPullRequest(7), atCommit(commitA))
	g.deliver(t, "check_run", withAction("completed"), onPullRequest(7), atCommit(commitB))

	rows, err := g.db.QueryContext(t.Context(), `
		SELECT sha FROM github_subject_revision WHERE repository_id = $1 AND kind = 'pull_request' AND subject_key = '7'`,
		g.repository)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var sha string
		if err := rows.Scan(&sha); err != nil {
			t.Fatal(err)
		}
		got = append(got, sha)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	want := []string{commitA, commitB}
	if !slices.Equal(got, want) {
		t.Errorf("revisions = %v, want %v", got, want)
	}
}

func (g githubFixture) repositoryName(t *testing.T, id int64) string {
	t.Helper()
	var name string
	if err := g.db.QueryRowContext(t.Context(), `SELECT full_name FROM github_repository WHERE repository_id = $1`, id).Scan(&name); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestRepositoryKeepsTheNameItWasFirstSeenUnder(t *testing.T) {
	g := newGitHubFixture(t)
	g.deliver(t, "issues", onIssue(7))
	g.deliver(t, "issues", onIssue(7), inRepository(g.repository, "test-owner/renamed"))
	if name := g.repositoryName(t, g.repository); name != testRepositoryName {
		t.Errorf("repository named %q, want the first, %q: only a refresh of its access renames it", name, testRepositoryName)
	}
}

func TestInstallationEventNamingNoRepositoryIsStoredWithoutOne(t *testing.T) {
	g := newGitHubFixture(t)
	event := g.delivery("installation", withAction("suspend"))
	event.Repository = nil
	if !g.ingest(t, event) {
		t.Fatal("not stored")
	}
	stored, _ := g.storedDelivery(t, g.app, event.DeliveryID)
	if stored.repository.Valid {
		t.Errorf("repository_id = %d, want none", stored.repository.Int64)
	}
	if got := postgres.Count(t, g.db, `SELECT generation FROM github_installation WHERE app_id = $1 AND installation_id = $2`, g.app, g.installation); got != 1 {
		t.Errorf("first installation generation = %d, want 1", got)
	}
}

// invalidationState is what an installation event moves on or drops.
type invalidationState struct {
	installation, access, subject int64
	accessValidUntil              *time.Time
	subjectLastSuccess            *time.Time
	claims                        int
}

func (g githubFixture) invalidationState(t *testing.T, subject githubstate.SubjectKey) invalidationState {
	t.Helper()
	var state invalidationState
	var validUntil, lastSuccess sql.NullTime
	if err := g.db.QueryRowContext(t.Context(), `
		SELECT (SELECT generation FROM github_installation WHERE app_id = $1 AND installation_id = $2),
			(SELECT generation FROM github_repository_access WHERE app_id = $1 AND installation_id = $2 AND repository_id = $3),
			(SELECT valid_until FROM github_repository_access WHERE app_id = $1 AND installation_id = $2 AND repository_id = $3),
			(SELECT generation FROM github_subject WHERE repository_id = $3 AND kind = $4 AND subject_key = $5),
			(SELECT last_success_at FROM github_subject WHERE repository_id = $3 AND kind = $4 AND subject_key = $5),
			(SELECT count(*) FROM github_repository_access WHERE app_id = $1 AND claim IS NOT NULL) +
			(SELECT count(*) FROM github_subject WHERE repository_id = $3 AND claim IS NOT NULL)`,
		g.app, g.installation, g.repository, subject.Kind, subject.Key).
		Scan(&state.installation, &state.access, &validUntil, &state.subject, &lastSuccess, &state.claims); err != nil {
		t.Fatal(err)
	}
	if validUntil.Valid {
		state.accessValidUntil = utc(validUntil.Time)
	}
	if lastSuccess.Valid {
		state.subjectLastSuccess = utc(lastSuccess.Time)
	}
	return state
}

func TestInstallationEventsInvalidateWhatWasLearnedUnderTheInstallation(t *testing.T) {
	for _, event := range []string{"installation", "installation_repositories"} {
		t.Run(event, func(t *testing.T) {
			g := newGitHubFixture(t)
			sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
			statetest.RefreshSubject(t, g.state, sub.Subject, statetest.Validate(t, g.state, g.access()))
			// A refresh in flight holds a lease on each.
			postgres.Exec(t, g.db, `UPDATE github_repository_access SET claim = gen_random_uuid(), claim_until = now() + interval '30 seconds' WHERE app_id = $1`, g.app)
			postgres.Exec(t, g.db, `UPDATE github_subject SET claim = gen_random_uuid(), claim_until = now() + interval '30 seconds' WHERE repository_id = $1`, g.repository)
			before := g.invalidationState(t, sub.Subject)
			if before.accessValidUntil == nil || before.subjectLastSuccess == nil || before.claims != 2 {
				t.Fatalf("state before = %+v, want a validated grant and a refreshed subject, both leased", before)
			}

			// An event that is not about the installation changes nothing it holds.
			g.deliver(t, "check_run", withAction("completed"), atCommit(commitA))
			requireEqual(t, g.invalidationState(t, sub.Subject), before)

			d := g.delivery(event, withAction("removed"))
			if created, err := g.coordinator.Receive(t.Context(), d); err != nil || !created {
				t.Fatalf("receive installation = %v, %v", created, err)
			}
			after := g.invalidationState(t, sub.Subject)
			if after.installation != before.installation+1 || after.access != before.access+1 || after.subject != before.subject+1 {
				t.Errorf("generations after = %+v, want each moved on from %+v", after, before)
			}
			if after.accessValidUntil != nil || after.subjectLastSuccess != nil || after.claims != 0 {
				t.Errorf("state after = %+v, want nothing valid, refreshed or leased", after)
			}
			if _, err := g.state.Fence(t.Context(), g.access()); err == nil {
				t.Error("a fence was taken on an invalidated grant")
			}
			// A worker can revalidate access after acknowledgement but before publication.
			// Retrying or publishing the receipt must preserve the renewed access.
			statetest.Validate(t, g.state, g.access())
			renewed := g.invalidationState(t, sub.Subject)
			if renewed.accessValidUntil == nil {
				t.Fatal("expected a revalidated grant")
			}
			conflict := d
			digest := sha256.Sum256([]byte("different installation change"))
			conflict.Digest = digest[:]
			if created, err := g.coordinator.Receive(t.Context(), d); err != nil || created {
				t.Fatalf("installation retry = %t, %v", created, err)
			}
			if _, err := g.coordinator.Receive(t.Context(), conflict); !errors.Is(err, githubstate.ErrDeliveryReused) {
				t.Fatalf("installation ID reuse = %v, want conflict", err)
			}
			requireEqual(t, g.invalidationState(t, sub.Subject), renewed)
			if applied, err := g.coordinator.ApplyNextReceipt(t.Context()); err != nil || !applied {
				t.Fatalf("apply installation = %v, %v", applied, err)
			}
			requireEqual(t, g.invalidationState(t, sub.Subject), renewed)
			if applied, err := g.coordinator.ApplyNextReceipt(t.Context()); err != nil || applied {
				t.Fatalf("queue after installation retries = %t, %v, want empty", applied, err)
			}
		})
	}
}

func TestInstallationEventStopsALeaseInFlightFromRecording(t *testing.T) {
	for _, event := range []string{"installation", "installation_repositories"} {
		t.Run(event, func(t *testing.T) {
			g := newGitHubFixture(t)
			sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
			access := statetest.Acquire(t, g.state, g.access())
			subject := statetest.Acquire(t, g.state, sub.Subject)

			g.deliver(t, event, withAction("removed"))

			statetest.RequireDeferred(t, g.state.CompleteAccess(t.Context(), *access, nil))
			statetest.RequireDeferred(t, g.state.CompleteSubject(t.Context(), *subject, githubstate.AccessFence{Key: g.access()}, githubstate.SubjectObservation{}))
			if _, err := g.state.Fence(t.Context(), g.access()); err == nil {
				t.Error("the grant is valid though its refresh was refused")
			}
			replacement := statetest.Acquire(t, g.state, g.access())
			if err := g.state.CompleteAccess(t.Context(), *replacement, nil); err != nil {
				t.Fatal(err)
			}
			if again, err := g.state.Acquire(t.Context(), g.access()); err != nil || again != nil {
				t.Errorf("a fresh grant was leased again: %v, %v", again, err)
			}
		})
	}
}

// wakeState is when a subscription is next due.
type wakeState struct {
	generation  int64
	nextAttempt time.Time
}

func (g githubFixture) wakeState(t *testing.T, sub githubSubscription) wakeState {
	t.Helper()
	var state wakeState
	if err := g.db.QueryRowContext(t.Context(), `
		SELECT generation, next_attempt FROM subscription WHERE id = $1`, sub.ID).
		Scan(&state.generation, &state.nextAttempt); err != nil {
		t.Fatal(err)
	}
	state.nextAttempt = state.nextAttempt.UTC()
	return state
}

func TestIngestMakesTheAppsActiveSourcesDueAndLeavesOthersAlone(t *testing.T) {
	g := newGitHubFixture(t)
	source := g.source(githubmodel.IssueSubject{Number: 7})
	idle := g.follow(t, source)
	backedOff := g.followIn(t, "backed-off", source)
	expired := g.followIn(t, "expired", source)
	otherApp := newGitHubFixtureAt(t, g.databaseURL)
	foreign := otherApp.follow(t, source)

	postgres.Exec(t, g.db, `UPDATE subscription SET expires_at = now() - interval '1 minute' WHERE id = $1`, expired.ID)
	postgres.Exec(t, g.db, `
		UPDATE subscription SET error = 'rate limited', error_kind = 'rate_limited', error_since = now(), error_observed_at = now(),
			next_attempt = now() + interval '1 hour' WHERE id = $1`, backedOff.ID)
	later := time.Now().Add(24 * time.Hour)
	for _, sub := range []githubSubscription{idle, expired} {
		postgres.Exec(t, g.db, `UPDATE subscription SET next_attempt = $2 WHERE id = $1`, sub.ID, later)
	}
	postgres.Exec(t, g.db, `UPDATE subscription SET next_attempt = $2 WHERE id = $1`, foreign.ID, later)
	unaffected := map[string]githubSubscription{"backing off": backedOff, "expired": expired, "another App's": foreign}
	was := map[string]wakeState{}
	for name, sub := range unaffected {
		was[name] = g.wakeState(t, sub)
	}

	before := now()
	g.deliver(t, "issues", onIssue(7))

	woken := g.wakeState(t, idle)
	if woken.generation != 1 {
		t.Errorf("idle source generation = %d, want 1", woken.generation)
	}
	if woken.nextAttempt.Before(before) || woken.nextAttempt.After(time.Now()) {
		t.Errorf("idle source next attempt = %v, want the moment of the delivery", woken.nextAttempt)
	}
	for name, sub := range unaffected {
		if current := g.wakeState(t, sub); current != was[name] {
			t.Errorf("%s source changed from %+v to %+v", name, was[name], current)
		}
	}
}

func TestIngestKeepsAnAlreadyDueSourceDeadline(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.IssueSubject{Number: 7}))
	due := now().Add(-5 * time.Minute)
	postgres.Exec(t, g.db, `UPDATE subscription SET next_attempt = $2 WHERE id = $1`, sub.ID, due)

	g.deliver(t, "issues", onIssue(7))

	if got := g.wakeState(t, sub).nextAttempt; !got.Equal(due) {
		t.Errorf("already-due source moved from %v to %v after a wake", due, got)
	}
}

func TestIngestWakesWorkersOnlyForADeliveryItStores(t *testing.T) {
	g := newGitHubFixture(t)
	g.follow(t, g.source(githubmodel.IssueSubject{Number: 7}))
	g.parkFollowers(t)
	check := observeFanoutWakeups(t, g)
	delivery := g.delivery("issues", onIssue(7))
	check("a new delivery", true, func() { g.ingest(t, delivery) })
	check("a redelivery", false, func() { g.ingest(t, delivery) })
	check("a refused delivery", false, func() {
		changed := delivery
		changed.Digest = []byte("other")
		if _, err := g.coordinator.Receive(t.Context(), changed); !errors.Is(err, githubstate.ErrDeliveryReused) {
			t.Error(err)
		}
	})
}

func TestPublicationFailurePreservesQueuedReceiptAndRollsBackWake(t *testing.T) {
	g := newGitHubFixture(t)
	collect := observeReceiptQueue(t, g.coordinator)
	sub := g.follow(t, g.source(githubmodel.IssueSubject{Number: 7}))
	g.parkFollowers(t)
	before := g.wakeState(t, sub)
	postgres.Exec(t, g.db, `
		CREATE FUNCTION reject_mailbox_publication() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'simulated source wake publication failure';
		END $$`)
	postgres.Exec(t, g.db, fmt.Sprintf(`CREATE TRIGGER reject_mailbox_publication BEFORE UPDATE ON subscription
		FOR EACH ROW WHEN (OLD.id = '%s') EXECUTE FUNCTION reject_mailbox_publication()`, sub.ID))
	t.Cleanup(func() {
		for _, statement := range []string{"DROP TRIGGER reject_mailbox_publication ON subscription", "DROP FUNCTION reject_mailbox_publication()"} {
			if _, err := g.db.ExecContext(context.Background(), statement); err != nil {
				t.Error(err)
			}
		}
	})

	d := g.delivery("issues", onIssue(7))
	if created, err := g.coordinator.Receive(t.Context(), d); err != nil || !created {
		t.Fatalf("receive = %v, %v", created, err)
	}
	postgres.Exec(t, g.db, "UPDATE github_delivery SET received_at = now() - interval '15 seconds' WHERE delivery_id = $1", d.DeliveryID)
	if applied, err := g.coordinator.ApplyNextReceipt(t.Context()); err == nil || applied {
		t.Fatalf("apply with a failing publication = %v, %v", applied, err)
	}
	failed := collect()
	if _, observed := failed[queuePrefix+"publication_seconds_count"]; observed {
		t.Fatal("rolled-back publication contributed a latency sample")
	}
	requireEqual(t, failed[queuePrefix+"failures_total"], float64(1))
	requireEqual(t, failed[queuePrefix+"applied_total"], float64(0))
	requireEqual(t, failed[queuePrefix+"depth"], float64(1))
	_, position := g.storedDelivery(t, g.app, d.DeliveryID)
	if len(g.links(t, position)) != 0 {
		t.Fatal("failed publication left matchable links")
	}
	after := g.wakeState(t, sub)
	if after.generation != before.generation || !after.nextAttempt.Equal(before.nextAttempt) {
		t.Errorf("wake state after publication failure = %+v, want original %+v", after, before)
	}
	postgres.Exec(t, g.db, "ALTER TABLE subscription DISABLE TRIGGER reject_mailbox_publication")
	restarted := New(g.db, g.runner, g.Store, g.mailbox, testRedeliveryWindow)
	retryMetrics := observeReceiptQueue(t, restarted)
	// A new worker must discover the rollback even though it missed the notification.
	signals := testwakeups.ListenWakeups(t, g.databaseURL, wakeup.WorkChannel)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	done := make(chan error, 1)
	go func() { done <- restarted.RunReceipts(ctx, nil) }()
	channeltest.ReceiveWithin(t, awaitBound, signals[wakeup.WorkChannel], "pending receipt publication after worker restart")
	stop()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(g.links(t, position)) != 1 || g.wakeState(t, sub).generation != before.generation+1 {
		t.Fatal("retry did not publish the receipt once")
	}
	if created, err := restarted.Receive(t.Context(), d); err != nil || created {
		t.Fatalf("redelivery after retry = %v, %v", created, err)
	}
	retried := retryMetrics()
	requireEqual(t, retried[queuePrefix+"publication_seconds_count"], float64(1))
	if elapsed := retried[queuePrefix+"publication_seconds_sum"]; elapsed < 15 {
		t.Fatalf("retry lost the original receipt timestamp: latency = %v seconds", elapsed)
	}
}

func TestStoredDeliveryProjectionsMatchGolden(t *testing.T) {
	for _, vector := range githubfixture.LoadGolden(t, goldenRlocation).Deliveries {
		t.Run(vector.Name, func(t *testing.T) {
			g := newGitHubFixture(t)
			ingest := goldenIngest(t, vector)
			ingest.AppID = g.app
			if !g.ingest(t, ingest) {
				t.Fatal("not stored")
			}

			stored, position := g.storedDelivery(t, g.app, ingest.DeliveryID)
			if stored.installation != ingest.InstallationID || stored.event != ingest.Event || stored.digest != vector.Ingest.Digest {
				t.Errorf("stored %+v, want installation %d, event %q, digest %s", stored, ingest.InstallationID, ingest.Event, vector.Ingest.Digest)
			}
			if !sameText(stored.action, ingest.Action) || !sameText(stored.headSHA, ingest.HeadSHA) {
				t.Errorf("action %+v and head_sha %+v, want %v and %v", stored.action, stored.headSHA, ingest.Action, ingest.HeadSHA)
			}
			if stored.repository.Valid != (ingest.Repository != nil) || (ingest.Repository != nil && stored.repository.Int64 != ingest.Repository.ID) {
				t.Errorf("repository_id = %+v, want %v", stored.repository, ingest.Repository)
			}
			// The body is kept as JSON, whatever the formatting it arrived in.
			jsonassert.RequireEqual(t, stored.payload, []byte(vector.Raw))
			jsonassert.RequireEqual(t, stored.payload, vector.Ingest.Payload)

			var wantLinks []string
			for _, subject := range ingest.Subjects {
				wantLinks = append(wantLinks, fmt.Sprintf("%d/%s/%s", subject.RepositoryID, subject.Kind, subject.Key))
			}
			slices.Sort(wantLinks)
			if got := g.links(t, position); !slices.Equal(got, slices.Compact(wantLinks)) {
				t.Errorf("links = %v, want %v", got, slices.Compact(wantLinks))
			}
			for _, subject := range ingest.Subjects {
				if ingest.HeadSHA != nil {
					if got := postgres.Count(t, g.db, `
						SELECT count(*) FROM github_subject_revision
						WHERE repository_id = $1 AND kind = $2 AND subject_key = $3 AND sha = $4`,
						subject.RepositoryID, subject.Kind, subject.Key, *ingest.HeadSHA); got != 1 {
						t.Errorf("%d rows for revision %s of %+v, want 1", got, *ingest.HeadSHA, subject)
					}
				}
			}
		})
	}
}

func sameText(got sql.NullString, want *string) bool {
	return got.Valid == (want != nil) && (want == nil || got.String == *want)
}

// pythonStored writes a delivery through a peer implementation that supplies the required compact fact.
func (g githubFixture) pythonStored(t *testing.T, ingest githubstate.Ingest) {
	t.Helper()
	fact, err := facts.Project(ingest.Event, ingest.Payload)
	if err != nil {
		t.Fatal("project compact fact:", err)
	}
	postgres.Exec(t, g.db, `INSERT INTO github_installation (app_id, installation_id, generation) VALUES ($1, $2, 0) ON CONFLICT DO NOTHING`, ingest.AppID, ingest.InstallationID)
	_, wire, err := storagecodec.EncodeFact(fact)
	if err != nil {
		t.Fatal(err)
	}
	var repository sql.NullInt64
	if ingest.Repository != nil {
		repository = sql.NullInt64{Int64: ingest.Repository.ID, Valid: true}
		postgres.Exec(t, g.db, `INSERT INTO github_repository (repository_id, full_name) VALUES ($1, $2) ON CONFLICT DO NOTHING`, ingest.Repository.ID, ingest.Repository.Name)
	}
	postgres.Exec(t, g.db, `
		INSERT INTO github_delivery (app_id, delivery_id, installation_id, repository_id, event, action, head_sha, digest, raw_body, fact_proto)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, convert_to($9::text, 'UTF8'), $10::bytea)`,
		ingest.AppID, ingest.DeliveryID, ingest.InstallationID, repository, ingest.Event, ingest.Action, ingest.HeadSHA, ingest.Digest,
		string(ingest.Payload), wire)
}

func TestDeliveriesPythonStoredAreRecognisedAsRedeliveries(t *testing.T) {
	for _, vector := range githubfixture.LoadGolden(t, goldenRlocation).Deliveries {
		t.Run(vector.Name, func(t *testing.T) {
			g := newGitHubFixture(t)
			ingest := goldenIngest(t, vector)
			ingest.AppID = g.app
			g.pythonStored(t, ingest)

			if g.ingest(t, ingest) {
				t.Error("a delivery Python stored was stored again")
			}
			if got := g.deliveries(t); got != 1 {
				t.Errorf("%d deliveries, want the 1 Python stored", got)
			}
			digest, err := hex.DecodeString(vector.Ingest.Digest)
			if err != nil {
				t.Fatal(err)
			}
			digest[0] ^= 1
			changed := ingest
			changed.Digest = digest
			if _, err := g.coordinator.Receive(t.Context(), changed); !errors.Is(err, githubstate.ErrDeliveryReused) {
				t.Errorf("error = %v, want githubstate.ErrDeliveryReused", err)
			}
		})
	}
}

func TestGitHubRetentionDeletesReceiptsAndLinksButPreservesMailboxCopies(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	delivered := g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7), labelled("copied"))
	claim := g.claimSubscription(t, sub.ID)
	if err := g.record(t, claim, g.prepare(t, sub)); err != nil {
		t.Fatal(err)
	}
	_, position := g.storedDelivery(t, g.app, delivered.DeliveryID)
	cutoff := time.Now().UTC().Add(-7 * 24 * time.Hour).Truncate(time.Microsecond)
	postgres.Exec(t, g.db, `UPDATE github_delivery SET received_at = $2 WHERE position = $1`, position, cutoff.Add(-time.Second))
	missed := g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7), labelled("expired before matching"))
	postgres.Exec(t, g.db, `UPDATE github_delivery SET received_at = $2 WHERE delivery_id = $1`, missed.DeliveryID, cutoff.Add(-time.Second))
	boundary := g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7), labelled("boundary"))
	postgres.Exec(t, g.db, `UPDATE github_delivery SET received_at = $2 WHERE delivery_id = $1`, boundary.DeliveryID, cutoff)
	g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7), labelled("recent"))
	if err := g.coordinator.Cleanup(t.Context(), cutoff); err != nil {
		t.Fatal(err)
	}
	if got := g.deliveries(t); got != 2 {
		t.Fatalf("retained %d receipts, want 2", got)
	}
	if got := g.links(t, position); len(got) != 0 {
		t.Fatalf("expired links remain: %v", got)
	}
	g.requireDelivered(t, "copied")
	step := g.prepare(t, sub)
	if len(step.Matched) != 2 {
		t.Fatalf("matched %d receipts, want boundary and recent", len(step.Matched))
	}
	if err := g.record(t, claim, step); err != nil {
		t.Fatal(err)
	}
	g.requireDelivered(t, "copied", "boundary", "recent")
	// Ingress must recognize even a receipt that never reached a mailbox.
	if g.ingest(t, missed) || g.ingest(t, delivered) {
		t.Fatal("redelivery recreated an expired receipt")
	}
	changed := missed
	digest := sha256.Sum256([]byte("other content"))
	changed.Digest = digest[:]
	if _, err := g.coordinator.Receive(t.Context(), changed); !errors.Is(err, githubstate.ErrDeliveryReused) {
		t.Fatalf("reusing an expired delivery ID: %v, want ErrDeliveryReused", err)
	}
	other := missed
	other.AppID++
	if !g.ingest(t, other) {
		t.Fatal("expired ID prevented a delivery for another App")
	}
	if err := g.record(t, claim, g.prepare(t, sub)); err != nil {
		t.Fatal(err)
	}
	g.requireDelivered(t, "copied", "boundary", "recent")
}

func TestRedeliveryWindowSlidesAcrossFactCleanup(t *testing.T) {
	g := newGitHubFixture(t)
	d := g.deliver(t, "issue_comment", onPullRequest(7))
	postgres.Exec(t, g.db, `UPDATE github_delivery SET received_at = now() - interval '8 days',
		last_arrival_at = now() - interval '2 hours' WHERE delivery_id = $1`, d.DeliveryID)
	if g.ingest(t, d) {
		t.Fatal("live retry queued work")
	}
	if err := g.coordinator.Cleanup(t.Context(), time.Now().Add(-7*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if g.deliveries(t) != 0 || g.ingest(t, d) {
		t.Fatal("retry extended fact retention or cleanup lost the retry")
	}
	age := func(hours int) {
		postgres.Exec(t, g.db, `UPDATE github_expired_delivery SET last_arrival_at = now() - make_interval(hours => $1)
			WHERE delivery_id = $2`, hours, d.DeliveryID)
	}
	age(1)
	changed := d
	changed.Digest = []byte("different")
	if _, err := g.coordinator.Receive(t.Context(), changed); !errors.Is(err, githubstate.ErrDeliveryReused) {
		t.Fatalf("conflict: %v", err)
	}
	if postgres.Count(t, g.db, `SELECT count(*) FROM github_expired_delivery
		WHERE delivery_id = $1 AND last_arrival_at < now() - interval '30 minutes'`, d.DeliveryID) != 1 {
		t.Fatal("conflict renewed the identity")
	}
	if g.ingest(t, d) || postgres.Count(t, g.db, `SELECT count(*) FROM github_expired_delivery
		WHERE delivery_id = $1 AND last_arrival_at > now() - interval '1 minute'`, d.DeliveryID) != 1 {
		t.Fatal("retry did not renew the expired receipt's identity")
	}
	age(3)
	if !g.ingest(t, d) || g.ingest(t, d) {
		t.Fatal("retry after the window must start a new receipt exactly once, even before maintenance")
	}
}

func TestGitHubRetentionBoundsEachDeletionBatch(t *testing.T) {
	g := newGitHubFixture(t)
	seed := g.deliver(t, "issue_comment", withAction("created"), onPullRequest(7))
	postgres.Exec(t, g.db, `INSERT INTO github_delivery
		(app_id, delivery_id, installation_id, event, digest, raw_body, fact_proto, received_at)
		SELECT app_id, gen_random_uuid(), installation_id, event, digest, raw_body, fact_proto, now() - interval '8 days'
		FROM github_delivery CROSS JOIN generate_series(1,$2::int) WHERE delivery_id = $1`, seed.DeliveryID, retentionPageSize+1)
	cutoff := time.Now().Add(-7 * 24 * time.Hour)
	if err := g.coordinator.Cleanup(t.Context(), cutoff); err != nil {
		t.Fatal(err)
	}
	if got := g.deliveries(t); got != 2 {
		t.Fatalf("retained %d receipts, want recent seed and one expired receipt", got)
	}
	if err := g.coordinator.Cleanup(t.Context(), cutoff); err != nil {
		t.Fatal(err)
	}
	if got := g.deliveries(t); got != 1 {
		t.Fatalf("retained %d receipts, want recent seed", got)
	}
}

func TestPendingReceiptsKeepCreationBoundaryAndPublishInOrder(t *testing.T) {
	g := newGitHubFixture(t)
	source := g.source(githubmodel.CommitSubject{SHA: commitA})
	first := g.follow(t, source)
	g.addRevision(t, first.Subject, commitA)
	receive := func(label string) {
		t.Helper()
		d := g.delivery("check_run", withAction("completed"), atCommit(commitA), labelled(label))
		if created, err := g.coordinator.Receive(t.Context(), d); err != nil || !created {
			t.Fatalf("receive = %v, %v", created, err)
		}
	}
	receive("early")
	late := g.follow(t, source)
	receive("late")
	cutoff := time.Now().Add(time.Hour)
	if err := g.coordinator.CleanupPayloads(t.Context(), cutoff); err != nil {
		t.Fatal(err)
	}
	if got := postgres.Count(t, g.db, "SELECT count(*) FROM github_delivery WHERE app_id = $1 AND raw_body IS NULL", g.app); got != 2 {
		t.Fatalf("pending receipts with expired bodies = %d, want both", got)
	}
	// Both receipts are past the same cutoff. Each publication releases just
	// its own receipt for cleanup, even while the other is still queued.
	cleanup := func(pending int, delivered ...string) {
		t.Helper()
		if err := g.coordinator.Cleanup(t.Context(), cutoff); err != nil {
			t.Fatal(err)
		}
		if got := g.deliveries(t); got != pending {
			t.Fatalf("receipts after cleanup = %d, want %d pending", got, pending)
		}
		g.reconcileAll(t, first, late)
		g.requireDelivered(t, delivered...)
	}
	publish := func() {
		t.Helper()
		if ok, err := g.coordinator.ApplyNextReceipt(t.Context()); err != nil || !ok {
			t.Fatalf("apply = %v, %v", ok, err)
		}
		g.reconcileAll(t, first, late)
	}
	cleanup(2)
	publish()
	cleanup(1, "early")
	requireEqual(t, g.mailboxEntries(t)[0].SubscriptionIDs, []string{first.ID.String()})
	publish()
	cleanup(0, "early", "late")
	if ok, err := g.coordinator.ApplyNextReceipt(t.Context()); err != nil || ok {
		t.Fatalf("drained = %v, %v", ok, err)
	}
}

func TestQueuedPRCommentMarkersUseCompactFacts(t *testing.T) {
	g := newGitHubFixture(t)
	for _, event := range []string{"issue_comment", "pull_request_review_comment"} {
		delivery := g.delivery(event, withAction("created"), onPullRequest(7))
		delivery.Fact = []byte(`{"comment":{"id":123,"body":"feedback","updated_at":"2026-10-27T01:05:00Z"}}`)
		created, err := g.coordinator.Receive(t.Context(), delivery)
		if err != nil || !created {
			t.Fatalf("receipt: %v, %v", created, err)
		}
		postgres.Exec(t, g.db, `UPDATE github_delivery SET raw_body=NULL`)
		if applied, err := g.coordinator.ApplyNextReceipt(t.Context()); err != nil || !applied {
			t.Fatalf("apply: %v, %v", applied, err)
		}
	}
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_comment_event WHERE payload_proto IS NULL
        AND comment_id=123 AND pull_request_number=7 AND repository_id=$1`, g.repository); got != 2 {
		t.Fatalf("retained %d version markers, want one per category", got)
	}
}
