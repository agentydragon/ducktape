package sqlcdb

import (
	"context"
	"database/sql"

	"github.com/agentydragon/ducktape/agentplane/postgres"
)

// Tx keeps OAuth, connection changes and notifications on one transaction.
type Tx struct {
	*Queries
	tx *sql.Tx
}

func (q *Queries) Bind(tx *sql.Tx) Tx {
	return Tx{Queries: q.WithTx(tx), tx: tx}
}

func (t Tx) Notify(ctx context.Context, channel string) error {
	return postgres.Notify(ctx, t.tx, channel, "")
}
