package rpc

import (
	"context"
	"strconv"

	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	"k8s.io/apimachinery/pkg/types"
)

// postgresIssuerRecords is the issuer-local adapter. No external PolicyService caller can write
// credential IDs or status. A future event driver holds one authority epoch through a reconcile.
type postgresIssuerRecords struct{ postgresRegistrations }

func (p postgresIssuerRecords) List(ctx context.Context, namespace string) ([]workloadapi.WorkloadCredential, error) {
	rows, err := p.store.WorkloadRegistrationInventory(ctx, p.epoch, namespace)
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
	return registrationError(record.Name, p.store.ReportWorkloadRegistration(ctx, p.epoch, record.Namespace, record.Name, expected, status))
}

// issuerRecords returns a reconcile-scoped adapter for tests of the PostgreSQL provisioning path.
// Deployment stays on the native controller until its event driver and owner cleanup are available.
func (s *Service) issuerRecords(ctx context.Context) (postgresIssuerRecords, error) {
	return OpenPostgresIssuerRecords(ctx, s.policies)
}

// OpenPostgresIssuerRecords pins a local provisioner to the active PostgreSQL epoch.
func OpenPostgresIssuerRecords(ctx context.Context, store *identitystore.Store) (postgresIssuerRecords, error) {
	authority, err := store.RegistrationAuthority(ctx)
	if err != nil {
		return postgresIssuerRecords{}, err
	}
	if authority.Phase != "postgres" {
		return postgresIssuerRecords{}, identitystore.ErrRegistrationFenced
	}
	return postgresIssuerRecords{postgresRegistrations{store, authority.Epoch}}, nil
}

var _ interface {
	Get(context.Context, types.NamespacedName) (*workloadapi.WorkloadCredential, error)
	List(context.Context, string) ([]workloadapi.WorkloadCredential, error)
	UpdateStatus(context.Context, *workloadapi.WorkloadCredential, workloadapi.WorkloadCredentialStatus) error
} = postgresIssuerRecords{}
