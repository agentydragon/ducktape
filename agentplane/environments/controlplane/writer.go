package controlplane

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/postgres"
)

const writerTimeout = 45 * time.Second

type writerGate struct {
	namespace string
	locks     *sql.DB
}

// A transaction-scoped lock excludes another pass on this key until drain
// or PostgreSQL session loss. A lock alone cannot fence a remote effect:
// child creates have persistent receipts, updates and deletes have object
// preconditions, and Runtime calls have durable incarnation fences.
func (g *writerGate) run(ctx context.Context, name string, work func(context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	drain, cancel := context.WithTimeout(context.WithoutCancel(ctx), writerTimeout)
	defer cancel()
	return postgres.Transaction(drain, g.locks, sql.TxOptions{}, func(tx *sql.Tx) error {
		var acquired bool
		if err := tx.QueryRowContext(drain, `SELECT pg_try_advisory_xact_lock(hashtextextended($1,0))`, recordstore.WriterKey(g.namespace, name)).Scan(&acquired); err != nil {
			return err
		}
		if !acquired {
			return fmt.Errorf("previous Sandbox pass still draining: %q", name)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return work(drain)
	})
}
