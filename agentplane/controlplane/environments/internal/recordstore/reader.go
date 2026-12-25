package recordstore

import (
	"context"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Reader serves Sandboxes from Store and every other kind from Objects, so code written against the API server reads
// Sandbox records from their rows. A list's continue token is the last name of the page before.
type Reader struct {
	Store   *Store
	Objects client.Reader
}

func (r Reader) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	sandbox, ok := obj.(*sandboxapi.Sandbox)
	if !ok {
		return r.Objects.Get(ctx, key, obj, opts...)
	}
	if len(opts) > 0 {
		return errors.New("recorded Sandboxes are read without get options")
	}
	recorded, err := r.Store.Get(ctx, key)
	if err != nil {
		return err
	}
	*sandbox = *recorded
	return nil
}

func (r Reader) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	sandboxes, ok := list.(*sandboxapi.SandboxList)
	if !ok {
		return r.Objects.List(ctx, list, opts...)
	}
	options := (&client.ListOptions{}).ApplyOptions(opts)
	if options.LabelSelector != nil || options.FieldSelector != nil || options.Raw != nil {
		return errors.New("recorded Sandboxes are listed by namespace, limit and continue token only")
	}
	items, next, err := r.Store.List(ctx, options.Namespace, options.Continue, options.Limit)
	if err != nil {
		return err
	}
	*sandboxes = sandboxapi.SandboxList{Items: items}
	sandboxes.Continue = next
	return nil
}
