package host

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/google/uuid"

	"github.com/agentydragon/ducktape/agentplane/firecracker/firecrackerconfig"
	"google.golang.org/protobuf/proto"
)

const (
	stateDirectory = "/var/lib/agentplane/state"
	// runtimeDirectory is the Sandbox's own Runtime claim. The guest's Runtime disk and the
	// launcher's checkpoints stay there when the state claim moves to another Sandbox.
	runtimeDirectory      = "/var/lib/agentplane/runtime"
	workspaceImage        = "/var/lib/agentplane/workspace/disk.img"
	workspaceBlock        = "/dev/agentplane-workspace"
	configSourceDirectory = "/run/agentplane/config"
	launchSourceDirectory = "/run/agentplane/sandbox"
	trustSourceDirectory  = "/run/agentplane/trust"
	bytesPerMiB           = 1024 * 1024
)

// Guest device order and write access determine both VMM configuration and checkpoint ownership.
var guestDrives = []struct {
	name     string
	readonly bool
}{
	{"rootfs", false},
	{"runner", true},
	{"state", false},
	{"workspace", false},
	{"config", true},
	{"launch", true},
	{"trust", true},
	{"runtime_volume", false},
}

type FileRecord struct {
	Size int64 `json:"size"`
}

type Manifest struct {
	PodUID         string `json:"pod_uid"`
	EnvironmentUID string `json:"sandbox_uid"`
	BootID         string `json:"boot_id"`
	// Config is the launcher settings the checkpoint was taken under (binary protobuf); a resume needs equal settings.
	Config            []byte                `json:"config_proto"`
	FirecrackerSHA256 string                `json:"firecracker_sha256"`
	Generation        string                `json:"generation"`
	Files             map[string]FileRecord `json:"files"`
	InputSHA256       map[string]string     `json:"input_sha256"`
}

type Storage struct {
	config       *firecrackerconfig.Config
	firecracker  string
	Work         string
	Paths        map[string]string
	ManifestPath string
	ActivePath   string

	// Pinned before boot or snapshot load. Never adopt changed inputs at suspend.
	inputSHA256           map[string]string
	liveDirectory         string
	configSourceDirectory string
	launchSourceDirectory string
	trustSourceDirectory  string
}

func NewStorage(config *firecrackerconfig.Config, binary string) *Storage {
	work := filepath.Join(runtimeDirectory, "firecracker")
	workspace := workspaceImage
	if config.GetWorkspaceKind() == WorkspaceKindBlockFilesystem {
		workspace = workspaceBlock
	}
	live := filepath.Join(work, "live")
	storage := &Storage{
		config:                config,
		firecracker:           binary,
		Work:                  work,
		ManifestPath:          filepath.Join(work, "manifest.json"),
		ActivePath:            filepath.Join(work, "active"),
		liveDirectory:         live,
		configSourceDirectory: configSourceDirectory,
		launchSourceDirectory: launchSourceDirectory,
		trustSourceDirectory:  trustSourceDirectory,
		Paths: map[string]string{
			"kernel":         filepath.Join(config.GetBootDirectory(), "vmlinux"),
			"rootfs":         filepath.Join(live, "rootfs.ext4"),
			"runner":         filepath.Join(config.GetRunnerDirectory(), "disk", "runner.img"),
			"state":          filepath.Join(stateDirectory, "disk.img"),
			"runtime_volume": filepath.Join(runtimeDirectory, "disk.img"),
			"workspace":      workspace,
			"config":         filepath.Join(live, "config.iso"),
			"launch":         filepath.Join(live, "launch.iso"),
			"trust":          filepath.Join(live, "trust.iso"),
		},
	}
	return storage
}

func (storage *Storage) LockOwner() (io.Closer, error) {
	if err := os.MkdirAll(storage.Work, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(storage.Work, "owner.lock")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, err
	}
	return &ownerLock{file: file}, nil
}

type ownerLock struct {
	file *os.File
}

func (lock *ownerLock) Close() error {
	unlockErr := syscall.Flock(int(lock.file.Fd()), syscall.LOCK_UN)
	closeErr := lock.file.Close()
	return errors.Join(unlockErr, closeErr)
}

