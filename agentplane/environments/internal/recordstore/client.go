package recordstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	jsonpatch "gopkg.in/evanphx/json-patch.v4"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// patchConflictRetries is how often a patch without a resource version is applied again after a conflicting write,
// as the API server's maxRetryWhenPatchConflicts.
const patchConflictRetries = 5

// Client reads and writes Sandboxes in their rows and every other kind through the embedded client, so code written
// against the API server keeps Sandbox records in the Store.
//
// Each recorded Sandbox has an anchor: a Sandbox custom resource of the same name and UID, which Create makes first
// so the API server assigns the UID, and which owns the Sandbox's Kubernetes objects. The anchor keeps the spec it
// was created with; only the row changes after that. RemoveAnchor deletes it once no row has its name and nothing
// holds it.
//
// Sandbox writes take merge patches only, and no write options.
type Client struct {
	client.Client
	Store *Store
	// Anchors reads anchors from the API server, so a lagging cache behind Client never decides an anchor's removal.
	Anchors client.Reader
}

func (c Client) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	return Reader{Store: c.Store, Objects: c.Client}.Get(ctx, key, obj, opts...)
}

func (c Client) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	return Reader{Store: c.Store, Objects: c.Client}.List(ctx, list, opts...)
}

// Create creates the Sandbox's anchor, then records the Sandbox with the anchor's UID. An anchor whose row the store
// then refuses stays until RemoveAnchor.
func (c Client) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	sandbox, ok := obj.(*sandboxapi.Sandbox)
	if !ok {
		return c.Client.Create(ctx, obj, opts...)
	}
	if len(opts) > 0 {
		return errWriteOptions
	}
	return c.Store.Create(ctx, sandbox, func(ctx context.Context) (types.UID, error) {
		anchor := sandbox.DeepCopy()
		anchor.UID = ""
		if err := c.Client.Create(ctx, anchor); err != nil {
			return "", err
		}
		return anchor.UID, nil
	})
}

func (c Client) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	sandbox, ok := obj.(*sandboxapi.Sandbox)
	if !ok {
		return c.Client.Update(ctx, obj, opts...)
	}
	if len(opts) > 0 {
		return errWriteOptions
	}
	return c.Store.Update(ctx, sandbox)
}

func (c Client) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
	sandbox, ok := obj.(*sandboxapi.Sandbox)
	if !ok {
		return c.Client.Patch(ctx, obj, patch, opts...)
	}
	if len(opts) > 0 {
		return errWriteOptions
	}
	return c.patch(ctx, sandbox, patch, c.Store.Update)
}

// Delete removes the Sandbox's row, or marks it deleted while it has finalizers. Its anchor stays until RemoveAnchor.
func (c Client) Delete(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
	sandbox, ok := obj.(*sandboxapi.Sandbox)
	if !ok {
		return c.Client.Delete(ctx, obj, opts...)
	}
	options := (&client.DeleteOptions{}).ApplyOptions(opts)
	if options.GracePeriodSeconds != nil || options.PropagationPolicy != nil || len(options.DryRun) > 0 || options.Raw != nil {
		return errors.New("recorded Sandboxes are deleted with preconditions only")
	}
	var preconditions metav1.Preconditions
	if options.Preconditions != nil {
		preconditions = *options.Preconditions
	}
	return c.Store.Delete(ctx, client.ObjectKeyFromObject(sandbox), preconditions)
}

func (c Client) DeleteAllOf(ctx context.Context, obj client.Object, opts ...client.DeleteAllOfOption) error {
	if _, ok := obj.(*sandboxapi.Sandbox); ok {
		return errors.New("recorded Sandboxes are deleted one at a time")
	}
	return c.Client.DeleteAllOf(ctx, obj, opts...)
}

func (c Client) Status() client.SubResourceWriter {
	return statusWriter{SubResourceWriter: c.Client.Status(), client: c}
}

