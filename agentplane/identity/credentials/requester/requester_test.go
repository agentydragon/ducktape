package requester

import (
	"context"
	"errors"
	"os"
	"testing"

	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const testNamespace = "test-requests"

var objects client.Client

func TestMain(m *testing.M) {
	os.Exit(kubeapiserver.Run(m, func(server *kubeapiserver.Server) error {
		scheme := runtime.NewScheme()
		for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, workloadapi.AddToScheme} {
			if err := add(scheme); err != nil {
				return err
			}
		}
		var err error
		if objects, err = client.New(server.Config, client.Options{Scheme: scheme}); err != nil {
			return err
		}
		return objects.Create(context.Background(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: testNamespace}})
	}))
}

// The owner is data to the requester: no Sandbox exists here.
func owner(name string, uid types.UID) Owner { return ForSandbox(testNamespace, name, uid) }

// labelsOf reports the Sandbox labels the record carries, and whether it has any owner reference.
func labelsOf(record *workloadapi.WorkloadCredential) (name string, uid types.UID, owned bool) {
	return record.Labels[sandboxapi.SandboxLabel], types.UID(record.Labels[sandboxapi.SandboxUIDLabel]), len(record.OwnerReferences) != 0
}

func newRequester(t *testing.T) Requester {
	t.Helper()
	requester, err := New(objects, objects)
	if err != nil {
		t.Fatal(err)
	}
	return requester
}

func ensure(t *testing.T, requester Requester, request Request) Credential {
	t.Helper()
	credential, err := requester.Ensure(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	return credential
}

func record(t *testing.T, name string) *workloadapi.WorkloadCredential {
	t.Helper()
	var record workloadapi.WorkloadCredential
	if err := objects.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: name}, &record); err != nil {
		t.Fatal(err)
	}
	return &record
}

// issue writes what the issuer would for the record's current generation.
func issue(t *testing.T, record *workloadapi.WorkloadCredential, id string, accepted *workloadapi.Binding, ready metav1.ConditionStatus, reason string) {
	t.Helper()
	record.Status.ObservedGeneration = record.Generation
	record.Status.CredentialID = id
	record.Status.URI = "spiffe://agentplane/" + testNamespace + "/" + record.Name + "/" + id
	record.Status.SecretName = "svid-" + record.Name + "-" + id
	record.Status.AcceptedBinding = accepted
	meta.SetStatusCondition(&record.Status.Conditions, metav1.Condition{
		Type: workloadapi.ConditionReady, Status: ready, Reason: reason, Message: "test " + reason, ObservedGeneration: record.Generation,
	})
	if err := objects.Status().Update(t.Context(), record); err != nil {
		t.Fatal(err)
	}
}

const (
	firstID   = "0123456789abcdef0123456789abcdef"
	secondID  = "fedcba9876543210fedcba9876543210"
	firstPod  = types.UID("11111111-1111-4111-8111-111111111111")
	secondPod = types.UID("22222222-2222-4222-8222-222222222222")
)

