// Package kubefault decorates a Kubernetes client with test-controlled read failures.
package kubefault

import (
	"context"

	"k8s.io/apimachinery/pkg/watch"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// Hooks are called instead of the corresponding read operation. A nil hook delegates to the
// wrapped client. Hooks receive the wrapped client so they can selectively delegate after
// recording or matching a resource.
type Hooks struct {
	Get   func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error
	List  func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error
	Watch func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) (watch.Interface, error)
}

// New returns objects with the requested read hooks. Writes always pass through unchanged.
func New(objects client.WithWatch, hooks Hooks) client.WithWatch {
	return interceptor.NewClient(objects, interceptor.Funcs{
		Get:   hooks.Get,
		List:  hooks.List,
		Watch: hooks.Watch,
	})
}
