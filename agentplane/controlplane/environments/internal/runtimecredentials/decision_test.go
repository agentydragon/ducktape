package runtimecredentials

import (
	"context"
	"reflect"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubevirtv1 "kubevirt.io/api/core/v1"
)

type recordingRequester struct {
	requests []requester.Request
	revoked  []requester.Owner
	issued   requester.Issued
	err      error
}

func (r *recordingRequester) Ensure(_ context.Context, request requester.Request) (requester.Credential, error) {
	r.requests = append(r.requests, request)
	if r.err != nil {
		return nil, r.err
	}
	return r.issued, nil
}

func (r *recordingRequester) Revoke(_ context.Context, owner requester.Owner) error {
	r.revoked = append(r.revoked, owner)
	return nil
}

// The decision boundary can accept a Pod using only snapshots and the credential requester;
// publishing the incarnation and persisting its binding remain the controller's responsibility.
func TestAcceptPodLeavesSnapshotsUnchanged(t *testing.T) {
	environment := &environmentapi.Environment{
		Name: "environment", Namespace: "test", UID: "environment-uid", Revision: "7",
		Spec: environmentapi.EnvironmentSpec{Identity: &environmentapi.IdentityRef{Name: "agent", UID: "identity-uid"}},
	}
	identity := registration.Identity{Name: "agent", UID: "identity-uid"}
	record := registration.Registration{
		Namespace: environment.Namespace, Name: environment.Name, Holder: registration.Environment{Name: environment.Name, UID: environment.UID}, Subject: identity,
	}
	const id = "0123456789abcdef0123456789abcdef"
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: environment.Name, UID: "pod-uid", ResourceVersion: "11", Labels: map[string]string{environmentapi.EnvironmentRuntimeCredentialMetadataKey: id}}}
	beforeEnvironment, beforePod, beforeRecord := environment.DeepCopy(), pod.DeepCopy(), record
	credentials := &recordingRequester{issued: requester.Issued{ID: id, Accepted: true}}
	requests := Requests{Requester: credentials, Identity: LiveIdentity{Identity: identity}, Record: requester.InspectRecord(&record, Owner(environment))}
	outcome, err := requests.Decide(context.Background(), environment, Workload{Pod: pod}, true)
	if err != nil {
		t.Fatal(err)
	}
	if accepted, ok := outcome.(AcceptPod); !ok || accepted.Issued.ID != id {
		t.Fatalf("outcome = %#v, want accepted Pod", outcome)
	}
	if !reflect.DeepEqual(environment, beforeEnvironment) || !reflect.DeepEqual(pod, beforePod) || !reflect.DeepEqual(record, beforeRecord) {
		t.Fatal("decision changed an input snapshot")
	}
	if len(credentials.requests) != 1 || len(credentials.revoked) != 0 {
		t.Fatalf("credential requests = %+v, revocations = %+v", credentials.requests, credentials.revoked)
	}
	binding, ok := credentials.requests[0].Binding.(registration.Pod)
	if !ok || binding.UID != pod.UID || credentials.requests[0].Subject.UID != identity.UID {
		t.Fatalf("credential request lost UID fence: %+v", credentials.requests[0])
	}
}

