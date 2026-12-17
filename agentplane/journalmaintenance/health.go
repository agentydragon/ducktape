package journalmaintenance

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"net/url"
	"strings"
	"time"

	_ "github.com/lib/pq"
)

// HealthSQL runs on the staging primary for both guard publishers.
//
//go:embed health.sql
var HealthSQL string

// Bind the psql variables in the same statement for the in-cluster monitor.
var monitorSQL = strings.NewReplacer(":'observed_at'", "$1", ":'free_bytes'", "$2", ":'archive_free_bytes'", "$3").Replace(HealthSQL)

func monitorDB(uri string) (*sql.DB, error) {
	u, err := url.Parse(uri)
	if err != nil || (u.Scheme != "postgresql" && u.Scheme != "postgres") || u.Host == "" ||
		u.User.Username() != "http_body_monitor" || u.Path != "/postgres" {
		return nil, errors.New("expected the journal monitor database URL")
	}
	q := u.Query()
	q.Set("application_name", "journal-maintenance-monitor")
	q.Set("connect_timeout", "5")
	q.Set("options", "-c default_transaction_read_only=on -c statement_timeout=5000")
	u.RawQuery = q.Encode()
	db, err := sql.Open("postgres", u.String())
	if err != nil {
		return nil, errors.New("invalid journal monitor database configuration")
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func primaryHealth(ctx context.Context, db *sql.DB, started time.Time, free, archiveFree int64) ([]byte, error) {
	var raw []byte
	err := db.QueryRowContext(ctx, monitorSQL, started, free, archiveFree).Scan(&raw)
	return raw, err
}
