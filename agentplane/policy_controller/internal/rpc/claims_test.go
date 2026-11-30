package rpc

import (
	"errors"
	"io"
	"slices"
	"testing"

	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func newDatabaseFixture(t *testing.T) *backendFixture {
	t.Helper()
	return newBackendFixture(t, newKubeClient(t, policySetObject("base")), true, integrationDatabase.Clone(t))
}

func (f *backendFixture) claim(t *testing.T, kind ClaimOwnerKind, identity *policypb.Identity, key string) {
	t.Helper()
	_, err := f.owners[kind].RegisterIdentityClaim(testContext(t), &policypb.RegisterIdentityClaimRequest{
		IdentityName: identity.GetIdentity().GetName(), IdentityUid: identity.GetIdentity().GetUid(), ClaimKey: key,
	})
	if err != nil {
		t.Fatalf("%s claim %q: %v", kind, key, err)
	}
}

func (f *backendFixture) release(t *testing.T, kind ClaimOwnerKind, identity *policypb.Identity, key string) {
	t.Helper()
	if _, err := f.owners[kind].ReleaseIdentityClaim(testContext(t), &policypb.ReleaseIdentityClaimRequest{
		IdentityUid: identity.GetIdentity().GetUid(), ClaimKey: key,
	}); err != nil {
		t.Fatalf("%s release %q: %v", kind, key, err)
	}
}

func (f *backendFixture) tryDelete(t *testing.T, identity *policypb.Identity, validateOnly bool) error {
	t.Helper()
	_, err := f.app.DeleteIdentity(testContext(t), &policypb.DeleteIdentityRequest{
		Namespace: policyNS, Name: identity.GetIdentity().GetName(), Uid: identity.GetIdentity().GetUid(), ValidateOnly: validateOnly,
	})
	return err
}

func (f *backendFixture) exists(t *testing.T, name string) bool {
	t.Helper()
	_, err := f.app.GetIdentity(testContext(t), &policypb.GetIdentityRequest{Name: name})
	return err == nil
}

// The refusals of the Kubernetes-side checks are not claims: they stay advisory, run first, and are the same in both
// backends.
func TestNonClaimRefusalsAreTheSameInBothBackends(t *testing.T) {
	forEachBackend(t, func(t *testing.T, f *backendFixture) {
		identity := f.create(t, "referenced")
		binding := &policyapi.PolicyBinding{
			ObjectMeta: metav1.ObjectMeta{Namespace: policyNS, Name: "unowned-grant"},
			Spec:       policyapi.PolicyBindingSpec{Subject: policyapi.Subject{Identity: &policyapi.IdentityRef{Name: "referenced"}}, PolicySets: []string{"base"}},
		}
		if err := f.kube.Create(t.Context(), binding); err != nil {
			t.Fatal(err)
		}
		for _, validateOnly := range []bool{true, false} {
			err := f.tryDelete(t, identity, validateOnly)
			wantCode(t, "delete of an Identity an unowned binding names", err, codes.FailedPrecondition)
			if got := refusalViolations(err); !slices.Equal(got, []string{"PolicyBinding/unowned-grant"}) {
				t.Fatalf("violations = %v", got)
			}
		}
	})
}

func TestClaimMethodsAreUnimplementedWhileKubernetesHoldsTheRecord(t *testing.T) {
	f := newBackendFixture(t, newKubeClient(t), false, "")
	owner := f.owners[ClaimOwnerSandbox]
	_, err := owner.RegisterIdentityClaim(testContext(t), &policypb.RegisterIdentityClaimRequest{IdentityName: "x", IdentityUid: uuid.NewString(), ClaimKey: "k"})
	wantCode(t, "register against Kubernetes", err, codes.Unimplemented)
	_, err = owner.ReleaseIdentityClaim(testContext(t), &policypb.ReleaseIdentityClaimRequest{IdentityUid: uuid.NewString(), ClaimKey: "k"})
	wantCode(t, "release against Kubernetes", err, codes.Unimplemented)
	stream, err := owner.SyncIdentityClaims(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	// The server answers without reading, so the send may find the stream already ended; the status is on receive.
	if err := stream.Send(&policypb.SyncIdentityClaimsRequest{Last: true}); err != nil && !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	_, err = stream.CloseAndRecv()
	wantCode(t, "sync against Kubernetes", err, codes.Unimplemented)
}

func TestClaimsRefuseDeleteAndWithdrawUntilReleased(t *testing.T) {
	f := newDatabaseFixture(t)
	identity := f.create(t, "claimed")
	f.claim(t, ClaimOwnerSandbox, identity, "ns/box/uid")
	f.claim(t, ClaimOwnerSession, identity, "session-1")
	f.claim(t, ClaimOwnerConnection, identity, "connection-1")
	want := []string{"ConnectionClaim/connection-1", "SandboxClaim/ns/box/uid", "SessionClaim/session-1"}
	for _, validateOnly := range []bool{true, false} {
		err := f.tryDelete(t, identity, validateOnly)
		wantCode(t, "delete of a claimed Identity", err, codes.FailedPrecondition)
		if got := refusalViolations(err); !slices.Equal(got, want) {
			t.Fatalf("validate_only=%t violations = %v, want %v", validateOnly, got, want)
		}
	}
	if !f.exists(t, "claimed") {
		t.Fatal("a refused delete removed the Identity")
	}
	f.release(t, ClaimOwnerSandbox, identity, "ns/box/uid")
	f.release(t, ClaimOwnerConnection, identity, "connection-1")
	err := f.tryDelete(t, identity, true)
	wantCode(t, "validate-only with a claim left", err, codes.FailedPrecondition)
	if got := refusalViolations(err); !slices.Equal(got, []string{"SessionClaim/session-1"}) {
		t.Fatalf("violations = %v", got)
	}
	f.release(t, ClaimOwnerSession, identity, "session-1")
	if err := f.tryDelete(t, identity, true); err != nil || !f.exists(t, "claimed") {
		t.Fatalf("validate-only of an unclaimed Identity = %v", err)
	}
	f.deleteIdentity(t, identity)

	declared, err := f.provider.DeclareIdentity(testContext(t), &policypb.DeclareIdentityRequest{Name: "declared", Description: "d", Declaration: "declaration-a"})
	if err != nil {
		t.Fatal(err)
	}
	f.claim(t, ClaimOwnerSession, declared.GetIdentity(), "session-2")
	withdraw := func() error {
		_, err := f.provider.WithdrawDeclaredIdentity(testContext(t), &policypb.WithdrawDeclaredIdentityRequest{
			Name: "declared", Uid: declared.GetIdentity().GetIdentity().GetUid(), Declaration: "declaration-a",
		})
		return err
	}
	err = withdraw()
	wantCode(t, "withdraw of a claimed declared Identity", err, codes.FailedPrecondition)
	if got := refusalViolations(err); !slices.Equal(got, []string{"SessionClaim/session-2"}) || !f.exists(t, "declared") {
		t.Fatalf("withdraw violations = %v", got)
	}
	f.release(t, ClaimOwnerSession, declared.GetIdentity(), "session-2")
	if err := withdraw(); err != nil || f.exists(t, "declared") {
		t.Fatalf("withdraw after release = %v", err)
	}
}

func TestRegisterRefusesStaleIncarnationsAndRepeatsAreIdempotent(t *testing.T) {
	f := newDatabaseFixture(t)
	identity := f.create(t, "agent")
	register := func(name, uid string) error {
		_, err := f.owners[ClaimOwnerSandbox].RegisterIdentityClaim(testContext(t), &policypb.RegisterIdentityClaimRequest{IdentityName: name, IdentityUid: uid, ClaimKey: "k"})
		return err
	}
	uid := identity.GetIdentity().GetUid()
	wantCode(t, "register on another UID", register("agent", uuid.NewString()), codes.NotFound)
	wantCode(t, "register on an unknown name", register("nobody", uid), codes.NotFound)
	wantCode(t, "register with a malformed UID", register("agent", "not-a-uuid"), codes.InvalidArgument)
	f.claim(t, ClaimOwnerSandbox, identity, "k")
	f.claim(t, ClaimOwnerSandbox, identity, "k")
	f.release(t, ClaimOwnerSandbox, identity, "k")
	f.release(t, ClaimOwnerSandbox, identity, "k")
	f.deleteIdentity(t, identity)
	wantCode(t, "register on a tombstoned UID", register("agent", uid), codes.NotFound)
	f.release(t, ClaimOwnerSandbox, identity, "k")
}

func TestOwnersTouchOnlyTheirOwnKindOfClaims(t *testing.T) {
	f := newDatabaseFixture(t)
	identity := f.create(t, "shared")
	f.claim(t, ClaimOwnerSandbox, identity, "key")

	// Another kind releasing or syncing the same key leaves the sandbox claim in place.
	f.release(t, ClaimOwnerSession, identity, "key")
	stream, err := f.owners[ClaimOwnerSession].SyncIdentityClaims(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&policypb.SyncIdentityClaimsRequest{Last: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := stream.CloseAndRecv(); err != nil {
		t.Fatal(err)
	}
	err = f.tryDelete(t, identity, true)
	if got := refusalViolations(err); !slices.Equal(got, []string{"SandboxClaim/key"}) {
		t.Fatalf("violations = %v, want the sandbox claim intact", got)
	}

	// A request cannot choose the kind, and callers outside claim_owners cannot call at all.
	for name, caller := range map[string]policypb.PolicyServiceClient{"writer": f.app, "provider": f.provider, "unlisted": f.unlisted} {
		_, err := caller.RegisterIdentityClaim(testContext(t), &policypb.RegisterIdentityClaimRequest{
			IdentityName: "shared", IdentityUid: identity.GetIdentity().GetUid(), ClaimKey: "other",
		})
		if status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s register: %v, want PermissionDenied", name, err)
		}
	}
}

func TestSyncReleasesStraysAndReportsDeadIncarnations(t *testing.T) {
	f := newDatabaseFixture(t)
	live := f.create(t, "live")
	gone := f.create(t, "gone-soon")
	f.claim(t, ClaimOwnerSession, live, "kept")
	f.claim(t, ClaimOwnerSession, live, "stray")
	f.claim(t, ClaimOwnerConnection, live, "not-this-kind")
	staleUID := gone.GetIdentity().GetUid()
	f.deleteIdentity(t, gone)

	owner := func(identity *policypb.Identity, uid, key string) *policypb.IdentityClaim {
		return &policypb.IdentityClaim{IdentityName: identity.GetIdentity().GetName(), IdentityUid: uid, ClaimKey: key}
	}
	liveUID := live.GetIdentity().GetUid()
	stream, err := f.owners[ClaimOwnerSession].SyncIdentityClaims(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	// Chunks stream in; only the last completes the sync.
	if err := stream.Send(&policypb.SyncIdentityClaimsRequest{Claims: []*policypb.IdentityClaim{owner(live, liveUID, "kept")}}); err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&policypb.SyncIdentityClaimsRequest{Claims: []*policypb.IdentityClaim{owner(live, liveUID, "added"), owner(gone, staleUID, "dead")}, Last: true}); err != nil {
		t.Fatal(err)
	}
	response, err := stream.CloseAndRecv()
	if err != nil {
		t.Fatal(err)
	}
	if got := response.GetGone(); len(got) != 1 || got[0].GetIdentityUid() != staleUID || got[0].GetClaimKey() != "dead" || got[0].GetIdentityName() != "gone-soon" {
		t.Fatalf("gone = %v, want the claim on the deleted incarnation", got)
	}
	err = f.tryDelete(t, live, true)
	want := []string{"ConnectionClaim/not-this-kind", "SessionClaim/added", "SessionClaim/kept"}
	if got := refusalViolations(err); !slices.Equal(got, want) {
		t.Fatalf("claims after sync = %v, want %v", got, want)
	}

	// A stream that ends without its last chunk changes nothing.
	partial, err := f.owners[ClaimOwnerSession].SyncIdentityClaims(testContext(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := partial.Send(&policypb.SyncIdentityClaimsRequest{}); err != nil {
		t.Fatal(err)
	}
	_, err = partial.CloseAndRecv()
	wantCode(t, "sync without a last chunk", err, codes.InvalidArgument)
	if got := refusalViolations(f.tryDelete(t, live, true)); !slices.Equal(got, want) {
		t.Fatalf("claims after an incomplete sync = %v, want %v", got, want)
	}
}
