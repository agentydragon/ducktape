package host

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/firecracker/firecrackerconfig"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"google.golang.org/protobuf/proto"
)

const (
	WorkspaceKindRawDiskImage    = "RawDiskImage"
	WorkspaceKindBlockFilesystem = "BlockFilesystem"
)

// LoadConfig reads the launcher's YAML or JSON settings, applies the Pod-owned identity, sizing and image
// environment overrides, then validates the merged settings against config.proto.
func LoadConfig(path string) (*firecrackerconfig.Config, error) {
	settings := &firecrackerconfig.Config{}
	if err := protosettings.Decode(path, settings); err != nil {
		return nil, fmt.Errorf("decode launcher configuration: %w", err)
	}
	if err := applyConfigEnvironment(settings); err != nil {
		return nil, err
	}
	if err := protosettings.Validate(settings); err != nil {
		return nil, err
	}
	return settings, nil
}

// platformRoutePorts is the configured platform route ports in the network setup's type.
func platformRoutePorts(c *firecrackerconfig.Config) []int {
	ports := make([]int, 0, len(c.GetPlatformRoutePorts()))
	for _, port := range c.GetPlatformRoutePorts() {
		ports = append(ports, int(port))
	}
	return ports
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
