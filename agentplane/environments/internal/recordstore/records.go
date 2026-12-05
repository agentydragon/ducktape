package recordstore

import (
	"context"
	"errors"

	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Records is where EnvironmentService and resume read and write Sandboxes: with Authoritative, Store's rows, and
// otherwise the custom resources Objects serves. A write fails with the API server's error either way: Conflict when
// the record changed since the caller read it, AlreadyExists when a create's name is taken.
//
// CLEANUP(added 2026-12-05): Drop Authoritative, making Store's rows the only Sandbox records, once the
// EnvironmentService serving fixture (testing/serving_fixture) records its Sandboxes as rows. Every deployment and
// every Go test fixture sets it.
type Records struct {
	// Objects reads and writes the API server, uncached.
	Objects client.Client
	// Store holds the rows.
	Store *Store
	// Authoritative makes Store's rows the records; it needs Store.
	Authoritative bool
}

// Reader reads Sandboxes where the writes go, and every other kind from Objects.
func (r Records) Reader() client.Reader {
	if r.Authoritative {
		return Reader{Store: r.Store, Objects: r.Objects}
	}
	return r.Objects
}

// Create records a new Sandbox with sandbox's name, labels, annotations and spec, and sets sandbox to the record.
func (r Records) Create(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	if r.Authoritative {
		return apiError(sandbox, r.Store.Create(ctx, sandbox))
	}
	return r.Objects.Create(ctx, sandbox)
}

// WriteSpec applies change to the spec of sandbox as read, writes the spec over that record, and sets sandbox to the
// result.
func (r Records) WriteSpec(ctx context.Context, sandbox *sandboxapi.Sandbox, change func(*sandboxapi.SandboxSpec)) error {
	read := sandbox.DeepCopy()
	change(&sandbox.Spec)
	if r.Authoritative {
		return apiError(sandbox, r.Store.WriteSpec(ctx, sandbox))
	}
	return r.Objects.Patch(ctx, sandbox, client.MergeFromWithOptions(read, client.MergeFromWithOptimisticLock{}))
}

// RequestDeletion marks the record sandbox was read as deleted. The controller tears the Sandbox down, then removes
// it.
func (r Records) RequestDeletion(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	if r.Authoritative {
		return apiError(sandbox, r.Store.RequestDeletion(ctx, sandbox))
	}
	uid, version := sandbox.UID, sandbox.ResourceVersion
	return r.Objects.Delete(ctx, sandbox, &client.Preconditions{UID: &uid, ResourceVersion: &version})
}

// apiError is the API server's error for a refused row write.
func apiError(sandbox *sandboxapi.Sandbox, err error) error {
	switch {
	case errors.Is(err, ErrChanged):
		return apierrors.NewConflict(sandboxResource, sandbox.Name, err)
	case errors.Is(err, ErrNameTaken):
		return apierrors.NewAlreadyExists(sandboxResource, sandbox.Name)
	}
	return err
}
