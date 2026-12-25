package rpc

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
)

// postgresIssuerRecords is the issuer-local adapter. No external PolicyService caller can write
// credential IDs or status.
type postgresIssuerRecords struct{ postgresRegistrations }

func (p postgresIssuerRecords) List(ctx context.Context, namespace string) ([]registration.Registration, error) {
	return p.store.WorkloadRegistrationInventory(ctx, namespace)
}

func (p postgresIssuerRecords) Report(ctx context.Context, record registration.Registration, status registration.Status) error {
	return p.store.ReportWorkloadRegistration(ctx, record, status)
}

// IssuerRecords is the local provisioner's view of the registration store. It also serves
// requester.Records, for tests that request without RPC.
func IssuerRecords(store *identitystore.Store) postgresIssuerRecords {
	return postgresIssuerRecords{postgresRegistrations{store}}
}
