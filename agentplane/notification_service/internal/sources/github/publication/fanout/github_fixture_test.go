package fanout

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	inboxstore "github.com/agentydragon/ducktape/agentplane/notification_service/internal/inbox"
	mailboxtesting "github.com/agentydragon/ducktape/agentplane/notification_service/internal/mailbox/testing"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/publication"
	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	githubtesting "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/testing"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/google/uuid"
)

// These helpers stand in for the parts of the GitHub source that call GitHub and subscribe: they write the shared
// rows a subscription binds to, and take the steps of a reconcile that touch only the inbox.

const (
	testFreshness      = 10 * time.Minute
	testRepositoryName = "test-owner/test-repo"
)

var (
	commitA = strings.Repeat("a", 40)
	commitB = strings.Repeat("b", 40)
	commitC = strings.Repeat("c", 40)
)

// githubFixture is an App with one installation and one repository that no other test uses, one inbox that its
// subscriptions deliver to, and the shared GitHub state.
type githubFixture struct {
	fixture
	app, installation, repository int64
	inbox                         uuid.UUID
	state                         *githubstate.State
	coordinator                   *Coordinator
	mailbox                       *mailboxtesting.Fake
	claimedBy                     uuid.UUID
}

func newGitHubFixture(t *testing.T) githubFixture {
	t.Helper()
	return newGitHubFixtureWithStoreFixture(t, newFixture(t, defaultQuotas()))
}

func newGitHubFixtureWithStoreFixture(t *testing.T, f fixture) githubFixture {
	t.Helper()
	base := 1<<41 + rand.Int64N(1<<40)
	mailbox := &mailboxtesting.Fake{}
	return githubFixture{
		fixture: f, app: base, mailbox: mailbox, installation: base + 1, repository: base + 2,
		inbox:       f.insertInbox(t, f.sessionID),
		state:       githubstate.New(f.db, f.runner, testFreshness, publication.Adapter{}),
		coordinator: New(f.db, f.runner, f.Store, mailbox),
	}
}

func utc(at time.Time) *time.Time {
	value := at.UTC()
	return &value
}

func (g *githubFixture) setQuotas(quotas inboxstore.Quotas) {
	g.Store = inboxstore.New(g.db, g.runner, quotas)
	g.coordinator = New(g.db, g.runner, g.Store, g.mailbox)
}

// access is the installation's grant on the fixture's repository.
func (g githubFixture) access() githubstate.AccessKey {
	return githubstate.AccessKey{AppID: g.app, InstallationID: g.installation, RepositoryID: g.repository}
}

func (g githubFixture) pullRequest(number int64) githubstate.SubjectKey {
	return githubstate.SubjectKey{RepositoryID: g.repository, Kind: "pull_request", Key: fmt.Sprint(number)}
}

func (g githubFixture) source(subject githubmodel.Subject, events ...githubmodel.EventFilter) githubmodel.Source {
	return githubmodel.Source{Repository: testRepositoryName, Subject: subject, Events: events}
}

// A deliveryOption changes the delivery a test makes. Options apply in order, so one that refers to the
// delivery's repository comes after the option that sets it.
type deliveryOption func(*githubstate.Ingest)

func withAction(value string) deliveryOption {
	return func(i *githubstate.Ingest) { i.Action = &value }
}

func inInstallation(id int64) deliveryOption {
	return func(i *githubstate.Ingest) { i.InstallationID = id }
}

func inRepository(id int64, name string) deliveryOption {
	return func(i *githubstate.Ingest) { i.Repository = &githubmodel.Repository{ID: id, Name: name} }
}

// labelled sets a payload that tells the delivery apart in an inbox.
func labelled(label string) deliveryOption {
	return func(i *githubstate.Ingest) {
		value := json.RawMessage(fmt.Sprintf(`{"label": %q}`, label))
		i.Payload = value
		i.Fact = value
	}
}

func aboutSubject(kind, key string) deliveryOption {
	return func(i *githubstate.Ingest) {
		i.Subjects = append(i.Subjects, githubstate.SubjectKey{RepositoryID: i.Repository.ID, Kind: kind, Key: key})
	}
}

func onPullRequest(number int64) deliveryOption {
	return aboutSubject("pull_request", fmt.Sprint(number))
}
func onIssue(number int64) deliveryOption { return aboutSubject("issue", fmt.Sprint(number)) }
func onBranch(name string) deliveryOption { return aboutSubject("branch", name) }

// atCommit makes the delivery about a commit, seen in the delivery's repository.
func atCommit(sha string) deliveryOption {
	return func(i *githubstate.Ingest) {
		i.HeadSHA = &sha
		i.Revisions = append(i.Revisions, githubmodel.HeadRevision{Repository: *i.Repository, SHA: sha})
	}
}

