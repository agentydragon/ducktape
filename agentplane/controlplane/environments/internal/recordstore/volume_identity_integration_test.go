package recordstore

import (
	"errors"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/proto/volumepb"
	"github.com/google/uuid"
)

// ownedVolume records a Volume of identity whose claim is ready in testNamespace.
func ownedVolume(t *testing.T, store *Store, identity uuid.NullUUID, purpose volumepb.VolumePurpose, layout environmentapi.VolumeLayout) string {
	t.Helper()
	uid := uuid.New()
	if _, err := store.CreateVolume(t.Context(), Volume{
		UID: uid, PoolUID: testPool(t, store, "fast"), IdentityUID: identity, Purpose: purpose, Layout: layout, CapacityBytes: 1 << 30,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.PinClaim(t.Context(), uid, ClaimPin{Namespace: testNamespace, Name: uid.String(), UID: uid.String()}); err != nil {
		t.Fatal(err)
	}
	return uid.String()
}

func storedVolumeIdentity(t *testing.T, store *Store, raw string) uuid.NullUUID {
	t.Helper()
	v, _, err := store.Volume(t.Context(), uuid.MustParse(raw))
	if err != nil {
		t.Fatal(err)
	}
	return v.IdentityUID
}

func TestVolumesAttachOnlyAsTheirIdentityAndFollowARebind(t *testing.T) {
	s := openMigrated(t)
	ctx := t.Context()
	first, second := uuid.NullUUID{UUID: uuid.New(), Valid: true}, uuid.NullUUID{UUID: uuid.New(), Valid: true}
	environmentOf := func(name string, identity uuid.NullUUID, harnessStore, workspace string) *environmentapi.Environment {
		environment := testEnvironment(name, "", "")
		environment.Spec.Identity = &environmentapi.IdentityRef{UID: identity.UUID.String(), ClaimID: "test-claim"}
		environment.Spec.Backend = podBackend()
		environment.Spec.HarnessStoreUID, environment.Spec.WorkspaceVolumeUID = harnessStore, workspace
		return environment
	}
	volumes := func(identity uuid.NullUUID) (string, string) {
		backend := podBackend()
		return ownedVolume(t, s, identity, volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE, backend.StateLayout()),
			ownedVolume(t, s, identity, volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE, backend.WorkspaceLayout())
	}

	firstStore, firstWorkspace := volumes(first)
	if err := s.Create(ctx, environmentOf("other-identity", second, firstStore, firstWorkspace)); !errors.Is(err, ErrVolumeIdentity) {
		t.Fatalf("attach as another Identity: %v", err)
	}
	if storedVolumeIdentity(t, s, firstStore) != first {
		t.Fatal("a refused attach changed the Volume's Identity")
	}
	owner := environmentOf("own-identity", first, firstStore, firstWorkspace)
	if err := s.Create(ctx, owner); err != nil {
		t.Fatal(err)
	}

	// CLEANUP(added 2026-12-31): Drop with the legacy case once Volume Identities are required.
	legacyStore, legacyWorkspace := volumes(uuid.NullUUID{})
	if err := s.Create(ctx, environmentOf("legacy-volumes", second, legacyStore, legacyWorkspace)); err != nil {
		t.Fatalf("legacy Volume without an Identity: %v", err)
	}

	rebound := get(t, s, owner)
	rebound.Spec.Running = false
	rebound.Spec.Identity = &environmentapi.IdentityRef{UID: second.UUID.String(), ClaimID: "test-rebind"}
	if err := s.WriteSpec(ctx, rebound); err != nil {
		t.Fatal(err)
	}
	for _, volume := range []string{firstStore, firstWorkspace} {
		if got := storedVolumeIdentity(t, s, volume); got != second {
			t.Fatalf("Volume %s has Identity %v after the rebind, want %v", volume, got, second)
		}
	}

	unbound := get(t, s, owner)
	unbound.Spec.Identity = nil
	if err := s.WriteSpec(ctx, unbound); err != nil {
		t.Fatal(err)
	}
	if got := storedVolumeIdentity(t, s, firstStore); got != second {
		t.Fatalf("unbinding moved the Volume to %v", got)
	}
}

func TestVolumeRetryMustNameTheSameIdentity(t *testing.T) {
	s := openMigrated(t)
	v := Volume{
		UID: uuid.New(), PoolUID: testPool(t, s, "fast"), IdentityUID: uuid.NullUUID{UUID: uuid.New(), Valid: true},
		Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE, Layout: environmentapi.VolumeLayout{Type: environmentapi.DirectoryTree},
		CapacityBytes: 1 << 30,
	}
	if _, err := s.CreateVolume(t.Context(), v); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateVolume(t.Context(), v); err != nil {
		t.Fatalf("identical retry: %v", err)
	}
	v.IdentityUID.UUID = uuid.New()
	if _, err := s.CreateVolume(t.Context(), v); !errors.Is(err, ErrVolumeConflict) {
		t.Fatalf("retry as another Identity: %v", err)
	}
}
