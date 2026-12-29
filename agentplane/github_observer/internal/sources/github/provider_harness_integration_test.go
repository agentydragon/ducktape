package github

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/durations"
	mailboxtesting "github.com/agentydragon/ducktape/agentplane/github_observer/internal/mailbox/testing"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/client"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/publication"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/publication/fanout"
	githubstate "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	fixture "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/testing"   // Shared fake API server; avoids colliding with Go testing.
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/github_observer/migrations"
	"github.com/agentydragon/ducktape/agentplane/github_observer/observerconfig"
	"github.com/agentydragon/ducktape/agentplane/protosettings/backoff"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model" // Distinguishes GitHub-owned types from common subscription model types.
	"github.com/agentydragon/ducktape/agentplane/subscriptions/model"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

var database *postgres.Database

// testFailureRetry is the production default: a fixed minute.
var testFailureRetry = backoff.Fixed(time.Minute)

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, migrations.Up, &database))
}

const (
	nextSHA = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	// The repository the tests follow and the one a pull request's head can be in.
	baseRepository     = 100
	baseInstallation   = 11
	forkRepository     = 200
	forkInstallation   = 22
	baseRepositoryName = "owner/repo"
)

// world is the GitHub the provider reads: `owner/repo` (100), which the App reaches through installation 11, and
// `fork/repo` (200), through 22. Pull request 7 has the head `head`, in the fork when `fork` is set. Any branch is
// at `head`, and does not exist while it is empty.
type world struct {
	t *testing.T

	mu               sync.Mutex
	head             string
	base             string
	fork             bool
	revoked, limited bool
	// onRequest runs before a request is answered, outside the lock; it may block until the request is cancelled.
	onRequest func(ctx context.Context, path string)
}

func (w *world) update(change func(*world)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	change(w)
}

func (w *world) serve(rw http.ResponseWriter, r *http.Request, path string) bool {
	w.mu.Lock()
	head, base, fork, revoked, limited, hook := w.head, w.base, w.fork, w.revoked, w.limited, w.onRequest
	w.mu.Unlock()
	if hook != nil {
		hook(r.Context(), path)
	}
	reply := func(status int, body string) {
		rw.WriteHeader(status)
		fmt.Fprint(rw, body)
	}
	last := path[strings.LastIndex(path, "/")+1:]
	inFork := strings.Contains(path, "/fork/repo") || path == "/repositories/200"
	switch {
	case limited:
		rw.Header().Set("X-RateLimit-Remaining", "0")
		rw.Header().Set("Retry-After", "120")
		reply(http.StatusForbidden, "")
	case revoked:
		reply(http.StatusNotFound, "")
	case strings.HasSuffix(path, "/access_tokens"):
		return false
	case strings.HasSuffix(path, "/installation"):
		if inFork {
			reply(http.StatusOK, fmt.Sprintf(`{"id": %d}`, forkInstallation))
		} else {
			reply(http.StatusOK, fmt.Sprintf(`{"id": %d}`, baseInstallation))
		}
	case path == "/repos/owner/repo" || path == "/repositories/100":
		reply(http.StatusOK, fmt.Sprintf(`{"id": %d, "full_name": %q}`, baseRepository, baseRepositoryName))
	case path == "/repos/fork/repo" || path == "/repositories/200":
		reply(http.StatusOK, fmt.Sprintf(`{"id": %d, "full_name": "fork/repo"}`, forkRepository))
	case strings.HasSuffix(path, "/reviews"), strings.HasSuffix(path, "/comments"):
		reply(http.StatusOK, `[]`)
	case strings.Contains(path, "/pulls/"):
		repository := fmt.Sprintf(`{"id": %d, "full_name": %q}`, baseRepository, baseRepositoryName)
		if fork {
			repository = fmt.Sprintf(`{"id": %d, "full_name": "fork/repo"}`, forkRepository)
		}
		reply(http.StatusOK, fmt.Sprintf(`{"number": %s, "state": "open", "merged": false, "base": {"ref": "main", "sha": %q}, "mergeable": true, "merge_commit_sha": %q, "head": {"sha": %q, "repo": %s}}`, last, base, fixture.MergeCommitSHA, head, repository))
	case strings.Contains(path, "/issues/"):
		reply(http.StatusOK, fmt.Sprintf(`{"number": %s}`, last))
	case path == "/repos/owner/repo/git/ref/heads/main":
		if base == "" {
			reply(http.StatusNotFound, "")
		} else {
			reply(http.StatusOK, fmt.Sprintf(`{"object": {"sha": %q}}`, base))
		}
	case strings.Contains(path, "/git/ref/"):
		if head == "" {
			reply(http.StatusNotFound, "")
		} else {
			reply(http.StatusOK, fmt.Sprintf(`{"object": {"sha": %q}}`, head))
		}
	case path == "/repos/owner/repo/git/commits/"+fixture.MergeCommitSHA:
		reply(http.StatusOK, fmt.Sprintf(`{"sha": %q, "parents": [{"sha": %q}, {"sha": %q}]}`, fixture.MergeCommitSHA, base, head))
	case strings.HasSuffix(path, "/check-runs"):
		reply(http.StatusOK, `{"total_count": 0, "check_runs": []}`)
	case strings.HasSuffix(path, "/status"):
		reply(http.StatusOK, fmt.Sprintf(`{"sha": %q, "state":"pending", "total_count": 0, "statuses": []}`, head))
	case strings.Contains(path, "/commits/"):
		reply(http.StatusOK, fmt.Sprintf(`{"sha": %q}`, last))
	default:
		w.t.Errorf("unexpected request %s %s", r.Method, path)
		reply(http.StatusInternalServerError, "")
	}
	return true
}