// inFork also puts the delivery's commit in another repository, as a pull request's head is.
func inFork(id int64, name string) deliveryOption {
	return func(i *githubstate.Ingest) {
		i.Revisions = append(i.Revisions, githubmodel.HeadRevision{Repository: githubmodel.Repository{ID: id, Name: name}, SHA: *i.HeadSHA})
	}
}

// delivery is a delivery of the event to the fixture's repository.
func (g githubFixture) delivery(event string, options ...deliveryOption) githubstate.Ingest {
	id := uuid.New()
	digest := sha256.Sum256(id[:])
	ingest := githubstate.Ingest{
		AppID: g.app, DeliveryID: id, InstallationID: g.installation,
		Repository: &githubmodel.Repository{ID: g.repository, Name: testRepositoryName},
		Event:      event, Digest: digest[:], Payload: json.RawMessage(fmt.Sprintf(`{"delivery": %q}`, id)),
	}
	for _, option := range options {
		option(&ingest)
	}
	return ingest
}

func (g githubFixture) ingest(t *testing.T, ingest githubstate.Ingest) bool {
	t.Helper()
	created, err := g.coordinator.Ingest(t.Context(), ingest)
	if err != nil {
		t.Fatal(err)
	}
	return created
}

// deliver ingests a new delivery of the event to the fixture's repository.
func (g githubFixture) deliver(t *testing.T, event string, options ...deliveryOption) githubstate.Ingest {
	t.Helper()
	ingest := g.delivery(event, options...)
	if !g.ingest(t, ingest) {
		t.Fatalf("delivery %s of %s was stored before", ingest.DeliveryID, event)
	}
	return ingest
}

type githubSubscription struct {
	ID, InboxID uuid.UUID
	Source      githubmodel.Source
	Subject     githubstate.SubjectKey
}

// follow subscribes the fixture's inbox to the source, under the fixture's grant.
func (g githubFixture) follow(t *testing.T, source githubmodel.Source, key string) githubSubscription {
	t.Helper()
	return g.followIn(t, "", source, key)
}

// followIn subscribes another Session of the fixture's owner, keyed by label, to the source. An empty label
// is the fixture's own inbox.
func (g githubFixture) followIn(t *testing.T, label string, source githubmodel.Source, key string) githubSubscription {
	t.Helper()
	subject, err := githubstate.NewSubjectKey(g.repository, source.Subject)
	if err != nil {
		t.Fatal(err)
	}
	access := g.access()
	subscription, err := g.Subscribe(t.Context(), g.incarnation(), sourceadapter.Subscribe{
		SessionID: g.sessionForLabel(label), IdempotencyKey: key,
		Source: sourceadapter.WrapGitHubSource(source), LifetimeDays: 7,
	}, sourceadapter.GitHubAuthorization{Access: access})
	if err != nil {
		t.Fatal(err)
	}
	return githubSubscription{ID: subscription.ID, InboxID: g.inboxID(t, subscription.SessionID), Source: source, Subject: subject}
}

// sessionForLabel gives each label its own distinct Session identity.
func (g githubFixture) sessionForLabel(label string) string {
	if label == "" {
		return g.sessionID
	}
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte(g.sessionID+"/"+label)).String()
}

