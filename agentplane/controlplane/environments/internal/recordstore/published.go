package recordstore

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/postgres"
)

// Set the search path on every connection, including Goose and LISTEN.
// Never fall back to the Dispatcher's public tables.
func scopedURL(raw, name string) (string, error) {
	u, err := url.Parse(postgres.DriverURL(raw))
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return "", fmt.Errorf("expected PostgreSQL URL")
	}
	q := u.Query()
	q.Set("search_path", name)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// PublishedURL resolves only a committed publication. Imports are never served.
func PublishedURL(ctx context.Context, db *sql.DB, raw string) (string, error) {
	published, err := sqlcdb.New(db).RecordsPublished(ctx)
	if err != nil || !published {
		return "", err
	}
	return scopedURL(raw, "environment_records")
}