var (
	// testSession is the Session the fake Dispatcher delivers every watch to.
	testSession = "session"
	// testIncarnation owns the Sessions' subscriptions as an Identity incarnation.
	testIncarnation = subscriptionstore.Owner{Identity: model.Identity{Name: "test-identity", UID: "test-identity-uid"}}
	// baseAccess is the access to the repository the tests follow.
	baseAccess = githubstate.AccessKey{AppID: fixture.AppID, InstallationID: baseInstallation, RepositoryID: baseRepository}
	forkAccess = githubstate.AccessKey{AppID: fixture.AppID, InstallationID: forkInstallation, RepositoryID: forkRepository}
)

// harness is a Provider over real PostgreSQL and the world.
type harness struct {
	t        *testing.T
	db       *sql.DB
	fake     *fixture.FakeGitHub
	settings *observerconfig.GitHubApp
	world    *world
	store    *subscriptionstore.Store
	mailbox  *mailboxtesting.Fake
	provider *Provider
}

// newHarness starts from a database without the other tests' rows: the worker claims whichever subscription is due.
func newHarness(t *testing.T) *harness {
	t.Helper()
	db := postgres.Open(t, database.URL)
	h := &harness{t: t, db: db, mailbox: &mailboxtesting.Fake{}, fake: fixture.NewFake(t), world: &world{t: t, head: fixture.SHA, base: fixture.BaseSHA}}
	h.fake.Handler = h.world.serve
	h.settings = h.fake.Serve()
	postgres.Exec(h.t, h.db, `TRUNCATE subscription, github_installation, github_repository, github_delivery, github_pr_api_budget CASCADE`)
	h.restart()
	return h
}

// restart is a new process over the same rows: nothing but them carries over.
func (h *harness) restart() {
	h.t.Helper()
	runner := transaction.New(h.db)
	h.store = subscriptionstore.New(h.db, runner)
	api, err := client.New(h.settings, fixture.KeyPEM())
	if err != nil {
		h.t.Fatal(err)
	}
	publisher := publication.Adapter{Mode: "app"}
	sharedState := githubstate.New(h.db, runner, durations.AppFreshness(h.settings),
		durations.AppMergeabilityRecheck(h.settings),
		publisher)
	coordinator := fanout.New(h.db, runner, h.store, h.mailbox, publisher)
	h.provider, err = NewProvider(api, coordinator, sharedState, h.settings, testFailureRetry)
	if err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) text(query string, args ...any) string {
	h.t.Helper()
	var value string
	if err := h.db.QueryRowContext(h.t.Context(), query, args...).Scan(&value); err != nil {
		h.t.Fatal(err)
	}
	return value
}

