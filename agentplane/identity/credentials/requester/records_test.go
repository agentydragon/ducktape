package requester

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
)

var testRecordResource = schema.GroupResource{Group: workloadapi.SchemeGroupVersion.Group, Resource: "workloadcredentials"}

// memoryRecords keeps records as PolicyService's store does for the requester: a fresh UID and generation 1 on
// create, a generation bump on each spec change, and a revision that every later write must name.
type memoryRecords struct {
	mu      sync.Mutex
	records map[types.NamespacedName]*workloadapi.WorkloadCredential
}

func newMemoryRecords() *memoryRecords {
	return &memoryRecords{records: map[types.NamespacedName]*workloadapi.WorkloadCredential{}}
}

func recordKey(record *workloadapi.WorkloadCredential) types.NamespacedName {
	return types.NamespacedName{Namespace: record.Namespace, Name: record.Name}
}

func (m *memoryRecords) Get(_ context.Context, key types.NamespacedName) (*workloadapi.WorkloadCredential, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	record, ok := m.records[key]
	if !ok {
		return nil, apierrors.NewNotFound(testRecordResource, key.Name)
	}
	return record.DeepCopy(), nil
}

func (m *memoryRecords) Create(_ context.Context, record *workloadapi.WorkloadCredential) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.records[recordKey(record)]; ok {
		return apierrors.NewAlreadyExists(testRecordResource, record.Name)
	}
	record.UID, record.Generation, record.ResourceVersion = types.UID(uuid.NewString()), 1, "1"
	m.records[recordKey(record)] = record.DeepCopy()
	return nil
}

// Update writes record's metadata and spec, never its status.
func (m *memoryRecords) Update(_ context.Context, record *workloadapi.WorkloadCredential) error {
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

func (m *memoryRecords) Delete(_ context.Context, record *workloadapi.WorkloadCredential) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.current(record); err != nil {
		return err
	}
	delete(m.records, recordKey(record))
	return nil
}

// updateStatus writes record's status, as the issuer does.
func (m *memoryRecords) updateStatus(record *workloadapi.WorkloadCredential) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, err := m.current(record)
	if err != nil {
		return err
	}
	stored := current.DeepCopy()
	stored.Status = *record.Status.DeepCopy()
	m.store(stored)
	record.ResourceVersion = stored.ResourceVersion
	return nil
}

// current is the stored record that record names by UID and revision.
func (m *memoryRecords) current(record *workloadapi.WorkloadCredential) (*workloadapi.WorkloadCredential, error) {
	current, ok := m.records[recordKey(record)]
	if !ok {
		return nil, apierrors.NewNotFound(testRecordResource, record.Name)
	}
	if (record.UID != "" && record.UID != current.UID) || record.ResourceVersion != current.ResourceVersion {
		return nil, apierrors.NewConflict(testRecordResource, record.Name, fmt.Errorf("record changed"))
	}
	return current, nil
}

func (m *memoryRecords) store(record *workloadapi.WorkloadCredential) {
	revision, _ := strconv.Atoi(m.records[recordKey(record)].ResourceVersion)
	record.ResourceVersion = strconv.Itoa(revision + 1)
	m.records[recordKey(record)] = record
}