func TestARequestIsPendingUntilIssuedForItsCurrentSpec(t *testing.T) {
	requester := newRequester(t)
	request := Request{Owner: owner("test-lifecycle", "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"), Subject: Identity{Name: "test-agent"}}
	if credential := ensure(t, requester, request); credential != (Pending{Reason: "Requested", Message: "WorkloadCredential test-requests/test-lifecycle is waiting for issuance"}) {
		t.Fatalf("first Ensure = %+v", credential)
	}
	created := record(t, "test-lifecycle")
	if name, uid, owned := labelsOf(created); name != "test-lifecycle" || uid != "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa" || owned ||
		created.Spec.Subject.Identity == nil || created.Spec.Subject.Identity.Name != "test-agent" || created.Spec.Binding != nil {
		t.Fatalf("created %+v", created)
	}

	issue(t, created, firstID, nil, metav1.ConditionFalse, "CertificatePending")
	if credential, ok := ensure(t, requester, request).(Pending); !ok || credential.Reason != "CertificatePending" {
		t.Fatalf("a not-Ready record = %+v", credential)
	}
	issue(t, created, firstID, nil, metav1.ConditionTrue, "Issued")
	want := Issued{ID: firstID, URI: "spiffe://agentplane/test-requests/test-lifecycle/" + firstID, SecretName: "svid-test-lifecycle-" + firstID}
	if credential := ensure(t, requester, request); credential != want {
		t.Fatalf("issued = %+v", credential)
	}

	// Binding the incarnation is a new generation: the old status no longer answers.
	request.Binding = Pod{Name: "test-first-pod", UID: firstPod}
	if _, ok := ensure(t, requester, request).(Pending); !ok {
		t.Fatal("a new binding answered with the previous generation's status")
	}
	bound := record(t, "test-lifecycle")
	if bound.Spec.Binding == nil || bound.Spec.Binding.PodUID != firstPod || *bound.Spec.Pod != (workloadapi.PodRef{Name: "test-first-pod", UID: firstPod}) {
		t.Fatalf("binding not written: %+v", bound.Spec)
	}
	if _, ok := ensure(t, requester, request).(Pending); !ok {
		t.Fatal("a generation the issuer has not observed answered")
	}
	issue(t, bound, firstID, &workloadapi.Binding{PodUID: firstPod}, metav1.ConditionTrue, "Issued")
	want.Accepted = true
	if credential := ensure(t, requester, request); credential != want {
		t.Fatalf("accepted = %+v", credential)
	}

	// The subject never moves under the same incarnation; the CRD refuses it.
	request.Subject = Identity{Name: "test-other-agent"}
	if _, err := requester.Ensure(t.Context(), request); !apierrors.IsInvalid(err) {
		t.Fatalf("re-pointing a running incarnation: %v", err)
	}
	request.Binding = Pod{Name: "test-second-pod", UID: "22222222-2222-4222-8222-222222222222"}
	if _, ok := ensure(t, requester, request).(Pending); !ok {
		t.Fatal("a new incarnation answered before issuance")
	}
	// The issuer rotated: the accepted binding of the old ID does not carry to the new one.
	issue(t, record(t, "test-lifecycle"), secondID, nil, metav1.ConditionTrue, "Issued")
	if credential, ok := ensure(t, requester, request).(Issued); !ok || credential.Accepted || credential.ID != secondID {
		t.Fatalf("after rotation = %+v", credential)
	}
}

func TestAnEarlierOwnersRecordIsReplacedAndAForeignOneKept(t *testing.T) {
	requester := newRequester(t)
	earlier := Request{Owner: owner("test-reused", "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"), Subject: Identity{Name: "test-agent"}}
	ensure(t, requester, earlier)
	later := earlier
	later.Owner = owner("test-reused", "cccccccc-cccc-4ccc-8ccc-cccccccccccc")
	if credential, ok := ensure(t, requester, later).(Pending); !ok || credential.Reason != "PredecessorDeleting" {
		t.Fatalf("an earlier owner's record = %+v", credential)
	}
	ensure(t, requester, later)
	if _, uid, _ := labelsOf(record(t, "test-reused")); uid != "cccccccc-cccc-4ccc-8ccc-cccccccccccc" {
		t.Fatalf("the record is still the earlier owner's: %s", uid)
	}

	foreign := Request{
		Owner:   Owner{Namespace: testNamespace, Name: "test-reused", Holder: Unowned{Labels: map[string]string{"test.example/owner-uid": "foreign"}}},
		Subject: Identity{Name: "test-agent"},
	}
	if credential, ok := ensure(t, requester, foreign).(Pending); !ok || credential.Reason != "RecordConflict" {
		t.Fatalf("another holder's record = %+v", credential)
	}
	if err := requester.Revoke(t.Context(), foreign.Owner); err != nil {
		t.Fatal(err)
	}
	if _, uid, _ := labelsOf(record(t, "test-reused")); uid != "cccccccc-cccc-4ccc-8ccc-cccccccccccc" {
		t.Fatalf("a foreign request changed the record: %s", uid)
	}

	if err := requester.Revoke(t.Context(), later.Owner); err != nil {
		t.Fatal(err)
	}
	err := objects.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: "test-reused"}, &workloadapi.WorkloadCredential{})
	if !apierrors.IsNotFound(err) {
		t.Fatalf("revoked record survived: %v", err)
	}
	if err := requester.Revoke(t.Context(), later.Owner); err != nil {
		t.Fatalf("revoking a gone record: %v", err)
	}
}

