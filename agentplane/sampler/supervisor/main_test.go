package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Keep the settings decoder strict for both the top-level service settings
// and the nested worker limits so a misspelled limit cannot be ignored.
func TestSettingsRejectUnknownWorkerLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "supervisor.yaml")
	if err := os.WriteFile(path, []byte("limits:\n  fixture_unknown: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSettings(path); err == nil || !strings.Contains(err.Error(), "unknown field limits.fixture_unknown") {
		t.Fatalf("settings error = %v", err)
	}
}
