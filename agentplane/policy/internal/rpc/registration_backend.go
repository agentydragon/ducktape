package rpc

import (
	"context"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
)

// postgresRegistrations is the requester's and the resolver's view of the registration store.
type postgresRegistrations struct{ store *identitystore.Store }

func (p postgresRegistrations) Get(ctx context.Context, namespace, name string) (registration.Registration, error) {
	return p.store.WorkloadRegistration(ctx, namespace, name)
}

func (p postgresRegistrations) GetByIssuedURI(ctx context.Context, uri string) (registration.Registration, error) {
	return p.store.WorkloadRegistrationByIssuedURI(ctx, uri)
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

// ownerRegistrations selects the record by the strongest pin the caller supplied.
// The namespace and legacy name remain scope checks even for an exact UID.
type ownerRegistrations struct {
	postgresRegistrations
	owner requester.Owner
}

func (s *Service) registrationsFor(owner requester.Owner) ownerRegistrations {
	return ownerRegistrations{postgresRegistrations{s.policies}, owner}
}

func (p ownerRegistrations) Get(ctx context.Context, namespace, name string) (registration.Registration, error) {
	var record registration.Registration
	var err error
	if p.owner.ExpectedUID != "" {
		uid, parseErr := parseRecordUID(string(p.owner.ExpectedUID))
		if parseErr != nil {
			return record, parseErr
		}
		record, err = p.store.WorkloadRegistrationByUID(ctx, uid)
	} else if env, ok := p.owner.Holder.(registration.Environment); ok {
		record, err = p.store.WorkloadRegistrationByEnvironment(ctx, namespace, string(env.UID))
	} else {
		// Before inspection an Action box has only a Kubernetes name and caller.
		return p.postgresRegistrations.Get(ctx, namespace, name)
	}
	if err == nil && (record.Namespace != namespace || record.Name != name) {
		err = registration.ErrNotFound
	}
	if errors.Is(err, registration.ErrNotFound) && p.owner.ExpectedPodUID != "" {
		return registration.Registration{}, requester.ErrRecordChanged
	}
	return record, err
}
