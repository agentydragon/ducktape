package migrations

import (
	"database/sql"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notifications/model"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

var integrationDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, postgres.NoMigrations, &integrationDatabase))
}

func cloneDatabase(t *testing.T) *sql.DB {
	t.Helper()
	db := postgres.Open(t, integrationDatabase.Clone(t))
	db.SetMaxOpenConns(4)
	return db
}

// seedHistoricalSubscription inserts an Action watch as releases before migration 53 wrote it, including
// the legacy columns that the schemas of those releases require.
func seedHistoricalSubscription(t *testing.T, db *sql.DB) uuid.UUID {
	t.Helper()
	id := uuid.New()
	postgres.Exec(t, db, `INSERT INTO subscription
		(id, session_id, idempotency_key, version, cancelled, expires_at, generation, actions_after_sequence,
		 creation_proto, source_provider, owner_identity_name, owner_identity_uid)
		VALUES ($1, $2, $3, 1, false, now() + interval '1 day', 0, 0, 'fixture', 'actions', 'owner', 'uid')`,
		id, "dispatcher:"+id.String(), id.String())
	return id
}

func TestFreshBaselineSupportsNotificationStore(t *testing.T) {
	db := cloneDatabase(t)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	owner := subscriptionstore.Owner{Identity: model.Identity{Name: "baseline-identity", UID: "baseline-identity-uid"}}
	id := uuid.New()
	if err := subscriptionstore.New(db, transaction.New(db)).Follow(t.Context(), id, owner,
		sourceadapter.WrapActionsSource(model.ActionsSource{RequestID: uuid.New()}), sourceadapter.ActionsAuthorization{},
		time.Now().Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var owned int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM subscription WHERE id = $1
		AND owner_identity_name = $2 AND owner_identity_uid = $3`,
		id, owner.Identity.Name, owner.Identity.UID).Scan(&owned); err != nil || owned != 1 {
		t.Fatalf("fresh owned subscription rows = %d, error %v", owned, err)
	}
	assertApplied(t, db, 36)
	assertApplied(t, db, 38)
	assertApplied(t, db, 39)
	assertApplied(t, db, 40)
	assertApplied(t, db, 41)
	if err := migratetest.Through(t, schema, 36).Up(t.Context(), db); err != nil {
		t.Fatal("startup of older binary:", err)
	}
	if err := Up(t.Context(), db); err != nil {
		t.Fatal("second startup:", err)
	}
}

func TestCommitObservationMigrationBackfillsAndSupportsOldWriters(t *testing.T) {
	db := cloneDatabase(t)
	migratetest.UpTo(t, db, schema, 40)
	postgres.Exec(t, db, `INSERT INTO github_repository (repository_id, full_name) VALUES (7001, 'owner/commit-observations')`)

	const sha = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	checkPayload := `{"repositoryId":7001,"headSha":"` + sha + `","id":11,"checkAppId":701,"name":"build","status":"completed","conclusion":"success","detailsUrl":"https://checks.example/11","observedAt":"2026-12-12T10:00:00Z"}`
	statusPayload := `{"repositoryId":7001,"headSha":"` + sha + `","id":12,"name":"ci/unit","status":"success","targetUrl":"https://statuses.example/12","observedAt":"2026-12-12T10:01:00Z"}`
	missingAppPayload := `{"repositoryId":7001,"headSha":"` + sha + `","id":13,"name":"external","status":"in_progress","observedAt":"2026-12-12T10:02:00Z"}`
	postgres.Exec(t, db, `INSERT INTO github_commit_current
		(app_id, installation_id, repository_id, head_sha, event, entity_key, last_sequence, payload)
		VALUES (1, 2, 7001, $1, 'check_run', '11', 1, $2),
			(1, 2, 7001, $1, 'status', 'ci/unit', 2, $3),
			(1, 2, 7001, $1, 'check_run', '13', 3, $4)`, sha, checkPayload, statusPayload, missingAppPayload)
	postgres.Exec(t, db, `INSERT INTO github_commit_event
		(app_id, installation_id, repository_id, head_sha, event, payload)
		VALUES (1, 2, 7001, $1, 'check_run', $2), (1, 2, 7001, $1, 'status', $3)`, sha, checkPayload, statusPayload)

	// Compare against the bytes actually stored by the old schema, which normalizes JSON.
	var storedCheck string
	if err := db.QueryRowContext(t.Context(), `SELECT payload::text FROM github_commit_current
		WHERE entity_key = '11'`).Scan(&storedCheck); err != nil {
		t.Fatal(err)
	}
	if err := migratetest.Through(t, schema, 59).Up(t.Context(), db); err != nil {
		t.Fatal("upgrade to typed commit observations:", err)
	}

	var providerID int64
	var appID sql.NullInt64
	var name, status, conclusion sql.NullString
	var observedAt time.Time
	if err := db.QueryRowContext(t.Context(), `SELECT provider_id, check_app_id, check_name, check_status, check_conclusion, observed_at
		FROM github_commit_current WHERE event = 'check_run' AND entity_key = '11'`).Scan(
		&providerID, &appID, &name, &status, &conclusion, &observedAt); err != nil {
		t.Fatal("read backfilled check run:", err)
	}
	if providerID != 11 || !appID.Valid || appID.Int64 != 701 || name.String != "build" || status.String != "completed" ||
		conclusion.String != "success" || !observedAt.Equal(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("backfilled check run = id %d app %v name %q status %q conclusion %q observed %s", providerID, appID, name.String, status.String, conclusion.String, observedAt)
	}
	if err := db.QueryRowContext(t.Context(), `SELECT check_app_id FROM github_commit_current WHERE event = 'check_run' AND entity_key = '13'`).Scan(&appID); err != nil {
		t.Fatal("read backfilled check without an App ID:", err)
	}
	if appID.Valid {
		t.Fatalf("missing legacy App ID backfilled as %d", appID.Int64)
	}
	var contextKey, commitState string
	if err := db.QueryRowContext(t.Context(), `SELECT entity_key, commit_state FROM github_commit_current WHERE event = 'status'`).Scan(&contextKey, &commitState); err != nil {
		t.Fatal("read backfilled commit status:", err)
	}
	if contextKey != "ci/unit" || commitState != "success" {
		t.Fatalf("backfilled commit status = %q/%q, want context key ci/unit and success", contextKey, commitState)
	}
	if got := postgres.Count(t, db, `SELECT count(*) FROM github_commit_event WHERE event = 'check_run' AND check_status = 'completed'`); got != 1 {
		t.Fatalf("backfilled completed event projections = %d, want one", got)
	}
	if got := postgres.Count(t, db, `SELECT count(*) FROM github_commit_current WHERE entity_key = '11' AND payload::text = $1`, storedCheck); got != 1 {
		t.Fatalf("migration changed opaque check-run payload count to %d", got)
	}

	// An older binary writes only payload. The trigger projects both inserts and later payload updates.
	oldWriterPayload := `{"repositoryId":7001,"headSha":"` + sha + `","id":14,"appId":702,"name":"old-writer","status":"completed","conclusion":"failure","observedAt":"2026-12-12T10:03:00Z"}`
	postgres.Exec(t, db, `INSERT INTO github_commit_event (app_id, installation_id, repository_id, head_sha, event, payload)
		VALUES (1, 2, 7001, $1, 'check_run', $2)`, sha, oldWriterPayload)
	postgres.Exec(t, db, `INSERT INTO github_commit_current
		(app_id, installation_id, repository_id, head_sha, event, entity_key, last_sequence, payload)
		VALUES (1, 2, 7001, $1, 'check_run', '14', 4, $2)`, sha, oldWriterPayload)
	if got := postgres.Count(t, db, `SELECT count(*) FROM github_commit_current
		WHERE entity_key = '14' AND provider_id = 14 AND check_app_id = 702 AND check_status = 'completed' AND check_conclusion = 'failure'`); got != 1 {
		t.Fatalf("old-writer insert projection rows = %d, want one", got)
	}
	if got := postgres.Count(t, db, `SELECT count(*) FROM github_commit_event WHERE event = 'check_run' AND check_status = 'completed'`); got != 2 {
		t.Fatalf("old-writer event projection rows = %d, want two", got)
	}
	// Updating typed metadata must preserve escapes that JSONB cannot store.
	updated := strings.Replace(oldWriterPayload, `"appId":702`, `"checkAppId":703,"extra":"\u0000\ud800"`, 1)
	postgres.Exec(t, db, `UPDATE github_commit_current SET payload = github_legacy_projection($1::json),
		payload_json = $1::json, check_name_bytes = convert_to(check_name, 'UTF8') WHERE entity_key = '14'`, updated)
	if got := postgres.Count(t, db, `SELECT count(*) FROM github_commit_current
		WHERE entity_key = '14' AND check_app_id = 703 AND payload_json::text = $1`, updated); got != 1 {
		t.Fatalf("dual-write projection rows = %d", got)
	}
	postgres.Exec(t, db, "CALL github_copy_documents()")
	if got := postgres.Count(t, db, `SELECT count(*) FROM github_commit_current WHERE entity_key = '14'
		AND payload_json::text = $1`, updated); got != 1 {
		t.Fatal("backfill overwrote an opaque observation")
	}
	// A replica still on the previous version supersedes the current observation.
	postgres.Exec(t, db, `UPDATE github_commit_current SET payload = $1 WHERE entity_key = '14'`, oldWriterPayload)
	if got := postgres.Count(t, db, `SELECT count(*) FROM github_commit_current WHERE entity_key = '14'
		AND check_app_id = 702 AND payload_json IS NULL AND check_name_bytes IS NULL`); got != 1 {
		t.Fatal("legacy update left a stale observation")
	}
	postgres.Exec(t, db, "CALL github_copy_documents()")
	if got := postgres.Count(t, db, `SELECT count(*) FROM github_commit_current WHERE entity_key = '14'
		AND payload_json::text = payload::text AND check_name_bytes = convert_to(check_name, 'UTF8')`); got != 1 {
		t.Fatal("retry missed the legacy update")
	}
}

func TestBaselineRejectsUnknownObjectsOnFreshHistory(t *testing.T) {
	db := cloneDatabase(t)
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE retained_user_data (id int)`); err != nil {
		t.Fatal(err)
	}
	err := Up(t.Context(), db)
	if err == nil || !strings.Contains(err.Error(), "unrecognized objects") {
		t.Fatalf("Up error = %v", err)
	}
	var count int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM retained_user_data`).Scan(&count); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentUpSerializesFreshBaseline(t *testing.T) {
	db := cloneDatabase(t)
	start := make(chan struct{})
	errors := make(chan error, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); <-start; errors <- Up(t.Context(), db) }()
	}
	close(start)
	wg.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal(err)
		}
	}
	assertApplied(t, db, 36)
}

type gooseRow struct {
	id      int64
	version int64
	applied bool
	stamp   time.Time
}

func readHistory(t *testing.T, db *sql.DB) []gooseRow {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `SELECT id, version_id, is_applied, tstamp FROM notification_service_goose_version ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var result []gooseRow
	for rows.Next() {
		var row gooseRow
		if err := rows.Scan(&row.id, &row.version, &row.applied, &row.stamp); err != nil {
			t.Fatal(err)
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}

func assertApplied(t *testing.T, db *sql.DB, version int64) {
	t.Helper()
	for _, row := range readHistory(t, db) {
		if row.version == version && row.applied {
			return
		}
	}
	t.Fatalf("Goose version %d is not applied", version)
}

func version35Database(t *testing.T) *sql.DB {
	t.Helper()
	db := cloneDatabase(t)
	// Reconstruct the predecessor from the baseline alone, without later migrations or ledger entries.
	migratetest.UpTo(t, db, schema, 36)
	postgres.Exec(t, db, `DROP TABLE github_branch_subscription_checkpoint, github_branch_observation;
		DROP SEQUENCE github_branch_observation_version;
		UPDATE notification_service_goose_version SET version_id=35 WHERE version_id=36`)
	return db
}

func TestBaselineRejectsIncompleteVersion35(t *testing.T) {
	db := version35Database(t)
	subscription := seedHistoricalSubscription(t, db)
	postgres.Exec(t, db, `DROP INDEX ix_github_delivery_match_event_fanout`)
	before := readHistory(t, db)
	if err := Up(t.Context(), db); err == nil || !strings.Contains(err.Error(), "Incomplete Notifications v35 schema") {
		t.Fatalf("Up error = %v", err)
	}
	if after := readHistory(t, db); !slices.Equal(before, after) {
		t.Fatalf("Goose history changed from %v to %v", before, after)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM subscription WHERE id = $1`, subscription) != 1 {
		t.Fatal("lost existing subscription")
	}
	if postgres.Count(t, db, `SELECT count(*) FROM pg_class WHERE relnamespace = current_schema()::regnamespace
		AND relname IN ('github_branch_subscription_checkpoint', 'github_branch_observation', 'github_branch_observation_version')`) != 0 {
		t.Fatal("branch observation objects created on incomplete schema")
	}
}

func TestBaselineAddsBranchObservationsToVersion35(t *testing.T) {
	db := version35Database(t)
	subscription := seedHistoricalSubscription(t, db)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	assertApplied(t, db, 35)
	assertApplied(t, db, 36)
	assertApplied(t, db, 37)
	if postgres.Count(t, db, `SELECT count(*) FROM pg_index
		WHERE indexrelid = 'ix_delivery_raw_expiry'::regclass AND indisvalid AND indisready`) != 1 {
		t.Fatal("raw body expiry index is not usable after upgrade")
	}
	postgres.Exec(t, db, `INSERT INTO github_branch_subscription_checkpoint(subscription_id,version)
		VALUES ($1,nextval('github_branch_observation_version'))`, subscription)
	if postgres.Count(t, db, `SELECT count(*) FROM github_branch_observation`) != 0 {
		t.Fatal("unexpected observation after upgrade")
	}
}

func TestCommitObservationBackfillResumesAfterFailedBatch(t *testing.T) {
	db := cloneDatabase(t)
	migratetest.UpTo(t, db, schema, 40)
	postgres.Exec(t, db, "INSERT INTO github_repository (repository_id, full_name) VALUES (1, 'owner/restart')")
	// Sort the malformed timestamp into the second batch. The first batch must
	// commit independently, without marking the migration as applied.
	postgres.Exec(t, db, `INSERT INTO github_commit_current
		(app_id, installation_id, repository_id, head_sha, event, entity_key, last_sequence, payload)
		SELECT 1, 2, 1, repeat('a', 40), 'check_run', i::text, i,
			jsonb_build_object('id', i, 'name', 'ci', 'status', 'completed',
				'observedAt', CASE WHEN i = 1600 THEN 'invalid' ELSE '2026-12-12T10:00:00Z' END)
		FROM generate_series(1000, 1600) i`)
	postgres.Exec(t, db, `INSERT INTO github_commit_event
		(app_id, installation_id, repository_id, head_sha, event, payload)
		SELECT app_id, installation_id, repository_id, head_sha, event, payload FROM github_commit_current`)
	if err := migratetest.Through(t, schema, 59).Up(t.Context(), db); err == nil {
		t.Fatal("migration accepted a malformed observation time")
	}
	if got := postgres.Count(t, db, "SELECT count(*) FROM github_commit_current WHERE provider_id IS NOT NULL"); got != 500 {
		t.Fatalf("committed %d current rows before interruption, want 500", got)
	}
	postgres.Exec(t, db, `UPDATE github_commit_current SET payload = jsonb_set(payload, '{observedAt}', '"2026-12-12T10:00:00Z"')
		WHERE entity_key = '1600'`)
	if err := migratetest.Through(t, schema, 59).Up(t.Context(), db); err != nil {
		t.Fatal("resume commit observation migration:", err)
	}
	assertApplied(t, db, 41)
	for _, query := range []string{
		"SELECT count(*) FROM github_commit_current WHERE provider_id = entity_key::bigint AND observed_at IS NOT NULL",
		"SELECT count(*) FROM github_commit_event WHERE check_status = 'completed'",
	} {
		if got := postgres.Count(t, db, query); got != 601 {
			t.Fatalf("%s returned %d, want 601", query, got)
		}
	}
}

func TestSubjectRevisionsDuringRepositoryCutover(t *testing.T) {
	db := cloneDatabase(t)
	migratetest.UpTo(t, db, schema, 45)
	postgres.Exec(t, db, `INSERT INTO github_repository (repository_id, full_name) VALUES (1, 'owner/repo'), (2, 'fork/repo')`)
	postgres.Exec(t, db, `INSERT INTO github_subject (repository_id, kind, subject_key, generation)
		VALUES (1, 'pull_request', '7', 0), (2, 'branch', 'main', 0)`)
	const oldInsert = `INSERT INTO github_subject_revision (repository_id, kind, subject_key, head_repository_id, sha)
		VALUES (1, 'pull_request', '7', 1, $1), (1, 'pull_request', '7', 2, $1), (2, 'branch', 'main', 2, $1)
		ON CONFLICT DO NOTHING`
	postgres.Exec(t, db, oldInsert, strings.Repeat("a", 40))
	id := seedPullRequestWatch(t, db)
	postgres.Exec(t, db, `INSERT INTO github_commit_subscription_snapshot
		(subscription_id, app_id, installation_id, repository_id, event, sequence, payload)
		VALUES ($1, 1, 2, 1, 'status', 1, '{}'), ($1, 1, 3, 2, 'status', 2, '{}')`, id)

	migratetest.UpTo(t, db, schema, 46)
	if got := postgres.Count(t, db, `SELECT count(*) FROM github_commit_subscription_snapshot`); got != 1 {
		t.Fatalf("retained %d snapshots, want only the PR repository", got)
	}
	if got := postgres.Count(t, db, `SELECT count(*) FROM github_commit_subscription_snapshot WHERE repository_id = 1`); got != 1 {
		t.Fatal("lost the PR repository snapshot")
	}
	postgres.Exec(t, db, oldInsert, strings.Repeat("b", 40))
	const insert = `INSERT INTO github_subject_revision (repository_id, kind, subject_key, sha)
		VALUES (1, 'pull_request', '7', $1) ON CONFLICT DO NOTHING`
	postgres.Exec(t, db, insert, strings.Repeat("c", 40))
	if got := postgres.Count(t, db, `SELECT count(*) FROM github_subject_revision WHERE head_repository_id <> repository_id`); got != 0 {
		t.Fatalf("found %d cross-repository links during rollout", got)
	}
	if got := postgres.Count(t, db, `SELECT count(*) FROM github_subject_revision WHERE head_repository_id = 1`); got != 3 {
		t.Fatalf("old reader sees %d revisions, want all three PR commits", got)
	}
	if got := postgres.Count(t, db, `SELECT count(*) FROM github_subject_revision WHERE repository_id = 2`); got != 2 {
		t.Fatalf("direct branch retained %d commits, want two", got)
	}

	// Simulate a late commit by a subscription that read the links before migration 46.
	postgres.Exec(t, db, `INSERT INTO github_commit_subscription_snapshot
		(subscription_id, app_id, installation_id, repository_id, event, sequence, payload)
		VALUES ($1, 1, 3, 2, 'status', 3, '{}')`, id)
	migratetest.UpTo(t, db, schema, 47)
	if got := postgres.Count(t, db, `SELECT count(*) FROM github_commit_subscription_snapshot WHERE repository_id = 2`); got != 0 {
		t.Fatalf("retained %d late cross-repository snapshots", got)
	}
	if err := migratetest.Through(t, schema, 46).Up(t.Context(), db); err != nil {
		t.Fatal("restart previous image after cutover:", err)
	}
	postgres.Exec(t, db, insert, strings.Repeat("c", 40))
	postgres.Exec(t, db, insert, strings.Repeat("d", 40))
	if got := postgres.Count(t, db, `SELECT count(*) FROM github_subject_revision WHERE repository_id = 1`); got != 4 {
		t.Fatalf("retained %d PR commits, want four distinct revisions", got)
	}
	if got := postgres.Count(t, db, `SELECT count(*) FROM github_subject_revision WHERE repository_id = 2`); got != 2 {
		t.Fatalf("direct branch retained %d commits after cutover, want two", got)
	}
}

func TestCommentRepairMigrationPreservesSubscriptionsAndOpaqueFeedback(t *testing.T) {
	db := cloneDatabase(t)
	migratetest.UpTo(t, db, schema, 47)
	old := seedHistoricalSubscription(t, db)
	migratetest.UpTo(t, db, schema, 48)
	if err := migratetest.Through(t, schema, 47).Up(t.Context(), db); err != nil {
		t.Fatal("previous binary startup:", err)
	}
	current := seedHistoricalSubscription(t, db)
	if got := postgres.Count(t, db, `SELECT count(*) FROM subscription WHERE id IN ($1,$2) AND github_comments_since IS NOT NULL`, old, current); got != 2 {
		t.Fatalf("subscriptions with repair boundaries = %d, want 2", got)
	}
	postgres.Exec(t, db, `INSERT INTO github_repository (repository_id,full_name) VALUES (1,'owner/repo')`)
	const payload = `{"body":"\u0000\ud800"}`
	postgres.Exec(t, db, `INSERT INTO github_comment_event
        (app_id, installation_id, repository_id, pull_request_number, event, comment_id, updated_at, body_digest, payload)
        VALUES (1,2,1,7,'issue_comment',10,now(),'digest',$1::json)`, payload)
	var stored string
	if err := db.QueryRowContext(t.Context(), `SELECT payload::text FROM github_comment_event`).Scan(&stored); err != nil || stored != payload {
		t.Fatalf("opaque comment payload = %q, error = %v", stored, err)
	}
}

func seedPullRequestWatch(t *testing.T, db *sql.DB) uuid.UUID {
	t.Helper()
	postgres.Exec(t, db, `INSERT INTO github_installation (app_id, installation_id, generation) VALUES (1, 2, 0)`)
	postgres.Exec(t, db, `INSERT INTO github_repository_access (app_id, installation_id, repository_id, generation)
		VALUES (1, 2, 1, 0)`)
	id := uuid.New()
	postgres.Exec(t, db, `INSERT INTO subscription
		(id, idempotency_key, version, cancelled, expires_at, generation, github_start_position,
		 github_app_id, github_installation_id, github_repository_id, github_subject_kind, github_subject_key,
		 creation_proto, source_provider, session_id, owner_identity_name, owner_identity_uid)
		VALUES ($1, 'follow', 1, false, now() + interval '1 day', 0, 0, 1, 2, 1, 'pull_request', '7',
		 'fixture', 'github', 'session', 'owner', 'uid')`, id)
	return id
}

func TestCommentActivationSkipsMixedWriterHistory(t *testing.T) {
	db := cloneDatabase(t)
	migratetest.UpTo(t, db, schema, 48)
	postgres.Exec(t, db, `INSERT INTO github_repository (repository_id, full_name) VALUES (1, 'owner/repo')`)
	postgres.Exec(t, db, `INSERT INTO github_subject (repository_id, kind, subject_key, generation)
        VALUES (1, 'pull_request', '7', 0)`)
	id := seedPullRequestWatch(t, db)
	postgres.Exec(t, db, `UPDATE subscription SET github_comments_since = '2020-01-01', github_start_position = 42 WHERE id=$1`, id)
	migratetest.UpTo(t, db, schema, 49)
	if err := migratetest.Through(t, schema, 48).Up(t.Context(), db); err != nil {
		t.Fatal("reader from the previous release:", err)
	}
	if got := postgres.Count(t, db, `SELECT count(*) FROM subscription WHERE id=$1 AND github_start_position=42
        AND github_comments_since > '2020-01-01' AND github_comments_since <= now()`, id); got != 1 {
		t.Fatal("activation must advance the comment boundary and preserve the raw delivery cursor")
	}
}

func TestDocumentCopyResumesWithoutRestoringExpiredBodies(t *testing.T) {
	db := cloneDatabase(t)
	migratetest.UpTo(t, db, schema, 56)
	postgres.Exec(t, db, `INSERT INTO github_delivery
		(app_id, delivery_id, installation_id, event, digest, payload, fact)
		SELECT 1, gen_random_uuid(), 2, 'check_run', 'original',
			CASE WHEN i % 2 = 0 THEN jsonb_build_object('id', i) END, jsonb_build_object('id', i)
		FROM generate_series(1, 601) i`)
	postgres.Exec(t, db, "CREATE SEQUENCE stop_copy MAXVALUE 500")
	postgres.Exec(t, db, `CREATE FUNCTION interrupt_copy() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN PERFORM nextval('stop_copy'); RETURN NEW; END $$`)
	postgres.Exec(t, db, `CREATE TRIGGER interrupt_copy BEFORE UPDATE ON github_delivery
		FOR EACH ROW EXECUTE FUNCTION interrupt_copy()`)
	if err := migratetest.Through(t, schema, 59).Up(t.Context(), db); err != nil {
		t.Fatal("startup must not backfill", err)
	}
	if _, err := db.ExecContext(t.Context(), "CALL github_copy_documents()"); err == nil || !strings.Contains(err.Error(), "stop_copy") {
		t.Fatalf("expected interruption during second batch, got %v", err)
	}
	if n := postgres.Count(t, db, "SELECT count(*) FROM github_delivery WHERE fact_json IS NOT NULL"); n != 500 {
		t.Fatalf("copied %d receipts before interruption", n)
	}
	postgres.Exec(t, db, "DROP TRIGGER interrupt_copy ON github_delivery")
	// Expire a retained body between retries, just as maintenance does.
	postgres.Exec(t, db, "UPDATE github_delivery SET payload = NULL, raw_body = NULL WHERE position = 600")
	postgres.Exec(t, db, "CALL github_copy_documents()")
	if n := postgres.Count(t, db, `SELECT count(*) FROM github_delivery
		WHERE digest = 'original' AND (fact_json->>'id')::int = position
			AND (raw_body IS NULL) = (position % 2 = 1 OR position = 600)
			AND (raw_body IS NULL OR raw_body = convert_to(fact_json::text, 'UTF8'))`); n != 601 {
		t.Fatalf("preserved %d of 601 receipts", n)
	}
}

func TestDocumentReaderCutoverRequiresBackfillAndSupportsRollingWrites(t *testing.T) {
	db := cloneDatabase(t)
	migratetest.UpTo(t, db, schema, 59)
	postgres.Exec(t, db, `INSERT INTO github_delivery
		(app_id, delivery_id, installation_id, event, digest, payload, fact)
		VALUES (1, gen_random_uuid(), 2, 'push', 'legacy', '{}', '{}')`)
	if err := migratetest.Through(t, schema, 62).Up(t.Context(), db); err == nil || !strings.Contains(err.Error(), "document_present") {
		t.Fatalf("expected missing receipt to block cutover, got %v", err)
	}
	postgres.Exec(t, db, "CALL github_copy_documents()")
	if err := migratetest.Through(t, schema, 62).Up(t.Context(), db); err != nil {
		t.Fatal("cutover after copy:", err)
	}
	postgres.Exec(t, db, "UPDATE github_delivery SET raw_body = NULL WHERE digest = 'legacy'")
	postgres.Exec(t, db, "CALL github_copy_documents()")
	if n := postgres.Count(t, db, `SELECT count(*) FROM github_delivery
		WHERE payload IS NULL AND raw_body IS NULL AND fact_json IS NOT NULL`); n != 1 {
		t.Fatal("expiry left a legacy body or backfill resurrected it")
	}

	const opaque = `{"action":"created","body":"a\u0000b\ud800"}`
	postgres.Exec(t, db, `INSERT INTO github_delivery
		(app_id, delivery_id, installation_id, event, digest, fact, fact_json)
		VALUES (1, gen_random_uuid(), 2, 'issue_comment', 'dual', github_legacy_projection($1::json), $1::json)`, opaque)
	postgres.Exec(t, db, `INSERT INTO github_delivery
		(app_id, delivery_id, installation_id, event, digest, fact_json)
		VALUES (1, gen_random_uuid(), 2, 'issue_comment', 'new', $1)`, opaque)
	if n := postgres.Count(t, db, `SELECT count(*) FROM github_delivery
		WHERE fact_json::text = $1 AND fact->>'body' = 'ab'`, opaque); n != 2 {
		t.Fatal("old and new readers disagree on rolling writes")
	}
}

func TestDocumentCleanupPreservesRollingProjections(t *testing.T) {
	db := cloneDatabase(t)
	migratetest.UpTo(t, db, schema, 62)
	postgres.Exec(t, db, `INSERT INTO github_repository (repository_id, full_name) VALUES (3, 'owner/repo')`)
	const review = `{"action":"submitted","reviewer":{"id":41},"state":"APPROVED","commitSha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","body":"a\u0000b\ud800"}`
	postgres.Exec(t, db, `INSERT INTO github_pr_state_current
		(app_id, installation_id, repository_id, pull_request_number, event, entity_id, last_sequence, payload_json)
		VALUES (1, 2, 3, 7, 'pull_request_review', 41, 1, $1)`, review)
	postgres.Exec(t, db, `INSERT INTO github_pr_state_event
		(app_id, installation_id, repository_id, pull_request_number, event, payload_json)
		VALUES (1, 2, 3, 7, 'pull_request_review', $1)`, review)

	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if n := postgres.Count(t, db, `SELECT count(*) FROM github_pr_state_current
		WHERE payload_json::text = $1 AND reviewer_id = 41 AND review_state = 'APPROVED'`, review); n != 1 {
		t.Fatal("cleanup lost the stored review or its projection")
	}
	updated := strings.Replace(review, "APPROVED", "DISMISSED", 1)
	postgres.Exec(t, db, "UPDATE github_pr_state_current SET payload_json = $1", updated)
	postgres.Exec(t, db, `INSERT INTO github_pr_state_event
		(app_id, installation_id, repository_id, pull_request_number, event, payload_json)
		VALUES (1, 2, 3, 7, 'pull_request_review', $1)`, updated)
	if n := postgres.Count(t, db, `SELECT count(*) FROM github_pr_state_current
		WHERE payload_json::text = $1 AND reviewer_id = 41 AND review_state = 'DISMISSED'`, updated); n != 1 {
		t.Fatal("version 62 update did not refresh the review projection")
	}
	if n := postgres.Count(t, db, `SELECT count(*) FROM github_pr_state_event
		WHERE action = 'submitted' AND payload_json::text IN ($1, $2)`, review, updated); n != 2 {
		t.Fatal("event projection or opaque replay data lost across cleanup")
	}
}
