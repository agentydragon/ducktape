package migrations

import (
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	"github.com/google/uuid"
)

func TestLegacyGitHubFactMigrationKeepsReceiptAndBody(t *testing.T) {
	db := cloneDatabase(t)
	resetSchema(t, db)
	migratetest.UpTo(t, db, schema, 32)

	const repositoryID = int64(44)
	deliveryID := uuid.New()
	payload := `{"issue":{"number":7},"body":"retained legacy body"}`
	if _, err := db.ExecContext(t.Context(), `INSERT INTO github_repository (repository_id, full_name) VALUES ($1, 'owner/repo')`, repositoryID); err != nil {
		t.Fatal("seed repository:", err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO github_subject (repository_id, kind, subject_key, generation)
		VALUES ($1, 'pull_request', '7', 0)`, repositoryID); err != nil {
		t.Fatal("seed subject:", err)
	}
	var position int64
	if err := db.QueryRowContext(t.Context(), `INSERT INTO github_delivery
		(app_id, delivery_id, installation_id, repository_id, event, action, digest, payload, fact)
		VALUES (42, $1, 43, $2, 'issue_comment', 'created', decode('aabb', 'hex'), $3::jsonb, NULL)
		RETURNING "position"`, deliveryID, repositoryID, payload).Scan(&position); err != nil {
		t.Fatal("seed legacy receipt:", err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO github_delivery_subject
		(delivery_position, repository_id, kind, subject_key) VALUES ($1, $2, 'pull_request', '7')`, position, repositoryID); err != nil {
		t.Fatal("seed receipt subject link:", err)
	}

	if err := Up(t.Context(), db); err != nil {
		t.Fatal("apply legacy-fact migration:", err)
	}
	var marked, bodyPreserved, digestPreserved bool
	if err := db.QueryRowContext(t.Context(), `SELECT fact = 'null'::jsonb, payload = $2::jsonb,
		digest = decode('aabb', 'hex') FROM github_delivery WHERE "position" = $1`, position, payload).
		Scan(&marked, &bodyPreserved, &digestPreserved); err != nil {
		t.Fatal("read migrated receipt:", err)
	}
	if !marked || !bodyPreserved || !digestPreserved {
		t.Fatalf("legacy receipt after migration: null marker=%t body preserved=%t digest preserved=%t",
			marked, bodyPreserved, digestPreserved)
	}
	var links int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM github_delivery_subject WHERE delivery_position = $1`, position).Scan(&links); err != nil {
		t.Fatal("read receipt subject links:", err)
	}
	if links != 1 {
		t.Fatalf("receipt subject links = %d, want 1", links)
	}

	_, err := db.ExecContext(t.Context(), `INSERT INTO github_delivery
		(app_id, delivery_id, installation_id, event, digest, payload)
		VALUES (42, $1, 43, 'issue_comment', decode('ccdd', 'hex'), '{}'::jsonb)`, uuid.New())
	if err == nil || !strings.Contains(err.Error(), "fact") {
		t.Fatalf("insert from a pre-fact writer error = %v, want NOT NULL violation on fact", err)
	}
}
