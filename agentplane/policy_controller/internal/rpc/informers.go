package rpc

import (
	"context"
	"log/slog"
	"sync"

	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	toolscache "k8s.io/client-go/tools/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// informers are the policy namespace's shared informers, one per watched kind. Every Watch stream of a kind reads its
// store and wakes on its events, so a change costs each stream one diff against memory rather than an API List.
// The Identity informer belongs to the Kubernetes Identity store.
type informers struct {
	bindings, sets toolscache.SharedIndexInformer
}

func newInformers(objects client.WithWatch, namespace string) (informers, error) {
	bindings, err := newInformer(objects, namespace, "PolicyBinding", &policyapi.PolicyBinding{}, func() client.ObjectList { return &policyapi.PolicyBindingList{} })
	if err != nil {
		return informers{}, err
	}
	sets, err := newInformer(objects, namespace, "PolicySet", &policyapi.PolicySet{}, func() client.ObjectList { return &policyapi.PolicySetList{} })
	if err != nil {
		return informers{}, err
	}
	return informers{bindings: bindings, sets: sets}, nil
}

func newInformer(objects client.WithWatch, namespace, kind string, object client.Object, newList func() client.ObjectList) (toolscache.SharedIndexInformer, error) {
	options := func(raw metav1.ListOptions) *client.ListOptions {
		return &client.ListOptions{Namespace: namespace, Raw: &raw}
	}
	informer := toolscache.NewSharedIndexInformer(listWatch{&toolscache.ListWatch{
		ListWithContextFunc: func(ctx context.Context, raw metav1.ListOptions) (runtime.Object, error) {
			list := newList()
			if err := objects.List(ctx, list, options(raw)); err != nil {
				return nil, err
			}
			return list, nil
		},
		WatchFuncWithContext: func(ctx context.Context, raw metav1.ListOptions) (watch.Interface, error) {
			return objects.Watch(ctx, newList(), options(raw))
		},
	}}, object, 0, toolscache.Indexers{})
	// The reflector relists and rewatches by itself; streams keep serving the last synced state meanwhile.
	err := informer.SetWatchErrorHandlerWithContext(func(ctx context.Context, _ *toolscache.Reflector, err error) {
		slog.WarnContext(ctx, "PolicyService informer watch failed", "kind", kind, "error", err)
	})
	return informer, err
}

// listWatch opts out of WatchList streaming: the controller-runtime fake client that tests pass as objects does not
// send its initial-events bookmark, and a classic List then Watch costs one List per informer start.
type listWatch struct{ *toolscache.ListWatch }

func (listWatch) IsWatchListSemanticsUnSupported() bool { return true }

// run runs the informers until ctx ends.
func (i informers) run(ctx context.Context) {
	var running sync.WaitGroup
	for _, informer := range []toolscache.SharedIndexInformer{i.bindings, i.sets} {
		running.Go(func() { informer.RunWithContext(ctx) })
	}
	running.Wait()
}
