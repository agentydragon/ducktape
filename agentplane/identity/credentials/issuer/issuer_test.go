package issuer

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
	"testing"
	"time"

	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/resolver"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/testing/memoryrecords"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const (
	testNamespace  = "test-issuance"
	testIssuer     = "test-workload-issuer"
	subjectAccount = "test-agent"
	subjectUID     = "00000000-0000-4000-8000-0000000000a1"
)

func requestedIdentity() requester.Identity {
	return requester.Identity{Name: subjectAccount, UID: types.UID(subjectUID)}
}

// world is one test's registrations, its Certificates and Secrets, and the issuer over them. The
// test plays cert-manager.
type world struct {
	records *memoryrecords.Records
	objects client.Client
	issuer  *Reconciler
	ca      *transporttesting.CA
}

func newWorld(t *testing.T) *world {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	objects := clientfake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(NewCertificate()).Build()
	records := memoryrecords.New()
	return &world{
		records: records, objects: objects, ca: transporttesting.NewCA(t),
		issuer: &Reconciler{Registrations: records, Client: objects, APIReader: objects, Issuer: testIssuer},
	}
}

// provision is one pass of the Policy Controller's provisioner over the namespace.
func (w *world) provision(t *testing.T) {
	t.Helper()
	if err := w.issuer.SweepRevoked(t.Context(), testNamespace); err != nil {
		t.Fatal(err)
	}
	records, err := w.records.List(t.Context(), testNamespace)
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range records {
		if _, err := w.issuer.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(&record)}); err != nil {
			t.Fatal(err)
		}
	}
}

// eventually provisions until check holds. Each step of issuance takes one pass.
func (w *world) eventually(t *testing.T, what string, check func() (bool, string)) {
	t.Helper()
	for range 5 {
		if ok, _ := check(); ok {
			return
		}
		w.provision(t)
	}
	if ok, state := check(); !ok {
		t.Fatalf("provisioning did not settle %s; last: %s", what, state)
	}
}

func owner(name string) requester.Owner {
	return requester.ForSandbox(testNamespace, name, types.UID("0f0e0d0c-0b0a-4908-8706-"+fmt.Sprintf("%012x", len(name))))
}

func (w *world) requester() requester.Requester { return requester.ForRecords(w.records) }

func (w *world) get(t *testing.T, name string) *workloadapi.WorkloadCredential {
	t.Helper()
	record, err := w.records.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	return record
}

// observed provisions until the issuer has computed status for the record's current generation.
func (w *world) observed(t *testing.T, name string) *workloadapi.WorkloadCredential {
	t.Helper()
	var record *workloadapi.WorkloadCredential
	w.eventually(t, "the issuer to observe "+name, func() (bool, string) {
		record = w.get(t, name)
		return record.Status.ObservedGeneration == record.Generation && record.Status.CredentialID != "", fmt.Sprintf("%+v", record.Status)
	})
	return record
}

func (w *world) certificate(t *testing.T, name string) (*unstructured.Unstructured, error) {
	t.Helper()
	certificate := NewCertificate()
	return certificate, w.objects.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: name}, certificate)
}

// awaitCertificate provisions until the issuer has created the Certificate.
func (w *world) awaitCertificate(t *testing.T, name string) *unstructured.Unstructured {
	t.Helper()
	var issued *unstructured.Unstructured
	w.eventually(t, "Certificate "+name, func() (bool, string) {
		var err error
		issued, err = w.certificate(t, name)
		if apierrors.IsNotFound(err) {
			return false, err.Error()
		}
		if err != nil {
			t.Fatal(err)
		}
		return true, ""
	})
	return issued
}

