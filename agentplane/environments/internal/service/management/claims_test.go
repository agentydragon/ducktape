package management

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/sandboxclaims"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	claimstesting "github.com/agentydragon/ducktape/agentplane/policy/identityclaims/testing"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/testing/testscheme"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// claimingAccess is Access over a fake PolicyService and an Identity view in which each name in identityNames is
// live, with the UID PolicyService gave it and the fake knows. wrap, when set, wraps the client Access writes through.
func claimingAccess(t *testing.T, wrap func(client.Client) client.Client, identityNames ...string) (*Access, client.Client, *claimstesting.Fake, map[string]auth.Identity) {
	t.Helper()
	raw := clientfake.NewClientBuilder().WithScheme(testscheme.New(t)).Build()
	base := &assigningClient{Client: raw}
	policy := policyservicetesting.New(t, raw, namespace, peertls.SandboxControllerURI)
	fake := claimstesting.New()
	identities := map[string]auth.Identity{}
	for _, name := range identityNames {
		identities[name] = policy.CreateIdentityAndWait(t, name)
		fake.AddIdentity(identities[name])
	}
	objectsClient := client.Client(base)
	if wrap != nil {
		objectsClient = wrap(base)
	}
	owner, err := sandboxclaims.New(fake, 5*time.Second, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	access, err := New(namespace, recordstore.Records{Objects: objectsClient}, policy.View(), owner, Actor{ServiceSPIFFEID: "spiffe://agentplane/app"})
	if err != nil {
		t.Fatal(err)
	}
	return access, base, fake, identities
}

func createRequest(identity string) *environmentpb.CreateEnvironmentRequest {
	return &environmentpb.CreateEnvironmentRequest{Name: "claimed", Template: "pod", Identity: identity}
}

func sandboxExists(t *testing.T, objects client.Client, name string) bool {
	t.Helper()
	err := objects.Get(context.Background(), client.ObjectKey{Namespace: namespace, Name: name}, &sandboxapi.Sandbox{})
	if err != nil && !apierrors.IsNotFound(err) {
		t.Fatal(err)
	}
	return err == nil
}

func TestCreateClaimsTheIdentityUnderTheNewSandboxKey(t *testing.T) {
	access, objects, fake, identities := claimingAccess(t, nil, "agent")
	target, err := access.Create(t.Context(), createRequest("agent"))
	if err != nil {
		t.Fatal(err)
	}
	got := fake.Claims()
	if len(got) != 1 || got[0].Identity != identities["agent"] || got[0].Key != namespace+"/claimed/"+target.GetUid() {
		t.Fatalf("claims = %+v, want the new Sandbox's on the Identity", got)
	}
	if err := fake.DeleteIdentity(identities["agent"]); err == nil {
		t.Fatal("the Identity of a created Sandbox was deletable")
	}
	if !sandboxExists(t, objects, "claimed") {
		t.Fatal("the Sandbox is missing")
	}
}

func TestCreateFailsClosedAndLeavesNoSandboxWhenTheClaimIsRefused(t *testing.T) {
	access, objects, fake, identities := claimingAccess(t, nil, "agent")
	fake.SetUnavailable(true)
	if _, err := access.Create(t.Context(), createRequest("agent")); err == nil {
		t.Fatal("a Sandbox was created while PolicyService was unavailable")
	}
	if sandboxExists(t, objects, "claimed") {
		t.Fatal("the refused Sandbox was left behind")
	}

	// The view still shows an Identity PolicyService has deleted: the claim is fenced by incarnation.
	fake.SetUnavailable(false)
	if err := fake.DeleteIdentity(identities["agent"]); err != nil {
		t.Fatal(err)
	}
	_, err := access.Create(t.Context(), createRequest("agent"))
	var invalid *InvalidSandboxError
	if !errors.As(err, &invalid) {
		t.Fatalf("create on a dead incarnation = %v, want InvalidSandboxError", err)
	}
	if sandboxExists(t, objects, "claimed") || len(fake.Claims()) != 0 {
		t.Fatal("a refused create left a Sandbox or a claim")
	}
}

// rejectingPatchClient fails every Patch.
type rejectingPatchClient struct{ client.Client }

func (rejectingPatchClient) Patch(context.Context, client.Object, client.Patch, ...client.PatchOption) error {
	return errors.New("admission refused the patch")
}

func rebindable(t *testing.T, objects client.Client, identity string) *sandboxapi.Sandbox {
	t.Helper()
	resource := testSandbox("rebind", "sandbox-uid", sandboxapi.OperatingModeSuspended)
	resource.Status.StopStage = sandboxapi.StopStageStopped
	resource.Spec.Identity = &sandboxapi.IdentityRef{Name: identity}
	if err := objects.Create(t.Context(), resource); err != nil {
		t.Fatal(err)
	}
	return resource
}

func TestSetIdentityRegistersBeforeThePatchAndReleasesTheFormerClaimAfterIt(t *testing.T) {
	access, objects, fake, identities := claimingAccess(t, nil, "former", "next")
	resource := rebindable(t, objects, "former")
	key := namespace + "/rebind/" + string(resource.UID)
	if err := fake.Register(t.Context(), identities["former"], key); err != nil {
		t.Fatal(err)
	}
	next := identities["next"]
	if err := access.SetIdentity(t.Context(), resource.Name, string(resource.UID), &identitypb.Identity{Name: next.Name, Uid: next.UID}); err != nil {
		t.Fatal(err)
	}
	got := fake.Claims()
	if len(got) != 1 || got[0].Identity != next || got[0].Key != key {
		t.Fatalf("claims = %+v, want only the next Identity's", got)
	}
	if stored := readSandbox(t, objects, "rebind"); stored.Spec.Identity.Name != "next" {
		t.Fatalf("spec.identity = %+v", stored.Spec.Identity)
	}

	if err := access.SetIdentity(t.Context(), resource.Name, string(resource.UID), nil); err != nil {
		t.Fatal(err)
	}
	if got := fake.Claims(); len(got) != 0 {
		t.Fatalf("claims after clearing the Identity = %+v, want none", got)
	}
}

func TestSetIdentityReleasesTheNewClaimWhenThePatchFailsAndRefusesWhenUnavailable(t *testing.T) {
	access, objects, fake, identities := claimingAccess(t, nil, "former", "next")
	resource := rebindable(t, objects, "former")
	key := namespace + "/rebind/" + string(resource.UID)
	if err := fake.Register(t.Context(), identities["former"], key); err != nil {
		t.Fatal(err)
	}
	next := identities["next"]
	target := &identitypb.Identity{Name: next.Name, Uid: next.UID}

	fake.SetUnavailable(true)
	if err := access.SetIdentity(t.Context(), resource.Name, string(resource.UID), target); err == nil {
		t.Fatal("rebound while PolicyService was unavailable")
	}
	fake.SetUnavailable(false)
	if stored := readSandbox(t, objects, "rebind"); stored.Spec.Identity.Name != "former" {
		t.Fatalf("a refused rebind changed spec.identity to %+v", stored.Spec.Identity)
	}
}

func TestSetIdentityCompensatesAFailedPatch(t *testing.T) {
	access, objects, fake, identities := claimingAccess(t, func(c client.Client) client.Client { return rejectingPatchClient{c} }, "former", "next")
	resource := rebindable(t, objects, "former")
	if err := fake.Register(t.Context(), identities["former"], namespace+"/rebind/"+string(resource.UID)); err != nil {
		t.Fatal(err)
	}
	next := identities["next"]
	if err := access.SetIdentity(t.Context(), resource.Name, string(resource.UID), &identitypb.Identity{Name: next.Name, Uid: next.UID}); err == nil {
		t.Fatal("the rejected patch succeeded")
	}
	got := fake.Claims()
	if len(got) != 1 || got[0].Identity != identities["former"] {
		t.Fatalf("claims after a rejected rebind = %+v, want only the former Identity's", got)
	}
}

// The CRD refused an Identity change while anything runs; rows have no admission, so Access checks it itself.
func TestSetIdentityRefusesARunningSandbox(t *testing.T) {
	access, objects, fake, identities := claimingAccess(t, nil, "former", "next")
	resource := testSandbox("rebind", "sandbox-uid", sandboxapi.OperatingModeRunning)
	resource.Spec.Identity = &sandboxapi.IdentityRef{Name: "former"}
	if err := objects.Create(t.Context(), resource); err != nil {
		t.Fatal(err)
	}
	next := identities["next"]
	for _, target := range []*identitypb.Identity{{Name: next.Name, Uid: next.UID}, nil} {
		var notStopped *SandboxNotStoppedError
		if err := access.SetIdentity(t.Context(), resource.Name, string(resource.UID), target); !errors.As(err, &notStopped) {
			t.Fatalf("setting Identity %v on a running Sandbox returned %v, want SandboxNotStoppedError", target, err)
		}
	}
	if stored := readSandbox(t, objects, "rebind"); stored.Spec.Identity == nil || stored.Spec.Identity.Name != "former" {
		t.Fatalf("a refused change set spec.identity to %+v", stored.Spec.Identity)
	}
	if got := fake.Claims(); len(got) != 0 {
		t.Fatalf("a refused change registered claims %+v", got)
	}
}
