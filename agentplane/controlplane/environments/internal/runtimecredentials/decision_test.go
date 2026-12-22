package runtimecredentials

import (
	"context"
	"reflect"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/reference"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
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
	sandbox := &sandboxapi.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Name: "sandbox", Namespace: "test", UID: "sandbox-uid", ResourceVersion: "7"},
		Spec:       sandboxapi.SandboxSpec{Identity: &sandboxapi.IdentityRef{Name: "agent", UID: "identity-uid"}},
	}
	identity := requester.Identity{Name: "agent", UID: "identity-uid"}
	record := &workloadapi.WorkloadCredential{ObjectMeta: metav1.ObjectMeta{
		Name: sandbox.Name, Namespace: sandbox.Namespace,
		Labels: map[string]string{reference.SandboxLabel: sandbox.Name, reference.SandboxUIDLabel: string(sandbox.UID)},
	}, Spec: workloadapi.WorkloadCredentialSpec{Subject: workloadapi.Subject{Identity: &workloadapi.IdentitySubject{Name: identity.Name, UID: identity.UID}}}}
	const id = "0123456789abcdef0123456789abcdef"
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: sandbox.Name, UID: "pod-uid", ResourceVersion: "11", Labels: map[string]string{sandboxapi.EnvironmentRuntimeCredentialMetadataKey: id}}}
	beforeSandbox, beforePod, beforeRecord := sandbox.DeepCopy(), pod.DeepCopy(), record.DeepCopy()
	credentials := &recordingRequester{issued: requester.Issued{ID: id, Accepted: true}}
	requests := Requests{Requester: credentials, Identity: LiveIdentity{Identity: identity}, Record: requester.InspectRecord(record, Owner(sandbox))}
	outcome, err := requests.Decide(context.Background(), sandbox, Workload{Pod: pod}, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if accepted, ok := outcome.(AcceptPod); !ok || accepted.Issued.ID != id {
		t.Fatalf("outcome = %#v, want accepted Pod", outcome)
	}
	if !reflect.DeepEqual(sandbox, beforeSandbox) || !reflect.DeepEqual(pod, beforePod) || !reflect.DeepEqual(record, beforeRecord) {
		t.Fatal("decision changed an input snapshot")
	}
	if len(credentials.requests) != 1 || len(credentials.revoked) != 0 {
		t.Fatalf("credential requests = %+v, revocations = %+v", credentials.requests, credentials.revoked)
	}
	binding, ok := credentials.requests[0].Binding.(requester.Pod)
	if !ok || binding.UID != pod.UID || credentials.requests[0].Subject.UID != identity.UID {
		t.Fatalf("credential request lost UID fence: %+v", credentials.requests[0])
	}
}