// issue does what cert-manager would for the Certificate named in the record's status: marks it
// Ready and writes its Secret, labelled from secretTemplate.
func (w *world) issue(t *testing.T, record *workloadapi.WorkloadCredential) {
	t.Helper()
	ctx := t.Context()
	issued := w.awaitCertificate(t, record.Status.SecretName)
	labels, _, _ := unstructured.NestedStringMap(issued.Object, "spec", "secretTemplate", "labels")
	uris, _, _ := unstructured.NestedStringSlice(issued.Object, "spec", "uris")
	config := w.ca.IssueWithUsage(t, uris[0], x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth)
	pair := map[string][]byte{}
	for key, file := range map[string]string{corev1.TLSCertKey: config.CertFile, corev1.TLSPrivateKeyKey: config.KeyFile} {
		content, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		pair[key] = content
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: testNamespace, Name: record.Status.SecretName, Labels: labels,
			Annotations: map[string]string{certificateNameAnnotation: issued.GetName()},
		},
		Type: corev1.SecretTypeTLS, Data: pair,
	}
	if err := w.objects.Create(ctx, secret); apierrors.IsAlreadyExists(err) {
		if err := w.objects.Update(ctx, secret); err != nil {
			t.Fatal(err)
		}
	} else if err != nil {
		t.Fatal(err)
	}
	if err := unstructured.SetNestedSlice(issued.Object, []interface{}{map[string]interface{}{
		"type": "Ready", "status": "True", "reason": "Ready", "message": "test issued", "lastTransitionTime": time.Now().UTC().Format(time.RFC3339),
	}}, "status", "conditions"); err != nil {
		t.Fatal(err)
	}
	if err := w.objects.Status().Update(ctx, issued); err != nil {
		t.Fatal(err)
	}
}

func (w *world) ensureIssued(t *testing.T, requests requester.Requester, request requester.Request) requester.Issued {
	t.Helper()
	var issued requester.Issued
	w.eventually(t, "issuance for "+request.Owner.Name, func() (bool, string) {
		credential, err := requests.Ensure(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		issued, _ = credential.(requester.Issued)
		return issued.ID != "", fmt.Sprintf("%+v", credential)
	})
	return issued
}

func (w *world) leaf(t *testing.T, name string) *x509.Certificate {
	t.Helper()
	var secret corev1.Secret
	if err := w.objects.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: name}, &secret); err != nil {
		t.Fatal(err)
	}
	pair, err := tls.X509KeyPair(secret.Data[corev1.TLSCertKey], secret.Data[corev1.TLSPrivateKeyKey])
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

// subjectView is the Identity lookup available to the resolver; the issuer never reads Identities.
type subjectView struct{}

func (subjectView) GetIdentityUID(_ context.Context, name string) (string, bool, error) {
	return subjectUID, name == subjectAccount, nil
}

func (w *world) resolver(t *testing.T) *resolver.Resolver {
	t.Helper()
	resolves, err := resolver.New(w.records.Reader(), []string{testNamespace}, subjectView{})
	if err != nil {
		t.Fatal(err)
	}
	return resolves
}