// An unowned record is told from another's by its labels alone: a same-named record of another
// holder, or of another owner's labels, is never adopted, changed or revoked.
func TestAnUnownedRecordIsKnownByItsLabels(t *testing.T) {
	requester := newRequester(t)
	labelled := func(uid string) Owner {
		return Owner{Namespace: testNamespace, Name: "test-unowned", Holder: Unowned{Labels: map[string]string{"test.example/owner-uid": uid}}}
	}
	first := Request{Owner: labelled("first"), Subject: Identity{Name: "test-agent", UID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"}}
	ensure(t, requester, first)
	created := record(t, "test-unowned")
	if len(created.OwnerReferences) != 0 || created.Labels["test.example/owner-uid"] != "first" || created.Labels[UnownedLabel] != "true" {
		t.Fatalf("created %+v", created.ObjectMeta)
	}
	issue(t, created, firstID, nil, metav1.ConditionTrue, "Issued")
	if credential, ok := ensure(t, requester, first).(Issued); !ok || credential.ID != firstID {
		t.Fatalf("the owner's record = %+v", credential)
	}

	successor := Request{Owner: labelled("successor"), Subject: Identity{Name: "test-agent", UID: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"}}
	controlled := Request{Owner: owner("test-unowned", "cccccccc-cccc-4ccc-8ccc-cccccccccccc"), Subject: first.Subject}
	for name, other := range map[string]Request{"other labels": successor, "a Sandbox": controlled} {
		if credential, ok := ensure(t, requester, other).(Pending); !ok || credential.Reason != "RecordConflict" {
			t.Errorf("%s: %+v, want RecordConflict", name, credential)
		}
		if err := requester.Revoke(t.Context(), other.Owner); err != nil {
			t.Fatal(err)
		}
	}
	if kept := record(t, "test-unowned"); kept.UID != created.UID || kept.Spec.Subject.Identity.UID != first.Subject.UID {
		t.Fatalf("another holder changed the record: %+v", kept)
	}

	if err := requester.Revoke(t.Context(), first.Owner); err != nil {
		t.Fatal(err)
	}
	if err := objects.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: "test-unowned"}, &workloadapi.WorkloadCredential{}); !apierrors.IsNotFound(err) {
		t.Fatalf("revoked record survived: %v", err)
	}
}

// A Sandbox's record is not an unowned owner's, even with its labels, nor the Sandbox's any more.
func TestASandboxRecordIsNotAnUnownedOnes(t *testing.T) {
	requester := newRequester(t)
	held := Request{Owner: owner("test-held", "dddddddd-dddd-4ddd-8ddd-dddddddddddd"), Subject: Identity{Name: "test-agent"}}
	ensure(t, requester, held)
	existing := record(t, "test-held")
	labels := map[string]string{"test.example/owner-uid": "first"}
	existing.Labels["test.example/owner-uid"], existing.Labels[UnownedLabel] = "first", "true"
	if err := objects.Update(t.Context(), existing); err != nil {
		t.Fatal(err)
	}
	unowned := Request{Owner: Owner{Namespace: testNamespace, Name: "test-held", Holder: Unowned{Labels: labels}}, Subject: Identity{Name: "test-agent"}}
	for name, request := range map[string]Request{"unowned": unowned, "Sandbox": held} {
		if credential, ok := ensure(t, requester, request).(Pending); !ok || credential.Reason != "RecordConflict" {
			t.Errorf("%s: a record with both holders' labels = %+v, want RecordConflict", name, credential)
		}
	}
}

// A record written with its Sandbox's owner reference is the Sandbox's, and takes the Sandbox's
// labels in place of the reference.
func TestARecordWithItsSandboxsOwnerReferenceTakesItsLabels(t *testing.T) {
	requester := newRequester(t)
	request := Request{Owner: owner("test-referenced", "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"), Subject: Identity{Name: "test-agent"}}
	referenced := &workloadapi.WorkloadCredential{
		ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "test-referenced", OwnerReferences: []metav1.OwnerReference{{
			APIVersion: sandboxapi.GroupVersion.String(), Kind: sandboxapi.SandboxKind, Name: "test-referenced",
			UID: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", Controller: new(true),
		}}},
		Spec: workloadapi.WorkloadCredentialSpec{Subject: workloadapi.Subject{Identity: &workloadapi.IdentitySubject{Name: "test-agent"}}},
	}
	if err := objects.Create(t.Context(), referenced); err != nil {
		t.Fatal(err)
	}
	issue(t, referenced, firstID, nil, metav1.ConditionTrue, "Issued")
	if credential, ok := ensure(t, requester, request).(Issued); !ok || credential.ID != firstID {
		t.Fatalf("the Sandbox's referenced record = %+v", credential)
	}
	relabelled := record(t, "test-referenced")
	if name, uid, owned := labelsOf(relabelled); name != "test-referenced" || uid != "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee" || owned || relabelled.UID != referenced.UID {
		t.Fatalf("relabelled %+v", relabelled.ObjectMeta)
	}
	if credential, ok := ensure(t, requester, request).(Issued); !ok || credential.ID != firstID {
		t.Fatalf("the relabelled record = %+v", credential)
	}
}

func TestActionBoxRevokePinsPodAndCredential(t *testing.T) {
	requester := newRequester(t)
	owner := Owner{
		Namespace: testNamespace, Name: "test-box-before-bind",
		Holder: Unowned{Labels: ActionBoxLabels("agent", "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")},
	}
	request := Request{Owner: owner, Subject: Identity{Name: "agent", UID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"}}
	ensure(t, requester, request)
	created := record(t, owner.Name)
	issue(t, created, firstID, nil, metav1.ConditionTrue, "Issued")

	// Dispose can race the first asynchronous bind. The issued credential and record UID still
	// identify the exact Pod start, and deleting the unbound record makes that credential unusable.
	owner.ExpectedUID = created.UID
	owner.ExpectedPodUID = firstPod
	owner.ExpectedCredentialID = firstID
	if err := requester.Revoke(t.Context(), owner); err != nil {
		t.Fatalf("revoke before first bind: %v", err)
	}
	if err := objects.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: owner.Name}, &workloadapi.WorkloadCredential{}); !apierrors.IsNotFound(err) {
		t.Fatalf("pre-bind revocation left its record: %v", err)
	}

	owner.Name = "test-box-replaced"
	owner.ExpectedUID = ""
	owner.ExpectedPodUID = ""
	owner.ExpectedCredentialID = ""
	request = Request{Owner: owner, Subject: request.Subject}
	ensure(t, requester, request)
	created = record(t, owner.Name)
	created.Spec.Binding = &workloadapi.Binding{PodUID: secondPod}
	created.Spec.Pod = &workloadapi.PodRef{Name: "test-box-replaced", UID: secondPod}
	if err := objects.Update(t.Context(), created); err != nil {
		t.Fatal(err)
	}
	created = record(t, owner.Name)
	issue(t, created, secondID, &workloadapi.Binding{PodUID: secondPod}, metav1.ConditionTrue, "Issued")

	owner.ExpectedUID = created.UID
	owner.ExpectedPodUID = firstPod
	owner.ExpectedCredentialID = firstID
	if err := requester.Revoke(t.Context(), owner); !errors.Is(err, ErrRecordChanged) {
		t.Fatalf("stale Pod revoke = %v, want ErrRecordChanged", err)
	}
	if kept := record(t, owner.Name); kept.UID != created.UID || kept.Status.CredentialID != secondID || kept.Spec.Binding.PodUID != secondPod {
		t.Fatalf("stale revoke changed replacement registration: %+v", kept)
	}
	owner.ExpectedPodUID = secondPod
	owner.ExpectedCredentialID = secondID
	if err := requester.Revoke(t.Context(), owner); err != nil {
		t.Fatalf("current Pod revoke: %v", err)
	}
}

type racingDeleteWriter struct {
	client.Writer
	beforeDelete func(context.Context)
}

func (w *racingDeleteWriter) Delete(ctx context.Context, object client.Object, options ...client.DeleteOption) error {
	if w.beforeDelete != nil {
		before := w.beforeDelete
		w.beforeDelete = nil
		before(ctx)
	}
	return w.Writer.Delete(ctx, object, options...)
}

func TestExactBoxRevokeDoesNotDeleteAChangedSnapshot(t *testing.T) {
	name := "test-box-snapshot-race"
	owner := Owner{
		Namespace: testNamespace, Name: name,
		Holder: Unowned{Labels: ActionBoxLabels("agent", "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb")},
	}
	writer := &racingDeleteWriter{Writer: objects}
	records, err := NativeRecords(objects, writer)
	if err != nil {
		t.Fatal(err)
	}
	requester := ForRecords(records)
	request := Request{Owner: owner, Subject: Identity{Name: "agent", UID: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"}}
	ensure(t, requester, request)
	created := record(t, name)
	issue(t, created, firstID, nil, metav1.ConditionTrue, "Issued")
	owner.ExpectedUID = created.UID
	owner.ExpectedPodUID = firstPod
	owner.ExpectedCredentialID = firstID

	writer.beforeDelete = func(ctx context.Context) {
		var current workloadapi.WorkloadCredential
		if err := objects.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: name}, &current); err != nil {
			t.Fatal(err)
		}
		current.Spec.Binding = &workloadapi.Binding{PodUID: secondPod}
		current.Spec.Pod = &workloadapi.PodRef{Name: name, UID: secondPod}
		if err := objects.Update(ctx, &current); err != nil {
			t.Fatal(err)
		}
		if err := objects.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: name}, &current); err != nil {
			t.Fatal(err)
		}
		current.Status.ObservedGeneration = current.Generation
		current.Status.CredentialID = secondID
		current.Status.AcceptedBinding = &workloadapi.Binding{PodUID: secondPod}
		if err := objects.Status().Update(ctx, &current); err != nil {
			t.Fatal(err)
		}
	}
	if err := requester.Revoke(t.Context(), owner); !errors.Is(err, ErrRecordChanged) {
		t.Fatalf("revoke across a snapshot change = %v, want ErrRecordChanged", err)
	}
	if kept := record(t, name); kept.UID != created.UID || kept.Status.CredentialID != secondID || kept.Spec.Binding.PodUID != secondPod {
		t.Fatalf("snapshot race deleted or changed the replacement: %+v", kept)
	}
}

