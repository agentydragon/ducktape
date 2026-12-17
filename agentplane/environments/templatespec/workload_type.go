package templatespec

import "github.com/agentydragon/ducktape/agentplane/environments/workloadtype"

// WorkloadTypeOf reports the concrete workload selected by a validated template profile.
func WorkloadTypeOf(spec *SandboxTemplateSpec) (workloadtype.Type, error) {
	if err := ValidateTemplateSpec(spec); err != nil {
		return workloadtype.Unknown, err
	}
	switch {
	case spec.Pod != nil:
		return workloadtype.Pod, nil
	case spec.VM != nil:
		return workloadtype.KubeVirtVM, nil
	case spec.Firecracker != nil:
		return workloadtype.Firecracker, nil
	default:
		return workloadtype.Unknown, &TemplateInvalidError{Message: "must set exactly one of pod, vm and firecracker"}
	}
}
