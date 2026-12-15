// Package memoryrecords keeps workload registrations in memory as PolicyService's store does, for
// tests of the requester, the issuer and the resolver without PostgreSQL.
package memoryrecords

import (
	"context"
	"fmt"
	"strconv"
	"sync"

	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/google/uuid"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var resource = schema.GroupResource{Group: workloadapi.SchemeGroupVersion.Group, Resource: "workloadcredentials"}

// Records gives a record a fresh UID and generation 1 on create and bumps its generation on each
// spec change. Every later write must name the record's UID and current revision.
type Records struct {
	mu      sync.Mutex
	records map[types.NamespacedName]*workloadapi.WorkloadCredential
}

func New() *Records {
	return &Records{records: map[types.NamespacedName]*workloadapi.WorkloadCredential{}}
}

func key(record *workloadapi.WorkloadCredential) types.NamespacedName {
	return types.NamespacedName{Namespace: record.Namespace, Name: record.Name}
}

func (m *Records) Get(_ context.Context, key types.NamespacedName) (*workloadapi.WorkloadCredential, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	record, ok := m.records[key]
	if !ok {
		return nil, apierrors.NewNotFound(resource, key.Name)
	}
	return record.DeepCopy(), nil
}

func (m *Records) List(_ context.Context, namespace string) ([]workloadapi.WorkloadCredential, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var result []workloadapi.WorkloadCredential
	for key, record := range m.records {
		if key.Namespace == namespace {
			result = append(result, *record.DeepCopy())
		}
	}
	return result, nil
}

func (m *Records) Create(_ context.Context, record *workloadapi.WorkloadCredential) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.records[key(record)]; ok {
		return apierrors.NewAlreadyExists(resource, record.Name)
	}
	record.UID, record.Generation, record.ResourceVersion = types.UID(uuid.NewString()), 1, "1"
	m.records[key(record)] = record.DeepCopy()
	return nil
}

// Update writes record's metadata and spec, never its status.
func (m *Records) Update(_ context.Context, record *workloadapi.WorkloadCredential) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, err := m.current(record)
	if err != nil {
		return err
	}
	stored := record.DeepCopy()
	stored.UID, stored.Generation, stored.Status = current.UID, current.Generation, current.Status
	if !equality.Semantic.DeepEqual(current.Spec, record.Spec) {
		stored.Generation++
	}
	m.store(stored)
	record.Generation, record.ResourceVersion = stored.Generation, stored.ResourceVersion
	return nil
}

func (m *Records) Delete(_ context.Context, record *workloadapi.WorkloadCredential) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.current(record); err != nil {
		return err
	}
	delete(m.records, key(record))
	return nil
}

// UpdateStatus writes only status, as the issuer does.
func (m *Records) UpdateStatus(_ context.Context, record *workloadapi.WorkloadCredential, status workloadapi.WorkloadCredentialStatus) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, err := m.current(record)
	if err != nil {
		return err
	}
	stored := current.DeepCopy()
	stored.Status = *status.DeepCopy()
	m.store(stored)
	record.ResourceVersion = stored.ResourceVersion
	return nil
}

// current is the stored record that record names by UID and revision.
func (m *Records) current(record *workloadapi.WorkloadCredential) (*workloadapi.WorkloadCredential, error) {
	current, ok := m.records[key(record)]
	if !ok {
		return nil, apierrors.NewNotFound(resource, record.Name)
	}
	if (record.UID != "" && record.UID != current.UID) || record.ResourceVersion != current.ResourceVersion {
		return nil, apierrors.NewConflict(resource, record.Name, fmt.Errorf("record changed"))
	}
	return current, nil
}

func (m *Records) store(record *workloadapi.WorkloadCredential) {
	revision, _ := strconv.Atoi(m.records[key(record)].ResourceVersion)
	record.ResourceVersion = strconv.Itoa(revision + 1)
	m.records[key(record)] = record
}

// Reader reads the records as PolicyService's resolver does.
func (m *Records) Reader() client.Reader { return reader{m} }

type reader struct{ records *Records }

func (r reader) Get(ctx context.Context, key client.ObjectKey, out client.Object, _ ...client.GetOption) error {
	to, ok := out.(*workloadapi.WorkloadCredential)
	if !ok {
		return fmt.Errorf("records hold only WorkloadCredentials, not %T", out)
	}
	record, err := r.records.Get(ctx, key)
	if err != nil {
		return err
	}
	*to = *record
	return nil
}

func (reader) List(context.Context, client.ObjectList, ...client.ListOption) error {
	return fmt.Errorf("records are read one at a time")
}
