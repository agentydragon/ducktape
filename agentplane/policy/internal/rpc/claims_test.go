package rpc

import (
	"slices"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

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

// A standing binding blocks deletion independently of claims.
func TestStandingBindingRefusesIdentityDeletion(t *testing.T) {
	f := newDatabaseFixture(t)
	identity := f.create(t, "referenced")
	seedPolicy(t, f.store, &identitystore.PolicyRecord{
		Kind: identitystore.Binding, Name: "unowned-grant", UID: uuid.New(), Proto: &recordspb.PolicyBinding{Spec: &resourcepb.PolicyBindingSpec{
			Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Name: "referenced"}}}, PolicySetRefs: requestedSets([]string{"base"}),
		}},
	})
	for _, validateOnly := range []bool{true, false} {
		err := f.tryDelete(t, identity, validateOnly)
		wantCode(t, "delete of an Identity an unowned binding names", err, codes.FailedPrecondition)
		if got := refusalViolations(err); !slices.Equal(got, []string{"PolicyBinding/unowned-grant"}) {
			t.Fatalf("violations = %v", got)
		}
	}
}

func TestClaimsRefuseDeleteAndWithdrawUntilReleased(t *testing.T) {
	f := newDatabaseFixture(t)
	identity := f.create(t, "claimed")
	f.claim(t, ClaimOwnerEnvironment, identity, "ns/box/uid")
	f.claim(t, ClaimOwnerSession, identity, "session-1")
	f.claim(t, ClaimOwnerConnection, identity, "connection-1")
	want := []string{"ConnectionClaim/connection-1", "EnvironmentClaim/ns/box/uid", "SessionClaim/session-1"}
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
	f.release(t, ClaimOwnerEnvironment, identity, "ns/box/uid")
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
}

func TestRegisterRefusesStaleIncarnationsAndRepeatsAreIdempotent(t *testing.T) {
	f := newDatabaseFixture(t)
	identity := f.create(t, "agent")
	register := func(name, uid string) error {
		_, err := f.owners[ClaimOwnerEnvironment].RegisterIdentityClaim(testContext(t), &policypb.RegisterIdentityClaimRequest{IdentityName: name, IdentityUid: uid, ClaimKey: "k"})
		return err
	}
	uid := identity.GetIdentity().GetUid()
	wantCode(t, "register on another UID", register("agent", uuid.NewString()), codes.NotFound)
	wantCode(t, "register on an unknown name", register("nobody", uid), codes.NotFound)
	wantCode(t, "register with a malformed UID", register("agent", "not-a-uuid"), codes.InvalidArgument)
	f.claim(t, ClaimOwnerEnvironment, identity, "k")
	if err := register("", uid); err != nil {
		t.Fatalf("UID-only retry: %v", err)
	}
	f.release(t, ClaimOwnerEnvironment, identity, "k")
	f.release(t, ClaimOwnerEnvironment, identity, "k")
	f.deleteIdentity(t, identity)
	wantCode(t, "register on a tombstoned UID", register("agent", uid), codes.NotFound)
	f.release(t, ClaimOwnerEnvironment, identity, "k")
}

func TestGetClaimedIdentityRequiresTheMatchingOwnerAndLiveIncarnation(t *testing.T) {
	f := newDatabaseFixture(t)
	identity := f.create(t, "agent")
	const key = "ns/box/uid"
	f.claim(t, ClaimOwnerEnvironment, identity, key)
	request := &policypb.GetClaimedIdentityRequest{IdentityName: "agent", ClaimKey: key}
	gotResponse, err := f.owners[ClaimOwnerEnvironment].GetClaimedIdentity(testContext(t), request)
	got := gotResponse.GetIdentity()
	if err != nil || got.GetUid() != identity.GetIdentity().GetUid() {
		t.Fatalf("claimed Identity = %v, %v", got, err)
	}
	_, err = f.owners[ClaimOwnerSession].GetClaimedIdentity(testContext(t), request)
	wantCode(t, "claim of a different kind", err, codes.NotFound)
	f.release(t, ClaimOwnerEnvironment, identity, key)
	f.deleteIdentity(t, identity)
	successor := f.create(t, "agent")
	f.claim(t, ClaimOwnerEnvironment, successor, "ns/replacement/uid")
	_, err = f.owners[ClaimOwnerEnvironment].GetClaimedIdentity(testContext(t), request)
	wantCode(t, "same-name successor claimed by another Environment", err, codes.NotFound)
}

func TestOwnersTouchOnlyTheirOwnKindOfClaims(t *testing.T) {
	f := newDatabaseFixture(t)
	identity := f.create(t, "shared")
	f.claim(t, ClaimOwnerEnvironment, identity, "key")

	// Another kind releasing or syncing the same key leaves the Environment claim in place.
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
	if got := refusalViolations(err); !slices.Equal(got, []string{"EnvironmentClaim/key"}) {
		t.Fatalf("violations = %v, want the Environment claim intact", got)
	}

	// A request cannot choose the kind, and callers outside claim_owner_kinds cannot call at all.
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
	if err := stream.Send(&policypb.SyncIdentityClaimsRequest{Claims: []*policypb.IdentityClaim{
		{IdentityUid: liveUID, ClaimKey: "added"},
		owner(gone, staleUID, "dead"),
		{IdentityUid: staleUID, ClaimKey: "dead-uid"},
		{IdentityUid: liveUID, IdentityName: "wrong", ClaimKey: "wrong-name"},
	}, Last: true}); err != nil {
		t.Fatal(err)
	}
	response, err := stream.CloseAndRecv()
	if err != nil {
		t.Fatal(err)
	}
	if got := response.GetGone(); len(got) != 3 || got[0].GetIdentityUid() != staleUID || got[0].GetClaimKey() != "dead" || got[0].GetIdentityName() != "gone-soon" ||
		got[1].GetIdentityUid() != staleUID || got[1].GetClaimKey() != "dead-uid" || got[2].GetClaimKey() != "wrong-name" {
		t.Fatalf("gone = %v, want both stale claims and the mismatched name", got)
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
