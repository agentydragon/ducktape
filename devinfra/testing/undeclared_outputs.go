package undeclaredoutputs

import (
	"os"
	"path/filepath"
)

// Dir returns the Bazel artifact directory, with the same fallback as the Python test helper.
func Dir() (string, error) {
	dir := os.Getenv("TEST_UNDECLARED_OUTPUTS_DIR")
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "test-outputs")
	}
	return dir, os.MkdirAll(dir, 0o750)
}
