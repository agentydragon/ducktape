package controlplane

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/prometheus/client_golang/prometheus"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
)

const writerTimeout = 45 * time.Second

var lastPass = prometheus.NewGauge(prometheus.GaugeOpts{Name: "agentplane_sandbox_last_success_timestamp_seconds", Help: "Unix time of the last successful Sandbox reconciliation on this replica."})

func init() {
	metrics.Registry.MustRegister(lastPass)
}

type writerGate struct {
	namespace string
	leader    func(context.Context) error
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
	err := postgres.Transaction(drain, g.locks, sql.TxOptions{}, func(tx *sql.Tx) error {
		var acquired bool
		if err := tx.QueryRowContext(drain, `SELECT pg_try_advisory_xact_lock(hashtextextended($1,0))`, recordstore.WriterKey(g.namespace, name)).Scan(&acquired); err != nil {
			return err
		}
		if !acquired {
			return fmt.Errorf("previous Sandbox pass still draining: %q", name)
		}
		if err := g.leader(ctx); err != nil {
			return err
		}
		return work(drain)
	})
	if err == nil && name != "" {
		lastPass.SetToCurrentTime()
	}
	return err
}
