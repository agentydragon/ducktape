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

// EnableWorkloadAuthoritySelection routes registrations by the store's authority phase instead of
// to native records. `workload_registrations: database` and the handoff fixture turn it on.
func (s *Service) EnableWorkloadAuthoritySelection() {
	s.selectWorkloadAuthority = true
}

func (s *Service) workloadRecords(ctx context.Context) (requester.Records, error) {
	native, err := requester.NativeRecords(s.objects, s.objects)
	if err != nil || !s.selectWorkloadAuthority {
		return native, err
	}
	authority, err := s.policies.RegistrationAuthority(ctx)
	if err != nil {
		return nil, err
	}
	switch authority.Phase {
	case "kubernetes":
		return nativeFence{native, s.policies, authority}, nil
	case "postgres":
		return postgresRegistrations{s.policies, authority.Epoch}, nil
	default:
		return nil, identitystore.ErrRegistrationFenced
	}
}

// A native operation takes a shared authority lease. This is additional to the Kubernetes
// admission fence, which is what prevents writes from old binaries and out-of-band controllers.
type nativeFence struct {
	records   requester.Records
	store     *identitystore.Store
	authority identitystore.RegistrationAuthority
}

func (n nativeFence) Get(ctx context.Context, key types.NamespacedName) (*workloadapi.WorkloadCredential, error) {
	var record *workloadapi.WorkloadCredential
	err := n.store.WithNativeWorkloadAuthority(ctx, n.authority.Epoch, func() error {
		var err error
		record, err = n.records.Get(ctx, key)
		return err
	})
	return record, err
}

func (n nativeFence) Create(ctx context.Context, record *workloadapi.WorkloadCredential) error {
	return n.store.WithNativeWorkloadAuthority(ctx, n.authority.Epoch, func() error { return n.records.Create(ctx, record) })
}

func (n nativeFence) Update(ctx context.Context, record *workloadapi.WorkloadCredential) error {
	return n.store.WithNativeWorkloadAuthority(ctx, n.authority.Epoch, func() error { return n.records.Update(ctx, record) })
}

func (n nativeFence) Delete(ctx context.Context, record *workloadapi.WorkloadCredential) error {
	return n.store.WithNativeWorkloadAuthority(ctx, n.authority.Epoch, func() error { return n.records.Delete(ctx, record) })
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
