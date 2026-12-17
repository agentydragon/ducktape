// Package workloadtype defines the workload types shared by placement, profile validation and Kubernetes management.
package workloadtype

import (
	"errors"
	"fmt"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/environments/environmentsconfig"
)

type Type = environmentsconfig.SandboxWorkloadType

const (
	Unknown     = environmentsconfig.SandboxWorkloadType_SANDBOX_WORKLOAD_TYPE_UNSPECIFIED
	Pod         = environmentsconfig.SandboxWorkloadType_SANDBOX_WORKLOAD_TYPE_POD
	KubeVirtVM  = environmentsconfig.SandboxWorkloadType_SANDBOX_WORKLOAD_TYPE_KUBEVIRT_VM
	Firecracker = environmentsconfig.SandboxWorkloadType_SANDBOX_WORKLOAD_TYPE_FIRECRACKER
)

// Readiness is discovered at runtime. Configuration controls enablement separately.
type Readiness struct {
	Available bool
	Reason    string
	Message   string
}

// Policy distinguishes workload types retained for existing assignments from types accepted for new placements.
// Readiness is an installation observation and never turns an unconfigured type on.
type Policy struct {
	Managed   []Type
	Enabled   []Type
	Readiness map[Type]Readiness
}

func PodOnly() Policy {
	return Policy{Managed: []Type{Pod}, Enabled: []Type{Pod}}
}

func (p Policy) Validate() error {
	if !slices.Contains(p.Managed, Pod) || !slices.Contains(p.Enabled, Pod) {
		return errors.New("POD must be managed and enabled")
	}
	for _, types := range [][]Type{p.Managed, p.Enabled} {
		seen := make(map[Type]struct{}, len(types))
		for _, workload := range types {
			if _, known := environmentsconfig.SandboxWorkloadType_name[int32(workload)]; !known || workload == Unknown {
				return fmt.Errorf("unknown Sandbox workload type %q", workload)
			}
			if _, duplicate := seen[workload]; duplicate {
				return fmt.Errorf("duplicate Sandbox workload type %q", workload)
			}
			seen[workload] = struct{}{}
		}
	}
	for _, workload := range p.Enabled {
		if !slices.Contains(p.Managed, workload) {
			return fmt.Errorf("enabled Sandbox workload type %q is not managed", workload)
		}
	}
	for workload := range p.Readiness {
		if !slices.Contains(p.Managed, workload) {
			return fmt.Errorf("readiness was supplied for unmanaged Sandbox workload type %q", workload)
		}
	}
	return nil
}

func (p Policy) Manages(workload Type) bool { return slices.Contains(p.Managed, workload) }

func (p Policy) Enables(workload Type) bool { return slices.Contains(p.Enabled, workload) }

func (p Policy) TypeReadiness(workload Type) Readiness {
	if !p.Manages(workload) {
		return Readiness{
			Reason:  "WorkloadTypeNotManaged",
			Message: fmt.Sprintf("workload type %s is not managed by this Kubernetes installation", workload),
		}
	}
	if readiness, found := p.Readiness[workload]; found {
		if !readiness.Available && readiness.Reason == "" {
			readiness.Reason = "WorkloadTypeUnavailable"
		}
		return readiness
	}
	return Readiness{Available: true}
}

// PlacementError explains why a type cannot be selected for a newly created Environment.
type PlacementError struct {
	Type    Type
	Reason  string
	Message string
}

func (e *PlacementError) Error() string { return fmt.Sprintf("%s: %s", e.Reason, e.Message) }

func (p Policy) CheckPlacement(workload Type) error {
	if !p.Manages(workload) {
		return &PlacementError{
			Type: workload, Reason: "WorkloadTypeNotManaged",
			Message: fmt.Sprintf("workload type %s is not managed by this Kubernetes installation", workload),
		}
	}
	if !p.Enables(workload) {
		return &PlacementError{
			Type: workload, Reason: "WorkloadTypeDisabled",
			Message: fmt.Sprintf("workload type %s is disabled for new placements", workload),
		}
	}
	readiness := p.TypeReadiness(workload)
	if !readiness.Available {
		return &PlacementError{Type: workload, Reason: readiness.Reason, Message: readiness.Message}
	}
	return nil
}
