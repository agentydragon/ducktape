// Package memoryrecords keeps workload registrations in memory as PolicyService's store does, for
// tests of the requester, the issuer and the resolver without PostgreSQL.
package memoryrecords

import (
	"context"
	"sync"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/google/uuid"
)

type key struct{ namespace, name string }

type Records struct {
	mu      sync.Mutex
	records map[key]registration.Registration
}

func New() *Records { return &Records{records: map[key]registration.Registration{}} }

func (m *Records) Get(_ context.Context, namespace, name string) (registration.Registration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	record, ok := m.records[key{namespace, name}]
	if !ok {
		return registration.Registration{}, registration.ErrNotFound
	}
	return record, nil
}

func (m *Records) GetByIssuedURI(_ context.Context, uri string) (registration.Registration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, record := range m.records {
		if issued, err := record.URI(); err == nil && issued == uri {
			return record, nil
		}
	}
	return registration.Registration{}, registration.ErrNotFound
}

func (m *Records) List(_ context.Context, namespace string) ([]registration.Registration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var result []registration.Registration
	for key, record := range m.records {
		if key.namespace == namespace {
			result = append(result, record)
		}
	}
	return result, nil
}

func (m *Records) Create(_ context.Context, record registration.Registration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.records[key{record.Namespace, record.Name}]; ok {
		return registration.ErrExists
	}
	record.UID, record.Revision, record.Generation, record.Status = uuid.New(), 1, 1, registration.Status{}
	m.records[key{record.Namespace, record.Name}] = record
	return nil
}

// Update writes record's subject and binding. Unlike PolicyService's store, it keeps the issuer's
// status across a new binding.
func (m *Records) Update(_ context.Context, record registration.Registration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, err := m.current(record)
	if err != nil {
		return err
	}
	if current.Subject != record.Subject || !registration.SameBinding(current.Binding, record.Binding) {
		current.Generation++
	}
	current.Subject, current.Binding = record.Subject, record.Binding
	m.store(current)
	return nil
}

func (m *Records) Revoke(_ context.Context, record registration.Registration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.current(record); err != nil {
		return err
	}
	delete(m.records, key{record.Namespace, record.Name})
	return nil
}

func (m *Records) Report(_ context.Context, record registration.Registration, status registration.Status) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, err := m.current(record)
	if err != nil {
		return err
	}
	current.Status = status
	m.store(current)
	return nil
}

func (m *Records) current(record registration.Registration) (registration.Registration, error) {
	current, ok := m.records[key{record.Namespace, record.Name}]
	if !ok {
		return registration.Registration{}, registration.ErrNotFound
	}
	if (record.UID != uuid.Nil && record.UID != current.UID) || record.Revision != current.Revision {
		return registration.Registration{}, registration.ErrChanged
	}
	return current, nil
}

func (m *Records) store(record registration.Registration) {
	record.Revision++
	m.records[key{record.Namespace, record.Name}] = record
}
