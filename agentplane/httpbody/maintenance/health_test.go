package maintenance

import (
	"database/sql"
	_ "embed"
	"encoding/json"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	_ "github.com/lib/pq"
)

//go:embed health.sql
var healthSQL string

func TestHealthWithoutReplicationOrArchiving(t *testing.T) {
	ctx := t.Context()
	fixture, err := postgres.Start(ctx, postgres.NoMigrations)
	if err != nil {
		t.Fatal(err)
	}
	defer fixture.Close()
	db, err := sql.Open("postgres", fixture.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Supply the three operator measurements as parameters in place of psql.
	query := strings.NewReplacer(":'observed_at'", "$1", ":'free_bytes'", "$2", ":'archive_free_bytes'", "$3").Replace(healthSQL)
	var raw []byte
	if err := db.QueryRowContext(ctx, query, "2026-12-13T19:25:41Z", 50<<30, 9<<30).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var s sample
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	if s.UpdatedAt.IsZero() || s.Free == nil || *s.Free != 50<<30 || s.ArchiveFree == nil || *s.ArchiveFree != 9<<30 ||
		s.Pending == nil || *s.Pending != 0 || s.SlotsOK || s.ArchiveOK || s.Lag != nil || s.Retained != nil {
		t.Fatalf("unexpected guard sample: %s", raw)
	}
}