func TestSubjectSnapshotsPreserveIdentityAndOwnerUIDFences(t *testing.T) {
	environment := &environmentapi.Environment{
		Name: "environment", Namespace: "test", UID: "environment-uid",
		Spec: environmentapi.EnvironmentSpec{Identity: &environmentapi.IdentityRef{Name: "agent", UID: "old-identity-uid"}},
	}
	oldIdentity := registration.Identity{Name: "agent", UID: "old-identity-uid"}
	recreatedIdentity := LiveIdentity{Identity: registration.Identity{Name: "agent", UID: "new-identity-uid"}}
	record := registration.Registration{
		Namespace: environment.Namespace, Name: environment.Name, Holder: registration.Environment{Name: environment.Name, UID: environment.UID}, Subject: oldIdentity,
	}
	rebound := environment.DeepCopy()
	rebound.Spec.Identity.UID = string(recreatedIdentity.Identity.UID)
	t.Run("running keeps deleted identity", func(t *testing.T) {
		credentials := &recordingRequester{}
		requests := Requests{Requester: credentials, Identity: MissingIdentity{}, Record: requester.InspectRecord(&record, Owner(environment))}
		_, changed, _, err := requests.RequestIncarnation(context.Background(), environment, registration.Pod{Name: environment.Name, UID: "pod-uid"})
		if err != nil || changed || len(credentials.requests) != 1 || credentials.requests[0].Subject.UID != oldIdentity.UID {
			t.Fatalf("changed=%v, err=%v, requests=%+v", changed, err, credentials.requests)
		}
	})
	t.Run("running rejects a registration for the same-name successor", func(t *testing.T) {
		successor := record
		successor.Subject.UID = recreatedIdentity.Identity.UID
		credentials := &recordingRequester{}
		requests := Requests{Requester: credentials, Identity: recreatedIdentity, Record: requester.InspectRecord(&successor, Owner(environment))}
		_, changed, _, err := requests.RequestIncarnation(context.Background(), environment, registration.Pod{Name: environment.Name, UID: "pod-uid"})
		if err != nil || !changed || len(credentials.requests) != 0 || len(credentials.revoked) != 0 {
			t.Fatalf("changed=%v, err=%v, requester=%+v", changed, err, credentials)
		}
	})
	t.Run("start refuses the same-name successor until an explicit rebind", func(t *testing.T) {
		credentials := &recordingRequester{}
		requests := Requests{Requester: credentials, Identity: recreatedIdentity, Record: requester.InspectRecord(&record, Owner(environment))}
		_, gate, err := requests.RequestStart(context.Background(), environment)
		if err != nil || gate == nil || gate.Reason != ReasonIdentityMissing || len(credentials.requests) != 0 || len(credentials.revoked) != 0 {
			t.Fatalf("gate=%v, err=%v, requester=%+v", gate, err, credentials)
		}
	})
	t.Run("next start revokes before changing subject", func(t *testing.T) {
		credentials := &recordingRequester{}
		requests := Requests{Requester: credentials, Identity: recreatedIdentity, Record: requester.InspectRecord(&record, Owner(rebound))}
		_, gate, err := requests.RequestStart(context.Background(), rebound)
		if err != nil || gate == nil || gate.Reason != "IdentityChanged" || len(credentials.requests) != 0 || len(credentials.revoked) != 1 {
			t.Fatalf("gate=%v, err=%v, requester=%+v", gate, err, credentials)
		}
		if holder := credentials.revoked[0].Holder.(registration.Environment); holder.UID != environment.UID {
			t.Fatalf("revocation owner = %+v", holder)
		}
	})
	t.Run("predecessor Environment record cannot select subject", func(t *testing.T) {
		predecessor := record
		predecessor.Holder = registration.Environment{Name: environment.Name, UID: "predecessor-environment-uid"}
		credentials := &recordingRequester{}
		requests := Requests{Requester: credentials, Identity: recreatedIdentity, Record: requester.InspectRecord(&predecessor, Owner(rebound))}
		_, changed, _, err := requests.RequestIncarnation(context.Background(), rebound, registration.Pod{Name: environment.Name, UID: "pod-uid"})
		if err != nil || changed || len(credentials.requests) != 1 || credentials.requests[0].Subject.UID != recreatedIdentity.Identity.UID {
			t.Fatalf("changed=%v, err=%v, requests=%+v", changed, err, credentials.requests)
		}
	})
}

// An Identity view that cannot answer is not the Identity being gone: it never replaces a running
// incarnation and never revokes, and only a start waits for the view.
func TestUnknownIdentityNeverReplacesOrRevokesButBlocksAStart(t *testing.T) {
	environment := &environmentapi.Environment{
		Name: "environment", Namespace: "test", UID: "environment-uid",
		Spec: environmentapi.EnvironmentSpec{Identity: &environmentapi.IdentityRef{Name: "agent", UID: "recorded-uid"}},
	}
	recorded := registration.Identity{Name: "agent", UID: "recorded-uid"}
	record := registration.Registration{
		Namespace: environment.Namespace, Name: environment.Name, Holder: registration.Environment{Name: environment.Name, UID: environment.UID}, Subject: recorded,
	}
	pod := registration.Pod{Name: environment.Name, UID: "pod-uid"}

	t.Run("running incarnation with its record keeps the recorded subject", func(t *testing.T) {
		credentials := &recordingRequester{}
		_, changed, pending, err := Requests{Requester: credentials, Identity: UnknownIdentity{}, Record: requester.InspectRecord(&record, Owner(environment))}.RequestIncarnation(context.Background(), environment, pod)
		if err != nil || changed || pending != nil || len(credentials.requests) != 1 || credentials.requests[0].Subject != recorded || len(credentials.revoked) != 0 {
			t.Fatalf("changed=%v pending=%v err=%v requester=%+v", changed, pending, err, credentials)
		}
	})
	t.Run("running incarnation without a record waits instead of being replaced", func(t *testing.T) {
		credentials := &recordingRequester{}
		_, changed, pending, err := Requests{Requester: credentials, Identity: UnknownIdentity{}}.RequestIncarnation(context.Background(), environment, pod)
		if err != nil || changed || pending == nil || pending.Reason != ReasonIdentityUnknown || len(credentials.requests) != 0 || len(credentials.revoked) != 0 {
			t.Fatalf("changed=%v pending=%v err=%v requester=%+v", changed, pending, err, credentials)
		}
	})
	t.Run("running incarnation without a record is replaced when the Identity is missing", func(t *testing.T) {
		_, changed, _, err := Requests{Requester: &recordingRequester{}, Identity: MissingIdentity{}}.RequestIncarnation(context.Background(), environment, pod)
		if err != nil || !changed {
			t.Fatalf("changed=%v err=%v, want missing to replace where unknown waits", changed, err)
		}
	})
	for name, record := range map[string]*registration.Registration{"with a record": &record, "without a record": nil} {
		t.Run("start "+name+" is refused without requesting or revoking", func(t *testing.T) {
			credentials := &recordingRequester{}
			_, gate, err := Requests{Requester: credentials, Identity: UnknownIdentity{}, Record: requester.InspectRecord(record, Owner(environment))}.RequestStart(context.Background(), environment)
			if err != nil || gate == nil || gate.Reason != ReasonIdentityUnknown || len(credentials.requests) != 0 || len(credentials.revoked) != 0 {
				t.Fatalf("gate=%v err=%v requester=%+v", gate, err, credentials)
			}
		})
	}
}

