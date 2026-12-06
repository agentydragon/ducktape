package sandboxcontroller

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	"github.com/sethvargo/go-retry"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"
)

// sandboxes reads Sandboxes from their rows and every other kind from objects.
func (r *Reconciler) sandboxes(objects client.Reader) client.Reader {
	return recordstore.Reader{Store: r.Rows, Objects: objects}
}

// rowChanges enqueues the Sandbox each row change notice names, and every recorded Sandbox once the notices connect
// and again after each reconnection, because notices sent meanwhile are lost.
func (r *Reconciler) rowChanges() source.Source {
	return source.Func(func(ctx context.Context, queue workqueue.TypedRateLimitingInterface[reconcile.Request]) error {
		reconnected, stop, err := r.Rows.SubscribeNames(func(name types.NamespacedName) {
			if name.Namespace == r.Namespace {
				queue.Add(reconcile.Request{NamespacedName: name})
			}
		})
		if err != nil {
			return err
		}
		go func() {
			defer stop()
			for {
				generation := r.Rows.Generation()
				if err := retry.Do(ctx, sourceListRetry(), func(ctx context.Context) error {
					recorded, _, err := r.Rows.List(ctx, r.Namespace, "", 0)
					if err != nil {
						ctrl.LoggerFrom(ctx).Error(err, "listing Sandbox rows failed; retrying")
						return retry.RetryableError(err)
					}
					for i := range recorded {
						queue.Add(reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&recorded[i])})
					}
					return nil
				}); err != nil {
					return // Every failure is retried, so only ctx ending stops it: the manager is stopping.
				}
				for r.Rows.Generation() == generation {
					select {
					case <-ctx.Done():
						return
					case <-reconnected:
					}
				}
			}
		}()
		return nil
	})
}