func TestSubjectSnapshotsPreserveIdentityAndOwnerUIDFences(t *testing.T) {
	sandbox := &sandboxapi.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Name: "sandbox", Namespace: "test", UID: "sandbox-uid"},
		Spec:       sandboxapi.SandboxSpec{Identity: &sandboxapi.IdentityRef{Name: "agent", UID: "old-identity-uid"}},
	}
	oldIdentity := requester.Identity{Name: "agent", UID: "old-identity-uid"}
	recreatedIdentity := LiveIdentity{Identity: requester.Identity{Name: "agent", UID: "new-identity-uid"}}
	record := &workloadapi.WorkloadCredential{ObjectMeta: metav1.ObjectMeta{
		Name: sandbox.Name, Namespace: sandbox.Namespace,
		Labels: map[string]string{reference.SandboxLabel: sandbox.Name, reference.SandboxUIDLabel: string(sandbox.UID)},
	}, Spec: workloadapi.WorkloadCredentialSpec{Subject: workloadapi.Subject{Identity: &workloadapi.IdentitySubject{Name: oldIdentity.Name, UID: oldIdentity.UID}}}}
	rebound := sandbox.DeepCopy()
	rebound.Spec.Identity.UID = string(recreatedIdentity.Identity.UID)
	t.Run("running keeps deleted identity", func(t *testing.T) {
		credentials := &recordingRequester{}
		requests := Requests{Requester: credentials, Identity: MissingIdentity{}, Record: requester.InspectRecord(record, Owner(sandbox))}
		_, changed, _, err := requests.RequestIncarnation(context.Background(), sandbox, requester.Pod{Name: sandbox.Name, UID: "pod-uid"})
		if err != nil || changed || len(credentials.requests) != 1 || credentials.requests[0].Subject.UID != oldIdentity.UID {
			t.Fatalf("changed=%v, err=%v, requests=%+v", changed, err, credentials.requests)
		}
	})
	t.Run("running rejects a registration for the same-name successor", func(t *testing.T) {
		successor := record.DeepCopy()
		successor.Spec.Subject.Identity.UID = recreatedIdentity.Identity.UID
		credentials := &recordingRequester{}
		requests := Requests{Requester: credentials, Identity: recreatedIdentity, Record: requester.InspectRecord(successor, Owner(sandbox))}
		_, changed, _, err := requests.RequestIncarnation(context.Background(), sandbox, requester.Pod{Name: sandbox.Name, UID: "pod-uid"})
		if err != nil || !changed || len(credentials.requests) != 0 || len(credentials.revoked) != 0 {
			t.Fatalf("changed=%v, err=%v, requester=%+v", changed, err, credentials)
		}
	})
	t.Run("start refuses the same-name successor until an explicit rebind", func(t *testing.T) {
		credentials := &recordingRequester{}
		requests := Requests{Requester: credentials, Identity: recreatedIdentity, Record: requester.InspectRecord(record, Owner(sandbox))}
		_, gate, err := requests.RequestStart(context.Background(), sandbox)
		if err != nil || gate == nil || gate.Reason != ReasonIdentityMissing || len(credentials.requests) != 0 || len(credentials.revoked) != 0 {
			t.Fatalf("gate=%v, err=%v, requester=%+v", gate, err, credentials)
		}
	})
	t.Run("next start revokes before changing subject", func(t *testing.T) {
		credentials := &recordingRequester{}
		requests := Requests{Requester: credentials, Identity: recreatedIdentity, Record: requester.InspectRecord(record, Owner(rebound))}
		_, gate, err := requests.RequestStart(context.Background(), rebound)
		if err != nil || gate == nil || gate.Reason != "IdentityChanged" || len(credentials.requests) != 0 || len(credentials.revoked) != 1 {
			t.Fatalf("gate=%v, err=%v, requester=%+v", gate, err, credentials)
		}
		if holder := credentials.revoked[0].Holder.(requester.Sandbox); holder.UID != sandbox.UID {
			t.Fatalf("revocation owner = %+v", holder)
		}
	})
	t.Run("predecessor Sandbox record cannot select subject", func(t *testing.T) {
		predecessor := record.DeepCopy()
		predecessor.Labels[reference.SandboxUIDLabel] = "predecessor-sandbox-uid"
		credentials := &recordingRequester{}
		requests := Requests{Requester: credentials, Identity: recreatedIdentity, Record: requester.InspectRecord(predecessor, Owner(rebound))}
		_, changed, _, err := requests.RequestIncarnation(context.Background(), rebound, requester.Pod{Name: sandbox.Name, UID: "pod-uid"})
		if err != nil || changed || len(credentials.requests) != 1 || credentials.requests[0].Subject.UID != recreatedIdentity.Identity.UID {
			t.Fatalf("changed=%v, err=%v, requests=%+v", changed, err, credentials.requests)
		}
	})
}

