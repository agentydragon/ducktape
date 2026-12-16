package configuration

import (
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/env/envconfig"
	"github.com/prometheus/procfs"
)

// validateGuestResources checks what the schema's rules don't: each executor budget fits the service headroom left
// after the aggregate and the budgets before it.
func validateGuestResources(r *envconfig.GuestResources) error {
	memoryHeadroom := r.GetServiceMemoryHighBytes() - r.GetAggregate().GetMemoryMaxBytes()
	pidsHeadroom := r.GetServicePidsMax() - r.GetAggregate().GetPidsMax()
	for _, budget := range []struct {
		name   string
		limits *envconfig.ResourceLimits
	}{{"executor", r.GetExecutor()}, {"executor workload", r.GetExecutorWorkload()}} {
		limits := budget.limits
		if limits == nil {
			continue
		}
		if limits.GetMemoryMaxBytes() > memoryHeadroom {
			return fmt.Errorf("%s memory cap must fit within remaining service memory high", budget.name)
		}
		if limits.GetPidsMax() >= pidsHeadroom {
			return fmt.Errorf("%s PID cap must leave room for Environment Runtime and supervisors", budget.name)
		}
		if limits.GetCpuQuotaMicros() > r.GetServiceCpuQuotaMicros() {
			return fmt.Errorf("%s CPU quota must fit within Environment Runtime service quota", budget.name)
		}
		memoryHeadroom -= limits.GetMemoryMaxBytes()
		pidsHeadroom -= limits.GetPidsMax()
	}
	return nil
}

// guestResourceSystemdProperties reads and validates the shared configuration before returning
// systemd properties. The VM applies these before starting the Environment Runtime, so this
// path must reject malformed limits before systemctl is invoked.
func GuestResourceSystemdProperties(configPath string) ([]string, error) {
	return guestResourceSystemdPropertiesWithProcRoot(configPath, "/proc")
}

func guestResourceSystemdPropertiesWithProcRoot(configPath, procRoot string) ([]string, error) {
	file, err := readConfiguration(configPath)
	if err != nil {
		return nil, err
	}
	_, _, vm, err := resolveEnvironment(file)
	if err != nil {
		return nil, fmt.Errorf("invalid VM environment: %w", err)
	}
	if vm == nil {
		return nil, errors.New("resource preflight requires a VM environment")
	}
	actualMemory, err := guestMemoryTotalBytes(procRoot)
	if err != nil {
		return nil, fmt.Errorf("cannot verify guest memory for config at %s: %w", configPath, err)
	}
	if err := validateGuestMemoryCapacity(vm.GetResources(), actualMemory); err != nil {
		return nil, fmt.Errorf("invalid Environment Runtime config at %s: %w", configPath, err)
	}
	return guestResourceProperties(vm.GetResources()), nil
}

func guestResourceProperties(resources *envconfig.GuestResources) []string {
	return []string{
		fmt.Sprintf("MemoryHigh=%d", resources.GetServiceMemoryHighBytes()),
		fmt.Sprintf("MemoryMax=%d", resources.GetServiceMemoryMaxBytes()),
		"MemorySwapMax=0",
		fmt.Sprintf("CPUQuota=%d%%", resources.GetServiceCpuQuotaMicros()/1000),
		fmt.Sprintf("TasksMax=%d", resources.GetServicePidsMax()),
	}
}

func validateGuestMemoryCapacity(resources *envconfig.GuestResources, actualMemoryBytes int64) error {
	if actualMemoryBytes <= 0 {
		return errors.New("guest reports no available memory")
	}
	if resources.GetServiceMemoryMaxBytes() >= actualMemoryBytes {
		return fmt.Errorf("service memory max %d bytes must be below guest MemTotal %d bytes", resources.GetServiceMemoryMaxBytes(), actualMemoryBytes)
	}
	return nil
}

func guestMemoryTotalBytes(procRoot string) (int64, error) {
	filesystem, err := procfs.NewFS(procRoot)
	if err != nil {
		return 0, err
	}
	meminfo, err := filesystem.Meminfo()
	if err != nil {
		return 0, err
	}
	return guestMemoryBytesFromProcfs(meminfo.MemTotalBytes, procRoot)
}

func guestMemoryBytesFromProcfs(memTotalBytes *uint64, procRoot string) (int64, error) {
	if memTotalBytes == nil {
		return 0, fmt.Errorf("MemTotal is missing from proc filesystem %s", procRoot)
	}
	if *memTotalBytes == 0 {
		return 0, fmt.Errorf("MemTotal is zero in proc filesystem %s", procRoot)
	}
	if *memTotalBytes > uint64(^uint64(0)>>1) {
		return 0, fmt.Errorf("MemTotal is too large in proc filesystem %s", procRoot)
	}
	return int64(*memTotalBytes), nil
}
