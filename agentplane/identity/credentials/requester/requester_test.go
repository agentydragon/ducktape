package requester

import (
	"context"
	"errors"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/testing/memoryrecords"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/types"
)

const testNamespace = "test-requests"

// stored holds every test's records; each test names its own.
var stored = memoryrecords.New()

// The owner is data to the requester: no Environment exists here.
func owner(name string, uid types.UID) Owner { return ForEnvironment(testNamespace, name, uid) }

func newRequester() Requester { return ForRecords(stored) }

func requireGone(t *testing.T, name string) {
	t.Helper()
	if _, err := stored.Get(t.Context(), testNamespace, name); !errors.Is(err, registration.ErrNotFound) {
		t.Fatalf("record %s survived: %v", name, err)
	}
}

func ensure(t *testing.T, requester Requester, request Request) Credential {
	t.Helper()
	credential, err := requester.Ensure(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	return credential
}

func record(t *testing.T, name string) registration.Registration {
	t.Helper()
	record, err := stored.Get(t.Context(), testNamespace, name)
	if err != nil {
		t.Fatal(err)
	}
	return record
}

// issue reports what the issuer would for the record's current generation.
func issue(t *testing.T, name, id string, accepted registration.Incarnation, ready bool, reason string) {
	t.Helper()
	current := record(t, name)
	status := registration.Status{
		ObservedGeneration: current.Generation, CredentialID: id, SecretName: "svid-" + name + "-" + id, Accepted: accepted,
		Ready: &registration.Condition{True: ready, Reason: reason, Message: "test " + reason},
	}
	if err := stored.Report(t.Context(), current, status); err != nil {
		t.Fatal(err)
	}
}

const (
	firstID   = "0123456789abcdef0123456789abcdef"
	secondID  = "fedcba9876543210fedcba9876543210"
	firstPod  = types.UID("11111111-1111-4111-8111-111111111111")
	secondPod = types.UID("22222222-2222-4222-8222-222222222222")
)

var testSubject = registration.Identity{Name: "test-agent", UID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"}

func TestARequestRequiresAnIdentityUID(t *testing.T) {
	requester := newRequester()
	request := Request{Owner: owner("test-missing-identity-uid", "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"), Subject: registration.Identity{Name: "test-agent"}}
	if _, err := requester.Ensure(t.Context(), request); err == nil {
		t.Fatal("a name-only Identity subject was accepted")
	}
	requireGone(t, request.Owner.Name)
}

func TestARequestIsPendingUntilIssuedForItsCurrentSpec(t *testing.T) {
	requester := newRequester()
	request := Request{Owner: owner("test-lifecycle", "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"), Subject: testSubject}
	if credential, ok := ensure(t, requester, request).(Pending); !ok || credential.Reason != "Requested" {
		t.Fatalf("first Ensure = %+v", credential)
	}
	created := record(t, "test-lifecycle")
	if created.Holder != (registration.Environment{Name: "test-lifecycle", UID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"}) ||
		created.Subject != testSubject || created.Binding != nil {
		t.Fatalf("created %+v", created)
	}

	issue(t, "test-lifecycle", firstID, nil, false, "CertificatePending")
	if credential, ok := ensure(t, requester, request).(Pending); !ok || credential.Reason != "CertificatePending" {
		t.Fatalf("a not-Ready record = %+v", credential)
	}
	issue(t, "test-lifecycle", firstID, nil, true, "Issued")
	want := Issued{ID: firstID, URI: "spiffe://agentplane/test-requests/test-lifecycle/" + firstID, SecretName: "svid-test-lifecycle-" + firstID}
	if credential := ensure(t, requester, request); credential != want {
		t.Fatalf("issued = %+v", credential)
	}

	// Binding the incarnation is a new generation: the old status no longer answers.
	request.Binding = registration.Pod{Name: "test-first-pod", UID: firstPod}
	if _, ok := ensure(t, requester, request).(Pending); !ok {
		t.Fatal("a new binding answered with the previous generation's status")
	}
	if bound := record(t, "test-lifecycle"); bound.Binding != request.Binding {
		t.Fatalf("binding not written: %+v", bound.Binding)
	}
	if _, ok := ensure(t, requester, request).(Pending); !ok {
		t.Fatal("a generation the issuer has not observed answered")
	}
	issue(t, "test-lifecycle", firstID, registration.PodIncarnation{UID: firstPod}, true, "Issued")
	want.Accepted = true
	if credential := ensure(t, requester, request); credential != want {
		t.Fatalf("accepted = %+v", credential)
	}

	request.Binding = registration.Pod{Name: "test-second-pod", UID: secondPod}
	if _, ok := ensure(t, requester, request).(Pending); !ok {
		t.Fatal("a new incarnation answered before issuance")
	}
	// The issuer rotated: the accepted binding of the old ID does not carry to the new one.
	issue(t, "test-lifecycle", secondID, nil, true, "Issued")
	if credential, ok := ensure(t, requester, request).(Issued); !ok || credential.Accepted || credential.ID != secondID {
		t.Fatalf("after rotation = %+v", credential)
	}
}

func TestAnEarlierOwnersRecordIsReplacedAndAForeignOneKept(t *testing.T) {
	requester := newRequester()
	earlier := Request{Owner: owner("test-reused", "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"), Subject: testSubject}
	ensure(t, requester, earlier)
	later := earlier
	later.Owner = owner("test-reused", "cccccccc-cccc-4ccc-8ccc-cccccccccccc")
	if credential, ok := ensure(t, requester, later).(Pending); !ok || credential.Reason != "PredecessorDeleting" {
		t.Fatalf("an earlier owner's record = %+v", credential)
	}
	ensure(t, requester, later)
	if holder := record(t, "test-reused").Holder; holder != later.Owner.Holder {
		t.Fatalf("the record is still the earlier owner's: %+v", holder)
	}

	foreign := Request{
		Owner:   Owner{Namespace: testNamespace, Name: "test-reused", Holder: registration.Standing{DeclarationUID: "test-foreign-declaration"}},
		Subject: testSubject,
	}
	if credential, ok := ensure(t, requester, foreign).(Pending); !ok || credential.Reason != "RecordConflict" {
		t.Fatalf("another holder's record = %+v", credential)
	}
	if err := requester.Revoke(t.Context(), foreign.Owner); err != nil {
		t.Fatal(err)
	}
	if holder := record(t, "test-reused").Holder; holder != later.Owner.Holder {
		t.Fatalf("a foreign request changed the record: %+v", holder)
	}

	if err := requester.Revoke(t.Context(), later.Owner); err != nil {
		t.Fatal(err)
	}
	requireGone(t, "test-reused")
	if err := requester.Revoke(t.Context(), later.Owner); err != nil {
		t.Fatalf("revoking a gone record: %v", err)
	}
}

// A record is told from another's by its holder alone: a same-named record of another holder is
// never adopted, changed or revoked.
func TestAnotherHoldersRecordIsNeverAdopted(t *testing.T) {
	requester := newRequester()
	const name = "test-other-holders"
	declared := func(declaration types.UID) Owner {
		return Owner{Namespace: testNamespace, Name: name, Holder: registration.Standing{DeclarationUID: declaration}}
	}
	first := Request{Owner: declared("test-first-declaration"), Subject: testSubject}
	ensure(t, requester, first)
	created := record(t, name)
	if created.Holder != first.Owner.Holder {
		t.Fatalf("created %+v", created)
	}
	issue(t, name, firstID, nil, true, "Issued")
	if credential, ok := ensure(t, requester, first).(Issued); !ok || credential.ID != firstID {
		t.Fatalf("the owner's record = %+v", credential)
	}

	successor := Request{Owner: declared("test-successor-declaration"), Subject: registration.Identity{Name: "test-agent", UID: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"}}
	box := Request{Owner: Owner{Namespace: testNamespace, Name: name, Holder: registration.ActionBox{Caller: testSubject}}, Subject: testSubject}
	controlled := Request{Owner: owner(name, "cccccccc-cccc-4ccc-8ccc-cccccccccccc"), Subject: testSubject}
	for kind, other := range map[string]Request{"another declaration": successor, "an Action box": box, "an Environment": controlled} {
		if credential, ok := ensure(t, requester, other).(Pending); !ok || credential.Reason != "RecordConflict" {
			t.Errorf("%s: %+v, want RecordConflict", kind, credential)
		}
		if err := requester.Revoke(t.Context(), other.Owner); err != nil {
			t.Fatal(err)
		}
	}
	if kept := record(t, name); kept.UID != created.UID || kept.Subject != testSubject {
		t.Fatalf("another holder changed the record: %+v", kept)
	}

	if err := requester.Revoke(t.Context(), first.Owner); err != nil {
		t.Fatal(err)
	}
	requireGone(t, name)
}

func TestActionBoxRevokePinsPodAndCredential(t *testing.T) {
	requester := newRequester()
	caller := registration.Identity{Name: "agent", UID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"}
	owner := Owner{Namespace: testNamespace, Name: "test-box-before-bind", Holder: registration.ActionBox{Caller: caller}}
	request := Request{Owner: owner, Subject: caller}
	ensure(t, requester, request)
	issue(t, owner.Name, firstID, nil, true, "Issued")
	created := record(t, owner.Name)

	// Dispose can race the first asynchronous bind. The issued credential and record UID still
	// identify the exact Pod start, and deleting the unbound record makes that credential unusable.
	owner.ExpectedUID = uidOf(created)
	owner.ExpectedPodUID = firstPod
	owner.ExpectedCredentialID = firstID
	if err := requester.Revoke(t.Context(), owner); err != nil {
		t.Fatalf("revoke before first bind: %v", err)
	}
	requireGone(t, owner.Name)

	owner.Name = "test-box-replaced"
	owner.ExpectedUID = ""
	owner.ExpectedPodUID = ""
	owner.ExpectedCredentialID = ""
	request = Request{Owner: owner, Subject: request.Subject}
	ensure(t, requester, request)
	created = record(t, owner.Name)
	created.Binding = registration.Pod{Name: "test-box-replaced", UID: secondPod}
	if err := stored.Update(t.Context(), created); err != nil {
		t.Fatal(err)
	}
	issue(t, owner.Name, secondID, registration.PodIncarnation{UID: secondPod}, true, "Issued")
	created = record(t, owner.Name)

	owner.ExpectedUID = uidOf(created)
	owner.ExpectedPodUID = firstPod
	owner.ExpectedCredentialID = firstID
	if err := requester.Revoke(t.Context(), owner); !errors.Is(err, ErrRecordChanged) {
		t.Fatalf("stale Pod revoke = %v, want ErrRecordChanged", err)
	}
	if kept := record(t, owner.Name); kept.UID != created.UID || kept.Status.CredentialID != secondID || kept.Binding != created.Binding {
		t.Fatalf("stale revoke changed replacement registration: %+v", kept)
	}
	owner.ExpectedPodUID = secondPod
	owner.ExpectedCredentialID = secondID
	if err := requester.Revoke(t.Context(), owner); err != nil {
		t.Fatalf("current Pod revoke: %v", err)
	}
}

// racingRevoke runs beforeRevoke once, between the requester's read and its conditional revoke.
type racingRevoke struct {
	Records
	beforeRevoke func(context.Context)
}

func (r *racingRevoke) Revoke(ctx context.Context, record registration.Registration) error {
	if r.beforeRevoke != nil {
		before := r.beforeRevoke
		r.beforeRevoke = nil
		before(ctx)
	}
	return r.Records.Revoke(ctx, record)
}

func TestExactBoxRevokeDoesNotDeleteAChangedSnapshot(t *testing.T) {
	const name = "test-box-snapshot-race"
	caller := registration.Identity{Name: "agent", UID: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"}
	owner := Owner{Namespace: testNamespace, Name: name, Holder: registration.ActionBox{Caller: caller}}
	records := &racingRevoke{Records: stored}
	requester := ForRecords(records)
	ensure(t, requester, Request{Owner: owner, Subject: caller})
	issue(t, name, firstID, nil, true, "Issued")
	created := record(t, name)
	owner.ExpectedUID = uidOf(created)
	owner.ExpectedPodUID = firstPod
	owner.ExpectedCredentialID = firstID

	replacement := registration.Pod{Name: name, UID: secondPod}
	records.beforeRevoke = func(ctx context.Context) {
		current := record(t, name)
		current.Binding = replacement
		if err := stored.Update(ctx, current); err != nil {
			t.Fatal(err)
		}
		current = record(t, name)
		status := registration.Status{ObservedGeneration: current.Generation, CredentialID: secondID, Accepted: replacement.Incarnation()}
		if err := stored.Report(ctx, current, status); err != nil {
			t.Fatal(err)
		}
	}
	if err := requester.Revoke(t.Context(), owner); !errors.Is(err, ErrRecordChanged) {
		t.Fatalf("revoke across a snapshot change = %v, want ErrRecordChanged", err)
	}
	if kept := record(t, name); kept.UID != created.UID || kept.Status.CredentialID != secondID || kept.Binding != replacement {
		t.Fatalf("snapshot race deleted or changed the replacement: %+v", kept)
	}
}

type revokeRPCClient struct {
	policypb.PolicyServiceClient
	boundRequest *policypb.RevokeActionBoxWorkloadRegistrationRequest
	legacyCalls  int
	boundError   error
}

func (c *revokeRPCClient) RevokeActionBoxWorkloadRegistration(_ context.Context, request *policypb.RevokeActionBoxWorkloadRegistrationRequest, _ ...grpc.CallOption) (*policypb.RevokeActionBoxWorkloadRegistrationResponse, error) {
	c.boundRequest = request
	return &policypb.RevokeActionBoxWorkloadRegistrationResponse{}, c.boundError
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
		Holder: registration.ActionBox{Caller: registration.Identity{Name: "agent", UID: "dddddddd-dddd-4ddd-8ddd-dddddddddddd"}},
	}
	if err := requester.Revoke(t.Context(), owner); err != nil {
		t.Fatal(err)
	}
	if client.boundRequest == nil || client.boundRequest.GetRecordUid() != string(owner.ExpectedUID) ||
		client.boundRequest.GetPodUid() != string(owner.ExpectedPodUID) || client.boundRequest.GetCredentialId() != owner.ExpectedCredentialID ||
		client.boundRequest.GetOwner().GetSubject().GetName() != "" || client.boundRequest.GetOwner().GetSubject().GetUid() != "dddddddd-dddd-4ddd-8ddd-dddddddddddd" {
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
