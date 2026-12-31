package recordstore

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/proto/volumepb"
	"github.com/google/uuid"
)

// CLEANUP(added 2026-12-31): Remove this rolling-upgrade test with the old storage_class column.
func TestVolumeStorageClassAcrossRollingUpgrade(t *testing.T) {
	s := openMigrated(t)
	ctx := t.Context()
	const class = "test-pool-class"
	v, err := s.CreateVolume(ctx, Volume{
		UID: uuid.New(), IdentityUID: uuid.New(), PoolUID: testPool(t, s, class), CapacityBytes: 1 << 30,
		Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE,
		Layout:  environmentapi.VolumeLayout{Type: environmentapi.DirectoryTree},
	})
	if err != nil {
		t.Fatal(err)
	}

	// The old reader scans this field as a string, even for Volumes inserted by the new writer.
	var legacyClass string
	if err := s.db.QueryRowContext(ctx, "SELECT storage_class FROM environment_volume WHERE uid=$1", v.UID).Scan(&legacyClass); err != nil || legacyClass != class {
		t.Fatalf("old reader got class %q, want %q: %v", legacyClass, class, err)
	}
	// The new reader does not depend on that field.
	if _, err := s.db.ExecContext(ctx, "UPDATE environment_volume SET storage_class=NULL WHERE uid=$1", v.UID); err != nil {
		t.Fatal(err)
	}
	if got, _, err := s.Volume(ctx, v.UID); err != nil || got != v {
		t.Fatalf("new reader got %+v, want %+v: %v", got, v, err)
	}
}
