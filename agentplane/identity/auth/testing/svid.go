// Package workloadauthtesting creates live Sandbox workload credentials: the Pod on an envtest API server, and its
// Sandbox's registration in a PolicyService fixture.
package workloadauthtesting

import (
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type Workload struct {
	// Objects reads and writes the Pod on the test API server.
	Objects client.WithWatch
	// Policy holds the Sandbox's registration.
	Policy *policyservice.Fixture
	// Sandbox is the Sandbox the workload runs in, acting as Identity. Nothing records it: a test whose
	// EnvironmentService reads it records it there.
	Sandbox  *sandboxapi.Sandbox
	Identity auth.Identity
	// Record is the Sandbox's registration as last written, issued and accepted for the Pod.
	Record    *workloadapi.WorkloadCredential
	Principal auth.Principal
	Subject   auth.IdentityPrincipal
	URI       string
}

// PolicyWithWorkloadReader serves PolicyService over the live API server, with workload lookup
// granted to workloadReaderURI and the usual fixture permissions granted to clientURI.
func PolicyWithWorkloadReader(t *testing.T, api *kubeapiserver.Server, policyNamespace, clientURI, workloadReaderURI string, workloadNamespaces []string) (*policyservice.Fixture, identitycache.Peer) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := policyapi.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	objects, err := client.NewWithWatch(api.Config, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	return policyservice.NewWithWorkloadReader(t, objects, policyNamespace, clientURI, workloadReaderURI, workloadNamespaces)
}

// NewWorkload creates a Sandbox's Pod, and registers the Sandbox's credential in policy for a new Identity created
// through policy. Principal is the separate ServiceAccount identity a TokenReview of that Pod proves. No
// controller, issuer or kubelet runs.
func NewWorkload(t *testing.T, api *kubeapiserver.Server, policy *policyservice.Fixture, namespace, name string) Workload {
	return newWorkload(t, api, policy, namespace, name, nil)
}

// newWorkload runs the workload as identity, or as a new Identity named name that policy creates.
func newWorkload(t *testing.T, api *kubeapiserver.Server, policy *policyservice.Fixture, namespace, name string, identity *auth.Identity) Workload {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, policyapi.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	objects, err := client.NewWithWatch(api.Config, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	pod, err := api.Pod(t.Context(), auth.Account{Namespace: namespace, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	var account corev1.ServiceAccount
	if err := objects.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: name}, &account); err != nil {
		t.Fatal(err)
	}
	if identity == nil {
		created := policy.CreateIdentityAndWait(t, name)
		identity = &auth.Identity{Name: created.Name, UID: created.UID}
	}
	sandbox := &sandboxapi.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, UID: types.UID(uuid.NewString())},
		Spec: sandboxapi.SandboxSpec{
			Template: "test-template", Running: true, Identity: &sandboxapi.IdentityRef{Name: identity.Name, UID: identity.UID},
		},
		Status: sandboxapi.SandboxStatus{
			RunnerCredential: &sandboxapi.RunnerCredential{Kind: sandboxapi.RunnerCredentialKindPod, PodUID: string(pod.UID)},
			Incarnation:      &sandboxapi.Incarnation{Name: pod.Name, UID: string(pod.UID)},
		},
	}
	record := &workloadapi.WorkloadCredential{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace, Name: name,
			Labels: map[string]string{sandboxapi.SandboxLabel: sandbox.Name, sandboxapi.SandboxUIDLabel: string(sandbox.UID)},
		},
		Spec: workloadapi.WorkloadCredentialSpec{
			Subject: workloadapi.Subject{Identity: &workloadapi.IdentitySubject{Name: identity.Name, UID: types.UID(identity.UID)}},
			Binding: &workloadapi.Binding{PodUID: pod.UID},
			Pod:     &workloadapi.PodRef{Name: pod.Name, UID: pod.UID},
		},
	}
	policy.RegisterWorkload(t, record)
	workload := Workload{Objects: objects, Policy: policy, Sandbox: sandbox, Identity: *identity, Record: record}
	workload.URI = workload.Issue(t, strings.ReplaceAll(uuid.NewString(), "-", ""))
	workload.Principal = auth.Principal{Account: auth.Account{Namespace: namespace, Name: name}, ServiceAccountUID: string(account.UID), PodName: pod.Name, PodUID: string(pod.UID)}
	workload.Subject = identitySubject(workload, *identity)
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
	current := w.Policy.Workload(t, namespace, name)
	status := workloadapi.WorkloadCredentialStatus{
		CredentialID: id, URI: uri, SecretName: "svid-" + name + "-" + id, AcceptedBinding: current.Spec.Binding.DeepCopy(),
	}
	meta.SetStatusCondition(&status.Conditions, metav1.Condition{
		Type: workloadapi.ConditionReady, Status: metav1.ConditionTrue, Reason: "Issued", Message: "test issued", ObservedGeneration: current.Generation,
	})
	w.Policy.ReportWorkload(t, namespace, name, status)
	*w.Record = *w.Policy.Workload(t, namespace, name)
	return uri
}

