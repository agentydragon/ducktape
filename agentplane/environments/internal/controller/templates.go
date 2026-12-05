package sandboxcontroller

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	"github.com/sethvargo/go-retry"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/event"
)

// TemplateRecords holds the templates Sandboxes name: the Environments database (recordstore.Store).
type TemplateRecords interface {
	Template(ctx context.Context, name string) (recordstore.Template, error)
	TemplateNames(ctx context.Context) ([]string, error)
	SubscribeTemplateNames(changed func(name string)) (reconnected <-chan struct{}, stop func(), err error)
	Generation() uint64
}

// templateChangeSource retries the Sandboxes naming a template after it is created, updated or deleted, and the
// Sandboxes naming any template at the start and after each change of the LISTEN connection, because notices sent
// meanwhile are lost.
// A Sandbox naming a template deleted during such a gap needs no retry: it fails only its next start, which reads the
// template again. Each event carries only the template's namespace and name, which the mapper looks Sandboxes up by.
type templateChangeSource struct {
	templates TemplateRecords
	namespace string
	changes   chan<- event.GenericEvent
}

func (s templateChangeSource) Start(ctx context.Context) error {
	// The subscriber must return promptly, so names wait here until the controller takes them.
	names := workqueue.NewTyped[string]()
	defer names.ShutDown()
	reconnected, stop, err := s.templates.SubscribeTemplateNames(func(name string) { names.Add(name) })
	if err != nil {
		return err
	}
	defer stop()
	go s.forward(ctx, names)
	for {
		generation := s.templates.Generation()
		if err := retry.Do(ctx, templateListRetry(), func(ctx context.Context) error {
			current, err := s.templates.TemplateNames(ctx)
			if err != nil {
				ctrl.LoggerFrom(ctx).Error(err, "listing templates after a template notice gap failed; retrying")
				return retry.RetryableError(err)
			}
			for _, name := range current {
				names.Add(name)
			}
			return nil
		}); err != nil {
			return nil // Every failure is retried, so only ctx ending stops it: the manager is stopping.
		}
		for s.templates.Generation() == generation {
			select {
			case <-ctx.Done():
				return nil
			case <-reconnected:
			}
		}
	}
}

func (s templateChangeSource) forward(ctx context.Context, names workqueue.TypedInterface[string]) {
	for {
		name, shutdown := names.Get()
		if shutdown {
			return
		}
		select {
		case s.changes <- event.GenericEvent{Object: &metav1.PartialObjectMetadata{ObjectMeta: metav1.ObjectMeta{Namespace: s.namespace, Name: name}}}:
		case <-ctx.Done():
		}
		names.Done(name)
	}
}

func templateListRetry() retry.Backoff {
	return retry.WithCappedDuration(30*time.Second, retry.NewExponential(time.Second))
}