func pullRequestSource(number int64, events ...githubmodel.EventFilter) githubmodel.Source {
	source := githubmodel.Source{Repository: baseRepositoryName, Subject: githubmodel.PullRequestSubject{Number: number}}
	if len(events) > 0 {
		source.Events = events
	}
	return source
}

func (h *harness) follow(source githubmodel.Source) subscriptionstore.Subscription {
	h.t.Helper()
	access, err := h.provider.Authorize(h.t.Context(), source)
	if err != nil {
		h.t.Fatal(err)
	}
	id := uuid.New()
	if err := h.store.Follow(h.t.Context(), id, testIncarnation, sourceadapter.WrapGitHubSource(source),
		sourceadapter.GitHubAuthorization{Access: access}, time.Now().Add(7*24*time.Hour)); err != nil {
		h.t.Fatal(err)
	}
	h.mailbox.Route(id, testSession)
	return h.subscription(id)
}

// deliver takes an event through receipt and publication before returning.
func (h *harness) deliver(event string, payload map[string]any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	ingest, err := ParseDelivery(fixture.AppID, event, uuid.New(), raw)
	if err != nil {
		return err
	}
	if created, err := h.provider.fanout.Receive(h.t.Context(), ingest); err != nil || !created {
		return fmt.Errorf("receive fixture delivery = %t, %v", created, err)
	}
	if applied, err := h.provider.fanout.ApplyNextReceipt(h.t.Context()); err != nil || !applied {
		return fmt.Errorf("apply fixture delivery = %t, %v", applied, err)
	}
	return nil
}

func (h *harness) ingest(event string, payload map[string]any) {
	h.t.Helper()
	if err := h.deliver(event, payload); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) claim() subscriptionstore.Claim {
	h.t.Helper()
	claim, err := h.store.ClaimSource(h.t.Context())
	if err != nil || claim == nil {
		h.t.Fatalf("Claim = %+v, %v", claim, err)
	}
	return *claim
}

// next is the claimed subscription, if it is due.
func (h *harness) next(claim subscriptionstore.Claim) subscriptionstore.DueSubscription {
	h.t.Helper()
	due, err := h.store.Source(h.t.Context(), claim)
	if err != nil || due == nil {
		h.t.Fatalf("Source = %+v, %v; want a due subscription", due, err)
	}
	return *due
}

func (h *harness) requireNoneDue(claim subscriptionstore.Claim) {
	h.t.Helper()
	if due, err := h.store.Source(h.t.Context(), claim); err != nil || due != nil {
		h.t.Fatalf("Source = %+v, %v; want none due", due, err)
	}
	if other, err := h.store.ClaimSource(h.t.Context()); err != nil || other != nil {
		h.t.Fatalf("ClaimSource = %+v, %v; want none due", other, err)
	}
}

// reconcile reads the claimed subscription, and fails the test if that fails.
func (h *harness) reconcile(claim subscriptionstore.Claim) {
	h.t.Helper()
	if err := h.provider.Process(h.t.Context(), claim, h.next(claim)); err != nil {
		h.t.Fatal(err)
	}
}

// reconcileAll reads the claimed subscription while it is due, then claims and reads each other subscription
// that is due, as workers would, until none is.
func (h *harness) reconcileAll(claim subscriptionstore.Claim) {
	h.t.Helper()
	claimed := false
	release := func() {
		if claimed {
			if err := h.store.ReleaseSource(h.t.Context(), claim); err != nil {
				h.t.Fatal(err)
			}
		}
	}
	for range 10 {
		due, err := h.store.Source(h.t.Context(), claim)
		if err != nil {
			h.t.Fatal(err)
		}
		if due != nil {
			if err := h.provider.Process(h.t.Context(), claim, *due); err != nil {
				h.t.Fatal(err)
			}
			continue
		}
		release()
		next, err := h.store.ClaimSource(h.t.Context())
		if err != nil {
			h.t.Fatal(err)
		}
		if next == nil {
			return
		}
		claim, claimed = *next, true
	}
	h.t.Fatal("subscriptions are still due after 10 reads")
}

