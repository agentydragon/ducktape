package fanout

import (
	"errors"
	"testing"

	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model" // Distinguishes GitHub-owned types from common subscription model types.

	githubstate "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	"github.com/agentydragon/ducktape/agentplane/subscriptions/model"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

func TestAGitHubSubscriptionIsBoundToTheAccessItWasAuthorizedUnder(t *testing.T) {
	f := newGitHubFixture(t)
	github := githubmodel.Source{Repository: "test-owner/test-repo", Subject: githubmodel.PullRequestSubject{Number: 1}}
	invalidAccess := []githubstate.AccessKey{{InstallationID: 2, RepositoryID: 3}, {AppID: 1, RepositoryID: 3}, {AppID: 1, InstallationID: 2}}
	for _, bad := range invalidAccess {
		if err := f.followSource(t, uuid.New(), github, bad); !errors.Is(err, model.ErrInvalid) {
			t.Errorf("access %+v: error = %v, want model.ErrInvalid", bad, err)
		}
	}
	if err := f.followSource(t, uuid.New(), github, githubstate.AccessKey{}); err == nil {
		t.Error("a GitHub subscription was created without the access it was authorized under")
	}
	if subscriptions := postgres.Count(t, f.db, `SELECT count(*) FROM subscription WHERE owner_identity_name = $1 AND owner_identity_uid = $2`, f.owner.Identity.Name, f.owner.Identity.UID); subscriptions != 0 {
		t.Fatalf("%d subscriptions, want none", subscriptions)
	}
}

func TestSubscriptionsShareTheRowsOfTheirGrantAndSubject(t *testing.T) {
	g := newGitHubFixture(t)
	first := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	second := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	other := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 8}))
	if first.ID == second.ID {
		t.Fatal("two keys named one subscription")
	}

	for name, row := range map[string]struct {
		query string
		args  []any
	}{
		"installation": {`SELECT count(*) FROM github_installation WHERE app_id = $1`, []any{g.app}},
		"repository":   {`SELECT count(*) FROM github_repository WHERE repository_id = $1`, []any{g.repository}},
		"grant": {
			`SELECT count(*) FROM github_repository_access WHERE app_id = $1 AND repository_id = $2`,
			[]any{g.app, g.repository},
		},
	} {
		if got := postgres.Count(t, g.db, row.query, row.args...); got != 1 {
			t.Errorf("%d %s rows, want 1", got, name)
		}
	}
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_subject WHERE repository_id = $1`, g.repository); got != 2 {
		t.Errorf("%d subject rows, want 2", got)
	}
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM subscription WHERE github_app_id = $1`, g.app); got != 3 {
		t.Errorf("%d subscriptions, want 3", got)
	}

	var installation, repository int64
	var kind, key string
	if err := g.db.QueryRowContext(t.Context(), `
		SELECT github_installation_id, github_repository_id, github_subject_kind, github_subject_key
		FROM subscription WHERE id = $1`, other.ID).Scan(&installation, &repository, &kind, &key); err != nil {
		t.Fatal(err)
	}
	requireEqual(t, []any{installation, repository, kind, key}, []any{g.installation, g.repository, "pull_request", "8"})

	// A subscription cannot claim a subject or a grant that does not exist.
	postgres.RejectWrite(t, g.db, `UPDATE subscription SET github_subject_key = '999' WHERE id = $1`, first.ID)
	postgres.RejectWrite(t, g.db, `UPDATE subscription SET github_installation_id = 999 WHERE id = $1`, first.ID)
}