// A running incarnation without a controller-issued credential is never kept: it is replaced
// without asking PolicyService for anything.
func TestIncarnationWithoutCredentialIsReplaced(t *testing.T) {
	environment := &environmentapi.Environment{
		Name: "environment", Namespace: "test", UID: "environment-uid",
		Spec: environmentapi.EnvironmentSpec{Identity: &environmentapi.IdentityRef{Name: "agent", UID: "identity-uid"}},
	}
	running := kubevirtv1.RunStrategyAlways
	for name, workload := range map[string]Workload{
		"Pod": {Pod: &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: environment.Name, UID: "pod-uid"}}},
		"VM":  {VM: &kubevirtv1.VirtualMachine{ObjectMeta: metav1.ObjectMeta{Name: environment.Name}, Spec: kubevirtv1.VirtualMachineSpec{RunStrategy: &running}}},
	} {
		t.Run(name, func(t *testing.T) {
			credentials := &recordingRequester{}
			requests := Requests{Requester: credentials, Identity: LiveIdentity{Identity: registration.Identity{Name: "agent", UID: "identity-uid"}}}
			outcome, err := requests.Decide(context.Background(), environment, workload, true)
			if err != nil {
				t.Fatal(err)
			}
			switch outcome.(type) {
			case ReplacePod, HaltMismatch:
			default:
				t.Fatalf("outcome = %#v, want the incarnation replaced", outcome)
			}
			if len(credentials.requests) != 0 || len(credentials.revoked) != 0 {
				t.Fatalf("credential requests = %+v, revocations = %+v", credentials.requests, credentials.revoked)
			}
		})
	}
}

// An incarnation started before its registration was lost, as every running Environment was when
// registrations moved stores, is replaced: PolicyService will not bind a registration it lacks, so
// asking again would fail forever.
func TestIncarnationWithoutItsRegistrationIsReplaced(t *testing.T) {
	environment := &environmentapi.Environment{
		Name: "environment", Namespace: "test", UID: "environment-uid",
		Spec: environmentapi.EnvironmentSpec{Identity: &environmentapi.IdentityRef{Name: "agent", UID: "identity-uid"}},
	}
	labels := map[string]string{environmentapi.EnvironmentRuntimeCredentialMetadataKey: "0123456789abcdef0123456789abcdef"}
	vm := &kubevirtv1.VirtualMachine{ObjectMeta: metav1.ObjectMeta{Name: environment.Name, Annotations: labels}}
	for name, workload := range map[string]Workload{
		"Pod": {Pod: &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: environment.Name, UID: "pod-uid", Labels: labels}}},
		"VMI": {VM: vm, VMI: &kubevirtv1.VirtualMachineInstance{ObjectMeta: metav1.ObjectMeta{Name: environment.Name, UID: "vmi-uid", Labels: labels}}},
	} {
		t.Run(name, func(t *testing.T) {
			credentials := &recordingRequester{err: requester.ErrRecordChanged}
			requests := Requests{Requester: credentials, Identity: LiveIdentity{Identity: registration.Identity{Name: "agent", UID: "identity-uid"}}}
			outcome, err := requests.Decide(context.Background(), environment, workload, true)
			if err != nil {
				t.Fatal(err)
			}
			switch outcome.(type) {
			case ReplacePod, HaltMismatch:
			default:
				t.Fatalf("outcome = %#v, want the incarnation replaced", outcome)
			}
			if len(credentials.requests) != 1 || len(credentials.revoked) != 0 {
				t.Fatalf("credential requests = %+v, revocations = %+v", credentials.requests, credentials.revoked)
			}
		})
	}
}