type revokeRPCClient struct {
	policypb.PolicyServiceClient
	boundRequest *policypb.RevokeActionBoxWorkloadRegistrationRequest
	legacyCalls  int
	boundError   error
}

func (c *revokeRPCClient) RevokeActionBoxWorkloadRegistration(_ context.Context, request *policypb.RevokeActionBoxWorkloadRegistrationRequest, _ ...grpc.CallOption) (*policypb.RevokeWorkloadRegistrationResponse, error) {
	c.boundRequest = request
	return &policypb.RevokeWorkloadRegistrationResponse{}, c.boundError
}

func (c *revokeRPCClient) RevokeWorkloadRegistration(_ context.Context, _ *policypb.RevokeWorkloadRegistrationRequest, _ ...grpc.CallOption) (*policypb.RevokeWorkloadRegistrationResponse, error) {
	c.legacyCalls++
	return &policypb.RevokeWorkloadRegistrationResponse{}, nil
}

func TestPolicyServiceRevokeUsesTheStrictRPCWithoutFallback(t *testing.T) {
	client := &revokeRPCClient{}
	requester, err := NewPolicyService(client)
	if err != nil {
		t.Fatal(err)
	}
	owner := Owner{
		Namespace: "workloads", Name: "agent-box", ExpectedUID: "cccccccc-cccc-4ccc-8ccc-cccccccccccc",
		ExpectedPodUID: firstPod, ExpectedCredentialID: firstID,
		Holder: Unowned{Labels: ActionBoxLabels("agent", "dddddddd-dddd-4ddd-8ddd-dddddddddddd")},
	}
	if err := requester.Revoke(t.Context(), owner); err != nil {
		t.Fatal(err)
	}
	if client.boundRequest == nil || client.boundRequest.GetRecordUid() != string(owner.ExpectedUID) ||
		client.boundRequest.GetPodUid() != string(owner.ExpectedPodUID) || client.boundRequest.GetCredentialId() != owner.ExpectedCredentialID ||
		client.boundRequest.GetOwner().GetSubject().GetName() != "agent" || client.boundRequest.GetOwner().GetSubject().GetUid() != "dddddddd-dddd-4ddd-8ddd-dddddddddddd" {
		t.Fatalf("bound revoke lost its exact owner or incarnation: %+v", client.boundRequest)
	}
	unboundOwner := owner
	unboundOwner.ExpectedPodUID, unboundOwner.ExpectedCredentialID = "", ""
	if err := requester.Revoke(t.Context(), unboundOwner); err == nil {
		t.Fatal("Action box revoke without Pod and credential IDs succeeded")
	}
	client.boundError = status.Error(codes.Aborted, "registration changed")
	if err := requester.Revoke(t.Context(), owner); !errors.Is(err, ErrRecordChanged) {
		t.Fatalf("conditional revoke conflict = %v, want ErrRecordChanged", err)
	}
	client.boundError = status.Error(codes.Unimplemented, "older PolicyService")
	if err := requester.Revoke(t.Context(), owner); status.Code(err) != codes.Unimplemented {
		t.Fatalf("older PolicyService revoke = %v, want Unimplemented", err)
	}
	if client.legacyCalls != 0 {
		t.Fatalf("strict revoke fell back to UID-only RPC %d times", client.legacyCalls)
	}
}
