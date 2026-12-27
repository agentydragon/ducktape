package sandboxcontroller

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"
)

// TemplateRecords holds the templates Sandboxes name: the Environments database (recordstore.Store).
type TemplateRecords interface {
	TemplateByUID(ctx context.Context, uid string) (recordstore.Template, error)
	SubscribeTemplateNames(changed func(name string)) (reconnected <-chan struct{}, stop func(), err error)
}

// templateChanges retries starts that depend on a changed template. Running
// Sandboxes pick up the template only on their next start.
func templateChanges(templates TemplateRecords, rows environmentLister, namespace string) source.Source {
	return source.Func(func(ctx context.Context, queue workqueue.TypedRateLimitingInterface[reconcile.Request]) error {
		// Keep the LISTEN callback nonblocking. The empty key coalesces a full
		// resync on startup or reconnect into one scan of the namespace.
		names := workqueue.NewTyped[string]()
		reconnected, stop, err := templates.SubscribeTemplateNames(names.Add)
		if err != nil {
			names.ShutDown()
			return err
		}
		names.Add("")
		go func() {
			defer names.ShutDown()
			defer stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-reconnected:
					names.Add("")
				}
			}
		}()
		go func() {
			for {
				name, shutdown := names.Get()
				if shutdown {
					return
				}
				err := enqueueEnvironments(ctx, rows, namespace, name, queue.Add)
				names.Done(name)
				if err != nil {
					return
				}
			}
		}()
		return nil
	})
}
