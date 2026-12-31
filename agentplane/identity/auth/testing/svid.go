// Package workloadauthtesting creates live Environment workload credentials: the Pod on an envtest API server, and its
// Environment's registration in a PolicyService fixture.
package workloadauthtesting

import (
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/google/uuid"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

type Workload struct {
	// Policy holds the Environment's registration.
	Policy *policyservice.Fixture
	// Environment identifies the Environment hosting the workload. An EnvironmentService fixture can seed
	// its own record with this identity.
	Environment metav1.ObjectMeta
	Identity    auth.Identity
	// Record is the Environment's registration as last written, issued and accepted for the Pod.
	Record    *registration.Registration
	Principal auth.Principal
	Subject   auth.IdentityPrincipal
	URI       string
}

// NewWorkload creates an Environment's Pod, and registers the Environment's credential in policy for a new Identity created
// through policy. Principal is the separate ServiceAccount identity a TokenReview of that Pod proves. No
// controller, issuer or kubelet runs.
func NewWorkload(t *testing.T, api *kubeapiserver.Server, policy *policyservice.Fixture, namespace, name string) Workload {
	t.Helper()
	return newWorkload(t, api, policy, namespace, name, nil)
}

// newWorkload runs the workload as identity, or as a new Identity named name that policy creates.
func newWorkload(t *testing.T, api *kubeapiserver.Server, policy *policyservice.Fixture, namespace, name string, identity *auth.Identity) Workload {
	t.Helper()
	pod, err := api.Pod(t.Context(), auth.Account{Namespace: namespace, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	account, err := api.Clientset.CoreV1().ServiceAccounts(namespace).Get(t.Context(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	principal := auth.Principal{Account: auth.Account{Namespace: namespace, Name: name}, ServiceAccountUID: string(account.UID), PodName: pod.Name, PodUID: string(pod.UID)}
	return registerWorkload(t, policy, principal, identity)
}

// NewRegisteredWorkload seeds an accepted Pod binding in PolicyService without starting Kubernetes.
// Tests that need Kubernetes objects or tokens must use NewWorkload.
func NewRegisteredWorkload(t *testing.T, policy *policyservice.Fixture, namespace, name string) Workload {
	t.Helper()
	principal := auth.Principal{
		Account: auth.Account{Namespace: namespace, Name: name}, ServiceAccountUID: uuid.NewString(),
		PodName: name + "-pod", PodUID: uuid.NewString(),
	}
	return registerWorkload(t, policy, principal, nil)
}

func registerWorkload(t *testing.T, policy *policyservice.Fixture, principal auth.Principal, identity *auth.Identity) Workload {
	t.Helper()
	namespace, name := principal.Account.Namespace, principal.Account.Name
	if identity == nil {
		created := policy.CreateIdentityAndWait(t, name)
		identity = &created
	}
	environment := metav1.ObjectMeta{Namespace: namespace, Name: name, UID: types.UID(uuid.NewString())}
	record := &registration.Registration{
		Namespace: namespace, Name: name, Holder: registration.Environment{Name: environment.Name, UID: environment.UID},
		Subject: registration.Identity{Name: identity.Name, UID: types.UID(identity.UID)},
		Binding: registration.Pod{Name: principal.PodName, UID: types.UID(principal.PodUID)},
	}
	policy.RegisterWorkload(t, record)
	workload := Workload{Policy: policy, Environment: environment, Identity: *identity, Record: record, Principal: principal}
	workload.URI = workload.Issue(t, strings.ReplaceAll(uuid.NewString(), "-", ""))
	workload.Subject = identitySubject(workload)
	return workload
}

// Issue writes the status the issuer would for credential id, accepted for the registration's current binding,
// and returns the URI a certificate for it carries. Issuing another ID revokes the previous one.
func (w Workload) Issue(t *testing.T, id string) string {
	t.Helper()
	namespace, name := w.Record.Namespace, w.Record.Name
	uri, err := workloadid.ID{Namespace: namespace, Name: name, CredentialID: id}.URI()
	if err != nil {
		t.Fatal(err)
	}
	w.Policy.ReportWorkload(t, namespace, name, registration.Status{
		CredentialID: id, SecretName: "svid-" + name + "-" + id, Accepted: registration.IncarnationOf(w.Policy.Workload(t, namespace, name).Binding),
		Ready: &registration.Condition{True: true, Reason: "Issued", Message: "test issued"},
	})
	*w.Record = w.Policy.Workload(t, namespace, name)
	return uri
}

// Update writes Record's subject and binding, as the Environment's requester would. Leaving an accepted binding clears
// the issued credential.
func (w Workload) Update(t *testing.T) {
	t.Helper()
	w.Policy.UpdateWorkload(t, w.Record.Namespace, w.Record.Name, w.Record.Subject, w.Record.Binding)
	*w.Record = w.Policy.Workload(t, w.Record.Namespace, w.Record.Name)
}

// Reregister revokes the registration and registers Record's holder, subject and binding in its place, unissued: a
// registration's holder changes only that way. A nil holder registers a standing workload.
func (w Workload) Reregister(t *testing.T) {
	t.Helper()
	w.Revoke(t)
	w.Record.Status = registration.Status{}
	w.Policy.RegisterWorkload(t, w.Record)
}

// Revoke revokes the registration, as deleting its Environment does.
func (w Workload) Revoke(t *testing.T) {
	t.Helper()
	w.Policy.RevokeWorkload(t, w.Record.Namespace, w.Record.Name)
}

// SVIDResolver resolves workload certificates in namespaces against the registrations in the workload's
// PolicyService, checking subjects against identities.
func (w Workload) SVIDResolver(t *testing.T, namespaces []string, identities auth.IdentityUIDReader) *auth.SVIDResolver {
	t.Helper()
	return w.Policy.SVIDResolver(t, namespaces, identities)
}

// NewWorkloadForIdentity creates an Environment credential in policy for an explicitly supplied existing Identity. It
// preserves that Identity when creating another Environment incarnation under the same name.
func NewWorkloadForIdentity(t *testing.T, api *kubeapiserver.Server, policy *policyservice.Fixture, namespace, name string, identity auth.Identity) Workload {
	t.Helper()
	if identity.Name == "" || identity.UID == "" {
		t.Fatal("an existing Identity incarnation is required")
	}
	return newWorkload(t, api, policy, namespace, name, &identity)
}

func identitySubject(workload Workload) auth.IdentityPrincipal {
	return auth.IdentityPrincipal{
		Identity: workload.Identity,
		Workload: auth.Workload{CredentialURI: workload.URI, Environment: auth.Environment{
			Name: workload.Environment.Name, UID: string(workload.Environment.UID),
		}},
		PodName: workload.Principal.PodName, PodUID: workload.Principal.PodUID,
	}
}
