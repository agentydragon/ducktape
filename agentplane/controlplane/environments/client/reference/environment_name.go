package reference

import "k8s.io/apimachinery/pkg/util/validation"

// MaxEnvironmentNameLength is 57: it leaves six bytes for the "-state" suffix in
// environments/internal/controller.StateVolumeName within the 63-byte DNS label limit.
const MaxEnvironmentNameLength = 57

// IsValidEnvironmentName reports whether name meets the Environment DNS label contract.
func IsValidEnvironmentName(name string) bool {
	return len(name) > 0 && len(name) <= MaxEnvironmentNameLength && len(validation.IsDNS1123Label(name)) == 0
}
