package resolver_test

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/resolver"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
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

// register stores a registration and the status the issuer would report once it issues credential id for binding,
// and a leaf for its URI.
func register(t *testing.T, policy *policyservice.Fixture, ca *peertesting.CA, namespace, name string, holder registration.Holder, subject registration.Identity, binding registration.Binding, id string) issued {
	t.Helper()
	record := registration.Registration{
		Namespace: namespace, Name: name, Holder: holder, Subject: subject, Binding: binding,
		Status: registration.Status{CredentialID: id, SecretName: "svid-" + name + "-" + id, Accepted: registration.IncarnationOf(binding)},
	}
	policy.RegisterWorkload(t, &record)
	return issuedOf(t, ca, record)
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
		exact := request(cert)
		exact.ExactProof = true
		current, err := reader.ResolveWorkloadCredential(t.Context(), exact)
		if err != nil || current.GetIdentity() != nil || current.GetOwner() != nil ||
			current.GetSubject().GetName() != subjectIdentity || current.GetSubject().GetUid() != uid ||
			current.GetEnvironment().GetUid() != proof.GetOwner().GetUid() || current.GetEnvironment().GetName() != proof.GetOwner().GetName() ||
			current.GetPodUid() != proof.GetPodUid() || current.GetVmiUid() != proof.GetVmiUid() {
			t.Fatalf("exact proof of %s = %v, %v, legacy = %v", cert.record.Name, current, err, proof)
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
	subject := registration.Identity{Name: subjectIdentity, UID: types.UID(identity.UID)}
	managed := register(t, fixture, ca, servedNamespace, "resolve-managed", environmentHolder("owner-managed"), subject, podBinding(pod), credentialIDs[0])
	proof := resolve(managed, identity.UID)
	owner := proof.GetOwner()
	if holder := environmentHolder("owner-managed").(registration.Environment); owner.GetApiVersion() != reference.EnvironmentAPIVersion || owner.GetKind() != reference.SandboxKind ||
		owner.GetName() != holder.Name || owner.GetUid() != string(holder.UID) || !owner.GetController() {
		t.Fatalf("managed owner proof = %v, want %+v", owner, holder)
	}
	if proof.GetPodUid() != string(pod) || proof.GetPod().GetUid() != string(pod) || proof.GetPod().GetName() != podBinding(pod).Name {
		t.Fatalf("managed Pod proof = %v", proof)
	}

	const vmiUID = types.UID("22222222-2222-4222-8222-222222222222")
	vm := register(t, fixture, ca, servedNamespace, "resolve-vmi", environmentHolder("owner-vm"), subject, registration.VMI{UID: vmiUID}, credentialIDs[0])
	proof = resolve(vm, identity.UID)
	if proof.GetVmiUid() != string(vmiUID) || proof.GetPod() != nil || proof.GetOwner().GetKind() != reference.SandboxKind {
		t.Fatalf("VMI before launcher Pod = %v", proof)
	}
	fixture.UpdateWorkload(t, servedNamespace, vm.record.Name, subject, registration.VMI{UID: vmiUID, Launcher: &registration.Pod{Name: "launcher-pod", UID: pod}})
	proof = resolve(vm, identity.UID)
	if proof.GetVmiUid() != string(vmiUID) || proof.GetPod().GetUid() != string(pod) || proof.GetPod().GetName() != "launcher-pod" {
		t.Fatalf("VMI with launcher Pod = %v", proof)
	}

	box := register(t, fixture, ca, servedNamespace, "resolve-action-box", boxHolder, subject, podBinding(pod), credentialIDs[0])
	proof = resolve(box, identity.UID)
	if proof.GetOwner() != nil || proof.GetPodUid() != string(pod) || proof.GetPod().GetUid() != string(pod) {
		t.Fatalf("Action box proof = %v", proof)
	}

	standing := register(t, fixture, ca, servedNamespace, "resolve-standing", standingHolder, subject, nil, credentialIDs[0])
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
	unserved := register(t, fixture, ca, unservedNamespace, "resolve-elsewhere", standingHolder, subject, nil, credentialIDs[0])
	refuse(unserved)

	// Changing the desired incarnation revokes the current leaf immediately, before status rotates.
	newPod := types.UID("33333333-3333-4333-8333-333333333333")
	fixture.UpdateWorkload(t, servedNamespace, managed.record.Name, subject, podBinding(newPod))
	refuse(managed)
	fixture.ReportWorkload(t, servedNamespace, managed.record.Name, registration.Status{
		CredentialID: credentialIDs[1], SecretName: "svid-resolve-managed-" + credentialIDs[1], Accepted: registration.PodIncarnation{UID: newPod},
	})
	refuse(managed)
	rotated := issuedOf(t, ca, fixture.Workload(t, servedNamespace, managed.record.Name))
	if got := resolve(rotated, identity.UID).GetPodUid(); got != string(newPod) {
		t.Fatalf("rotated Pod UID = %q, want %s", got, newPod)
	}

	// The old reader connection and the still-valid certificates cannot outlive revocation.
	fixture.RevokeWorkload(t, servedNamespace, managed.record.Name)
	refuse(managed)
	refuse(rotated)
	replacement := register(t, fixture, ca, servedNamespace, managed.record.Name, environmentHolder("replacement-managed"), subject, podBinding(pod), "11112222333344445555666677778888")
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
