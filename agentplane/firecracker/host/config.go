package host

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/firecracker/firecrackerconfig"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"google.golang.org/protobuf/proto"
)

type WorkspaceKind string

const (
	WorkspaceKindRawDiskImage    WorkspaceKind = "RawDiskImage"
	WorkspaceKindBlockFilesystem WorkspaceKind = "BlockFilesystem"
)

// Config is the launcher's runtime settings: config.proto merged with the Pod environment.
type Config struct {
	PodUID             string
	SandboxUID         string
	VCPUCount          int
	MemoryMiB          int
	BootImage          string
	RunnerImage        string
	BootDirectory      string
	RunnerDirectory    string
	WorkspaceKind      WorkspaceKind
	StateSizeMiB       int
	WorkspaceSizeMiB   int
	RelayPort          int
	PlatformRoutePorts []int
}

// LoadConfig reads the launcher's YAML or JSON settings, applies the Pod-owned identity, sizing and image
// environment overrides, then checks the merged settings.
func LoadConfig(path string) (Config, error) {
	var settings firecrackerconfig.Config
	if err := protosettings.Decode(path, &settings); err != nil {
		return Config{}, fmt.Errorf("decode launcher configuration: %w", err)
	}
	if err := applyConfigEnvironment(&settings); err != nil {
		return Config{}, err
	}
	if err := protosettings.Validate(&settings); err != nil {
		return Config{}, err
	}
	// The file is a fragment, so config.proto can't require what the environment usually supplies.
	if settings.PodUid == nil || settings.SandboxUid == nil || settings.VcpuCount == nil || settings.MemoryMib == nil ||
		settings.BootImage == nil || settings.RunnerImage == nil || settings.WorkspaceKind == nil {
		return Config{}, errors.New("launcher configuration needs Pod and Sandbox UIDs, VCPU count, memory, images and workspace kind")
	}
	ports := make([]int, 0, len(settings.GetPlatformRoutePorts()))
	for _, port := range settings.GetPlatformRoutePorts() {
		ports = append(ports, int(port))
	}
	return Config{
		PodUID: settings.GetPodUid(), SandboxUID: settings.GetSandboxUid(),
		VCPUCount: int(settings.GetVcpuCount()), MemoryMiB: int(settings.GetMemoryMib()),
		BootImage: settings.GetBootImage(), RunnerImage: settings.GetRunnerImage(),
		BootDirectory: settings.GetBootDirectory(), RunnerDirectory: settings.GetRunnerDirectory(),
		WorkspaceKind: WorkspaceKind(settings.GetWorkspaceKind()),
		StateSizeMiB:  int(settings.GetStateSizeMib()), WorkspaceSizeMiB: int(settings.GetWorkspaceSizeMib()),
		RelayPort: int(settings.GetRelayPort()), PlatformRoutePorts: ports,
	}, nil
}

func applyConfigEnvironment(settings *firecrackerconfig.Config) error {
	integer := func(name string, field **int32) func(string) error {
		return func(value string) error {
			parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 32)
			if err != nil {
				return fmt.Errorf("%s must be an integer: %w", name, err)
			}
			*field = proto.Int32(int32(parsed))
			return nil
		}
	}
	text := func(field **string) func(string) error {
		return func(value string) error { *field = proto.String(value); return nil }
	}
	for _, override := range []struct {
		name string
		set  func(string) error
	}{
		{name: "POD_UID", set: text(&settings.PodUid)},
		{name: "SANDBOX_UID", set: text(&settings.SandboxUid)},
		{name: "FIRECRACKER_VCPU_COUNT", set: integer("FIRECRACKER_VCPU_COUNT", &settings.VcpuCount)},
		{name: "FIRECRACKER_MEMORY_MIB", set: integer("FIRECRACKER_MEMORY_MIB", &settings.MemoryMib)},
		{name: "FIRECRACKER_BOOT_IMAGE", set: text(&settings.BootImage)},
		{name: "FIRECRACKER_RUNNER_IMAGE", set: text(&settings.RunnerImage)},
		{name: "WORKSPACE_KIND", set: text(&settings.WorkspaceKind)},
	} {
		value, ok := os.LookupEnv(override.name)
		if !ok {
			continue
		}
		if err := override.set(value); err != nil {
			return err
		}
	}
	return nil
}
