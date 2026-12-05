package sandboxcontroller

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/sethvargo/go-retry"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"
)

// The controller's Sandbox records are the Environments database's rows, Rows, or without Rows, which only tests leave
// unset (recordstore.Records' CLEANUP), the custom resources. A custom resource carries StateVolumeFinalizer until its
// teardown ends; a deleted row stays until the controller removes it.

// sandboxes reads Sandboxes from objects, or with Rows from their rows; every other kind comes from objects.
func (r *Reconciler) sandboxes(objects client.Reader) client.Reader {
	if r.Rows == nil {
		return objects
	}
	return recordstore.Reader{Store: r.Rows, Objects: objects}
}

// writeStatus writes sandbox's status over the record it was read as, and sets sandbox to the result.
func (r *Reconciler) writeStatus(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	if r.Rows == nil {
		return r.Status().Update(ctx, sandbox)
	}
	return r.Rows.WriteStatus(ctx, sandbox)
}

// hold keeps the Sandbox's record, once deleted, until release.
func (r *Reconciler) hold(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	if r.Rows != nil || !controllerutil.AddFinalizer(sandbox, StateVolumeFinalizer) {
		return nil
	}
	return r.Update(ctx, sandbox)
}

// held is whether the deleted Sandbox's record waits for release.
func (r *Reconciler) held(sandbox *sandboxapi.Sandbox) bool {
	return r.Rows != nil || controllerutil.ContainsFinalizer(sandbox, StateVolumeFinalizer)
}

// release lets the deleted Sandbox's record go.
func (r *Reconciler) release(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	if r.Rows != nil {
		return r.Rows.Remove(ctx, sandbox)
	}
	controllerutil.RemoveFinalizer(sandbox, StateVolumeFinalizer)
	return r.Update(ctx, sandbox)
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
