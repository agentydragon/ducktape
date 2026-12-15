package rpc

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	"github.com/google/uuid"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var registrationResource = schema.GroupResource{
	Group: workloadapi.SchemeGroupVersion.Group, Resource: "workloadcredentials",
}

// workloadRecords pins one registration operation to the active PostgreSQL authority epoch.
func (s *Service) workloadRecords(ctx context.Context) (requester.Records, error) {
	records, err := openPostgresRegistrations(ctx, s.policies)
	if err != nil {
		return nil, err
	}
	return records, nil
}

func openPostgresRegistrations(ctx context.Context, store *identitystore.Store) (postgresRegistrations, error) {
	authority, err := store.RegistrationAuthority(ctx)
	if err != nil {
		return postgresRegistrations{}, err
	}
	if authority.Phase != "postgres" {
		return postgresRegistrations{}, identitystore.ErrRegistrationFenced
	}
	return postgresRegistrations{store, authority.Epoch}, nil
}

type postgresRegistrations struct {
	store *identitystore.Store
	epoch int64
}

func (p postgresRegistrations) Get(ctx context.Context, key types.NamespacedName) (*workloadapi.WorkloadCredential, error) {
	row, err := p.store.WorkloadRegistrationAt(ctx, p.epoch, key.Namespace, key.Name)
	if err != nil {
		return nil, registrationError(key.Name, err)
	}
	row.Record.ResourceVersion = strconv.FormatInt(row.Version.Revision, 10)
	return row.Record, nil
}

func (p postgresRegistrations) Create(ctx context.Context, record *workloadapi.WorkloadCredential) error {
	record.UID, record.Generation = types.UID(uuid.NewString()), 1
	version, err := p.store.CreateWorkloadRegistration(ctx, p.epoch, record)
	if err != nil {
		return registrationError(record.Name, err)
	}
	record.ResourceVersion = strconv.FormatInt(version.Revision, 10)
	return nil
}

func (p postgresRegistrations) Update(ctx context.Context, record *workloadapi.WorkloadCredential) error {
	expected, err := registrationVersion(record)
	if err != nil {
		return err
	}
	return registrationError(record.Name, p.store.UpdateWorkloadRegistration(ctx, p.epoch, record.Namespace, record.Name, expected, record.Spec))
}

func (p postgresRegistrations) Delete(ctx context.Context, record *workloadapi.WorkloadCredential) error {
	expected, err := registrationVersion(record)
	if err != nil {
		return err
	}
	return registrationError(record.Name, p.store.RevokeWorkloadRegistration(ctx, p.epoch, expected))
}

func registrationVersion(record *workloadapi.WorkloadCredential) (identitystore.RegistrationVersion, error) {
	uid, err := uuid.Parse(string(record.UID))
	if err != nil || uid == uuid.Nil {
		return identitystore.RegistrationVersion{}, errors.New("registration UID is required")
	}
	revision, err := strconv.ParseInt(record.ResourceVersion, 10, 64)
	if err != nil || revision <= 0 {
		return identitystore.RegistrationVersion{}, errors.New("registration revision is required")
	}
	return identitystore.RegistrationVersion{UID: uid, Revision: revision}, nil
}

func registrationError(name string, err error) error {
	switch {
	case errors.Is(err, identitystore.ErrRegistrationNotFound):
		return apierrors.NewNotFound(registrationResource, name)
	case errors.Is(err, identitystore.ErrRegistrationChanged):
		return apierrors.NewConflict(registrationResource, name, err)
	case errors.Is(err, identitystore.ErrRegistrationExists):
		return apierrors.NewAlreadyExists(registrationResource, name)
	default:
		return err
	}
}

// The shared verifier expects a Kubernetes-style Get, with NotFound distinguishing a
// revoked credential from an unavailable backend. It never calls List.
type workloadRecordReader struct {
	client.Reader
	service *Service
}

func (r workloadRecordReader) Get(ctx context.Context, key client.ObjectKey, out client.Object, _ ...client.GetOption) error {
	to, ok := out.(*workloadapi.WorkloadCredential)
	if !ok {
		return fmt.Errorf("invalid workload registration lookup type %T", out)
	}
	records, err := r.service.workloadRecords(ctx)
	if err != nil {
		return err
	}
	record, err := records.Get(ctx, key)
	if err != nil {
		return err
	}
	*to = *record
	return nil
}