func (storage *Storage) Prepare(ctx context.Context) error {
	for _, path := range []string{storage.ManifestPath, storage.ActivePath} {
		if _, err := os.Stat(path); err == nil {
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := os.MkdirAll(storage.liveDirectory, 0o700); err != nil {
		return err
	}
	rootfs := storage.Paths["rootfs"]
	if _, err := os.Stat(rootfs); errors.Is(err, os.ErrNotExist) {
		seed := filepath.Join(storage.config.GetBootDirectory(), "rootfs.ext4")
		if err := installStaged(rootfs, func(staging string) error {
			return copyAndSync(ctx, seed, staging)
		}); err != nil {
			return fmt.Errorf("copy rootfs image: %w", err)
		}
	} else if err != nil {
		return err
	}
	if err := createExt4(ctx, storage.Paths["state"], int64(storage.config.GetStateSizeMib())*bytesPerMiB, "APSTATE"); err != nil {
		return err
	}
	if err := createExt4(ctx, storage.Paths["runtime_volume"], int64(storage.config.GetRuntimeSizeMib())*bytesPerMiB, "APRUNTIME"); err != nil {
		return err
	}
	if storage.config.GetWorkspaceKind() == WorkspaceKindRawDiskImage {
		if err := os.MkdirAll(filepath.Dir(storage.Paths["workspace"]), 0o700); err != nil {
			return err
		}
		if err := createExt4(ctx, storage.Paths["workspace"], int64(storage.config.GetWorkspaceSizeMib())*bytesPerMiB, "APWORKSPACE"); err != nil {
			return err
		}
	} else if err := prepareWorkspaceBlock(ctx, storage.Paths["workspace"]); err != nil {
		return err
	}
	for _, image := range []struct {
		name   string
		label  string
		source string
	}{
		{name: "config", label: "APCONFIG", source: storage.configSourceDirectory},
		{name: "launch", label: "APLAUNCH", source: storage.launchSourceDirectory},
		{name: "trust", label: "APTRUST", source: storage.trustSourceDirectory},
	} {
		if err := createISO(ctx, storage.Paths[image.name], image.label, image.source); err != nil {
			return err
		}
	}
	inputs, err := storage.inputDigests()
	if err != nil {
		return err
	}
	storage.inputSHA256 = inputs
	return nil
}

func (storage *Storage) drivePaths(readonly bool) map[string]string {
	disks := make(map[string]string)
	for _, drive := range guestDrives {
		if drive.readonly == readonly {
			disks[drive.name] = storage.Paths[drive.name]
		}
	}
	return disks
}

// Rediscover the optional initramfs even on a launcher restart that skips Prepare.
func (storage *Storage) inputDigests() (map[string]string, error) {
	paths := storage.drivePaths(true)
	paths["kernel"] = storage.Paths["kernel"]
	paths["initrd"] = filepath.Join(storage.config.GetBootDirectory(), "initramfs.cpio")
	inputs := make(map[string]string)
	for name, path := range paths {
		info, err := os.Lstat(path)
		if name == "initrd" && errors.Is(err, os.ErrNotExist) {
			delete(storage.Paths, name)
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("inspect immutable input %s: %w", name, err)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("immutable input %s is not a regular file: %s", name, path)
		}
		sum, err := digest(path)
		if err != nil {
			return nil, fmt.Errorf("hash immutable input %s: %w", name, err)
		}
		if name == "initrd" {
			storage.Paths[name] = path
		}
		inputs[name] = sum
	}
	return inputs, nil
}

func (storage *Storage) verifyInputs(expected map[string]string) error {
	current, err := storage.inputDigests()
	if err != nil {
		return err
	}
	for name, hash := range current {
		if expected[name] != hash {
			return fmt.Errorf("immutable input changed: %s", name)
		}
	}
	if len(current) != len(expected) {
		return fmt.Errorf("immutable input set changed")
	}
	return nil
}

func (storage *Storage) ReadManifest() (*Manifest, error) {
	data, err := os.ReadFile(storage.ManifestPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	var manifest Manifest
	if err := decoder.Decode(&manifest); err != nil {
		return nil, fmt.Errorf("decode checkpoint manifest: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("checkpoint manifest contains trailing JSON")
		}
		return nil, fmt.Errorf("decode checkpoint manifest trailer: %w", err)
	}
	if manifest.PodUID != storage.config.GetPodUid() || manifest.EnvironmentUID != storage.config.GetSandboxUid() {
		return nil, fmt.Errorf("checkpoint belongs to a different Pod or Sandbox")
	}
	if manifest.BootID == "" {
		return nil, fmt.Errorf("checkpoint has no boot ID")
	}
	binaryDigest, err := digest(storage.firecracker)
	if err != nil {
		return nil, err
	}
	saved := &firecrackerconfig.Config{}
	if err := proto.Unmarshal(manifest.Config, saved); err != nil {
		return nil, fmt.Errorf("decode checkpoint configuration: %w", err)
	}
	if !proto.Equal(saved, storage.config) {
		return nil, fmt.Errorf("checkpoint configuration changed: %s", strings.Join(changedFields(saved, storage.config), ", "))
	}
	if manifest.FirecrackerSHA256 != binaryDigest {
		return nil, fmt.Errorf("checkpoint Firecracker binary changed")
	}
	if !validGeneration(manifest.Generation) {
		return nil, fmt.Errorf("invalid checkpoint generation")
	}
	if manifest.InputSHA256 == nil {
		return nil, fmt.Errorf("checkpoint lacks immutable input digests")
	}
	return &manifest, nil
}

func (storage *Storage) MarkActive() error {
	marker, err := os.OpenFile(storage.ActivePath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("an active VM continuation has an uncertain outcome")
	}
	if err != nil {
		return err
	}
	_, writeErr := marker.WriteString(storage.config.GetPodUid())
	syncErr := marker.Sync()
	closeErr := marker.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return err
	}
	return syncPath(storage.Work)
}

func (storage *Storage) ClearActive() error {
	if err := os.Remove(storage.ActivePath); err != nil {
		return err
	}
	return syncPath(storage.Work)
}

func (storage *Storage) Restore(ctx context.Context, manifest *Manifest) error {
	if manifest == nil || !validGeneration(manifest.Generation) {
		return fmt.Errorf("invalid checkpoint generation")
	}
	if err := storage.verifyInputs(manifest.InputSHA256); err != nil {
		return err
	}
	disks := storage.drivePaths(false)
	expected := make(map[string]struct{}, len(disks)+2)
	for name := range disks {
		expected[name] = struct{}{}
	}
	expected["memory"] = struct{}{}
	expected["vmstate"] = struct{}{}
	if len(manifest.Files) != len(expected) {
		return fmt.Errorf("checkpoint disk set is incomplete")
	}
	for name := range expected {
		if _, ok := manifest.Files[name]; !ok {
			return fmt.Errorf("checkpoint disk set is incomplete")
		}
	}
	generation := filepath.Join(storage.Work, manifest.Generation)
	for name, record := range manifest.Files {
		if record.Size < 0 {
			return fmt.Errorf("checkpoint file has negative size: %s", name)
		}
		info, err := os.Lstat(filepath.Join(generation, name))
		if err != nil {
			return fmt.Errorf("inspect checkpoint file %s: %w", name, err)
		}
		if !info.Mode().IsRegular() || info.Size() != record.Size {
			return fmt.Errorf("checkpoint file has invalid type or size: %s", name)
		}
	}
	for name, target := range disks {
		source := filepath.Join(generation, name)
		block, err := isBlockDevice(target)
		if err != nil {
			return err
		}
		if block {
			if err := copyToBlockDevice(ctx, source, target); err != nil {
				return err
			}
			continue
		}
		if err := installStaged(target, func(staging string) error {
			return copyAndSync(ctx, source, staging)
		}); err != nil {
			return err
		}
	}
	storage.inputSHA256 = manifest.InputSHA256
	return nil
}

// Checkpoint commits a generation of the writable disks plus the captured RAM and VM state. It takes ownership
// of the `memory` and `vmstate` files: they are renamed into the generation, so both must be on
// the filesystem holding `storage.Work`. Live disks need private copies independent of later writes.
func (storage *Storage) Checkpoint(ctx context.Context, memory, vmstate, bootID string) (*Manifest, error) {
	if bootID == "" {
		return nil, fmt.Errorf("checkpoint boot ID must be non-empty")
	}
	if err := storage.verifyInputs(storage.inputSHA256); err != nil {
		return nil, err
	}
	generation := randomName("checkpoint-")
	directory := filepath.Join(storage.Work, generation)
	if err := os.Mkdir(directory, 0o700); err != nil {
		return nil, err
	}
	disks := storage.drivePaths(false)
	files := make(map[string]FileRecord, len(disks)+2)
	for name, source := range disks {
		record, err := copyDurable(ctx, source, filepath.Join(directory, name))
		if err != nil {
			return nil, fmt.Errorf("checkpoint %s disk: %w", name, err)
		}
		files[name] = record
	}
	for name, source := range map[string]string{"memory": memory, "vmstate": vmstate} {
		record, err := moveDurable(source, filepath.Join(directory, name))
		if err != nil {
			return nil, fmt.Errorf("checkpoint %s: %w", name, err)
		}
		files[name] = record
	}
	if err := syncPath(directory); err != nil {
		return nil, err
	}
	binaryDigest, err := digest(storage.firecracker)
	if err != nil {
		return nil, err
	}
	encoded, err := proto.Marshal(storage.config)
	if err != nil {
		return nil, err
	}
	manifest := &Manifest{
		PodUID:            storage.config.GetPodUid(),
		EnvironmentUID:    storage.config.GetSandboxUid(),
		BootID:            bootID,
		Config:            encoded,
		FirecrackerSHA256: binaryDigest,
		Generation:        generation,
		Files:             files,
		InputSHA256:       storage.inputSHA256,
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		return nil, err
	}
	if err := installStaged(storage.ManifestPath, func(staging string) error {
		output, err := os.OpenFile(staging, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		_, writeErr := output.Write(data)
		syncErr := output.Sync()
		closeErr := output.Close()
		return errors.Join(writeErr, syncErr, closeErr)
	}); err != nil {
		return nil, err
	}
	return manifest, nil
}

func (storage *Storage) FinishCheckpoint(manifest *Manifest, capture string) error {
	if manifest == nil || !validGeneration(manifest.Generation) {
		return fmt.Errorf("invalid checkpoint generation")
	}
	if err := os.RemoveAll(capture); err != nil {
		return err
	}
	entries, err := os.ReadDir(storage.Work)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "checkpoint-") && entry.Name() != manifest.Generation {
			if err := os.RemoveAll(filepath.Join(storage.Work, entry.Name())); err != nil {
				return err
			}
		}
	}
	return syncPath(storage.Work)
}

// changedFields names the settings fields whose presence or value differs between a and b.
func changedFields(a, b *firecrackerconfig.Config) []string {
	var changed []string
	left, right := a.ProtoReflect(), b.ProtoReflect()
	fields := left.Descriptor().Fields()
	for i := range fields.Len() {
		field := fields.Get(i)
		if left.Has(field) != right.Has(field) || !left.Get(field).Equal(right.Get(field)) {
			changed = append(changed, string(field.Name()))
		}
	}
	return changed
}

func validGeneration(generation string) bool {
	return generation != "" && generation != "." && generation != ".." &&
		filepath.Base(generation) == generation && strings.HasPrefix(generation, "checkpoint-")
}

func digest(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	_, copyErr := io.Copy(hash, file)
	closeErr := file.Close()
	if err := errors.Join(copyErr, closeErr); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// moveDurable renames a finished capture into the generation after flushing its contents.
func moveDurable(source, destination string) (FileRecord, error) {
	if err := syncPath(source); err != nil {
		return FileRecord{}, err
	}
	if err := os.Chmod(source, 0o600); err != nil {
		return FileRecord{}, err
	}
	if err := os.Rename(source, destination); err != nil {
		return FileRecord{}, err
	}
	info, err := os.Lstat(destination)
	if err != nil {
		return FileRecord{}, err
	}
	if !info.Mode().IsRegular() {
		return FileRecord{}, fmt.Errorf("checkpoint capture is not a regular file: %s", destination)
	}
	return FileRecord{Size: info.Size()}, nil
}

func copyDurable(ctx context.Context, source, destination string) (FileRecord, error) {
	if err := copyAndSync(ctx, source, destination); err != nil {
		return FileRecord{}, err
	}
	info, err := os.Lstat(destination)
	if err != nil {
		return FileRecord{}, err
	}
	if !info.Mode().IsRegular() {
		return FileRecord{}, fmt.Errorf("checkpoint copy is not a regular file: %s", destination)
	}
	return FileRecord{Size: info.Size()}, nil
}

func copyAndSync(ctx context.Context, source, destination string) error {
	block, err := isBlockDevice(source)
	if err != nil {
		return err
	}
	if block {
		if err := copySparse(ctx, source, destination); err != nil {
			return err
		}
	} else {
		if _, err := runCommand(ctx, "cp", "--reflink=auto", "--sparse=always", "--", source, destination); err != nil {
			return err
		}
		if err := os.Chmod(destination, 0o600); err != nil {
			return err
		}
		if err := syncPath(destination); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return nil
}

func copySparse(ctx context.Context, source, destination string) error {
	reader, err := os.Open(source)
	if err != nil {
		return err
	}
	writer, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		_ = reader.Close()
		return err
	}
	buffer := make([]byte, 1024*1024)
	var size int64
	for {
		if err := ctx.Err(); err != nil {
			_ = reader.Close()
			_ = writer.Close()
			return err
		}
		count, readErr := reader.Read(buffer)
		if count > 0 {
			chunk := buffer[:count]
			if !allZero(chunk) {
				written, err := writer.Write(chunk)
				if err != nil {
					_ = reader.Close()
					_ = writer.Close()
					return err
				}
				if written != count {
					_ = reader.Close()
					_ = writer.Close()
					return io.ErrShortWrite
				}
			} else if _, err := writer.Seek(int64(count), io.SeekCurrent); err != nil {
				_ = reader.Close()
				_ = writer.Close()
				return err
			}
			size += int64(count)
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			_ = reader.Close()
			_ = writer.Close()
			return readErr
		}
	}
	if err := writer.Truncate(size); err != nil {
		_ = reader.Close()
		_ = writer.Close()
		return err
	}
	readCloseErr := reader.Close()
	syncErr := writer.Sync()
	closeErr := writer.Close()
	return errors.Join(readCloseErr, syncErr, closeErr)
}

func allZero(data []byte) bool {
	for _, value := range data {
		if value != 0 {
			return false
		}
	}
	return true
}

func createExt4(ctx context.Context, destination string, sizeBytes int64, label string) error {
	if _, err := os.Stat(destination); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return installStaged(destination, func(staging string) error {
		image, err := os.OpenFile(staging, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o666)
		if err != nil {
			return err
		}
		truncateErr := image.Truncate(sizeBytes)
		closeErr := image.Close()
		if err := errors.Join(truncateErr, closeErr); err != nil {
			return err
		}
		if _, err := runCommand(ctx, "mkfs.ext4", "-F", "-q", "-m", "0", "-L", label, staging); err != nil {
			return err
		}
		return syncPath(staging)
	})
}

func createISO(ctx context.Context, destination, label, source string) error {
	if _, err := os.Stat(destination); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return installStaged(destination, func(staging string) error {
		if _, err := runCommand(ctx, "xorriso", "-as", "mkisofs", "-quiet", "-R", "-J", "-V", label, "-o", staging, source); err != nil {
			return err
		}
		return syncPath(staging)
	})
}

func prepareWorkspaceBlock(ctx context.Context, device string) error {
	return prepareWorkspaceBlockWith(ctx, device, isBlockDevice, runCommand)
}

type (
	commandRunner func(context.Context, string, ...string) ([]byte, error)
	blockDetector func(string) (bool, error)
)

func prepareWorkspaceBlockWith(ctx context.Context, device string, isBlock blockDetector, run commandRunner) error {
	block, err := isBlock(device)
	if err != nil {
		return err
	}
	if !block {
		return fmt.Errorf("workspace block device is missing: %s", device)
	}
	output, err := run(ctx, "blkid", "-p", "-s", "TYPE", "-o", "value", device)
	if err == nil {
		if strings.TrimSpace(string(output)) != "ext4" {
			return fmt.Errorf("workspace block device has a non-ext4 signature: %s", device)
		}
		return nil
	}
	if commandExitCode(err) != 2 {
		return fmt.Errorf("cannot inspect workspace block device %s: %w", device, err)
	}
	file, err := os.Open(device)
	if err != nil {
		return err
	}
	buffer := make([]byte, 4*1024*1024)
	for {
		if err := ctx.Err(); err != nil {
			_ = file.Close()
			return err
		}
		count, readErr := file.Read(buffer)
		if count > 0 && !allZero(buffer[:count]) {
			_ = file.Close()
			return fmt.Errorf("workspace block device has unsigned nonzero data: %s", device)
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			_ = file.Close()
			return readErr
		}
	}
	if err := file.Close(); err != nil {
		return err
	}
	if _, err := run(ctx, "mkfs.ext4", "-F", "-q", "-m", "0", "-L", "APWORKSPACE", device); err != nil {
		return err
	}
	if err := syncPath(device); err != nil {
		return err
	}
	formatted, err := run(ctx, "blkid", "-p", "-s", "TYPE", "-o", "value", device)
	if err != nil || strings.TrimSpace(string(formatted)) != "ext4" {
		return fmt.Errorf("workspace block format did not produce ext4: %s", device)
	}
	return nil
}

func copyToBlockDevice(ctx context.Context, source, destination string) error {
	reader, err := os.Open(source)
	if err != nil {
		return err
	}
	writer, err := os.OpenFile(destination, os.O_WRONLY, 0)
	if err != nil {
		_ = reader.Close()
		return err
	}
	buffer := make([]byte, 1024*1024)
	var copyErr error
	for {
		if err := ctx.Err(); err != nil {
			copyErr = err
			break
		}
		count, readErr := reader.Read(buffer)
		if count > 0 {
			written, err := writer.Write(buffer[:count])
			if err != nil {
				copyErr = err
				break
			}
			if written != count {
				copyErr = io.ErrShortWrite
				break
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			copyErr = readErr
			break
		}
	}
	readCloseErr := reader.Close()
	syncErr := writer.Sync()
	writeCloseErr := writer.Close()
	if err := errors.Join(copyErr, readCloseErr, syncErr, writeCloseErr); err != nil {
		return err
	}
	return ctx.Err()
}

func isBlockDevice(path string) (bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	mode := info.Mode()
	return mode&os.ModeDevice != 0 && mode&os.ModeCharDevice == 0, nil
}

func commandExitCode(err error) int {
	var exitError interface{ ExitCode() int }
	if errors.As(err, &exitError) {
		return exitError.ExitCode()
	}
	return -1
}

func runCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, name, args...)
	output, err := command.CombinedOutput()
	if err != nil {
		return output, fmt.Errorf("%s failed: %w: %s", name, err, strings.TrimSpace(string(output)))
	}
	return output, nil
}

// syncPath flushes the file or directory at path. It opens read-only: fsync needs no write access,
// and a directory cannot be opened for writing.
func syncPath(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	syncErr := file.Sync()
	closeErr := file.Close()
	return errors.Join(syncErr, closeErr)
}

// installStaged builds a file beside destination and renames it into place, so a crash leaves the
// previous destination, if any, or the complete new file. build must flush the file before
// returning; the directory is synced after the rename.
func installStaged(destination string, build func(staging string) error) error {
	staging := uniqueSibling(destination)
	if err := build(staging); err != nil {
		_ = os.Remove(staging)
		return err
	}
	if err := os.Rename(staging, destination); err != nil {
		_ = os.Remove(staging)
		return err
	}
	return syncPath(filepath.Dir(destination))
}

func uniqueSibling(path string) string {
	name := randomName("." + filepath.Base(path) + ".")
	return filepath.Join(filepath.Dir(path), name)
}

func randomName(prefix string) string {
	return prefix + uuid.NewString()
}
