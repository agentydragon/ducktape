package recordstore

import (
	"errors"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/proto/volumepb"
	"github.com/google/uuid"
)

func storedVolumeIdentity(t *testing.T, store *Store, raw string) uuid.UUID {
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
	first, second := uuid.New(), uuid.New()
	environmentOf := func(name string, identity uuid.UUID, harnessStore, workspace string) *environmentapi.Environment {
		environment := testEnvironment(name, "", "")
		environment.Spec.Identity = &environmentapi.IdentityRef{UID: identity.String(), ClaimID: "test-claim"}
		environment.Spec.Backend = podBackend()
		environment.Spec.HarnessStoreUID, environment.Spec.WorkspaceVolumeUID = harnessStore, workspace
		return environment
	}
	volumes := func(identity uuid.UUID) (string, string) {
		backend := podBackend()
		return attachable(t, s, identity, volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE, backend.StateLayout()).String(),
			attachable(t, s, identity, volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE, backend.WorkspaceLayout()).String()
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

	unboundStore, unboundWorkspace := volumes(first)
	unboundCreate := environmentOf("no-identity", first, unboundStore, unboundWorkspace)
	unboundCreate.Spec.Identity = nil
	if err := s.Create(ctx, unboundCreate); !errors.Is(err, ErrVolumeIdentity) {
		t.Fatalf("attach to an Environment of no Identity: %v", err)
	}

	rebound := get(t, s, owner)
	rebound.Spec.Running = false
	rebound.Spec.Identity = &environmentapi.IdentityRef{UID: second.String(), ClaimID: "test-rebind"}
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
		UID: uuid.New(), PoolUID: testPool(t, s, "fast"), IdentityUID: uuid.New(),
		Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE, Layout: environmentapi.VolumeLayout{Type: environmentapi.DirectoryTree},
		CapacityBytes: 1 << 30,
	}
	if _, err := s.CreateVolume(t.Context(), v); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateVolume(t.Context(), v); err != nil {
		t.Fatalf("identical retry: %v", err)
	}
	v.IdentityUID = uuid.New()
	if _, err := s.CreateVolume(t.Context(), v); !errors.Is(err, ErrVolumeConflict) {
		t.Fatalf("retry as another Identity: %v", err)
	}
}
