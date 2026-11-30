// Package workloadauthtesting creates live Sandbox workload credentials on an envtest API server.
package workloadauthtesting

import (
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type Workload struct {
	Objects  client.WithWatch
	Sandbox  *sandboxapi.Sandbox
	Identity *policyapi.Identity
	// Record is the Sandbox's WorkloadCredential, issued and accepted for the Pod.
	Record    *workloadapi.WorkloadCredential
	Principal auth.Principal
	Subject   auth.IdentityPrincipal
	URI       string
}

// NewWorkload records a Sandbox, its Pod and Identity credential. Principal is the separate
// ServiceAccount identity a TokenReview of that Pod proves. No controller, issuer or kubelet runs.
func NewWorkload(t *testing.T, api *kubeapiserver.Server, namespace, name string) Workload {
	return newWorkload(t, api, namespace, name, namespace, nil)
}

func newWorkload(t *testing.T, api *kubeapiserver.Server, namespace, name, policyNamespace string, identity *policyapi.Identity) Workload {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, sandboxapi.AddToScheme, workloadapi.AddToScheme, policyapi.AddToScheme} {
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
	sandbox := &sandboxapi.Sandbox{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}, Spec: sandboxapi.SandboxSpec{Template: "test-template", Running: true}}
	if err := objects.Create(t.Context(), sandbox); err != nil {
		t.Fatal(err)
	}
	sandbox.Status = sandboxapi.SandboxStatus{
		RunnerCredential: &sandboxapi.RunnerCredential{Kind: sandboxapi.RunnerCredentialKindPod, PodUID: string(pod.UID)},
		Incarnation:      &sandboxapi.Incarnation{Name: pod.Name, UID: string(pod.UID)},
	}
	if err := objects.Status().Update(t.Context(), sandbox); err != nil {
		t.Fatal(err)
	}
	var account corev1.ServiceAccount
	if err := objects.Get(t.Context(), client.ObjectKeyFromObject(sandbox), &account); err != nil {
		t.Fatal(err)
	}
	if err := objects.Create(t.Context(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: policyNamespace}}); err != nil && !apierrors.IsAlreadyExists(err) {
		t.Fatal(err)
	}
	if identity == nil {
		identity = &policyapi.Identity{
			ObjectMeta: metav1.ObjectMeta{Namespace: policyNamespace, Name: name},
			Spec:       policyapi.IdentitySpec{Description: "test workload identity " + name},
		}
		if err := objects.Create(t.Context(), identity); err != nil {
			t.Fatal(err)
		}
	}
	record := &workloadapi.WorkloadCredential{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace, Name: name,
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(sandbox, sandboxapi.GroupVersion.WithKind(sandboxapi.SandboxKind))},
		},
		Spec: workloadapi.WorkloadCredentialSpec{
			Subject: workloadapi.Subject{Identity: &workloadapi.IdentitySubject{Name: identity.Name, UID: identity.UID}},
			Binding: &workloadapi.Binding{PodUID: pod.UID},
			Pod:     &workloadapi.PodRef{Name: pod.Name, UID: pod.UID},
		},
	}
	if err := objects.Create(t.Context(), record); err != nil {
		t.Fatal(err)
	}
	workload := Workload{Objects: objects, Sandbox: sandbox, Identity: identity, Record: record}
	workload.URI = workload.Issue(t, strings.ReplaceAll(uuid.NewString(), "-", ""))
	workload.Principal = auth.Principal{Account: auth.Account{Namespace: namespace, Name: name}, ServiceAccountUID: string(account.UID), PodName: pod.Name, PodUID: string(pod.UID)}
	workload.Subject = identitySubject(workload, identity)
	return workload
}

// Issue writes the status the issuer would for credential id, accepted for the record's binding,
// and returns the URI a certificate for it carries. Issuing another ID revokes the previous one.
func (w Workload) Issue(t *testing.T, id string) string {
	t.Helper()
	record := w.Record
	if err := w.Objects.Get(t.Context(), client.ObjectKeyFromObject(record), record); err != nil {
		t.Fatal(err)
	}
	uri, err := workloadid.ID{Namespace: record.Namespace, Name: record.Name, CredentialID: id}.URI()
	if err != nil {
		t.Fatal(err)
	}
	record.Status.ObservedGeneration = record.Generation
	record.Status.CredentialID, record.Status.URI, record.Status.SecretName = id, uri, "svid-"+record.Name+"-"+id
	record.Status.AcceptedBinding = record.Spec.Binding.DeepCopy()
	meta.SetStatusCondition(&record.Status.Conditions, metav1.Condition{
		Type: workloadapi.ConditionReady, Status: metav1.ConditionTrue, Reason: "Issued", Message: "test issued", ObservedGeneration: record.Generation,
	})
	if err := w.Objects.Status().Update(t.Context(), record); err != nil {
		t.Fatal(err)
	}
	return uri
}