// An owner's request is issued: the record's status names a fresh ID, its URI and a Secret, the
// Certificate asks the workload issuer for exactly that URI, and the requester sees it only once
// the Secret holds the key pair.
func TestARequestIsIssued(t *testing.T) {
	w := newWorld(t)
	requests := w.requester()
	request := requester.Request{Owner: owner("test-issued"), Subject: requestedIdentity()}
	if _, err := requests.Ensure(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	record := w.observed(t, "test-issued")
	id := record.Status.CredentialID
	if !validCredentialID(id) || record.Status.URI != "spiffe://agentplane/"+testNamespace+"/test-issued/"+id ||
		record.Status.SecretName != "svid-test-issued-"+id || record.Status.AcceptedBinding != nil {
		t.Fatalf("status %+v", record.Status)
	}
	if credential, err := requests.Ensure(t.Context(), request); err != nil || credential.(requester.Pending).Reason != "CertificatePending" {
		t.Fatalf("before cert-manager: %+v, %v", credential, err)
	}
	issued := w.awaitCertificate(t, record.Status.SecretName)
	spec, _, _ := unstructured.NestedMap(issued.Object, "spec")
	if uris := spec["uris"].([]interface{}); len(uris) != 1 || uris[0] != record.Status.URI ||
		spec["issuerRef"].(map[string]interface{})["name"] != testIssuer || len(issued.GetOwnerReferences()) != 0 ||
		issued.GetAnnotations()[RegistrationOwnerAnnotation] != string(record.UID) ||
		issued.GetLabels()[RecordUIDLabel] != string(record.UID) || issued.GetLabels()[CredentialIDLabel] != id {
		t.Fatalf("Certificate %+v", issued.Object)
	}
	w.issue(t, record)
	if got := w.ensureIssued(t, requests, request); got != (requester.Issued{ID: id, URI: record.Status.URI, SecretName: record.Status.SecretName}) {
		t.Fatalf("issued %+v", got)
	}
}

// A credential ID lives exactly as long as its accepted binding: the first binding accepts the ID
// the incarnation was started with, and a new one is minted only when the binding leaves it.
// Superseded Certificates and their Secrets go once the new generation is issued.
func TestAFreshIDOnlyWhenTheBindingChanges(t *testing.T) {
	ctx := t.Context()
	w := newWorld(t)
	requests := w.requester()
	resolves := w.resolver(t)
	request := requester.Request{Owner: owner("test-rotation"), Subject: requestedIdentity()}
	if _, err := requests.Ensure(ctx, request); err != nil {
		t.Fatal(err)
	}
	w.issue(t, w.observed(t, "test-rotation"))
	started := w.ensureIssued(t, requests, request)

	firstPod := types.UID("11111111-1111-4111-8111-111111111111")
	request.Binding = requester.Pod{Name: "test-pod", UID: firstPod}
	accepted := w.ensureIssued(t, requests, request)
	if accepted.ID != started.ID || !accepted.Accepted {
		t.Fatalf("the first binding did not accept the ID it was started with: %+v then %+v", started, accepted)
	}
	firstLeaf := w.leaf(t, accepted.SecretName)
	if peer, err := resolves.Resolve(ctx, firstLeaf); err != nil || peer.Binding.PodUID != firstPod {
		t.Fatalf("resolved %+v, %v", peer, err)
	}

	// cert-manager renewing the key under the same Certificate keeps the ID.
	w.issue(t, w.get(t, "test-rotation"))
	if again := w.ensureIssued(t, requests, request); again != accepted {
		t.Fatalf("renewal changed the credential: %+v then %+v", accepted, again)
	}

	// Clearing the binding revokes at once and rotates.
	request.Binding = nil
	if _, err := requests.Ensure(ctx, request); err != nil {
		t.Fatal(err)
	}
	cleared := w.observed(t, "test-rotation")
	if cleared.Status.CredentialID == accepted.ID || cleared.Status.AcceptedBinding != nil {
		t.Fatalf("clearing the binding kept the ID: %+v", cleared.Status)
	}
	if _, err := resolves.Resolve(ctx, firstLeaf); err == nil {
		t.Fatal("the cleared incarnation's certificate still resolves")
	}
	w.issue(t, cleared)
	restarted := w.ensureIssued(t, requests, request)

	// The old generation goes once the new one is issued.
	w.eventually(t, "the superseded Certificate and Secret to go", func() (bool, string) {
		_, certificateErr := w.certificate(t, accepted.SecretName)
		secretErr := w.objects.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: accepted.SecretName}, &corev1.Secret{})
		return apierrors.IsNotFound(certificateErr) && apierrors.IsNotFound(secretErr), fmt.Sprintf("%v, %v", certificateErr, secretErr)
	})
	if _, err := w.certificate(t, restarted.SecretName); err != nil {
		t.Fatalf("the current Certificate went too: %v", err)
	}

	// Replacing the binding with another Pod rotates too, and the new Pod accepts the fresh ID.
	request.Binding = requester.Pod{Name: "test-pod", UID: "22222222-2222-4222-8222-222222222222"}
	if accepted := w.ensureIssued(t, requests, request); accepted.ID != restarted.ID || !accepted.Accepted {
		t.Fatalf("binding after a fresh ID: %+v", accepted)
	}
	request.Binding = requester.Pod{Name: "test-pod", UID: "33333333-3333-4333-8333-333333333333"}
	if _, err := requests.Ensure(ctx, request); err != nil {
		t.Fatal(err)
	}
	replaced := w.observed(t, "test-rotation")
	if replaced.Status.CredentialID == restarted.ID || replaced.Status.AcceptedBinding == nil || replaced.Status.AcceptedBinding.PodUID != "33333333-3333-4333-8333-333333333333" {
		t.Fatalf("replacing the binding: %+v", replaced.Status)
	}
}