// Update writes the spec of Record, as the Sandbox's requester would. Leaving an accepted binding clears the issued
// credential.
func (w Workload) Update(t *testing.T) {
	t.Helper()
	w.Policy.UpdateWorkload(t, w.Record.Namespace, w.Record.Name, w.Record.Spec)
	*w.Record = *w.Policy.Workload(t, w.Record.Namespace, w.Record.Name)
}

// Reregister revokes the registration and registers Record in its place, unissued: a registration's labels and
// subject change only that way.
func (w Workload) Reregister(t *testing.T) {
	t.Helper()
	w.Revoke(t)
	w.Record.Status = workloadapi.WorkloadCredentialStatus{}
	w.Policy.RegisterWorkload(t, w.Record)
}

// Revoke revokes the registration, as deleting its Sandbox does.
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

// IdentityWorkload is a Workload whose record names an Identity in the policy namespace. Its
// Principal is still what a TokenReview of its Pod's token proves.
type IdentityWorkload struct{ Workload }

// NewIdentityWorkload creates a Sandbox and, through policy, a new Identity named name in policy's namespace,
// with its credential pinned to that Identity incarnation.
func NewIdentityWorkload(t *testing.T, api *kubeapiserver.Server, policy *policyservice.Fixture, namespace, name string) IdentityWorkload {
	t.Helper()
	return IdentityWorkload{Workload: newWorkload(t, api, policy, namespace, name, nil)}
}

// NewWorkloadForIdentity creates a Sandbox credential in policy for an explicitly supplied existing Identity. It
// preserves that Identity when creating another Sandbox incarnation under the same name.
func NewWorkloadForIdentity(t *testing.T, api *kubeapiserver.Server, policy *policyservice.Fixture, namespace, name string, identity auth.Identity) IdentityWorkload {
	t.Helper()
	if identity.Name == "" || identity.UID == "" {
		t.Fatal("an existing Identity incarnation is required")
	}
	return IdentityWorkload{Workload: newWorkload(t, api, policy, namespace, name, &identity)}
}

// RunAs replaces workload's registration with one naming identity, an existing Identity, as a Sandbox
// running as it would have; several workloads may run as one Identity.
func RunAs(t *testing.T, workload Workload, identity auth.Identity) IdentityWorkload {
	t.Helper()
	// A registration's subject changes only with a new binding, so it is replaced.
	workload.Record = workload.Record.DeepCopy()
	workload.Record.Spec.Subject = workloadapi.Subject{Identity: &workloadapi.IdentitySubject{Name: identity.Name, UID: types.UID(identity.UID)}}
	workload.Reregister(t)
	workload.Identity = identity
	workload.Sandbox = workload.Sandbox.DeepCopy()
	workload.Sandbox.Spec.Identity = &sandboxapi.IdentityRef{Name: identity.Name, UID: identity.UID}
	workload.URI = workload.Issue(t, strings.ReplaceAll(uuid.NewString(), "-", ""))
	workload.Subject = identitySubject(workload, identity)
	return IdentityWorkload{Workload: workload}
}

func identitySubject(workload Workload, identity auth.Identity) auth.IdentityPrincipal {
	return auth.IdentityPrincipal{
		Identity: identity,
		Workload: auth.Workload{Namespace: workload.Record.Namespace, Name: workload.Record.Name, Owner: auth.ControllerOwner{
			APIVersion: sandboxapi.GroupVersion.String(), Kind: sandboxapi.SandboxKind,
			Name: workload.Sandbox.Name, UID: string(workload.Sandbox.UID),
		}},
		PodName: workload.Principal.PodName, PodUID: workload.Principal.PodUID,
	}
}
