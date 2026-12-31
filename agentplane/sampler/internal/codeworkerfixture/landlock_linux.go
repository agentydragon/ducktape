//go:build linux

package codeworkerfixture

import (
	"testing"

	"golang.org/x/sys/unix"
)

// LandlockAvailable distinguishes kernels without signal scoping from a
// broken worker on a supported kernel. Integration tests exercise startup
// refusal in the former case and run the full cell lifecycle in the latter.
func LandlockAvailable(t testing.TB) bool {
	t.Helper()
	abi, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, 1)
	switch errno {
	case 0:
		return abi >= 6
	case unix.ENOSYS, unix.EOPNOTSUPP:
		return false
	default:
		t.Fatalf("query Landlock ABI: %v", errno)
		return false
	}
}