// claimInbox makes the inbox claimed by a worker, as a claim of the inbox does.
func (g *githubFixture) claimInbox(t *testing.T, inboxID uuid.UUID) inboxstore.Claim {
	t.Helper()
	g.exec(t, `UPDATE inbox SET claim_until = now() - interval '1 second' WHERE id = $1`, inboxID)
	g.exec(t, `UPDATE subscription SET next_attempt = now() - interval '1 hour' WHERE session_id = (SELECT session_id FROM inbox WHERE id = $1)`, inboxID)
	claim, err := g.Store.ClaimSource(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if claim == nil || claim.ID != inboxID {
		t.Fatalf("claimed inbox = %v, want %s", claim, inboxID)
	}
	var holder uuid.NullUUID
	if err := g.db.QueryRowContext(t.Context(), `SELECT claim FROM inbox WHERE id = $1`, inboxID).Scan(&holder); err != nil {
		t.Fatal(err)
	}
	g.claimedBy = holder.UUID
	return *claim
}

// validate refreshes the grant as a successful call to GitHub would, unless it is fresh, and returns its fence.
func (g githubFixture) validate(t *testing.T, key githubstate.AccessKey) githubstate.AccessFence {
	t.Helper()
	lease, err := g.state.Acquire(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	if lease != nil {
		if err := completeEmptyRefresh(t.Context(), g.state, *lease); err != nil {
			t.Fatal(err)
		}
	}
	fence, err := g.state.Fence(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	return fence
}

// refreshSubject refreshes the subject as a successful call to GitHub would, unless it is fresh.
func (g githubFixture) refreshSubject(t *testing.T, subject githubstate.SubjectKey, base githubstate.AccessFence) {
	t.Helper()
	lease, err := g.state.Acquire(t.Context(), subject)
	if err != nil {
		t.Fatal(err)
	}
	if lease != nil {
		if err := g.state.CompleteSubject(t.Context(), *lease, []githubstate.AccessFence{base}, githubstate.SubjectObservation{}); err != nil {
			t.Fatal(err)
		}
	}
}

// addRevisions records commits the subject is known at, as its refresh does.
func (g githubFixture) addRevisions(t *testing.T, subject githubstate.SubjectKey, revisions ...githubmodel.HeadRevision) {
	t.Helper()
	err := g.transaction(t.Context(), func(tx transaction.Tx) error { return githubstate.AddRevisionsTx(t.Context(), tx, subject, revisions) })
	if err != nil {
		t.Fatal(err)
	}
}

// forkName is the name of the repository a pull request's head is in.
const forkName = "test-fork-owner/test-repo"

// fork is a repository other than the fixture's, which an installation can be granted access to.
func (g githubFixture) fork(offset int64) githubmodel.Repository {
	return githubmodel.Repository{ID: g.repository + offset, Name: forkName}
}

// grant gives the installation access to the repository, as a pull request's fork has, and returns it.
func (g githubFixture) grant(t *testing.T, installation int64, repository githubmodel.Repository) githubstate.AccessKey {
	t.Helper()
	key := githubstate.AccessKey{AppID: g.app, InstallationID: installation, RepositoryID: repository.ID}
	if err := g.state.Grant(t.Context(), key, repository.Name); err != nil {
		t.Fatal(err)
	}
	return key
}

// A githubStep is what a worker has read to record one page for a subscription.
type githubStep struct {
	Recording
}

// prepare is the first half of a reconcile, without GitHub: it refreshes the grant and the subject, reads the
// subject's state and the fences of the grants that hold a revision of it, and matches a page of deliveries.
func (g githubFixture) prepare(t *testing.T, sub githubSubscription) githubStep {
	t.Helper()
	ctx := t.Context()
	var version, generation int64
	if err := g.db.QueryRowContext(ctx, `SELECT version, generation FROM subscription WHERE id = $1`, sub.ID).Scan(&version, &generation); err != nil {
		t.Fatal(err)
	}
	base := g.validate(t, g.access())
	g.refreshSubject(t, sub.Subject, base)
	subject, err := g.state.Subject(ctx, sub.Subject)
	if err != nil {
		t.Fatal(err)
	}
	retryAt := subject.RetryAt
	fences := []githubstate.AccessFence{base}
	grants, err := g.state.RevisionGrants(ctx, g.app, sub.Subject)
	if err != nil {
		t.Fatal(err)
	}
	for _, grant := range grants {
		if lease, err := g.state.Acquire(ctx, grant); err != nil {
			// A grant that cannot be refreshed now is left out, and the page is made again when it may be.
			var deferred *githubstate.RefreshDeferredError
			if !errors.As(err, &deferred) {
				t.Fatal(err)
			}
			if retryAt == nil || deferred.Until.Before(*retryAt) {
				retryAt = &deferred.Until
			}
			continue
		} else if lease != nil {
			if err := completeEmptyRefresh(ctx, g.state, *lease); err != nil {
				t.Fatal(err)
			}
		}
		fence, err := g.state.Fence(ctx, grant)
		if err != nil {
			t.Fatal(err)
		}
		fences = append(fences, fence)
	}
	var repairAt time.Time
	for _, fence := range fences {
		validUntil, err := g.state.ValidUntil(ctx, fence.Key)
		if err != nil {
			t.Fatal(err)
		}
		if repairAt.IsZero() || validUntil.Before(repairAt) {
			repairAt = validUntil
		}
	}
	matched, err := g.coordinator.Deliveries(ctx, Match{
		SubscriptionID: sub.ID, AppID: g.app, Subject: sub.Subject,
		Filters: sub.Source.Filters(), ObserveCheckRuns: sub.Source.CheckRunObservationsSelected(),
		ObserveCommitStatuses: sub.Source.CommitStatusObservationsSelected(), Fences: fences,
	})
	if err != nil {
		t.Fatal(err)
	}
	return githubStep{Recording{
		SubscriptionID: sub.ID, Version: version, Generation: generation, Matched: matched,
		More: len(matched) == DeliveryPageSize, Fences: fences, Subject: sub.Subject,
		SubjectGeneration: subject.Generation, RepairAt: repairAt, RetryAt: retryAt,
	}}
}

// record is the second half of a reconcile.
func (g githubFixture) record(t *testing.T, claim inboxstore.Claim, step githubStep) error {
	t.Helper()
	return g.coordinator.Record(t.Context(), claim, step.Recording)
}

// reconcile matches and records a page for the subscription.
func (g githubFixture) reconcile(t *testing.T, claim inboxstore.Claim, sub githubSubscription) error {
	t.Helper()
	return g.record(t, claim, g.prepare(t, sub))
}

// labels are the labels of the entries' payloads.
func labels(t *testing.T, entries []githubtesting.Entry) []string {
	t.Helper()
	var got []string
	for _, entry := range entries {
		var payload struct {
			Label string `json:"label"`
		}
		if err := json.Unmarshal(entry.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		got = append(got, payload.Label)
	}
	return got
}

// delivered is the labels of what was appended to the Session's mailbox.
func (g githubFixture) delivered(t *testing.T) []string {
	t.Helper()
	return g.mailboxLabels(t)
}

// entries are what was appended to the mailbox of the Session that owns the inbox, as the Session would read them.
func (g githubFixture) entries(t *testing.T, inboxID uuid.UUID) []githubtesting.Entry {
	t.Helper()
	var sessionID string
	if err := g.db.QueryRowContext(t.Context(), `SELECT session_id FROM inbox WHERE id = $1`, inboxID).Scan(&sessionID); err != nil {
		t.Fatal(err)
	}
	return githubtesting.MailboxEntries(g.mailbox, sessionID)
}

// mailboxLabels are the labels of the payloads of the mailbox's entries, in order, each checked to be a GitHub event
// of the fixture's Session.
func (g githubFixture) mailboxLabels(t *testing.T) []string {
	t.Helper()
	var got []string
	for _, entry := range g.mailboxEntries(t) {
		var payload struct {
			Label string `json:"label"`
		}
		if err := json.Unmarshal(entry.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		got = append(got, payload.Label)
	}
	return got
}

// mailboxEntries are the entries the Dispatcher would hold, each checked to be a GitHub event.
func (g githubFixture) mailboxEntries(t *testing.T) []mailboxtesting.Entry {
	t.Helper()
	entries := g.mailbox.Entries()
	for _, entry := range entries {
		if entry.Provider != "github" || entry.SourceEventKey == "" {
			t.Fatalf("appended %+v, want a GitHub event", entry)
		}
	}
	return entries
}

// webhookEvent is the GitHub event name in the source event key of a webhook entry, and empty for any other kind of
// event.
func webhookEvent(t *testing.T, entry mailboxtesting.Entry) string {
	t.Helper()
	parts := strings.Split(entry.SourceEventKey, ":")
	if parts[0] != "webhook" {
		return ""
	}
	if len(parts) < 5 {
		t.Fatalf("source event key %q is not a webhook key", entry.SourceEventKey)
	}
	return parts[3]
}

type subscriptionState struct {
	generation  int64
	nextAttempt sql.NullTime
	lastSuccess sql.NullTime
	errorKind   sql.NullString
}

func (g githubFixture) subscriptionState(t *testing.T, id uuid.UUID) subscriptionState {
	t.Helper()
	var state subscriptionState
	if err := g.db.QueryRowContext(t.Context(), `SELECT generation, next_attempt, last_success_at, error_kind FROM subscription WHERE id = $1`, id).
		Scan(&state.generation, &state.nextAttempt, &state.lastSuccess, &state.errorKind); err != nil {
		t.Fatal(err)
	}
	return state
}

// completeEmptyRefresh settles fixtures that intentionally observe no new subject facts or repository name.
func completeEmptyRefresh(ctx context.Context, state *githubstate.State, lease githubstate.RefreshLease) error {
	switch lease.Key.(type) {
	case githubstate.AccessKey:
		return state.CompleteAccess(ctx, lease, nil)
	case githubstate.SubjectKey:
		return state.CompleteSubject(ctx, lease, nil, githubstate.SubjectObservation{})
	default:
		return errors.New("fixture does not support this refresh kind")
	}
}

func requireDeferred(t *testing.T, err error) *githubstate.RefreshDeferredError {
	t.Helper()
	var deferred *githubstate.RefreshDeferredError
	if !errors.As(err, &deferred) {
		t.Fatalf("error = %v, want *githubstate.RefreshDeferredError", err)
	}
	return deferred
}

func (g githubFixture) status(t *testing.T, sub githubSubscription) githubstate.Status {
	t.Helper()
	status, ok := g.get(t, sub.ID).SourceStatus.(sourceadapter.GitHubStatus)
	if !ok {
		t.Fatal("a GitHub subscription has no GitHub status")
	}
	return status.Status
}

func (g githubFixture) read(t *testing.T, inboxID uuid.UUID, _ int64) githubtesting.Page {
	t.Helper()
	return githubtesting.Page{Entries: g.entries(t, inboxID)}
}
