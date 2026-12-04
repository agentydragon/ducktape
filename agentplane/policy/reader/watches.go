// Package reader reads PolicySets for a Go service that enforces one rule type: an Index of that
// type's rules and the bindings that grant them, kept current by PolicyService watches. A service
// that owns a binding condition can report it with WatchRulesAndReport.
//
// A lookup names its Subject: a ServiceAccount, or an Identity by name and UID. A binding of a
// ServiceAccount subject answers only a ServiceAccount lookup, and a binding of an Identity subject
// only an Identity lookup while the live Identity of that name has the lookup's UID.
package reader

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/tools/cache"
)

const (
	PolicySets     watchhealth.Kind = "policysets"
	PolicyBindings watchhealth.Kind = "policybindings"
	Identities     watchhealth.Kind = "identities"
)

// Watches runs a service's PolicyService streams and Kubernetes informers, and records their health.
type Watches struct {
	health    *watchhealth.Health
	informers []cache.SharedIndexInformer
	synced    []cache.InformerSynced
	// feeds run beside the informers, applying sources that are not informers.
	feeds []func(context.Context)
	// afterSync runs once every kind has listed and its objects are applied.
	afterSync []func(context.Context)
	// shutdown runs when Run returns, whether or not the first sync completed.
	shutdown []func()
}

// NewWatches returns Watches that are idle until Run.
func NewWatches(health *watchhealth.Health) *Watches {
	return &Watches{health: health}
}

// Object is what a typed shared informer holds: a pointer to a resource.
type Object interface {
	cache.Object
	runtime.Object
}

// Watch applies a generated shared informer's events through put and remove, and records the errors
// that end its ListAndWatch as kind's. Typed handlers preserve tombstone deletion and
// registration-level synchronization. The informer must use a client built with Health.Config.
func Watch[T Object](w *Watches, kind watchhealth.Kind, informer cache.TypedSharedIndexInformer[T], put func(T), remove func(name string)) error {
	if err := informer.SetWatchErrorHandlerWithContext(w.health.WatchErrorHandler(kind)); err != nil {
		return err
	}
	registration, err := informer.AddTypedEventHandler(cache.TypedResourceEventHandlerFuncs[T]{
		AddFunc:    put,
		UpdateFunc: func(_, updated T) { put(updated) },
		DeleteFunc: func(deleted cache.DeletedObject[T]) { remove(deleted.GetName()) },
	})
	if err != nil {
		return err
	}
	w.informers = append(w.informers, informer)
	w.synced = append(w.synced, registration.HasSynced)
	return nil
}

// Run lists and watches until ctx is done. The Health is marked synced once every kind has listed
// and its objects are applied.
func (w *Watches) Run(ctx context.Context) {
	var group wait.Group
	defer group.Wait()
	for _, shutdown := range w.shutdown {
		defer shutdown()
	}
	for _, informer := range w.informers {
		group.StartWithContext(ctx, informer.RunWithContext)
	}
	for _, feed := range w.feeds {
		group.StartWithContext(ctx, feed)
	}
	if !cache.WaitForCacheSync(ctx.Done(), w.synced...) {
		return
	}
	w.health.MarkSynced()
	for _, start := range w.afterSync {
		group.StartWithContext(ctx, start)
	}
	<-ctx.Done()
}
