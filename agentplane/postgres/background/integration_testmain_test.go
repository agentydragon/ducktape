package background

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	// Both packages are named postgres.
	testpostgres "github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

var integrationDatabase *testpostgres.Database

// testTable is the fixture's migration table. Tests connect as runnerRole, which, like a service role, holds no
// privileges beyond its own tables.
const (
	testTable  = "test_background_migration"
	runnerRole = "test_background_runner"
)

func TestMain(m *testing.M) {
	os.Exit(testpostgres.RunIntegrationTestsWithCloneTemplate(m, func(ctx context.Context, db *sql.DB) error {
		if _, err := db.ExecContext(ctx, `
			CREATE TABLE test_item (id bigint PRIMARY KEY, value text NOT NULL, converted text);
			CREATE ROLE `+runnerRole+` LOGIN PASSWORD '`+runnerRole+`';
			GRANT SELECT, UPDATE ON test_item TO `+runnerRole); err != nil {
			return err
		}
		return postgres.Transaction(ctx, db, sql.TxOptions{}, func(tx *sql.Tx) error {
			if err := (Set{Table: testTable}).CreateTable(ctx, tx); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `GRANT SELECT, INSERT, UPDATE ON `+testTable+` TO `+runnerRole)
			return err
		})
	}, &integrationDatabase))
}

// clone returns a fresh copy of the fixture, opened as the administrator for setup and as runnerRole.
func clone(t *testing.T) (admin, runner *sql.DB) {
	t.Helper()
	dsn := integrationDatabase.Clone(t)
	target, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	target.User = url.UserPassword(runnerRole, runnerRole)
	return testpostgres.Open(t, dsn), testpostgres.Open(t, target.String())
}