// An ownerless box mounts its issued Secret before it can bind the Pod. Accepting that first
// binding must keep the mounted Secret; replacing or clearing an accepted binding must rotate it.
func TestAnOwnerlessBoxKeepsItsMountedSecretUntilTheBindingChanges(t *testing.T) {
	ctx := t.Context()
	w := newWorld(t)
	requests := w.requester()
	resolves := w.resolver(t)
	request := requester.Request{
		Owner:   requester.Owner{Namespace: testNamespace, Name: "test-ownerless-box", Holder: requester.Unowned{Labels: map[string]string{"test-caller": "first"}}},
		Subject: requestedIdentity(),
	}
	if _, err := requests.Ensure(ctx, request); err != nil {
		t.Fatal(err)
	}
	w.issue(t, w.observed(t, request.Owner.Name))
	started := w.ensureIssued(t, requests, request)
	mountedLeaf := w.leaf(t, started.SecretName)

	firstPod := types.UID("55555555-5555-4555-8555-555555555555")
	request.Binding = requester.Pod{Name: "test-box-pod", UID: firstPod}
	if _, err := requests.Ensure(ctx, request); err != nil {
		t.Fatal(err)
	}
	bound := w.observed(t, request.Owner.Name)
	if bound.Status.CredentialID != started.ID || bound.Status.SecretName != started.SecretName {
		t.Fatalf("first binding changed the mounted credential: %+v then %+v", started, bound.Status)
	}
	accepted := w.ensureIssued(t, requests, request)
	if !accepted.Accepted {
		t.Fatalf("first Pod did not accept its mounted credential: %+v", accepted)
	}
	if peer, err := resolves.Resolve(ctx, mountedLeaf); err != nil || peer.Binding.PodUID != firstPod {
		t.Fatalf("the mounted credential resolved %+v, %v", peer, err)
	}
	if err := w.objects.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: started.SecretName}, &corev1.Secret{}); err != nil {
		t.Fatalf("the first Pod's mounted Secret disappeared: %v", err)
	}

	request.Binding = requester.Pod{Name: "test-box-pod", UID: "66666666-6666-4666-8666-666666666666"}
	if _, err := requests.Ensure(ctx, request); err != nil {
		t.Fatal(err)
	}
	replaced := w.observed(t, request.Owner.Name)
	if replaced.Status.CredentialID == started.ID || replaced.Status.SecretName == started.SecretName {
		t.Fatalf("replacement Pod reused the old credential: %+v", replaced.Status)
	}
	if _, err := resolves.Resolve(ctx, mountedLeaf); err == nil {
		t.Fatal("the previous Pod's mounted credential still resolves")
	}
	w.issue(t, replaced)
	replacement := w.ensureIssued(t, requests, request)
	replacementLeaf := w.leaf(t, replacement.SecretName)
	w.eventually(t, "the superseded mounted Secret to go", func() (bool, string) {
		err := w.objects.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: started.SecretName}, &corev1.Secret{})
		return apierrors.IsNotFound(err), fmt.Sprint(err)
	})

	request.Binding = nil
	if _, err := requests.Ensure(ctx, request); err != nil {
		t.Fatal(err)
	}
	cleared := w.observed(t, request.Owner.Name)
	if cleared.Status.CredentialID == replacement.ID || cleared.Status.SecretName == replacement.SecretName || cleared.Status.SecretName == started.SecretName {
		t.Fatalf("clearing the binding reused an earlier Secret: %+v", cleared.Status)
	}
	if _, err := resolves.Resolve(ctx, replacementLeaf); err == nil {
		t.Fatal("clearing the binding left the replacement Pod's credential valid")
	}
	w.issue(t, cleared)
	restarted := w.ensureIssued(t, requests, request)
	request.Binding = requester.Pod{Name: "test-box-pod", UID: "77777777-7777-4777-8777-777777777777"}
	if rebound := w.ensureIssued(t, requests, request); rebound.ID != restarted.ID || rebound.SecretName != restarted.SecretName || !rebound.Accepted {
		t.Fatalf("the next Pod's first binding changed its mounted credential: %+v then %+v", restarted, rebound)
	}
}

