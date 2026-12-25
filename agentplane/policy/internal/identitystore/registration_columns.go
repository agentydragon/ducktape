package identitystore

import (
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/sqlcdb"
	"github.com/google/uuid"
	"k8s.io/apimachinery/pkg/types"
)

// registrationColumns is a live registration in its typed columns. Exactly one holder's columns
// are set: an Environment's, an Action box caller's, or a standing workload declaration's.
type registrationColumns struct {
	generation                                  int64
	environmentName, environmentUID             *string
	actionBoxIdentityName, actionBoxIdentityUID *string
	standingDeclarationUID                      *string
	subjectName                                 string
	subjectUID                                  uuid.UUID
	vmiUID, podName, podUID                     *string
	observedGeneration                          *int64
	credentialID, secretName                    *string
	acceptedPodUID, acceptedVMIUID              *string
	ready                                       *bool
	readyReason, readyMessage                   *string
}

func optional[T comparable](value T) *T {
	var zero T
	if value == zero {
		return nil
	}
	return &value
}

func value[T any](pointer *T) T {
	var zero T
	if pointer == nil {
		return zero
	}
	return *pointer
}

func columnsOf(record registration.Registration) (registrationColumns, error) {
	if record.Namespace == "" || record.Name == "" || len(record.Name) > 200 || record.UID == uuid.Nil || record.Generation < 1 {
		return registrationColumns{}, errors.New("invalid workload registration metadata")
	}
	columns := registrationColumns{generation: record.Generation}
	switch holder := record.Holder.(type) {
	case registration.Environment:
		if holder.Name == "" || holder.UID == "" {
			return columns, errors.New("an Environment holder needs its name and UID")
		}
		columns.environmentName, columns.environmentUID = new(holder.Name), new(string(holder.UID))
	case registration.ActionBox:
		if holder.Caller.Name == "" || holder.Caller.UID == "" {
			return columns, errors.New("an Action box holder needs its caller's name and UID")
		}
		columns.actionBoxIdentityName, columns.actionBoxIdentityUID = new(holder.Caller.Name), new(string(holder.Caller.UID))
	case registration.Standing:
		if holder.DeclarationUID == "" {
			return columns, errors.New("a standing holder needs its declaration UID")
		}
		columns.standingDeclarationUID = new(string(holder.DeclarationUID))
	default:
		return columns, fmt.Errorf("unknown workload registration holder %T", record.Holder)
	}
	if record.Subject.Name == "" {
		return columns, errors.New("registration must name an Identity")
	}
	if record.Subject.UID == "" {
		return columns, errors.New("registration must pin an Identity UID")
	}
	uid, err := canonicaluuid.ParseCanonical(string(record.Subject.UID))
	if err != nil {
		return columns, errors.New("invalid workload registration subject UID")
	}
	columns.subjectName, columns.subjectUID = record.Subject.Name, uid
	if err := columns.setBinding(record.Binding); err != nil {
		return columns, err
	}
	return columns, columns.setStatus(record)
}

func (c *registrationColumns) setBinding(binding registration.Binding) error {
	pod := func(pod registration.Pod) error {
		if pod.Name == "" || pod.UID == "" {
			return errors.New("a registration's Pod needs its name and UID")
		}
		c.podName, c.podUID = new(pod.Name), new(string(pod.UID))
		return nil
	}
	switch binding := binding.(type) {
	case nil:
		return nil
	case registration.Pod:
		return pod(binding)
	case registration.VMI:
		if binding.UID == "" {
			return errors.New("a VMI binding needs its UID")
		}
		c.vmiUID = new(string(binding.UID))
		if binding.Launcher == nil {
			return nil
		}
		return pod(*binding.Launcher)
	default:
		return fmt.Errorf("unknown workload registration binding %T", binding)
	}
}

func (c *registrationColumns) setStatus(record registration.Registration) error {
	status := record.Status
	if status.CredentialID != "" {
		if _, err := record.URI(); err != nil {
			return fmt.Errorf("workload registration status: %w", err)
		}
	}
	c.observedGeneration, c.credentialID, c.secretName = optional(status.ObservedGeneration), optional(status.CredentialID), optional(status.SecretName)
	switch accepted := status.Accepted.(type) {
	case nil:
	case registration.PodIncarnation:
		c.acceptedPodUID = optional(string(accepted.UID))
	case registration.VMIIncarnation:
		c.acceptedVMIUID = optional(string(accepted.UID))
	default:
		return fmt.Errorf("unknown accepted incarnation %T", accepted)
	}
	if status.Accepted != nil && c.acceptedPodUID == nil && c.acceptedVMIUID == nil {
		return errors.New("an accepted incarnation needs its UID")
	}
	if ready := status.Ready; ready != nil {
		if ready.Reason == "" {
			return errors.New("a registration's Ready condition needs a reason")
		}
		c.ready, c.readyReason, c.readyMessage = new(ready.True), new(ready.Reason), new(ready.Message)
	}
	return nil
}

