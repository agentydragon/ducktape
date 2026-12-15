package resolver_test

import (
	"crypto/x509"
	"testing"

	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/resolver"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func serveLookup(t *testing.T, namespaces ...string) (*policyservice.Fixture, policypb.PolicyServiceClient) {
	t.Helper()
	fixture := policyservice.NewWithWorkloadReader(t, policyNamespace, peertls.AppURI, peertls.EgressProxyURI, namespaces)
	peer := fixture.PeerFor(peertls.EgressProxyURI)
	conn, err := peer.Dial()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return fixture, policypb.NewPolicyServiceClient(conn)
}

// register stores a registration and the status the issuer would report, and a leaf for the status's URI.
func register(t *testing.T, policy *policyservice.Fixture, ca *peertesting.CA, namespace, name string, owner *metav1.OwnerReference, spec workloadapi.WorkloadCredentialSpec, accepted *workloadapi.Binding, id string) issued {
	t.Helper()
	record := newRecord(namespace, name, owner, spec)
	record.Status = issuedStatus(t, namespace, name, accepted, id)
	policy.RegisterWorkload(t, record)
	return issued{record: record, leaf: leafFor(t, ca, record.Status.URI, x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth)}
}

func TestPolicyServiceResolvesLiveRegistration(t *testing.T) {
	fixture, reader := serveLookup(t, servedNamespace)
	identity := fixture.CreateIdentityAndWait(t, subjectIdentity)
	direct := fixture.WorkloadResolver(t, []string{servedNamespace}, fixture.View())
	ca := peertesting.NewCA(t)

	request := func(issued issued) *policypb.ResolveWorkloadCredentialRequest {
		t.Helper()
		id, err := resolver.WorkloadIDFromCertificate(issued.leaf)
		if err != nil {
			t.Fatal(err)
		}
		uri, err := id.URI()
		if err != nil {
			t.Fatal(err)
		}
		return &policypb.ResolveWorkloadCredentialRequest{Uri: uri}
	}
	resolve := func(cert issued, uid string) *policypb.ResolveWorkloadCredentialResponse {
		t.Helper()
		directProof, err := direct.Resolve(t.Context(), cert.leaf)
		if err != nil || string(directProof.Subject.UID) != uid {
			t.Fatalf("direct resolution of %s = %+v, %v", cert.record.Name, directProof, err)
		}
		proof, err := reader.ResolveWorkloadCredential(t.Context(), request(cert))
		if err != nil {
			t.Fatalf("RPC resolution of %s: %v", cert.record.Name, err)
		}
		if got := proof.GetIdentity(); got.GetNamespace() != policyNamespace || got.GetName() != subjectIdentity || got.GetUid() != uid {
			t.Fatalf("resolved Identity = %v, want %s/%s UID %s", got, policyNamespace, subjectIdentity, uid)
		}
		return proof
	}
	refuse := func(cert issued) {
		t.Helper()
		requireRefused(t, direct, cert.leaf)
		proof, err := reader.ResolveWorkloadCredential(t.Context(), request(cert))
		if status.Code(err) != codes.NotFound || proof != nil {
			t.Fatalf("current proof of %s = %v, %v; want NotFound", cert.record.Name, proof, err)
		}
	}

	pod := types.UID("11111111-1111-4111-8111-111111111111")
	managedSpec := identityPodSpec(pod, types.UID(identity.UID))
	managed := register(t, fixture, ca, servedNamespace, "resolve-managed", sandboxOwner("owner-managed"), managedSpec, managedSpec.Binding, credentialIDs[0])
	proof := resolve(managed, identity.UID)
	owner := proof.GetOwner()
	if recordOwner := sandboxOwner("owner-managed"); owner.GetApiVersion() != recordOwner.APIVersion || owner.GetKind() != recordOwner.Kind ||
		owner.GetName() != recordOwner.Name || owner.GetUid() != string(recordOwner.UID) || !owner.GetController() {
		t.Fatalf("managed owner proof = %v, want %+v", owner, recordOwner)
	}
	if proof.GetPodUid() != string(pod) || proof.GetPod().GetUid() != string(pod) || proof.GetPod().GetName() != managedSpec.Pod.Name {
		t.Fatalf("managed Pod proof = %v", proof)
	}

	vmSpec := identityPodSpec(pod, types.UID(identity.UID))
	vmSpec.Binding = &workloadapi.Binding{VMIUID: "22222222-2222-4222-8222-222222222222"}
	vmSpec.Pod = nil
	vm := register(t, fixture, ca, servedNamespace, "resolve-vmi", sandboxOwner("owner-vm"), vmSpec, vmSpec.Binding, credentialIDs[0])
	proof = resolve(vm, identity.UID)
	if proof.GetVmiUid() != string(vmSpec.Binding.VMIUID) || proof.GetPod() != nil || proof.GetOwner().GetKind() != "Sandbox" {
		t.Fatalf("VMI before launcher Pod = %v", proof)
	}
	vm.record.Spec.Pod = &workloadapi.PodRef{Name: "launcher-pod", UID: pod}
	fixture.UpdateWorkload(t, servedNamespace, vm.record.Name, vm.record.Spec)
	proof = resolve(vm, identity.UID)
	if proof.GetVmiUid() != string(vmSpec.Binding.VMIUID) || proof.GetPod().GetUid() != string(pod) || proof.GetPod().GetName() != "launcher-pod" {
		t.Fatalf("VMI with launcher Pod = %v", proof)
	}

	box := register(t, fixture, ca, servedNamespace, "resolve-action-box", nil, managedSpec, managedSpec.Binding, credentialIDs[0])
	proof = resolve(box, identity.UID)
	if proof.GetOwner() != nil || proof.GetPodUid() != string(pod) || proof.GetPod().GetUid() != string(pod) {
		t.Fatalf("Action box proof = %v", proof)
	}

	standingSpec := workloadapi.WorkloadCredentialSpec{Subject: workloadapi.Subject{Identity: &workloadapi.IdentitySubject{Name: subjectIdentity, UID: types.UID(identity.UID)}}}
	standing := register(t, fixture, ca, servedNamespace, "resolve-standing", nil, standingSpec, nil, credentialIDs[0])
	proof = resolve(standing, identity.UID)
	if proof.GetOwner() != nil || proof.GetAcceptedBinding() != nil || proof.GetPod() != nil {
		t.Fatalf("standing credential gained provenance: %v", proof)
	}

	if _, err := fixture.Policy().ResolveWorkloadCredential(t.Context(), request(managed)); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("Identity writer resolved a credential: %v", err)
	}
	if _, err := reader.CreateIdentity(t.Context(), &policypb.CreateIdentityRequest{Name: "write-denied", Description: "test"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("lookup reader created an Identity: %v", err)
	}
	if _, err := reader.CreatePolicyBinding(t.Context(), &policypb.CreatePolicyBindingRequest{Name: "write-denied"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("lookup reader reached policy mutation: %v", err)
	}
	if _, err := reader.ResolveWorkloadCredential(t.Context(), &policypb.ResolveWorkloadCredentialRequest{Uri: peertls.AppURI}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("service URI accepted as a workload credential: %v", err)
	}
	unserved := register(t, fixture, ca, unservedNamespace, "resolve-elsewhere", nil, standingSpec, nil, credentialIDs[0])
	refuse(unserved)

	// Changing the desired incarnation revokes the current leaf immediately, before status rotates.
	newPod := types.UID("33333333-3333-4333-8333-333333333333")
	managed.record.Spec = identityPodSpec(newPod, types.UID(identity.UID))
	fixture.UpdateWorkload(t, servedNamespace, managed.record.Name, managed.record.Spec)
	refuse(managed)
	rotatedStatus := issuedStatus(t, servedNamespace, managed.record.Name, managed.record.Spec.Binding, credentialIDs[1])
	fixture.ReportWorkload(t, servedNamespace, managed.record.Name, rotatedStatus)
	refuse(managed)
	rotated := issued{record: managed.record, leaf: leafFor(t, ca, rotatedStatus.URI, managed.leaf.ExtKeyUsage...)}
	if got := resolve(rotated, identity.UID).GetPodUid(); got != string(newPod) {
		t.Fatalf("rotated Pod UID = %q, want %s", got, newPod)
	}

	// The old reader connection and the still-valid certificates cannot outlive revocation.
	fixture.RevokeWorkload(t, servedNamespace, managed.record.Name)
	refuse(managed)
	refuse(rotated)
	replacementSpec := identityPodSpec(pod, types.UID(identity.UID))
	replacement := register(t, fixture, ca, servedNamespace, managed.record.Name, sandboxOwner("replacement-managed"), replacementSpec, replacementSpec.Binding, "11112222333344445555666677778888")
	if replacement.record.UID == managed.record.UID {
		t.Fatal("same-name record was not replaced")
	}
	resolve(replacement, identity.UID)
	refuse(managed)
	refuse(rotated)

	// A same-name replacement invalidates both standing and bound credentials.
	nextIdentity := fixture.ReplaceIdentityAndWait(t, identity)
	refuse(replacement)
	refuse(vm)
	refuse(box)
	refuse(standing)
	fixture.DeleteOutOfBandAndWait(t, nextIdentity)
	refuse(standing)
}
