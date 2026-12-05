package sandboxcontroller

import (
	"context"
	"fmt"

	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/sethvargo/go-retry"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"
)

// With Rows, a Sandbox's record is its row and its custom resource is its anchor, which owns its Kubernetes objects
// and goes once the row has (recordstore.Client). The anchor carries StateVolumeFinalizer while the Sandbox is not
// being deleted, so nothing it owns goes before teardown; teardown releases it last, just before the row's own.
// Deleting the anchor deletes the Sandbox, as deleting the custom resource did before the rows held the records.

// followAnchor keeps a recorded Sandbox and its anchor together and reports whether it wrote either, which ends this
// reconcile: the write's notice or event starts the next. A Sandbox whose anchor is gone or replaced has lost the
// objects the anchor owned, so it is deleted.
func (r *Reconciler) followAnchor(ctx context.Context, sandbox *sandboxapi.Sandbox) (bool, error) {
	anchor, err := r.anchor(ctx, sandbox)
	if err != nil {
		return false, err
	}
	switch {
	case sandbox.DeletionTimestamp != nil:
		return false, nil
	case anchor == nil || anchor.DeletionTimestamp != nil:
		return true, r.Delete(ctx, sandbox, client.Preconditions{UID: &sandbox.UID})
	case controllerutil.AddFinalizer(anchor, StateVolumeFinalizer):
		return true, r.Rows.Client.Update(ctx, anchor)
	}
	return false, nil
}

// releaseAnchor removes StateVolumeFinalizer from the deleted Sandbox's anchor, if it has one.
func (r *Reconciler) releaseAnchor(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	anchor, err := r.anchor(ctx, sandbox)
	if err != nil || anchor == nil || !controllerutil.RemoveFinalizer(anchor, StateVolumeFinalizer) {
		return err
	}
	return client.IgnoreNotFound(r.Rows.Client.Update(ctx, anchor))
}

// anchor reads the Sandbox's anchor from the cache, and from the API server where the cache has none of its UID, so
// a lagging cache never reads as a lost anchor; nil means the Sandbox has none.
func (r *Reconciler) anchor(ctx context.Context, sandbox *sandboxapi.Sandbox) (*sandboxapi.Sandbox, error) {
	key := client.ObjectKeyFromObject(sandbox)
	var anchor sandboxapi.Sandbox
	err := r.Rows.Client.Get(ctx, key, &anchor)
	if err == nil && anchor.UID == sandbox.UID {
		return &anchor, nil
	}
	if client.IgnoreNotFound(err) != nil {
		return nil, err
	}
	err = r.Rows.Anchors.Get(ctx, key, &anchor)
	if apierrors.IsNotFound(err) || (err == nil && anchor.UID != sandbox.UID) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the anchor of Sandbox %s: %w", key, err)
	}
	return &anchor, nil
}

// rowChanges enqueues the Sandbox each row change notice names, and every recorded Sandbox once the notices connect
// and again after each reconnection, because notices sent meanwhile are lost.
func (r *Reconciler) rowChanges() source.Source {
	return source.Func(func(ctx context.Context, queue workqueue.TypedRateLimitingInterface[reconcile.Request]) error {
		reconnected, stop, err := r.Rows.Store.SubscribeNames(func(name types.NamespacedName) {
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
				generation := r.Rows.Store.Generation()
				if err := retry.Do(ctx, sourceListRetry(), func(ctx context.Context) error {
					recorded, _, err := r.Rows.Store.List(ctx, r.Namespace, "", 0)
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
				for r.Rows.Store.Generation() == generation {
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