func (c registrationColumns) insert(record registration.Registration) sqlcdb.InsertRegistrationParams {
	return sqlcdb.InsertRegistrationParams{
		Namespace: record.Namespace, Name: record.Name, UID: record.UID, Generation: &c.generation,
		EnvironmentName: c.environmentName, EnvironmentUID: c.environmentUID,
		ActionBoxIdentityName: c.actionBoxIdentityName, ActionBoxIdentityUID: c.actionBoxIdentityUID,
		StandingDeclarationUID: c.standingDeclarationUID,
		SubjectIdentityName:    c.subjectName, SubjectIdentityUID: &c.subjectUID,
		VmiUID: c.vmiUID, PodName: c.podName, PodUID: c.podUID,
	}
}

// update writes the columns over the registration uid, if it is still at revision.
func (c registrationColumns) update(uid uuid.UUID, revision int64) sqlcdb.UpdateRegistrationParams {
	return sqlcdb.UpdateRegistrationParams{
		UID: uid, Revision: revision, Generation: &c.generation,
		SubjectIdentityName: c.subjectName, SubjectIdentityUID: &c.subjectUID,
		VmiUID: c.vmiUID, PodName: c.podName, PodUID: c.podUID,
		ObservedGeneration: c.observedGeneration, CredentialID: c.credentialID, SecretName: c.secretName,
		AcceptedPodUID: c.acceptedPodUID, AcceptedVmiUID: c.acceptedVMIUID,
		Ready: c.ready, ReadyReason: c.readyReason, ReadyMessage: c.readyMessage,
	}
}

func recordOf(row sqlcdb.WorkloadRegistration) (registration.Registration, error) {
	if row.Generation == nil || row.SubjectIdentityUID == nil {
		return registration.Registration{}, fmt.Errorf("workload registration %s/%s has no typed form", row.Namespace, row.Name)
	}
	record := registration.Registration{
		Namespace: row.Namespace, Name: row.Name, UID: row.UID, Revision: row.Revision, Generation: *row.Generation,
		Subject: registration.Identity{Name: row.SubjectIdentityName, UID: types.UID(row.SubjectIdentityUID.String())},
	}
	switch {
	case row.EnvironmentUID != nil:
		record.Holder = registration.Environment{Name: value(row.EnvironmentName), UID: types.UID(*row.EnvironmentUID)}
	case row.ActionBoxIdentityUID != nil:
		record.Holder = registration.ActionBox{Caller: registration.Identity{Name: value(row.ActionBoxIdentityName), UID: types.UID(*row.ActionBoxIdentityUID)}}
	case row.StandingDeclarationUID != nil:
		record.Holder = registration.Standing{DeclarationUID: types.UID(*row.StandingDeclarationUID)}
	default:
		return registration.Registration{}, fmt.Errorf("workload registration %s/%s names no holder", row.Namespace, row.Name)
	}
	var pod *registration.Pod
	if row.PodUID != nil {
		pod = &registration.Pod{Name: value(row.PodName), UID: types.UID(*row.PodUID)}
	}
	switch {
	case row.VmiUID != nil:
		record.Binding = registration.VMI{UID: types.UID(*row.VmiUID), Launcher: pod}
	case pod != nil:
		record.Binding = *pod
	}
	status := &record.Status
	status.ObservedGeneration, status.CredentialID, status.SecretName = value(row.ObservedGeneration), value(row.CredentialID), value(row.SecretName)
	switch {
	case row.AcceptedVmiUID != nil:
		status.Accepted = registration.VMIIncarnation{UID: types.UID(*row.AcceptedVmiUID)}
	case row.AcceptedPodUID != nil:
		status.Accepted = registration.PodIncarnation{UID: types.UID(*row.AcceptedPodUID)}
	}
	if row.Ready != nil {
		status.Ready = &registration.Condition{True: *row.Ready, Reason: value(row.ReadyReason), Message: value(row.ReadyMessage)}
	}
	return record, nil
}
