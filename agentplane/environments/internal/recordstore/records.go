package recordstore

import (
	"context"
	"database/sql"
	"errors"

	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Records is where EnvironmentService and resume read and write Sandboxes: Store's rows, with Objects for every other
// kind. A write fails with the API server's error: Conflict when the record changed since the caller read it,
// AlreadyExists when a create's name is taken.
type Records struct {
	// WakeDebit is set only on the request-local writer for an automatic wake.
	WakeDebit                 func(context.Context, *sql.Tx) error
	IndependentVolumeDefaults bool
	// Objects reads and writes the API server, uncached.
	Objects client.Client
	// Store holds the rows.
	Store *Store
}

// Reader reads Sandboxes where the writes go, and every other kind from Objects.
func (r Records) Reader() client.Reader {
	return Reader{Store: r.Store, Objects: r.Objects}
}

// Create records a new Sandbox with sandbox's name, labels, annotations and spec, and sets sandbox to the record.
func (r Records) Create(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	return apiError(sandbox, r.Store.create(ctx, sandbox, r.IndependentVolumeDefaults))
}

// WriteSpec applies change to the spec of sandbox as read, writes the spec over that record, and sets sandbox to the
// result.
func (r Records) WriteSpec(ctx context.Context, sandbox *sandboxapi.Sandbox, change func(*sandboxapi.SandboxSpec)) error {
	change(&sandbox.Spec)
	return apiError(sandbox, r.Store.writeSpec(ctx, sandbox, r.WakeDebit))
}

// WriterKey uses the empty name for namespace-wide claim sync.
func WriterKey(namespace, name string) string { return "agentplane/sandbox/" + namespace + "/" + name }

// WriteBinding excludes a concurrent claim sync from the start of registration
// until the new key is visible to its list. Independent binds can overlap.
func (r Records) WriteBinding(ctx context.Context, sandbox *sandboxapi.Sandbox, register func(context.Context) error) error {
	return apiError(sandbox, r.Store.writeSpec(ctx, sandbox, func(ctx context.Context, tx *sql.Tx) error {
		var acquired bool
		if err := tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock_shared(hashtextextended($1,0))`, WriterKey(sandbox.Namespace, "")).Scan(&acquired); err != nil {
			return err
		}
		if !acquired {
			return ErrChanged
		}
		return register(ctx)
	}))
}

// RequestDeletion marks the record sandbox was read as deleted. The controller tears the Sandbox down, then removes
// it.
func (r Records) RequestDeletion(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	return apiError(sandbox, r.Store.RequestDeletion(ctx, sandbox))
}

// apiError is the API server's error for a refused row write.
func apiError(sandbox *sandboxapi.Sandbox, err error) error {
	switch {
	case errors.Is(err, ErrChanged), errors.Is(err, ErrVolumeConflict):
		return apierrors.NewConflict(sandboxResource, sandbox.Name, err)
	case errors.Is(err, ErrNameTaken):
		return apierrors.NewAlreadyExists(sandboxResource, sandbox.Name)
	}
	return err
}
