package rpc

import (
	"context"
	"strconv"

	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
)

// postgresIssuerRecords is the issuer-local adapter. No external PolicyService caller can write
// credential IDs or status.
type postgresIssuerRecords struct{ postgresRegistrations }

func (p postgresIssuerRecords) List(ctx context.Context, namespace string) ([]workloadapi.WorkloadCredential, error) {
	rows, err := p.store.WorkloadRegistrationInventory(ctx, namespace)
	if err != nil {
		return nil, err
	}
	records := make([]workloadapi.WorkloadCredential, 0, len(rows))
	for _, row := range rows {
		row.Record.ResourceVersion = strconv.FormatInt(row.Version.Revision, 10)
		records = append(records, *row.Record)
	}
	return records, nil
}

func (p postgresIssuerRecords) UpdateStatus(ctx context.Context, record *workloadapi.WorkloadCredential, status workloadapi.WorkloadCredentialStatus) error {
	expected, err := registrationVersion(record)
	if err != nil {
		return err
	}
	return registrationError(record.Name, p.store.ReportWorkloadRegistration(ctx, record.Namespace, record.Name, expected, status))
}

// IssuerRecords is the local provisioner's view of the registration store. It also serves
// requester.Records, for tests that request without RPC.
func IssuerRecords(store *identitystore.Store) postgresIssuerRecords {
	return postgresIssuerRecords{postgresRegistrations{store}}
}
