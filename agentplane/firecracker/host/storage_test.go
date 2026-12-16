package host

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/firecracker/firecrackerconfig"
	"google.golang.org/protobuf/proto"
)

func TestCopyAndSyncCopiesSparseRegularFile(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source.img")
	destination := filepath.Join(root, "destination.img")
	const size = 4*1024*1024 + 17
	want := make([]byte, size)
	contents := map[int]string{0: "leading data", 2 * 1024 * 1024: "data after a hole"}
	for offset, value := range contents {
		copy(want[offset:], value)
	}
	file, err := os.Create(source)
	if err != nil {
		t.Fatal(err)
	}
	for offset, value := range contents {
		if _, err := file.WriteAt([]byte(value), int64(offset)); err != nil {
			t.Fatal(err)
		}
	}
	if err := file.Truncate(size); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	if err := copyAndSync(context.Background(), source, destination); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatal("copied sparse file contents do not match source")
	}
	info, err := os.Stat(destination)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("copied file mode = %o, want 600", info.Mode().Perm())
	}
}

func TestCreateExt4LeavesExistingDestinationAlone(t *testing.T) {
	destination := filepath.Join(t.TempDir(), "state.img")
	want := []byte("existing image")
	if err := os.WriteFile(destination, want, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := createExt4(context.Background(), destination, bytesPerMiB, "APSTATE"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("existing image contents = %q, want %q", got, want)
	}
}

func TestCreateExt4CreatesImageAtRequestedSize(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	formatter := filepath.Join(bin, "mkfs.ext4")
	if err := os.WriteFile(formatter, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	destination := filepath.Join(root, "state.img")
	wantSize := int64(2*bytesPerMiB + 17)
	if err := createExt4(context.Background(), destination, wantSize, "APSTATE"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(destination)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != wantSize {
		t.Fatalf("image size = %d bytes, want %d", info.Size(), wantSize)
	}
}

func TestInstallStagedLeavesDestinationAloneWhenBuildFails(t *testing.T) {
	directory := t.TempDir()
	destination := filepath.Join(directory, "disk.img")
	if err := os.WriteFile(destination, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("build failed")
	err := installStaged(destination, func(staging string) error {
		if err := os.WriteFile(staging, []byte("partial"), 0o600); err != nil {
			t.Fatal(err)
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatalf("failed build returned %v, want %v", err, failure)
	}
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) != 1 {
		t.Fatalf("directory entries = %v, %v; want only the destination", entries, err)
	}
	got, err := os.ReadFile(destination)
	if err != nil || string(got) != "old" {
		t.Fatalf("destination = %q, %v; want it unchanged", got, err)
	}
}

func testStorage(t *testing.T) *Storage {
	t.Helper()
	root := t.TempDir()
	bootDirectory := filepath.Join(root, "boot")
	runnerDirectory := filepath.Join(root, "runner")
	for _, directory := range []string{
		bootDirectory,
		filepath.Join(runnerDirectory, "disk"),
	} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for path, content := range map[string]string{
		filepath.Join(bootDirectory, "vmlinux"):              "kernel source",
		filepath.Join(bootDirectory, "rootfs.ext4"):          "rootfs source",
		filepath.Join(runnerDirectory, "disk", "runner.img"): "runner source",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	binary := filepath.Join(root, "firecracker")
	if err := os.WriteFile(binary, []byte("pinned test VMM"), 0o700); err != nil {
		t.Fatal(err)
	}
	config := &firecrackerconfig.Config{
		PodUid:           proto.String("pod-test"),
		SandboxUid:       proto.String("sandbox-test"),
		VcpuCount:        proto.Int32(1),
		MemoryMib:        proto.Int32(256),
		BootImage:        proto.String("registry.invalid/boot@sha256:abc"),
		RunnerImage:      proto.String("registry.invalid/runner@sha256:def"),
		BootDirectory:    proto.String(bootDirectory),
		RunnerDirectory:  proto.String(runnerDirectory),
		WorkspaceKind:    proto.String(WorkspaceKindRawDiskImage),
		StateSizeMib:     proto.Int32(256),
		WorkspaceSizeMib: proto.Int32(256),
		RelayPort:        proto.Int32(3128),
	}
	storage := NewStorage(config, binary)
	storage.Work = filepath.Join(root, "state", "firecracker")
	storage.ManifestPath = filepath.Join(storage.Work, "manifest.json")
	storage.ActivePath = filepath.Join(storage.Work, "active")
	storage.liveDirectory = filepath.Join(storage.Work, "live")
	state := filepath.Join(root, "state")
	workspace := filepath.Join(root, "workspace", "disk.img")
	storage.configSourceDirectory = filepath.Join(root, "config")
	storage.launchSourceDirectory = filepath.Join(root, "launch")
	storage.trustSourceDirectory = filepath.Join(root, "trust")
	if err := os.MkdirAll(storage.liveDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(workspace), 0o700); err != nil {
		t.Fatal(err)
	}
	storage.Paths = map[string]string{
		"kernel":    filepath.Join(storage.liveDirectory, "vmlinux"),
		"rootfs":    filepath.Join(storage.liveDirectory, "rootfs.ext4"),
		"runner":    filepath.Join(storage.liveDirectory, "runner.img"),
		"state":     filepath.Join(state, "disk.img"),
		"workspace": workspace,
		"config":    filepath.Join(storage.liveDirectory, "config.iso"),
		"launch":    filepath.Join(storage.liveDirectory, "launch.iso"),
		"trust":     filepath.Join(storage.liveDirectory, "trust.iso"),
	}
	for name, path := range storage.Paths {
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return storage
}

// capture writes fresh RAM and VM state files beside the generations, as the supervisor's
// snapshot does; Checkpoint consumes them.
func capture(t *testing.T, storage *Storage, memory, vmstate string) (string, string) {
	t.Helper()
	directory, err := os.MkdirTemp(storage.Work, ".capture-")
	if err != nil {
		t.Fatal(err)
	}
	memoryPath, vmstatePath := filepath.Join(directory, "memory"), filepath.Join(directory, "vmstate")
	if err := os.WriteFile(memoryPath, []byte(memory), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vmstatePath, []byte(vmstate), 0o600); err != nil {
		t.Fatal(err)
	}
	return memoryPath, vmstatePath
}

func TestCheckpointRestoresMatchingMemoryAndDisks(t *testing.T) {
	ctx := context.Background()
	storage := testStorage(t)
	memory, vmstate := capture(t, storage, "RAM at suspended boundary", "VMM at suspended boundary")
	if err := storage.MarkActive(); err != nil {
		t.Fatal(err)
	}
	manifest, err := storage.Checkpoint(ctx, memory, vmstate, "boot-test")
	if err != nil {
		t.Fatal(err)
	}
	if err := storage.ClearActive(); err != nil {
		t.Fatal(err)
	}
	unchanged, err := os.Stat(storage.Paths["runner"])
	if err != nil {
		t.Fatal(err)
	}
	// Equal-sized stale contents must be replaced with the checkpoint copy.
	if err := os.WriteFile(storage.Paths["rootfs"], []byte("stale!"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(storage.Paths["config"]); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(storage.Paths["state"], []byte("later state"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(storage.Paths["workspace"], []byte("later workspace"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := storage.MarkActive(); err != nil {
		t.Fatal(err)
	}
	loaded, err := storage.ReadManifest()
	if err != nil || loaded == nil {
		t.Fatalf("read checkpoint: manifest=%+v error=%v", loaded, err)
	}
	if err := storage.Restore(ctx, loaded); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"rootfs": "rootfs", "config": "config", "state": "state", "workspace": "workspace"} {
		data, err := os.ReadFile(storage.Paths[name])
		if err != nil || string(data) != want {
			t.Fatalf("restored %s = %q, %v", name, data, err)
		}
	}
	restored, err := os.Stat(storage.Paths["runner"])
	if err != nil || os.SameFile(unchanged, restored) {
		t.Fatalf("unchanged live runner disk was not replaced: %v", err)
	}
	runner, err := os.ReadFile(storage.Paths["runner"])
	if err != nil || string(runner) != "runner" {
		t.Fatalf("restored runner disk = %q, %v", runner, err)
	}
	generation := filepath.Join(storage.Work, manifest.Generation)
	for name, want := range map[string]string{"memory": "RAM at suspended boundary", "vmstate": "VMM at suspended boundary"} {
		data, err := os.ReadFile(filepath.Join(generation, name))
		if err != nil || string(data) != want {
			t.Fatalf("checkpoint %s = %q, %v", name, data, err)
		}
	}
	if err := storage.MarkActive(); err == nil || !strings.Contains(err.Error(), "uncertain") {
		t.Fatalf("active continuation was not fenced: %v", err)
	}
	if err := storage.ClearActive(); err != nil {
		t.Fatal(err)
	}
	memory, vmstate = capture(t, storage, "RAM at suspended boundary", "VMM at suspended boundary")
	second, err := storage.Checkpoint(ctx, memory, vmstate, "boot-test")
	if err != nil {
		t.Fatal(err)
	}
	capture := filepath.Join(storage.Work, ".capture")
	if err := os.Mkdir(capture, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := storage.FinishCheckpoint(second, capture); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(generation); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("previous checkpoint remains: %v", err)
	}
	if _, err := os.Stat(capture); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("capture remains: %v", err)
	}
	final, err := storage.ReadManifest()
	if err != nil || !reflect.DeepEqual(final, second) {
		t.Fatalf("final manifest = %+v, %v; want %+v", final, err, second)
	}
}

func TestCheckpointMovesCapturedFilesIntoGeneration(t *testing.T) {
	storage := testStorage(t)
	memory, vmstate := capture(t, storage, "ram", "vmstate")
	before, err := os.Stat(memory)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := storage.Checkpoint(context.Background(), memory, vmstate, "boot-test")
	if err != nil {
		t.Fatal(err)
	}
	moved, err := os.Stat(filepath.Join(storage.Work, manifest.Generation, "memory"))
	if err != nil || !os.SameFile(before, moved) {
		t.Fatalf("captured RAM was copied instead of moved: %v", err)
	}
	for _, path := range []string{memory, vmstate} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("capture file remains after checkpoint: %s, %v", path, err)
		}
	}
	if manifest.Files["memory"].Size != int64(len("ram")) {
		t.Fatalf("memory record = %+v", manifest.Files["memory"])
	}
}

func TestCheckpointRestoresOptionalInitrdAfterLauncherRestart(t *testing.T) {
	ctx := context.Background()
	storage := testStorage(t)
	source := filepath.Join(storage.config.GetBootDirectory(), "initramfs.cpio")
	if err := os.WriteFile(source, []byte("boot modules"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := storage.selectInitrd(); err != nil {
		t.Fatal(err)
	}
	if err := copyAndSync(ctx, source, storage.Paths["initrd"]); err != nil {
		t.Fatal(err)
	}
	memory, vmstate := capture(t, storage, "snapshot", "snapshot")
	manifest, err := storage.Checkpoint(ctx, memory, vmstate, "boot-test")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := manifest.Files["initrd"]; !ok {
		t.Fatal("checkpoint omitted initramfs")
	}
	path := storage.Paths["initrd"]
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	delete(storage.Paths, "initrd") // A restarted launcher has not prepared cold-boot files.
	if err := storage.Restore(ctx, manifest); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "boot modules" {
		t.Fatalf("restored initramfs = %q, %v", data, err)
	}
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	if err := storage.Restore(ctx, manifest); err == nil {
		t.Fatal("restore accepted a changed boot image without its checkpoint initramfs")
	}
}

func TestPartialCheckpointCannotReplaceCommittedManifest(t *testing.T) {
	storage := testStorage(t)
	memory, vmstate := capture(t, storage, "ram", "state")
	first, err := storage.Checkpoint(context.Background(), memory, vmstate, "boot-test")
	if err != nil {
		t.Fatal(err)
	}
	memory, vmstate = capture(t, storage, "ram", "state")
	if err := os.Remove(vmstate); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.Checkpoint(context.Background(), memory, vmstate, "boot-test"); err == nil {
		t.Fatal("checkpoint with a missing VM state file succeeded")
	}
	loaded, err := storage.ReadManifest()
	if err != nil || !reflect.DeepEqual(loaded, first) {
		t.Fatalf("partial checkpoint replaced the committed manifest: %+v, %v", loaded, err)
	}
}

func TestRestoreValidatesEveryGenerationFileBeforeWriting(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*testing.T, *Manifest, string)
	}{
		{name: "incomplete file set", change: func(_ *testing.T, manifest *Manifest, _ string) {
			delete(manifest.Files, "workspace")
		}},
		{name: "missing disk", change: func(t *testing.T, _ *Manifest, generation string) {
			if err := os.Remove(filepath.Join(generation, "workspace")); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "truncated RAM", change: func(t *testing.T, _ *Manifest, generation string) {
			if err := os.Truncate(filepath.Join(generation, "memory"), 1); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "nonregular disk", change: func(t *testing.T, _ *Manifest, generation string) {
			path := filepath.Join(generation, "workspace")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "symlink vmstate", change: func(t *testing.T, _ *Manifest, generation string) {
			path := filepath.Join(generation, "vmstate")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("memory", path); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "negative size", change: func(_ *testing.T, manifest *Manifest, _ string) {
			manifest.Files["memory"] = FileRecord{Size: -1}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			storage := testStorage(t)
			memory, vmstate := capture(t, storage, "ram", "vmstate")
			manifest, err := storage.Checkpoint(context.Background(), memory, vmstate, "boot-test")
			if err != nil {
				t.Fatal(err)
			}
			generation := filepath.Join(storage.Work, manifest.Generation)
			test.change(t, manifest, generation)
			if err := os.WriteFile(storage.Paths["state"], []byte("current state"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := storage.Restore(context.Background(), manifest); err == nil {
				t.Fatal("invalid generation was accepted")
			}
			data, err := os.ReadFile(storage.Paths["state"])
			if err != nil || string(data) != "current state" {
				t.Fatalf("restore wrote before validating all generation files: %q, %v", data, err)
			}
		})
	}
}

func TestReadManifestBindsIdentityBinaryAndBootID(t *testing.T) {
	storage := testStorage(t)
	memory, vmstate := capture(t, storage, "ram", "vmstate")
	if _, err := storage.Checkpoint(context.Background(), memory, vmstate, "boot-test"); err != nil {
		t.Fatal(err)
	}
	originalConfig := storage.config
	storage.config = proto.CloneOf(originalConfig)
	storage.config.PodUid = proto.String("pod-other")
	if _, err := storage.ReadManifest(); err == nil || !strings.Contains(err.Error(), "different Pod") {
		t.Fatalf("checkpoint identity was not checked: %v", err)
	}
	storage.config = originalConfig
	if err := os.WriteFile(storage.firecracker, []byte("changed VMM"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.ReadManifest(); err == nil || !strings.Contains(err.Error(), "configuration or Firecracker") {
		t.Fatalf("VMM digest was not checked: %v", err)
	}
	if err := os.Remove(storage.firecracker); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.ReadManifest(); err == nil {
		t.Fatal("missing Firecracker binary was accepted")
	}
}

func TestReadManifestRejectsEmptyBootIDAndUnsafeGeneration(t *testing.T) {
	storage := testStorage(t)
	for _, manifest := range []*Manifest{
		{PodUID: storage.config.GetPodUid(), SandboxUID: storage.config.GetSandboxUid(), ConfigSHA256: storage.configDigest(), FirecrackerSHA256: mustDigest(t, storage.firecracker), Generation: "checkpoint-safe"},
		{PodUID: storage.config.GetPodUid(), SandboxUID: storage.config.GetSandboxUid(), BootID: "boot-test", ConfigSHA256: storage.configDigest(), FirecrackerSHA256: mustDigest(t, storage.firecracker), Generation: ".."},
	} {
		data, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(storage.ManifestPath, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := storage.ReadManifest(); err == nil {
			t.Fatalf("unsafe checkpoint accepted: %+v", manifest)
		}
	}
}

func TestReadManifestRejectsPreviousUnversionedConfigDigest(t *testing.T) {
	storage := testStorage(t)
	data, err := json.Marshal(storage.config)
	if err != nil {
		t.Fatal(err)
	}
	oldDigest := sha256.Sum256(data)
	manifest := Manifest{
		PodUID: storage.config.GetPodUid(), SandboxUID: storage.config.GetSandboxUid(), BootID: "boot-test",
		ConfigSHA256: hex.EncodeToString(oldDigest[:]), FirecrackerSHA256: mustDigest(t, storage.firecracker),
		Generation: "checkpoint-old", Files: map[string]FileRecord{},
	}
	encoded, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(storage.ManifestPath, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.ReadManifest(); err == nil {
		t.Fatal("old checkpoint config digest was accepted")
	}
}

func mustDigest(t *testing.T, path string) string {
	t.Helper()
	hash, err := digest(path)
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

type fakeCommandError int

func (err fakeCommandError) Error() string { return fmt.Sprintf("exit %d", int(err)) }
func (err fakeCommandError) ExitCode() int { return int(err) }

func TestPrepareWorkspaceBlockPreservesExt4(t *testing.T) {
	device := filepath.Join(t.TempDir(), "workspace")
	if err := os.WriteFile(device, []byte("existing filesystem data"), 0o600); err != nil {
		t.Fatal(err)
	}
	var commands []string
	run := func(_ context.Context, name string, _ ...string) ([]byte, error) {
		commands = append(commands, name)
		return []byte("ext4\n"), nil
	}
	if err := prepareWorkspaceBlockWith(context.Background(), device, func(string) (bool, error) { return true, nil }, run); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(device)
	if err != nil || string(data) != "existing filesystem data" || !reflect.DeepEqual(commands, []string{"blkid"}) {
		t.Fatalf("existing ext4 workspace was changed: data=%q commands=%v error=%v", data, commands, err)
	}
}

func TestPrepareWorkspaceBlockFormatsOnlyUnsignedZeroDevice(t *testing.T) {
	device := filepath.Join(t.TempDir(), "workspace")
	if err := os.WriteFile(device, make([]byte, 8192), 0o600); err != nil {
		t.Fatal(err)
	}
	var commands []string
	run := func(_ context.Context, name string, _ ...string) ([]byte, error) {
		commands = append(commands, name)
		if name == "blkid" && len(commands) == 1 {
			return nil, fakeCommandError(2)
		}
		if name == "mkfs.ext4" {
			return nil, os.WriteFile(device, []byte("formatted ext4"), 0o600)
		}
		return []byte("ext4\n"), nil
	}
	if err := prepareWorkspaceBlockWith(context.Background(), device, func(string) (bool, error) { return true, nil }, run); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(device)
	if err != nil || string(data) != "formatted ext4" || !reflect.DeepEqual(commands, []string{"blkid", "mkfs.ext4", "blkid"}) {
		t.Fatalf("zero workspace was not formatted and verified: data=%q commands=%v error=%v", data, commands, err)
	}
}

func TestPrepareWorkspaceBlockRefusesDataAndNonExt4Signature(t *testing.T) {
	for _, test := range []struct {
		name string
		data []byte
		kind string
	}{
		{name: "unsigned nonzero", data: []byte("owner data")},
		{name: "other filesystem", data: []byte("xfs data"), kind: "xfs"},
	} {
		t.Run(test.name, func(t *testing.T) {
			device := filepath.Join(t.TempDir(), "workspace")
			if err := os.WriteFile(device, test.data, 0o600); err != nil {
				t.Fatal(err)
			}
			var commands []string
			run := func(_ context.Context, name string, _ ...string) ([]byte, error) {
				commands = append(commands, name)
				if test.kind != "" {
					return []byte(test.kind + "\n"), nil
				}
				return nil, fakeCommandError(2)
			}
			err := prepareWorkspaceBlockWith(context.Background(), device, func(string) (bool, error) { return true, nil }, run)
			if err == nil || !reflect.DeepEqual(commands, []string{"blkid"}) {
				t.Fatalf("unsafe workspace data was modified: err=%v commands=%v", err, commands)
			}
			data, readErr := os.ReadFile(device)
			if readErr != nil || !reflect.DeepEqual(data, test.data) {
				t.Fatalf("workspace contents changed: %q, %v", data, readErr)
			}
		})
	}
}

func TestLockOwnerExcludesConcurrentLauncher(t *testing.T) {
	storage := testStorage(t)
	first, err := storage.LockOwner()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := storage.LockOwner(); err == nil {
		t.Fatal("second launcher acquired the owner lock")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := storage.LockOwner()
	if err != nil {
		t.Fatal(err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
}

// The digest is matched against stored checkpoints, so it must not change across releases for the same settings.
func TestConfigDigestIsStableForStoredCheckpoints(t *testing.T) {
	storage := NewStorage(&firecrackerconfig.Config{
		PodUid: proto.String("pod-test"), SandboxUid: proto.String("sandbox-test"),
		VcpuCount: proto.Int32(2), MemoryMib: proto.Int32(512),
		BootImage: proto.String("registry.invalid/boot@sha256:abc"), RunnerImage: proto.String("registry.invalid/runner@sha256:def"),
		WorkspaceKind: proto.String(WorkspaceKindRawDiskImage), PlatformRoutePorts: []int32{9093},
	}, "/unused/firecracker")
	if got, want := storage.configDigest(), "8aa85d985fd3e33dbac6b1ceadef95d87167aee0e3faa3dafa4a511006f31b33"; got != want {
		t.Fatalf("configDigest() = %s, want %s", got, want)
	}
}
