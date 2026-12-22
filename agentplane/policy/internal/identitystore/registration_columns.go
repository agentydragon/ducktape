package identitystore

import (
	"errors"
	"fmt"
	"maps"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/reference"
	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/sqlcdb"
	"github.com/google/uuid"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// StandingWorkloadLabel names the standing workload declaration that holds a registration.
const StandingWorkloadLabel = "agentplane.allegedly.works/standing-workload-declaration-uid"

// registrationColumns is a live registration in its typed columns. The record's labels name
// exactly one holder: a Sandbox, an Action box's caller, or a standing workload declaration.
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

func columnsOf(record *workloadapi.WorkloadCredential) (registrationColumns, error) {
	columns := registrationColumns{generation: record.Generation}
	if err := columns.setHolder(record.Labels); err != nil {
		return columns, err
	}
	subject := record.Spec.Subject.Identity
	if subject == nil || subject.Name == "" {
		return columns, errors.New("registration must name an Identity")
	}
	if subject.UID == "" {
		return columns, errors.New("registration must pin an Identity UID")
	}
	uid, err := canonicaluuid.ParseCanonical(string(subject.UID))
	if err != nil {
		return columns, errors.New("invalid workload registration subject UID")
	}
	columns.subjectName, columns.subjectUID = subject.Name, uid
	if err := columns.setBinding(record.Spec); err != nil {
		return columns, err
	}
	return columns, columns.setStatus(record)
}

func (c *registrationColumns) setHolder(labels map[string]string) error {
	holder := maps.Clone(labels)
	take := func(key string) *string {
		value, ok := holder[key]
		delete(holder, key)
		if !ok {
			return nil
		}
		return &value
	}
	if unowned := take(requester.UnownedLabel); unowned == nil {
		c.environmentName, c.environmentUID = take(reference.SandboxLabel), take(reference.SandboxUIDLabel)
	} else if *unowned != "true" {
		return fmt.Errorf("label %s must be true", requester.UnownedLabel)
	} else if c.standingDeclarationUID = take(StandingWorkloadLabel); c.standingDeclarationUID == nil {
		c.actionBoxIdentityName, c.actionBoxIdentityUID = take(requester.ActionBoxIdentityLabel), take(requester.ActionBoxIdentityUIDLabel)
	}
	if len(holder) != 0 {
		return fmt.Errorf("workload registration labels %v name no single holder", labels)
	}
	return nil
}

func (c *registrationColumns) setBinding(spec workloadapi.WorkloadCredentialSpec) error {
	if pod := spec.Pod; pod != nil {
		if pod.Name == "" || pod.UID == "" {
			return errors.New("a registration's Pod needs its name and UID")
		}
		c.podName, c.podUID = &pod.Name, optional(string(pod.UID))
	}
	switch binding := spec.Binding; {
	case binding == nil:
		if spec.Pod != nil {
			return errors.New("a registration names a Pod only with a binding")
		}
	case binding.VMIUID != "" && binding.PodUID == "":
		c.vmiUID = optional(string(binding.VMIUID))
	case binding.PodUID != "" && binding.VMIUID == "":
		if spec.Pod == nil || spec.Pod.UID != binding.PodUID {
			return errors.New("a Pod binding names its own Pod")
		}
	default:
		return errors.New("a binding names exactly one Pod or VMI")
	}
	return nil
}

func (c *registrationColumns) setStatus(record *workloadapi.WorkloadCredential) error {
	status := record.Status
	if status.URI != "" || status.CredentialID != "" {
		uri, err := workloadid.ID{Namespace: record.Namespace, Name: record.Name, CredentialID: status.CredentialID}.URI()
		if err != nil || status.URI != uri {
			return errors.New("workload registration status has an inconsistent credential ID and URI")
		}
	}
	c.observedGeneration, c.credentialID, c.secretName = optional(status.ObservedGeneration), optional(status.CredentialID), optional(status.SecretName)
	if accepted := status.AcceptedBinding; accepted != nil {
		if (accepted.PodUID == "") == (accepted.VMIUID == "") {
			return errors.New("an accepted binding names exactly one Pod or VMI")
		}
		c.acceptedPodUID, c.acceptedVMIUID = optional(string(accepted.PodUID)), optional(string(accepted.VMIUID))
	}
	switch len(status.Conditions) {
	case 0:
		return nil
	case 1:
	default:
		return errors.New("a registration reports only its Ready condition")
	}
	ready := status.Conditions[0]
	if ready.Type != workloadapi.ConditionReady || ready.Reason == "" || ready.ObservedGeneration != status.ObservedGeneration ||
		(ready.Status != metav1.ConditionTrue && ready.Status != metav1.ConditionFalse) {
		return fmt.Errorf("unsupported registration condition %+v", ready)
	}
	c.ready, c.readyReason, c.readyMessage = new(ready.Status == metav1.ConditionTrue), &ready.Reason, &ready.Message
	return nil
}

func (c registrationColumns) sameHolder(other registrationColumns) bool {
	return value(c.environmentName) == value(other.environmentName) && value(c.environmentUID) == value(other.environmentUID) &&
		value(c.actionBoxIdentityName) == value(other.actionBoxIdentityName) &&
		value(c.actionBoxIdentityUID) == value(other.actionBoxIdentityUID) &&
		value(c.standingDeclarationUID) == value(other.standingDeclarationUID)
}

func (c registrationColumns) insert(namespace, name string, uid uuid.UUID) sqlcdb.InsertRegistrationParams {
	return sqlcdb.InsertRegistrationParams{
		Namespace: namespace, Name: name, UID: uid, Generation: &c.generation,
		EnvironmentName: c.environmentName, EnvironmentUID: c.environmentUID,
		ActionBoxIdentityName: c.actionBoxIdentityName, ActionBoxIdentityUID: c.actionBoxIdentityUID,
		StandingDeclarationUID: c.standingDeclarationUID,
		SubjectIdentityName:    c.subjectName, SubjectIdentityUID: &c.subjectUID,
		VmiUID: c.vmiUID, PodName: c.podName, PodUID: c.podUID,
	}
}

func (c registrationColumns) update(expected RegistrationVersion) sqlcdb.UpdateRegistrationParams {
	return sqlcdb.UpdateRegistrationParams{
		UID: expected.UID, Revision: expected.Revision, Generation: &c.generation,
		SubjectIdentityName: c.subjectName, SubjectIdentityUID: &c.subjectUID,
		VmiUID: c.vmiUID, PodName: c.podName, PodUID: c.podUID,
		ObservedGeneration: c.observedGeneration, CredentialID: c.credentialID, SecretName: c.secretName,
		AcceptedPodUID: c.acceptedPodUID, AcceptedVmiUID: c.acceptedVMIUID,
		Ready: c.ready, ReadyReason: c.readyReason, ReadyMessage: c.readyMessage,
	}
}

func recordOf(row sqlcdb.WorkloadRegistration) (*workloadapi.WorkloadCredential, error) {
	if row.Generation == nil || row.SubjectIdentityUID == nil {
		return nil, fmt.Errorf("workload registration %s/%s has no typed form", row.Namespace, row.Name)
	}
	record := &workloadapi.WorkloadCredential{
		ObjectMeta: metav1.ObjectMeta{Namespace: row.Namespace, Name: row.Name, UID: types.UID(row.UID.String()), Generation: *row.Generation},
		Spec: workloadapi.WorkloadCredentialSpec{Subject: workloadapi.Subject{Identity: &workloadapi.IdentitySubject{
			Name: row.SubjectIdentityName, UID: types.UID(row.SubjectIdentityUID.String()),
		}}},
	}
	switch {
	case row.EnvironmentUID != nil:
		record.Labels = map[string]string{reference.SandboxLabel: value(row.EnvironmentName), reference.SandboxUIDLabel: *row.EnvironmentUID}
	case row.ActionBoxIdentityUID != nil:
		record.Labels = map[string]string{
			requester.UnownedLabel: "true", requester.ActionBoxIdentityLabel: value(row.ActionBoxIdentityName),
			requester.ActionBoxIdentityUIDLabel: *row.ActionBoxIdentityUID,
		}
	default:
		record.Labels = map[string]string{requester.UnownedLabel: "true", StandingWorkloadLabel: value(row.StandingDeclarationUID)}
	}
	if row.PodUID != nil {
		record.Spec.Pod = &workloadapi.PodRef{Name: value(row.PodName), UID: types.UID(*row.PodUID)}
	}
	switch {
	case row.VmiUID != nil:
		record.Spec.Binding = &workloadapi.Binding{VMIUID: types.UID(*row.VmiUID)}
	case row.PodUID != nil:
		record.Spec.Binding = &workloadapi.Binding{PodUID: types.UID(*row.PodUID)}
	}
	status := &record.Status
	status.ObservedGeneration, status.CredentialID, status.SecretName = value(row.ObservedGeneration), value(row.CredentialID), value(row.SecretName)
	if status.CredentialID != "" {
		uri, err := workloadid.ID{Namespace: row.Namespace, Name: row.Name, CredentialID: status.CredentialID}.URI()
		if err != nil {
			return nil, fmt.Errorf("workload registration %s/%s: %w", row.Namespace, row.Name, err)
		}
		status.URI = uri
	}
	switch {
	case row.AcceptedVmiUID != nil:
		status.AcceptedBinding = &workloadapi.Binding{VMIUID: types.UID(*row.AcceptedVmiUID)}
	case row.AcceptedPodUID != nil:
		status.AcceptedBinding = &workloadapi.Binding{PodUID: types.UID(*row.AcceptedPodUID)}
	}
	if row.Ready != nil {
		ready := metav1.Condition{
			Type: workloadapi.ConditionReady, Status: metav1.ConditionFalse, Reason: value(row.ReadyReason), Message: value(row.ReadyMessage),
			ObservedGeneration: status.ObservedGeneration,
		}
		if *row.Ready {
			ready.Status = metav1.ConditionTrue
		}
		status.Conditions = []metav1.Condition{ready}
	}
	return record, nil
}
