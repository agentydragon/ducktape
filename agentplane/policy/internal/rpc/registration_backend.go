package rpc

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
)

// postgresRegistrations is the requester's and the resolver's view of the registration store.
type postgresRegistrations struct{ store *identitystore.Store }

func (p postgresRegistrations) Get(ctx context.Context, namespace, name string) (registration.Registration, error) {
	return p.store.WorkloadRegistration(ctx, namespace, name)
}

func (p postgresRegistrations) Create(ctx context.Context, record registration.Registration) error {
	_, err := p.store.CreateWorkloadRegistration(ctx, record)
	return err
}

func (p postgresRegistrations) Update(ctx context.Context, record registration.Registration) error {
	return p.store.UpdateWorkloadRegistration(ctx, record)
}

func (p postgresRegistrations) Revoke(ctx context.Context, record registration.Registration) error {
	return p.store.RevokeWorkloadRegistration(ctx, record)
}