// An Identity view that cannot answer is not the Identity being gone: it never replaces a running
// incarnation and never revokes, and only a start waits for the view.
func TestUnknownIdentityNeverReplacesOrRevokesButBlocksAStart(t *testing.T) {
	sandbox := &sandboxapi.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Name: "sandbox", Namespace: "test", UID: "sandbox-uid"},
		Spec:       sandboxapi.SandboxSpec{Identity: &sandboxapi.IdentityRef{Name: "agent", UID: "recorded-uid"}},
	}
	recorded := requester.Identity{Name: "agent", UID: "recorded-uid"}
	record := &workloadapi.WorkloadCredential{ObjectMeta: metav1.ObjectMeta{
		Name: sandbox.Name, Namespace: sandbox.Namespace,
		Labels: map[string]string{reference.SandboxLabel: sandbox.Name, reference.SandboxUIDLabel: string(sandbox.UID)},
	}, Spec: workloadapi.WorkloadCredentialSpec{Subject: workloadapi.Subject{Identity: &workloadapi.IdentitySubject{Name: recorded.Name, UID: recorded.UID}}}}
	pod := requester.Pod{Name: sandbox.Name, UID: "pod-uid"}

	t.Run("running incarnation with its record keeps the recorded subject", func(t *testing.T) {
		credentials := &recordingRequester{}
		_, changed, pending, err := Requests{Requester: credentials, Identity: UnknownIdentity{}, Record: requester.InspectRecord(record, Owner(sandbox))}.RequestIncarnation(context.Background(), sandbox, pod)
		if err != nil || changed || pending != nil || len(credentials.requests) != 1 || credentials.requests[0].Subject != recorded || len(credentials.revoked) != 0 {
			t.Fatalf("changed=%v pending=%v err=%v requester=%+v", changed, pending, err, credentials)
		}
	})
	t.Run("running incarnation without a record waits instead of being replaced", func(t *testing.T) {
		credentials := &recordingRequester{}
		_, changed, pending, err := Requests{Requester: credentials, Identity: UnknownIdentity{}}.RequestIncarnation(context.Background(), sandbox, pod)
		if err != nil || changed || pending == nil || pending.Reason != ReasonIdentityUnknown || len(credentials.requests) != 0 || len(credentials.revoked) != 0 {
			t.Fatalf("changed=%v pending=%v err=%v requester=%+v", changed, pending, err, credentials)
		}
	})
	t.Run("running incarnation without a record is replaced when the Identity is missing", func(t *testing.T) {
		_, changed, _, err := Requests{Requester: &recordingRequester{}, Identity: MissingIdentity{}}.RequestIncarnation(context.Background(), sandbox, pod)
		if err != nil || !changed {
			t.Fatalf("changed=%v err=%v, want missing to replace where unknown waits", changed, err)
		}
	})
	for name, record := range map[string]*workloadapi.WorkloadCredential{"with a record": record, "without a record": nil} {
		t.Run("start "+name+" is refused without requesting or revoking", func(t *testing.T) {
			credentials := &recordingRequester{}
			_, gate, err := Requests{Requester: credentials, Identity: UnknownIdentity{}, Record: requester.InspectRecord(record, Owner(sandbox))}.RequestStart(context.Background(), sandbox)
			if err != nil || gate == nil || gate.Reason != ReasonIdentityUnknown || len(credentials.requests) != 0 || len(credentials.revoked) != 0 {
				t.Fatalf("gate=%v err=%v requester=%+v", gate, err, credentials)
			}
		})
	}
}

// An incarnation started before its registration was lost, as every running Sandbox was when
// registrations moved stores, is replaced: PolicyService will not bind a registration it lacks, so
// asking again would fail forever.
func TestIncarnationWithoutItsRegistrationIsReplaced(t *testing.T) {
	sandbox := &sandboxapi.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Name: "sandbox", Namespace: "test", UID: "sandbox-uid"},
		Spec:       sandboxapi.SandboxSpec{Identity: &sandboxapi.IdentityRef{Name: "agent", UID: "identity-uid"}},
	}
	labels := map[string]string{sandboxapi.EnvironmentRuntimeCredentialMetadataKey: "0123456789abcdef0123456789abcdef"}
	vm := &kubevirtv1.VirtualMachine{ObjectMeta: metav1.ObjectMeta{Name: sandbox.Name, Annotations: labels}}
	for name, workload := range map[string]Workload{
		"Pod": {Pod: &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: sandbox.Name, UID: "pod-uid", Labels: labels}}},
		"VMI": {VM: vm, VMI: &kubevirtv1.VirtualMachineInstance{ObjectMeta: metav1.ObjectMeta{Name: sandbox.Name, UID: "vmi-uid", Labels: labels}}},
	} {
		t.Run(name, func(t *testing.T) {
			credentials := &recordingRequester{err: requester.ErrRecordChanged}
			requests := Requests{Requester: credentials, Identity: LiveIdentity{Identity: requester.Identity{Name: "agent", UID: "identity-uid"}}}
			outcome, err := requests.Decide(context.Background(), sandbox, workload, true, nil)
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