// RemoveAnchor deletes the named anchor unless a Sandbox of that name is recorded. A create holds the name until its
// row commits, so the anchor of a create under way stays. An anchor with finalizers is an error: whoever holds it has
// not let go of the objects it owns, which go when it does.
func (c Client) RemoveAnchor(ctx context.Context, name types.NamespacedName) error {
	return c.Store.Unrecorded(ctx, name, func(ctx context.Context) error {
		var anchor sandboxapi.Sandbox
		if err := c.Anchors.Get(ctx, name, &anchor); err != nil {
			return client.IgnoreNotFound(err)
		}
		if len(anchor.Finalizers) > 0 {
			return fmt.Errorf("Sandbox %s has no record, but its anchor %s has finalizers %v", name, anchor.UID, anchor.Finalizers)
		}
		return client.IgnoreNotFound(c.Client.Delete(ctx, &anchor, client.Preconditions{UID: &anchor.UID}))
	})
}

// patch applies a merge patch to the Sandbox's record and writes the result. As on the API server, a patch naming a
// resource version or UID is checked against them, and one naming no version is applied again after a conflict.
func (c Client) patch(ctx context.Context, sandbox *sandboxapi.Sandbox, patch client.Patch, write func(context.Context, *sandboxapi.Sandbox) error) error {
	if patch.Type() != types.MergePatchType {
		return fmt.Errorf("recorded Sandboxes take merge patches, not %s", patch.Type())
	}
	data, err := patch.Data(sandbox)
	if err != nil {
		return err
	}
	var versioned struct {
		Metadata struct {
			ResourceVersion string `json:"resourceVersion"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(data, &versioned); err != nil {
		return apierrors.NewBadRequest(fmt.Sprintf("decode merge patch: %v", err))
	}
	key := client.ObjectKeyFromObject(sandbox)
	for attempt := 0; ; attempt++ {
		current, err := c.Store.Get(ctx, key)
		if err != nil {
			return err
		}
		original, err := json.Marshal(current)
		if err != nil {
			return err
		}
		merged, err := jsonpatch.MergePatch(original, data)
		if err != nil {
			return apierrors.NewBadRequest(fmt.Sprintf("apply merge patch: %v", err))
		}
		var patched sandboxapi.Sandbox
		if err := json.Unmarshal(merged, &patched); err != nil {
			return apierrors.NewBadRequest(fmt.Sprintf("decode patched Sandbox: %v", err))
		}
		if client.ObjectKeyFromObject(&patched) != key {
			return apierrors.NewBadRequest(fmt.Sprintf("a patch of Sandbox %s renamed it %s", key, client.ObjectKeyFromObject(&patched)))
		}
		err = write(ctx, &patched)
		if apierrors.IsConflict(err) && versioned.Metadata.ResourceVersion == "" && attempt < patchConflictRetries {
			continue
		}
		if err != nil {
			return err
		}
		*sandbox = patched
		return nil
	}
}

// statusWriter writes recorded Sandboxes' status in their rows and other kinds' status through the embedded writer.
type statusWriter struct {
	client.SubResourceWriter
	client Client
}

func (w statusWriter) Create(ctx context.Context, obj client.Object, subResource client.Object, opts ...client.SubResourceCreateOption) error {
	if _, ok := obj.(*sandboxapi.Sandbox); ok {
		return errors.New("recorded Sandboxes have no status to create")
	}
	return w.SubResourceWriter.Create(ctx, obj, subResource, opts...)
}

func (w statusWriter) Update(ctx context.Context, obj client.Object, opts ...client.SubResourceUpdateOption) error {
	sandbox, ok := obj.(*sandboxapi.Sandbox)
	if !ok {
		return w.SubResourceWriter.Update(ctx, obj, opts...)
	}
	if len(opts) > 0 {
		return errWriteOptions
	}
	return w.client.Store.UpdateStatus(ctx, sandbox)
}

func (w statusWriter) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
	sandbox, ok := obj.(*sandboxapi.Sandbox)
	if !ok {
		return w.SubResourceWriter.Patch(ctx, obj, patch, opts...)
	}
	if len(opts) > 0 {
		return errWriteOptions
	}
	return w.client.patch(ctx, sandbox, patch, w.client.Store.UpdateStatus)
}

var errWriteOptions = errors.New("recorded Sandboxes are written without options")
