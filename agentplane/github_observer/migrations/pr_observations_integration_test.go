package migrations

import (
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

func TestPRObservationMigrationBackfillsAndTracksLegacyPayloadWriters(t *testing.T) {
	db := cloneDatabase(t)
	migratetest.UpTo(t, db, schema, 40)
	const (
		repositoryID = 100
		appID        = 101
		installID    = 102
		headSHA      = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		commitSHA    = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	)
	postgres.Exec(t, db, `INSERT INTO github_repository (repository_id, full_name) VALUES ($1, 'owner/repo')`, repositoryID)
	lifecycle := `{"pullRequestNumber":7,"state":"CLOSED","headSha":"` + headSHA + `","baseRef":"main","action":"closed","observedAt":"2026-12-13T00:00:00Z"}`
	review := `{"pullRequestNumber":7,"id":7001,"reviewer":{"id":41,"login":"reviewer"},"state":"APPROVED","commitSha":"` + commitSHA + `","action":"submitted","body":"review","htmlUrl":"https://github.test/review/7001"}`
	for _, observation := range []struct {
		event    string
		entityID int64
		payload  string
	}{{"pull_request", 7, lifecycle}, {"pull_request_review", 7001, review}} {
		postgres.Exec(t, db, `INSERT INTO github_pr_state_current
			(app_id, installation_id, repository_id, pull_request_number, event, entity_id, last_sequence, payload)
			VALUES ($1, $2, $3, 7, $4, $5, 1, $6)`,
			appID, installID, repositoryID, observation.event, observation.entityID, observation.payload)
		postgres.Exec(t, db, `INSERT INTO github_pr_state_event
			(app_id, installation_id, repository_id, pull_request_number, event, payload)
			VALUES ($1, $2, $3, 7, $4, $5)`,
			appID, installID, repositoryID, observation.event, observation.payload)
	}

	if err := migratetest.Through(t, schema, 59).Up(t.Context(), db); err != nil {
		t.Fatal("upgrade with legacy observation rows:", err)
	}
	assertApplied(t, db, 42)

	var state, action, storedHead, baseRef string
	if err := db.QueryRowContext(t.Context(), `SELECT pr_state, action, head_sha, base_ref
		FROM github_pr_state_current WHERE event = 'pull_request' AND entity_id = 7`).
		Scan(&state, &action, &storedHead, &baseRef); err != nil {
		t.Fatal("read backfilled lifecycle projection:", err)
	}
	if state != "CLOSED" || action != "closed" || storedHead != headSHA || baseRef != "main" {
		t.Fatalf("backfilled lifecycle projection = state %q, action %q, head %q, base %q",
			state, action, storedHead, baseRef)
	}

	var reviewerID int64
	var reviewState, storedCommit, reviewAction string
	if err := db.QueryRowContext(t.Context(), `SELECT reviewer_id, review_state, commit_sha, action
		FROM github_pr_state_current WHERE event = 'pull_request_review' AND entity_id = 7001`).
		Scan(&reviewerID, &reviewState, &storedCommit, &reviewAction); err != nil {
		t.Fatal("read backfilled review projection:", err)
	}
	if reviewerID != 41 || reviewState != "APPROVED" || storedCommit != commitSHA || reviewAction != "submitted" {
		t.Fatalf("backfilled review projection = reviewer %d, state %q, commit %q, action %q",
			reviewerID, reviewState, storedCommit, reviewAction)
	}
	var eventAction string
	if err := db.QueryRowContext(t.Context(), `SELECT action FROM github_pr_state_event
		WHERE event = 'pull_request_review'`).Scan(&eventAction); err != nil {
		t.Fatal("read backfilled event action:", err)
	}
	if eventAction != "submitted" {
		t.Fatalf("backfilled review event action = %q, want submitted", eventAction)
	}

	// An older binary names only the original columns. Generated projections must
	// follow its insert and update, while retaining the full replay payload.
	legacyLifecycle := strings.Replace(lifecycle, `"CLOSED"`, `"OPEN"`, 1)
	legacyLifecycle = strings.Replace(legacyLifecycle, `"closed"`, `"reopened"`, 1)
	postgres.Exec(t, db, `INSERT INTO github_pr_state_current
		(app_id, installation_id, repository_id, pull_request_number, event, entity_id, last_sequence, payload)
		VALUES ($1, $2, $3, 8, 'pull_request', 8, 0, $4)`,
		appID, installID, repositoryID, legacyLifecycle)
	var oldState, oldAction string
	if err := db.QueryRowContext(t.Context(), `SELECT pr_state, action FROM github_pr_state_current
		WHERE pull_request_number = 8 AND event = 'pull_request'`).Scan(&oldState, &oldAction); err != nil {
		t.Fatal("read legacy insert projection:", err)
	}
	if oldState != "OPEN" || oldAction != "reopened" {
		t.Fatalf("legacy insert projection = state %q, action %q", oldState, oldAction)
	}
	var legacyEventAction string
	if err := db.QueryRowContext(t.Context(), `INSERT INTO github_pr_state_event
		(app_id, installation_id, repository_id, pull_request_number, event, payload)
		VALUES ($1, $2, $3, 8, 'pull_request', $4) RETURNING action`,
		appID, installID, repositoryID, legacyLifecycle).Scan(&legacyEventAction); err != nil {
		t.Fatal("insert legacy event projection:", err)
	}
	if legacyEventAction != "reopened" {
		t.Fatalf("legacy event action = %q, want reopened", legacyEventAction)
	}
	merged := strings.Replace(legacyLifecycle, `"OPEN"`, `"MERGED"`, 1)
	postgres.Exec(t, db, `UPDATE github_pr_state_current SET payload = $1
		WHERE pull_request_number = 8 AND event = 'pull_request'`, merged)
	if err := db.QueryRowContext(t.Context(), `SELECT pr_state, action FROM github_pr_state_current
		WHERE pull_request_number = 8 AND event = 'pull_request'`).Scan(&oldState, &oldAction); err != nil {
		t.Fatal("read legacy update projection:", err)
	}
	if oldState != "MERGED" || oldAction != "reopened" {
		t.Fatalf("legacy update projection = state %q, action %q", oldState, oldAction)
	}

	if got := postgres.Count(t, db, `SELECT count(*) FROM github_pr_state_event
		WHERE event = 'pull_request_review' AND payload->>'body' = 'review' AND payload#>>'{reviewer,login}' = 'reviewer'`); got != 1 {
		t.Fatalf("review replay payload rows with body and login = %d, want one", got)
	}
}
