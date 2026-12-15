package testing

import (
	"os"
	"path/filepath"
	"runtime/pprof"
	"strings"
	"testing"
)

// DumpGoroutines writes every goroutine's stack to the test's undeclared outputs so a timed-out wait
// shows what the runtime was blocked on. It logs the artifact path; outside Bazel it logs the stacks.
func DumpGoroutines(t *testing.T, reason string) {
	t.Helper()
	var stacks strings.Builder
	if err := pprof.Lookup("goroutine").WriteTo(&stacks, 2); err != nil {
		t.Logf("dump goroutines after %s: %v", reason, err)
		return
	}
	outputs := os.Getenv("TEST_UNDECLARED_OUTPUTS_DIR")
	if outputs == "" {
		t.Logf("goroutines after %s:\n%s", reason, stacks.String())
		return
	}
	if err := os.MkdirAll(outputs, 0o750); err != nil {
		t.Logf("create undeclared test output directory: %v", err)
		return
	}
	name := strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()+"-"+reason) + "-goroutines.txt"
	path := filepath.Join(outputs, name)
	if err := os.WriteFile(path, []byte(stacks.String()), 0o640); err != nil {
		t.Logf("write goroutine dump: %v", err)
		return
	}
	t.Logf("goroutines after %s: %s", reason, path)
}
