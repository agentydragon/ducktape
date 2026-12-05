package recordstore

import (
	"context"
	"errors"
	"fmt"
	"slices"

	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"k8s.io/apimachinery/pkg/fields"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Reader serves Sandboxes from Store and every other kind from Objects, so code written against the API server reads
// Sandbox records from their rows. A list's continue token is the last name of the page before. A list selects on the
// fields the Sandbox Controller indexes, `spec.template` and `spec.identity` (the Identity's name), and filters each
// page, which can leave pages short.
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
	if options.LabelSelector != nil || options.Raw != nil {
		return errors.New("recorded Sandboxes are listed by namespace, fields, limit and continue token only")
	}
	selector := fields.Everything()
	if options.FieldSelector != nil {
		selector = options.FieldSelector
		for _, requirement := range selector.Requirements() {
			if requirement.Field != templateField && requirement.Field != identityField {
				return fmt.Errorf("recorded Sandboxes are not listed by %s", requirement.Field)
			}
		}
	}
	items, next, err := r.Store.List(ctx, options.Namespace, options.Continue, options.Limit)
	if err != nil {
		return err
	}
	*sandboxes = sandboxapi.SandboxList{Items: slices.DeleteFunc(items, func(sandbox sandboxapi.Sandbox) bool {
		return !selector.Matches(sandboxFields(&sandbox))
	})}
	sandboxes.Continue = next
	return nil
}

const (
	templateField = "spec.template"
	identityField = "spec.identity"
)

func sandboxFields(sandbox *sandboxapi.Sandbox) fields.Set {
	set := fields.Set{templateField: sandbox.Spec.Template}
	if sandbox.Spec.Identity != nil {
		set[identityField] = sandbox.Spec.Identity.Name
	}
	return set
}
