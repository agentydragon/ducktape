package resolver_test

import (
	"context"
	"errors"
	"testing"

	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/resolver"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func serveLookup(t *testing.T, kube client.WithWatch, namespaces ...string) (*policyservice.Fixture, policypb.PolicyServiceClient) {
	t.Helper()
	fixture, peer := policyservice.NewWithWorkloadReader(t, kube, policyNamespace, peertls.AppURI, peertls.EgressProxyURI, namespaces)
	conn, err := peer.Dial()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return fixture, policypb.NewPolicyServiceClient(conn)
}

func TestPolicyServiceResolvesLiveRegistration(t *testing.T) {
	fixture, reader := serveLookup(t, objects, servedNamespace)
	identity := fixture.CreateIdentityAndWait(t, subjectIdentity)
	legacy := newResolverWithIdentities(t, objects, fixture.View())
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
		legacyProof, err := legacy.Resolve(t.Context(), cert.leaf)
		if err != nil || string(legacyProof.Subject.UID) != uid {
			t.Fatalf("legacy resolution of %s = %+v, %v", cert.record.Name, legacyProof, err)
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
		requireRefused(t, legacy, cert.leaf)
		proof, err := reader.ResolveWorkloadCredential(t.Context(), request(cert))
		if status.Code(err) != codes.NotFound || proof != nil {
			t.Fatalf("current proof of %s = %v, %v; want NotFound", cert.record.Name, proof, err)
		}
	}

	pod := types.UID("11111111-1111-4111-8111-111111111111")
	managedSpec := identityPodSpec(pod, types.UID(identity.UID))
	managed := issue(t, ca, servedNamespace, "resolve-managed", sandboxOwner("owner-managed"), managedSpec, managedSpec.Binding, credentialIDs[0])
	proof := resolve(managed, identity.UID)
	owner := proof.GetOwner()
	if recordOwner := managed.record.OwnerReferences[0]; owner.GetApiVersion() != recordOwner.APIVersion || owner.GetKind() != recordOwner.Kind ||
		owner.GetName() != recordOwner.Name || owner.GetUid() != string(recordOwner.UID) || !owner.GetController() {
		t.Fatalf("managed owner proof = %v, want %+v", owner, recordOwner)
	}
	if proof.GetPodUid() != string(pod) || proof.GetPod().GetUid() != string(pod) || proof.GetPod().GetName() != managedSpec.Pod.Name {
		t.Fatalf("managed Pod proof = %v", proof)
	}

	vmSpec := identityPodSpec(pod, types.UID(identity.UID))
	vmSpec.Binding = &workloadapi.Binding{VMIUID: "22222222-2222-4222-8222-222222222222"}
	vmSpec.Pod = nil
	vm := issue(t, ca, servedNamespace, "resolve-vmi", sandboxOwner("owner-vm"), vmSpec, vmSpec.Binding, credentialIDs[0])
	proof = resolve(vm, identity.UID)
	if proof.GetVmiUid() != string(vmSpec.Binding.VMIUID) || proof.GetPod() != nil || proof.GetOwner().GetKind() != "Sandbox" {
		t.Fatalf("VMI before launcher Pod = %v", proof)
	}
	vm.record.Spec.Pod = &workloadapi.PodRef{Name: "launcher-pod", UID: pod}
	if err := objects.Update(t.Context(), vm.record); err != nil {
		t.Fatal(err)
	}
	proof = resolve(vm, identity.UID)
	if proof.GetVmiUid() != string(vmSpec.Binding.VMIUID) || proof.GetPod().GetUid() != string(pod) || proof.GetPod().GetName() != "launcher-pod" {
		t.Fatalf("VMI with launcher Pod = %v", proof)
	}

	box := issue(t, ca, servedNamespace, "resolve-action-box", nil, managedSpec, managedSpec.Binding, credentialIDs[0])
	proof = resolve(box, identity.UID)
	if proof.GetOwner() != nil || proof.GetPodUid() != string(pod) || proof.GetPod().GetUid() != string(pod) {
		t.Fatalf("Action box proof = %v", proof)
	}

	standingSpec := workloadapi.WorkloadCredentialSpec{Subject: workloadapi.Subject{Identity: &workloadapi.IdentitySubject{Name: subjectIdentity}}}
	standing := issue(t, ca, servedNamespace, "resolve-standing", nil, standingSpec, nil, credentialIDs[0])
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
	unserved := issue(t, ca, unservedNamespace, "resolve-elsewhere", nil, standingSpec, nil, credentialIDs[0])
	refuse(unserved)

	// Changing the desired incarnation revokes the current leaf immediately, before status rotates.
	newPod := types.UID("33333333-3333-4333-8333-333333333333")
	managed.record.Spec = identityPodSpec(newPod, types.UID(identity.UID))
	if err := objects.Update(t.Context(), managed.record); err != nil {
		t.Fatal(err)
	}
	refuse(managed)
	rotatedID := workloadid.ID{Namespace: servedNamespace, Name: managed.record.Name, CredentialID: credentialIDs[1]}
	rotatedURI, err := rotatedID.URI()
	if err != nil {
		t.Fatal(err)
	}
	managed.record.Status.CredentialID = rotatedID.CredentialID
	managed.record.Status.URI = rotatedURI
	managed.record.Status.AcceptedBinding = managed.record.Spec.Binding
	if err := objects.Status().Update(t.Context(), managed.record); err != nil {
		t.Fatal(err)
	}
	refuse(managed)
	rotated := issued{record: managed.record, leaf: leafFor(t, ca, rotatedURI, managed.leaf.ExtKeyUsage...)}
	if got := resolve(rotated, identity.UID).GetPodUid(); got != string(newPod) {
		t.Fatalf("rotated Pod UID = %q, want %s", got, newPod)
	}

	// The old reader connection and the still-valid certificates cannot outlive deletion.
	if err := objects.Delete(t.Context(), managed.record); err != nil {
		t.Fatal(err)
	}
	refuse(managed)
	refuse(rotated)
	replacementSpec := identityPodSpec(pod, types.UID(identity.UID))
	replacement := issue(t, ca, servedNamespace, managed.record.Name, sandboxOwner("replacement-managed"), replacementSpec, replacementSpec.Binding, "11112222333344445555666677778888")
	if replacement.record.UID == managed.record.UID {
		t.Fatal("same-name record was not replaced")
	}
	resolve(replacement, identity.UID)
	refuse(managed)
	refuse(rotated)

	// The same standing leaf follows the live UID by design; bound, UID-pinned leaves cannot.
	nextIdentity := fixture.ReplaceIdentityAndWait(t, identity)
	refuse(replacement)
	refuse(vm)
	refuse(box)
	resolve(standing, nextIdentity.UID)
	fixture.DeleteOutOfBandAndWait(t, nextIdentity)
	refuse(standing)
}

func TestPolicyServiceWorkloadLookupFailsClosedWithoutBackend(t *testing.T) {
	req := &policypb.ResolveWorkloadCredentialRequest{Uri: "spiffe://agentplane/test-workloads/current/0123456789abcdef0123456789abcdef"}
	unavailable := interceptor.NewClient(objects, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*workloadapi.WorkloadCredential); ok {
				return errors.New("test Kubernetes lookup failure")
			}
			return c.Get(ctx, key, obj, opts...)
		},
	})
	for _, tc := range []struct {
		name       string
		objects    client.WithWatch
		namespaces []string
	}{
		{"no lookup configured", objects, nil},
		{"Kubernetes unavailable", unavailable, []string{servedNamespace}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, reader := serveLookup(t, tc.objects, tc.namespaces...)
			got, err := reader.ResolveWorkloadCredential(t.Context(), req)
			if got != nil || status.Code(err) != codes.Unavailable {
				t.Fatalf("lookup = %v, %v; want Unavailable", got, err)
			}
		})
	}
}
