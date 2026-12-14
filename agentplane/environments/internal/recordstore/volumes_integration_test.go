package recordstore

import (
	"errors"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/environments/templatespec"
	"github.com/google/uuid"
)

func TestVolumeRetryCannotRebindRecreatedClaim(t *testing.T) {
	s := openMigrated(t)
	ctx := t.Context()
	v := Volume{UID: uuid.New(), Purpose: HarnessStore, Layout: templatespec.VolumeLayout{Type: templatespec.RawDiskImage, Filesystem: "ext4"}}
	if err := s.CreateVolume(ctx, v); err != nil {
		t.Fatal(err)
	}
	if got, pin, err := s.Volume(ctx, v.UID); err != nil || got != v || pin != nil {
		t.Fatalf("before binding: %+v %+v %v", got, pin, err)
	}
	p := ClaimPin{ClusterID: "cluster", Namespace: "dev", Name: "data", UID: "first"}
	if err := s.PinClaim(ctx, v.UID, p); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateVolume(ctx, v); err != nil {
		t.Fatal(err)
	}
	if err := s.PinClaim(ctx, v.UID, p); err != nil {
		t.Fatal(err)
	}
	other := v
	other.Purpose = Workspace
	if err := s.CreateVolume(ctx, other); !errors.Is(err, ErrVolumeConflict) {
		t.Fatalf("changed purpose: %v", err)
	}
	replacement := p
	replacement.UID = "second"
	if err := s.PinClaim(ctx, v.UID, replacement); !errors.Is(err, ErrVolumeConflict) {
		t.Fatalf("replacement PVC: %v", err)
	}
	other.UID = uuid.New()
	if err := s.CreateVolume(ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := s.PinClaim(ctx, other.UID, p); !errors.Is(err, ErrVolumeConflict) {
		t.Fatalf("duplicate claim: %v", err)
	}
	if err := s.PinClaim(ctx, other.UID, replacement); err != nil {
		t.Fatal(err)
	}
	if got, pin, err := s.Volume(ctx, v.UID); err != nil || got != v || pin == nil || *pin != p {
		t.Fatalf("original binding: %+v %+v %v", got, pin, err)
	}
}

func TestVolumeRejectsInconsistentLayout(t *testing.T) {
	s := openMigrated(t)
	for _, layout := range []templatespec.VolumeLayout{{Type: templatespec.DirectoryTree, Filesystem: "ext4"}, {Type: templatespec.BlockFilesystem}} {
		if err := s.CreateVolume(t.Context(), Volume{UID: uuid.New(), Purpose: Workspace, Layout: layout}); err == nil {
			t.Fatalf("accepted %+v", layout)
		}
	}
}
