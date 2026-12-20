package controlplane

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	coordination "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Leave time for the 30s Runtime handshake, its status write and marker release.
const writerTimeout = 45 * time.Second

// Election decides who may start work, but expiry cannot recall an issued
// write. Serialize passes across elections with a non-expiring, CAS-released
// marker. Never steal it, even on restart of the same Pod.
type writerGate struct {
	mu                  sync.Mutex
	reader              client.Reader
	writer              client.Writer
	namespace, identity string
	leader              func(context.Context) error
}

func (g *writerGate) run(ctx context.Context, work func(context.Context) error) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	key := client.ObjectKey{Namespace: g.namespace, Name: "agentplane-sandbox-writer"}
	var marker coordination.Lease
	err := g.reader.Get(ctx, key, &marker)
	switch {
	case apierrors.IsNotFound(err):
		marker.Namespace, marker.Name = key.Namespace, key.Name
		marker.Spec.HolderIdentity = &g.identity
		err = g.writer.Create(ctx, &marker)
	case err != nil:
		return err
	case marker.Spec.HolderIdentity != nil:
		return fmt.Errorf("waiting for controller writer %q to drain", *marker.Spec.HolderIdentity)
	default:
		marker.Spec.HolderIdentity = &g.identity
		err = g.writer.Update(ctx, &marker)
	}
	if err != nil {
		return err
	}

	// Check after admission. Cancellation stops new passes, but an admitted
	// pass drains independently. Panic or deadline leaves the fence closed.
	drain, cancel := context.WithTimeout(context.WithoutCancel(ctx), writerTimeout)
	defer cancel()
	if err = g.leader(ctx); err == nil {
		err = work(drain)
	}
	if drain.Err() != nil || errors.Is(err, context.DeadlineExceeded) || apierrors.IsTimeout(err) {
		return fmt.Errorf("writer %s did not confirm drain: %w", g.identity, errors.Join(err, drain.Err()))
	}
	marker.Spec.HolderIdentity = nil
	return errors.Join(err, g.writer.Update(drain, &marker))
}
