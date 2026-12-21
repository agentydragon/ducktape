package controlplane

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/prometheus/client_golang/prometheus"
	coordination "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
)

const (
	writerTimeout  = 45 * time.Second
	scopedProtocol = "scoped-writers-v1"
)

var (
	legacyBlocked = prometheus.NewGauge(prometheus.GaugeOpts{Name: "agentplane_sandbox_legacy_writer_blocked", Help: "An occupied legacy writer prevents scoped reconciliation."})
	lastPass      = prometheus.NewGauge(prometheus.GaugeOpts{Name: "agentplane_sandbox_last_success_timestamp_seconds", Help: "Unix time of the last successful Sandbox reconciliation on this replica."})
)

func init() {
	metrics.Registry.MustRegister(legacyBlocked, lastPass)
}

type writerGate struct {
	reader    client.Reader
	writer    client.Writer
	namespace string
	leader    func(context.Context) error
	locks     *sql.DB
}

// A protocol stamp excludes older binaries, including on rollback. Old
// writers only acquire a nil holder. Never steal an outstanding old pass.
func (g *writerGate) activate(ctx context.Context) error {
	key := client.ObjectKey{Namespace: g.namespace, Name: "agentplane-sandbox-writer"}
	var marker coordination.Lease
	err := g.reader.Get(ctx, key, &marker)
	protocol := scopedProtocol
	switch {
	case apierrors.IsNotFound(err):
		marker.Namespace, marker.Name = key.Namespace, key.Name
		marker.Spec.HolderIdentity = &protocol
		err = g.writer.Create(ctx, &marker)
	case err != nil:
		return err
	case marker.Spec.HolderIdentity == nil:
		marker.Spec.HolderIdentity = &protocol
		err = g.writer.Update(ctx, &marker)
	case *marker.Spec.HolderIdentity != protocol:
		legacyBlocked.Set(1)
		return fmt.Errorf("waiting for legacy controller writer %q to drain", *marker.Spec.HolderIdentity)
	}
	if err == nil {
		legacyBlocked.Set(0)
	}
	return err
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
		if err := g.activate(drain); err != nil {
			return err
		}
		return work(drain)
	})
	if err == nil && name != "" {
		lastPass.SetToCurrentTime()
	}
	return err
}
