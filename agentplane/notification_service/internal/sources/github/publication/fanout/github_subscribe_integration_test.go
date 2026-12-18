package fanout

import (
	"errors"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore/legacytest"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.

	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

func (g githubFixture) creation(source githubmodel.Source, key string) sourceadapter.Subscribe {
	return sourceadapter.Subscribe{SessionID: g.sessionID, IdempotencyKey: key, Source: sourceadapter.WrapGitHubSource(source), LifetimeDays: 7}
}

func (g githubFixture) actionsCreation() sourceadapter.Subscribe {
	return sourceadapter.Subscribe{SessionID: g.sessionID, IdempotencyKey: "actions", Source: sourceadapter.WrapActionsSource(model.ActionsSource{RequestID: uuid.New()}), LifetimeDays: 7}
}

func TestAGitHubSubscriptionIsBoundToTheAccessItWasAuthorizedUnder(t *testing.T) {
	f := newGitHubFixture(t)
	github := f.creation(githubmodel.Source{Repository: "owner/repository", Subject: githubmodel.PullRequestSubject{Number: 1}}, "github")
	access := githubstate.AccessKey{AppID: 1, InstallationID: 2, RepositoryID: 3}
	invalidAccess := []githubstate.AccessKey{{InstallationID: 2, RepositoryID: 3}, {AppID: 1, RepositoryID: 3}, {AppID: 1, InstallationID: 2}}
	for _, bad := range invalidAccess {
		if _, err := f.Subscribe(t.Context(), f.owner, github, sourceadapter.GitHubAuthorization{Access: bad}); !errors.Is(err, model.ErrInvalid) {
			t.Errorf("access %+v: error = %v, want model.ErrInvalid", bad, err)
		}
	}
	if _, err := f.Subscribe(t.Context(), f.owner, github, nil); err == nil {
		t.Error("a GitHub subscription was created without the access it was authorized under")
	}
	if _, err := f.Subscribe(t.Context(), f.owner, f.actionsCreation(), sourceadapter.GitHubAuthorization{Access: access}); err == nil {
		t.Error("an Actions subscription was created bound to GitHub access")
	}
	if subscriptions := postgres.Count(t, f.db, `SELECT count(*) FROM subscription WHERE owner_identity_name = $1 AND owner_identity_uid = $2`, f.owner.Identity.Name, f.owner.Identity.UID); subscriptions != 0 {
		t.Fatalf("%d subscriptions, want none", subscriptions)
	}
}

func TestSubscriptionsShareTheRowsOfTheirGrantAndSubject(t *testing.T) {
	g := newGitHubFixture(t)
	first := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "first")
	second := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "overlap")
	other := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 8}), "another-pr")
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
	subscription := g.follow(t, g.source(githubmodel.IssueSubject{Number: 7}), "follow")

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
	subscription := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "follow")
	for _, column := range []string{"actions_after_sequence = 0", "github_start_position = NULL", "github_app_id = NULL"} {
		postgres.RejectWrite(t, g.db, `UPDATE subscription SET `+column+` WHERE id = $1`, subscription.ID)
	}
}