// entries are what was appended to the one Session mailbox that every watch delivers to.
func (h *harness) entries() []fixture.Entry {
	return fixture.MailboxEntries(h.mailbox, testSession)
}

func (h *harness) subscription(id uuid.UUID) subscriptionstore.Subscription {
	h.t.Helper()
	subscription, err := h.store.ProviderSubscription(h.t.Context(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	if subscription == nil {
		h.t.Fatalf("watch %s has no stored status", id)
	}
	return *subscription
}

// payloads are the payloads of the entries, as JSON values.
func payloads(t *testing.T, entries []fixture.Entry) []any {
	t.Helper()
	values := make([]any, len(entries))
	for i, entry := range entries {
		if err := json.Unmarshal(entry.Payload, &values[i]); err != nil {
			t.Fatal(err)
		}
	}
	return values
}

// asJSON is the payload as the value an entry's payload decodes to.
func asJSON(t *testing.T, payload map[string]any) any {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func requireEqual(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

// sortedIDs are ids in the order entries list them.
func sortedIDs(ids ...uuid.UUID) []uuid.UUID {
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	return ids
}

func repositoryPayload(id int64, name string) map[string]any {
	return map[string]any{"id": id, "full_name": name}
}

// comment is a comment on pull request number, delivered to the base repository.
func comment(number int64) map[string]any {
	return map[string]any{
		"action": "created", "installation": map[string]any{"id": baseInstallation},
		"repository": repositoryPayload(baseRepository, baseRepositoryName),
		"issue":      map[string]any{"number": number, "pull_request": map[string]any{"url": "https://api.github.test/pulls/7"}},
		"comment":    map[string]any{"body": "kept verbatim"},
	}
}

// commentNotification is the compact issue-comment payload stored in a mailbox entry.
func commentNotification(number int64) map[string]any {
	return map[string]any{
		"action":     "created",
		"repository": repositoryPayload(baseRepository, baseRepositoryName),
		"issue":      map[string]any{"number": number, "pull_request": map[string]any{"url": "https://api.github.test/pulls/7"}},
		"comment":    map[string]any{"body": "kept verbatim"},
	}
}

// pullRequestPayload is a push to pull request 7, whose head repository is not named.
func pullRequestPayload(sha string) map[string]any {
	return map[string]any{
		"action": "synchronize", "installation": map[string]any{"id": baseInstallation},
		"repository":   repositoryPayload(baseRepository, baseRepositoryName),
		"pull_request": map[string]any{"number": 7, "head": map[string]any{"sha": sha}},
	}
}

// check is a completed check run on the commit, delivered to the base repository.
func check(sha string) map[string]any {
	return map[string]any{
		"action": "completed", "installation": map[string]any{"id": baseInstallation},
		"repository": repositoryPayload(baseRepository, baseRepositoryName),
		"check_run":  map[string]any{"head_sha": sha, "pull_requests": []any{}},
	}
}

// checkInFork is a completed check run in the fork, delivered under an installation.
func checkInFork(sha string, installation int64) map[string]any {
	payload := check(sha)
	payload["repository"] = repositoryPayload(forkRepository, "fork/repo")
	payload["installation"] = map[string]any{"id": installation}
	return payload
}

// checkNotification is the compact check-run payload stored in a mailbox entry.
func checkNotification(sha string, repository int64, fullName string) map[string]any {
	return map[string]any{
		"action":     "completed",
		"repository": repositoryPayload(repository, fullName),
		"check_run":  map[string]any{"head_sha": sha},
	}
}

func installationEvent(action string) map[string]any {
	return map[string]any{"installation": map[string]any{"id": baseInstallation}, "action": action}
}
