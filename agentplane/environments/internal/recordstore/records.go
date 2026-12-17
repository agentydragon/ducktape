package recordstore

import (
	"context"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/environments/workloadtype"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Records is where EnvironmentService and resume read and write Sandboxes: Store's rows, with Objects for every other
// kind. A write fails with the API server's error: Conflict when the record changed since the caller read it,
// AlreadyExists when a create's name is taken.
type Records struct {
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
	return apiError(sandbox, r.Store.create(ctx, sandbox, r.IndependentVolumeDefaults, nil))
}

// CreateWithWorkloadPolicy checks and pins the selected template inside the same transaction as Sandbox creation.
func (r Records) CreateWithWorkloadPolicy(ctx context.Context, sandbox *sandboxapi.Sandbox, templateUID string, policy workloadtype.Policy) error {
	if templateUID == "" {
		return ErrTemplateNotFound
	}
	if err := policy.Validate(); err != nil {
		return fmt.Errorf("workload placement policy: %w", err)
	}
	return apiError(sandbox, r.Store.create(ctx, sandbox, r.IndependentVolumeDefaults, &workloadPlacement{
		templateUID: templateUID, policy: policy,
	}))
}

// WriteSpec applies change to the spec of sandbox as read, writes the spec over that record, and sets sandbox to the
// result.
func (r Records) WriteSpec(ctx context.Context, sandbox *sandboxapi.Sandbox, change func(*sandboxapi.SandboxSpec)) error {
	change(&sandbox.Spec)
	return apiError(sandbox, r.Store.WriteSpec(ctx, sandbox))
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
