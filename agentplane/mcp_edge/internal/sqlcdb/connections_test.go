package sqlcdb

import (
	"os"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/mcp_edge/migrations"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

var database *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, migrations.Up, &database))
}

func TestMigratedConnectionPage(t *testing.T) {
	db := postgres.Open(t, database.Clone(t))
	ctx := t.Context()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()

	// Only this transaction can see the fixtures. A shared timestamp forces the UUID tie-break.
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	first, second, uid := uuid.UUID{1}, uuid.UUID{2}, uuid.New()
	if _, err := tx.ExecContext(ctx, `INSERT INTO external_connection
		(id, display_name, version, created_at, updated_at, bound_identity_name, bound_identity_uid)
		VALUES ($1, 'unbound', 1, $3, $3, NULL, NULL), ($2, 'bound', 1, $3, $3, 'agent', $4)`,
		first, second, at, uid); err != nil {
		t.Fatal(err)
	}

	q := New(db).WithTx(tx)
	page := ListConnectionsAfterParams{AfterTime: at, AfterID: uuid.Nil, PageSize: 1}
	rows, err := q.ListConnectionsAfter(ctx, page)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != first || rows[0].BoundIdentityName != nil || rows[0].BoundIdentityUID != nil {
		t.Fatalf("expected one unbound connection, got %+v", rows)
	}
	page.AfterID = rows[0].ID
	rows, err = q.ListConnectionsAfter(ctx, page)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != second || rows[0].BoundIdentityName == nil || *rows[0].BoundIdentityName != "agent" ||
		rows[0].BoundIdentityUID == nil || *rows[0].BoundIdentityUID != uid {
		t.Fatalf("expected one bound connection, got %+v", rows)
	}
}
