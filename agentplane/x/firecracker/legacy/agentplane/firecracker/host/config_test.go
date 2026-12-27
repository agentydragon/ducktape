package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var configEnvironment = []string{
	"POD_UID",
	"SANDBOX_UID",
	"FIRECRACKER_VCPU_COUNT",
	"FIRECRACKER_MEMORY_MIB",
	"FIRECRACKER_BOOT_IMAGE",
	"FIRECRACKER_RUNNER_IMAGE",
	"WORKSPACE_KIND",
}

func clearConfigEnvironment(t *testing.T) {
	t.Helper()
	for _, name := range configEnvironment {
		value, hadValue := os.LookupEnv(name)
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if hadValue {
				_ = os.Setenv(name, value)
			} else {
				_ = os.Unsetenv(name)
			}
		})
	}
}

func writeConfig(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const validConfigJSON = `{
  "pod_uid": "pod-from-file",
  "sandbox_uid": "sandbox-from-file",
  "vcpu_count": 2,
  "memory_mib": 512,
  "boot_image": "registry.invalid/boot@sha256:abc",
  "runner_image": "registry.invalid/runner@sha256:def",
  "workspace_kind": "RawDiskImage"
}`

func TestLoadConfigDefaultsAndEnvironmentOverrides(t *testing.T) {
	clearConfigEnvironment(t)
	t.Setenv("POD_UID", "pod-from-env")
	t.Setenv("FIRECRACKER_VCPU_COUNT", "4")
	t.Setenv("WORKSPACE_KIND", "BlockFilesystem")
	config, err := LoadConfig(writeConfig(t, validConfigJSON))
	if err != nil {
		t.Fatal(err)
	}
	if config.GetPodUid() != "pod-from-env" || config.GetSandboxUid() != "sandbox-from-file" || config.GetVcpuCount() != 4 ||
		config.GetWorkspaceKind() != WorkspaceKindBlockFilesystem || config.GetBootDirectory() != "/images/boot" ||
		config.GetRunnerDirectory() != "/images/runner" || config.GetStateSizeMib() != 2048 ||
		config.GetWorkspaceSizeMib() != 8192 || config.GetRelayPort() != 3128 || len(config.GetPlatformRoutePorts()) != 0 {
		t.Fatalf("unexpected loaded config: %v", config)
	}
}

func TestLoadConfigRequiresEnvironmentSuppliedFieldsAfterMerging(t *testing.T) {
	clearConfigEnvironment(t)
	fragment := strings.Replace(validConfigJSON, `"memory_mib": 512,`, "", 1)
	if _, err := LoadConfig(writeConfig(t, fragment)); err == nil {
		t.Fatal("accepted settings without memory")
	}
	t.Setenv("FIRECRACKER_MEMORY_MIB", "512")
	if _, err := LoadConfig(writeConfig(t, fragment)); err != nil {
		t.Fatal(err)
	}
}

func TestLoadConfigValidatesEnvironmentOverrides(t *testing.T) {
	clearConfigEnvironment(t)
	t.Setenv("FIRECRACKER_VCPU_COUNT", "33")
	if _, err := LoadConfig(writeConfig(t, validConfigJSON)); err == nil {
		t.Fatal("accepted an out-of-range VCPU count from the environment")
	}
}

func TestLoadConfigRejectsInvalidEnvironmentNumber(t *testing.T) {
	clearConfigEnvironment(t)
	t.Setenv("FIRECRACKER_MEMORY_MIB", "large")
	if _, err := LoadConfig(writeConfig(t, validConfigJSON)); err == nil {
		t.Fatal("invalid numeric environment override was accepted")
	}
}

func TestLoadConfigAcceptsAdditiveYAMLSettings(t *testing.T) {
	clearConfigEnvironment(t)
	yaml := strings.TrimSuffix(validConfigJSON, "}") + `, "future_setting": {"nested": null}}` + "\n# YAML comment\n"
	config, err := LoadConfig(writeConfig(t, yaml))
	if err != nil || config.GetMemoryMib() != 512 {
		t.Fatalf("YAML launcher settings = %v, %v", config, err)
	}
}