// A standing workload has no owner and no binding: its ID and Secret name never change.
func TestAStandingWorkloadKeepsItsCredential(t *testing.T) {
	ctx := t.Context()
	w := newWorld(t)
	record := &workloadapi.WorkloadCredential{
		ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "test-standing"},
		Spec:       workloadapi.WorkloadCredentialSpec{Subject: workloadapi.Subject{Identity: &workloadapi.IdentitySubject{Name: subjectAccount, UID: types.UID(subjectUID)}}},
	}
	if err := w.records.Create(ctx, record); err != nil {
		t.Fatal(err)
	}
	issued := w.observed(t, "test-standing")
	if issued.Status.SecretName != "svid-test-standing" {
		t.Fatalf("standing Secret name %q", issued.Status.SecretName)
	}
	w.issue(t, issued)
	w.issue(t, w.get(t, "test-standing"))
	w.eventually(t, "the standing record to be Ready", func() (bool, string) {
		current := w.get(t, "test-standing")
		ready := current.Status.Conditions
		return len(ready) == 1 && ready[0].Status == metav1.ConditionTrue && current.Status.CredentialID == issued.Status.CredentialID, fmt.Sprintf("%+v", current.Status)
	})
	if _, err := w.resolver(t).Resolve(ctx, w.leaf(t, "svid-test-standing")); err != nil {
		t.Fatal(err)
	}
}

// Deleting the record is emergency revocation: the next lookup refuses the old ID, and the
// provisioner deletes its Certificate, then its Secret.
func TestRevokingDeletesTheRecordAndItsSecret(t *testing.T) {
	ctx := t.Context()
	w := newWorld(t)
	requests := w.requester()
	request := requester.Request{Owner: owner("test-revoked"), Subject: requestedIdentity()}
	if _, err := requests.Ensure(ctx, request); err != nil {
		t.Fatal(err)
	}
	w.issue(t, w.observed(t, "test-revoked"))
	w.ensureIssued(t, requests, request)
	request.Binding = requester.Pod{Name: "test-pod", UID: "44444444-4444-4444-8444-444444444444"}
	accepted := w.ensureIssued(t, requests, request)
	revokedLeaf := w.leaf(t, accepted.SecretName)
	resolves := w.resolver(t)
	if _, err := resolves.Resolve(ctx, revokedLeaf); err != nil {
		t.Fatal(err)
	}

	if err := requests.Revoke(ctx, request.Owner); err != nil {
		t.Fatal(err)
	}
	if _, err := resolves.Resolve(ctx, revokedLeaf); err == nil {
		t.Fatal("a revoked credential still resolves")
	}
	w.eventually(t, "the revoked record's Certificate and Secret to go", func() (bool, string) {
		_, certificateErr := w.certificate(t, accepted.SecretName)
		secretErr := w.objects.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: accepted.SecretName}, &corev1.Secret{})
		return apierrors.IsNotFound(certificateErr) && apierrors.IsNotFound(secretErr), fmt.Sprintf("%v, %v", certificateErr, secretErr)
	})
}

// The provisioner deletes only what it issued: a Certificate whose registration mark does not match
// the URI it would have written stays, even once that registration is revoked.
func TestSweepingKeepsACertificateItDidNotIssue(t *testing.T) {
	ctx := t.Context()
	w := newWorld(t)
	requests := w.requester()
	request := requester.Request{Owner: owner("test-swept"), Subject: requestedIdentity()}
	if _, err := requests.Ensure(ctx, request); err != nil {
		t.Fatal(err)
	}
	record := w.observed(t, "test-swept")
	issued := w.awaitCertificate(t, record.Status.SecretName)
	tampered := issued.DeepCopy()
	tampered.SetName(issued.GetName() + "-tampered")
	tampered.SetResourceVersion("")
	if err := unstructured.SetNestedStringSlice(tampered.Object, []string{"spiffe://agentplane/" + testNamespace + "/test-other/" + record.Status.CredentialID}, "spec", "uris"); err != nil {
		t.Fatal(err)
	}
	if err := w.objects.Create(ctx, tampered); err != nil {
		t.Fatal(err)
	}

	if err := requests.Revoke(ctx, request.Owner); err != nil {
		t.Fatal(err)
	}
	w.eventually(t, "the revoked record's Certificate to go", func() (bool, string) {
		_, err := w.certificate(t, issued.GetName())
		return apierrors.IsNotFound(err), fmt.Sprint(err)
	})
	if _, err := w.certificate(t, tampered.GetName()); err != nil {
		t.Fatalf("the sweep deleted a Certificate it did not issue: %v", err)
	}
}