// Revoke deletes the record, as deleting its Sandbox does once the garbage collector, which envtest
// does not run, follows the owner reference.
func (w Workload) Revoke(t *testing.T) {
	t.Helper()
	if err := w.Objects.Delete(t.Context(), w.Record); err != nil && !apierrors.IsNotFound(err) {
		t.Fatal(err)
	}
}

// Delete deletes the Sandbox and, as the garbage collector would, its record.
func (w Workload) Delete(t *testing.T) {
	t.Helper()
	if err := w.Objects.Delete(t.Context(), w.Sandbox); err != nil {
		t.Fatal(err)
	}
	w.Revoke(t)
}

// IdentityWorkload is a Workload whose record names an Identity in the policy namespace. Its
// Principal is still what a TokenReview of its Pod's token proves.
type IdentityWorkload struct{ Workload }

// NewIdentityWorkload creates a Sandbox and a new Identity in policyNamespace, with its credential
// pinned to that Identity incarnation.
func NewIdentityWorkload(t *testing.T, api *kubeapiserver.Server, namespace, name, policyNamespace string) IdentityWorkload {
	t.Helper()
	return IdentityWorkload{Workload: newWorkload(t, api, namespace, name, policyNamespace, nil)}
}

// NewWorkloadForIdentity creates a Sandbox credential for an explicitly supplied existing Identity.
// It preserves that Identity when creating another Sandbox incarnation under the same name.
func NewWorkloadForIdentity(t *testing.T, api *kubeapiserver.Server, namespace, name string, identity *policyapi.Identity) IdentityWorkload {
	t.Helper()
	if identity == nil || identity.Namespace == "" || identity.Name == "" || identity.UID == "" {
		t.Fatal("an existing Identity incarnation is required")
	}
	return IdentityWorkload{Workload: newWorkload(t, api, namespace, name, identity.Namespace, identity)}
}

// RunAs replaces workload's record with one naming identity, an existing Identity, as a Sandbox
// running as it would have; several workloads may run as one Identity.
func RunAs(t *testing.T, workload Workload, identity *policyapi.Identity) IdentityWorkload {
	t.Helper()
	ctx := t.Context()
	// A record's subject changes only with a new binding, so the record is replaced.
	record := workload.Record
	if err := workload.Objects.Delete(ctx, record); err != nil {
		t.Fatal(err)
	}
	workload.Record = &workloadapi.WorkloadCredential{
		ObjectMeta: metav1.ObjectMeta{Namespace: record.Namespace, Name: record.Name, OwnerReferences: record.OwnerReferences},
		Spec:       *record.Spec.DeepCopy(),
	}
	workload.Record.Spec.Subject = workloadapi.Subject{Identity: &workloadapi.IdentitySubject{Name: identity.Name, UID: identity.UID}}
	if err := workload.Objects.Create(ctx, workload.Record); err != nil {
		t.Fatal(err)
	}
	workload.Identity = identity
	workload.URI = workload.Issue(t, strings.ReplaceAll(uuid.NewString(), "-", ""))
	workload.Subject = identitySubject(workload, identity)
	return IdentityWorkload{Workload: workload}
}

func identitySubject(workload Workload, identity *policyapi.Identity) auth.IdentityPrincipal {
	return auth.IdentityPrincipal{
		Identity: auth.Identity{Name: identity.Name, UID: string(identity.UID)},
		Workload: auth.Workload{Namespace: workload.Record.Namespace, Name: workload.Record.Name, Owner: auth.ControllerOwner{
			APIVersion: sandboxapi.GroupVersion.String(), Kind: sandboxapi.SandboxKind,
			Name: workload.Sandbox.Name, UID: string(workload.Sandbox.UID),
		}},
		PodName: workload.Principal.PodName, PodUID: workload.Principal.PodUID,
	}
}

// policyReaderURI is the service identity the PolicyService fixture admits for Identity reads; its
// value does not matter to the tests that resolve Identities.
const policyReaderURI = peertls.SessionsURI

// IdentityUIDs serves the real PolicyService over objects and returns the Identity UID source a
// service built on identitycache has: a cache following that service's Identity watch. An Identity
// created, replaced or deleted through objects reaches it after the watch event, so a test that
// asserts on such a change waits for it.
func IdentityUIDs(t *testing.T, objects client.WithWatch, policyNamespace string) auth.IdentityUIDReader {
	t.Helper()
	return identityUIDs(t, policyservice.ServeObjects(t, objects, policyNamespace, policyReaderURI))
}

// IdentityUIDsFromConfig is IdentityUIDs over a new client of config.
func IdentityUIDsFromConfig(t *testing.T, config *rest.Config, policyNamespace string) auth.IdentityUIDReader {
	t.Helper()
	return identityUIDs(t, policyservice.Serve(t, config, policyNamespace, policyReaderURI))
}

func identityUIDs(t *testing.T, peer identitycache.Peer) auth.IdentityUIDReader {
	t.Helper()
	identities, stop, err := identitycache.Start(t.Context(), peer, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	if err := identities.WaitCurrent(t.Context()); err != nil {
		t.Fatal(err)
	}
	return identities
}