func TestAGitHubSubscriptionStartsAtTheNewestDelivery(t *testing.T) {
	g := newGitHubFixture(t)
	g.deliver(t, "issues", onIssue(7))
	latest := g.deliver(t, "issues", onIssue(7))
	_, position := g.storedDelivery(t, g.app, latest.DeliveryID)
	subscription := g.follow(t, g.source(githubmodel.IssueSubject{Number: 7}))

	var start int64
	if err := g.db.QueryRowContext(t.Context(), `SELECT github_start_position FROM subscription WHERE id = $1`, subscription.ID).Scan(&start); err != nil {
		t.Fatal(err)
	}
	if start != position {
		t.Fatalf("start position = %d, want that of the newest delivery, %d", start, position)
	}
}

func TestGitHubSubscriptionStateIsSourceSpecific(t *testing.T) {
	g := newGitHubFixture(t)
	subscription := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	for _, column := range []string{"actions_after_sequence = 0", "github_start_position = NULL", "github_app_id = NULL"} {
		postgres.RejectWrite(t, g.db, `UPDATE subscription SET `+column+` WHERE id = $1`, subscription.ID)
	}
}

func TestAGitHubWatchStoresItsTypedCreation(t *testing.T) {
	g := newGitHubFixture(t)
	source := g.source(
		githubmodel.PullRequestSubject{Number: 7},
		githubmodel.EventFilter{Event: githubmodel.EventIssueComment, Actions: []string{"created", "edited"}},
		githubmodel.EventFilter{Event: githubmodel.EventCheckRun, Actions: []string{"completed"}},
	)
	watch := g.follow(t, source)
	var provider string
	var hasTypedCreation bool
	if err := g.db.QueryRowContext(t.Context(), `SELECT source_provider, creation_proto IS NOT NULL
		FROM subscription WHERE id = $1`, watch.ID).Scan(&provider, &hasTypedCreation); err != nil {
		t.Fatal(err)
	}
	if provider != "github" || !hasTypedCreation {
		t.Fatalf("new GitHub subscription storage = (provider %q, typed %t), want typed GitHub creation", provider, hasTypedCreation)
	}
	if stored := g.get(t, watch.ID).Source; !stored.Equal(source) {
		t.Fatalf("stored typed GitHub creation = %+v; want %+v", stored, source)
	}
}

func TestADueSubscriptionCarriesTheGitHubAccessItWasAuthorizedUnder(t *testing.T) {
	g := newGitHubFixture(t)
	subscription := g.follow(t, g.source(githubmodel.IssueSubject{Number: 7}))
	claim := g.claimSubscription(t, subscription.ID)

	due, err := g.Source(t.Context(), claim)
	if err != nil || due == nil {
		t.Fatalf("due subscription = %+v, %v; want the subscription", due, err)
	}
	requireEqual(t, due.ID, subscription.ID)
	requireEqual(t, due.Access, ptr(g.access()))
	requireEqual(t, due.Generation, int64(0))

	g.deliver(t, "issues", onIssue(7))
	if due, err = g.Source(t.Context(), claim); err != nil || due == nil || due.Generation != 1 {
		t.Fatalf("due subscription after ingress = %+v, %v; want generation 1", due, err)
	}
}

func TestARepeatedFollowRequiresAuthorizationWithoutGrantingAnotherInstallation(t *testing.T) {
	g := newGitHubFixture(t)
	original := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	source := original.Source
	if err := g.followSource(t, original.ID, source, githubstate.AccessKey{}); err == nil {
		t.Fatal("followed a GitHub watch again without GitHub access")
	}

	// The caller now has access through a different installation. Following
	// the known watch again keeps it without registering the new grant.
	other := g.access()
	other.InstallationID++
	if err := g.followSource(t, original.ID, source, other); err != nil {
		t.Fatal(err)
	}
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM subscription WHERE id = $1 AND github_installation_id = $2`, original.ID, g.installation); got != 1 {
		t.Fatal("a repeated Follow rebound the watch")
	}
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_repository_access
		WHERE app_id = $1 AND installation_id = $2 AND repository_id = $3`, other.AppID, other.InstallationID, other.RepositoryID); got != 0 {
		t.Fatal("a repeated Follow created a grant for the new installation")
	}
}