func TestFilterOrderAndDuplicatesDoNotChangeTheSubscriptionIdentity(t *testing.T) {
	g := newGitHubFixture(t)
	created := g.creation(g.source(
		githubmodel.PullRequestSubject{Number: 7},
		githubmodel.EventFilter{Event: githubmodel.EventIssueComment, Actions: []string{"created", "edited"}},
		githubmodel.EventFilter{Event: githubmodel.EventCheckRun, Actions: []string{"completed"}},
	), "follow")
	authorization := sourceadapter.GitHubAuthorization{Access: g.access()}
	original, err := g.Subscribe(t.Context(), g.owner, created, authorization)
	if err != nil {
		t.Fatal(err)
	}
	var provider string
	var hasTypedCreation bool
	if err := g.db.QueryRowContext(t.Context(), `SELECT source_provider, creation_proto IS NOT NULL
		FROM subscription WHERE id = $1`, original.ID).Scan(&provider, &hasTypedCreation); err != nil {
		t.Fatal(err)
	}
	if provider != "github" || !hasTypedCreation {
		t.Fatalf("new GitHub subscription storage = (provider %q, typed %t), want typed GitHub creation", provider, hasTypedCreation)
	}

	reordered := created
	reordered.Source = sourceadapter.WrapGitHubSource(g.source(
		githubmodel.PullRequestSubject{Number: 7},
		githubmodel.EventFilter{Event: githubmodel.EventCheckRun, Actions: []string{"completed", "completed"}},
		githubmodel.EventFilter{Event: githubmodel.EventIssueComment, Actions: []string{"edited", "created", "edited"}},
		githubmodel.EventFilter{Event: githubmodel.EventCheckRun, Actions: []string{"completed"}},
	))
	replayed, err := g.Subscribe(t.Context(), g.owner, reordered, authorization)
	if err != nil {
		t.Fatal(err)
	}
	if replayed.ID != original.ID {
		t.Fatalf("a replay with the filters reordered and repeated made subscription %s, not %s", replayed.ID, original.ID)
	}

	stored, err := g.GetSubscription(t.Context(), g.owner, original.ID)
	if err != nil || !sourceadapter.SourcesEqual(stored.Source, created.Source) {
		t.Fatalf("stored typed GitHub creation = %+v, %v; want %+v", stored.Source, err, created.Source)
	}

	// Idempotency still compares normalized filter sets regardless of their order or duplicates.
	if again, err := g.Subscribe(t.Context(), g.owner, created, authorization); err != nil || again.ID != original.ID {
		t.Fatalf("a normalized replay = %+v, %v; want subscription %s", again, err, original.ID)
	}

	changed := created
	changed.Source = sourceadapter.WrapGitHubSource(g.source(
		githubmodel.PullRequestSubject{Number: 7},
		githubmodel.EventFilter{Event: githubmodel.EventIssueComment, Actions: []string{"deleted"}},
		githubmodel.EventFilter{Event: githubmodel.EventCheckRun, Actions: []string{"completed"}},
	))
	if _, err := g.Subscribe(t.Context(), g.owner, changed, authorization); !errors.Is(err, legacytest.ErrIdempotencyKeyReused) {
		t.Fatalf("error = %v, want ErrIdempotencyKeyReused", err)
	}
}

func TestADueSubscriptionCarriesTheGitHubAccessItWasAuthorizedUnder(t *testing.T) {
	g := newGitHubFixture(t)
	subscription := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "follow")
	claim := g.claimSubscription(t, subscription.ID)

	due, err := g.Source(t.Context(), claim)
	if err != nil || due == nil {
		t.Fatalf("sourceadapter.Source = %+v, %v; want the subscription", due, err)
	}
	requireEqual(t, due.ID, subscription.ID)
	requireEqual(t, due.SourceState, sourceadapter.GitHubDueState{Access: g.access()})
	requireEqual(t, due.Generation, int64(0))

	g.deliver(t, "issues", onIssue(8))
	if due, err = g.Source(t.Context(), claim); err != nil || due == nil || due.Generation != 1 {
		t.Fatalf("sourceadapter.Source after ingress = %+v, %v; want generation 1", due, err)
	}

	actions, err := g.Subscribe(t.Context(), g.owner, g.actionsCreation(), sourceadapter.ActionsAuthorization{})
	if err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, g.db, `UPDATE subscription SET cancelled = true WHERE id = $1`, subscription.ID)
	actionsClaim := g.claimSubscription(t, actions.ID)
	if due, err = g.Source(t.Context(), actionsClaim); err != nil || due == nil {
		t.Fatalf("sourceadapter.Source of an Actions subscription = %+v, %v", due, err)
	}
	requireEqual(t, due.SourceState, sourceadapter.ActionsDueState{AfterSequence: ptr(int64(0))})
}

func TestReplayRequiresAuthorizationWithoutGrantingAnotherInstallation(t *testing.T) {
	g := newGitHubFixture(t)
	creation := g.creation(g.source(githubmodel.PullRequestSubject{Number: 7}), "replay")
	original, err := g.Subscribe(t.Context(), g.owner, creation, sourceadapter.GitHubAuthorization{Access: g.access()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Subscribe(t.Context(), g.owner, creation, sourceadapter.ActionsAuthorization{}); err == nil {
		t.Fatal("replayed a GitHub subscription with Action authorization")
	}

	// The caller now has access through a different installation. A retry
	// returns the existing subscription without registering the new grant.
	other := g.access()
	other.InstallationID++
	replay, err := g.Subscribe(t.Context(), g.owner, creation, sourceadapter.GitHubAuthorization{Access: other})
	if err != nil || replay.ID != original.ID {
		t.Fatalf("replay = %v, %v, want %v", replay.ID, err, original.ID)
	}
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_repository_access
		WHERE app_id = $1 AND installation_id = $2 AND repository_id = $3`, other.AppID, other.InstallationID, other.RepositoryID); got != 0 {
		t.Fatal("replay created a grant for the new installation")
	}
}
