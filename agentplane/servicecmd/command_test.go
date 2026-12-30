package servicecmd

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestMigrationAndServingRequireDifferentInputs(t *testing.T) {
	cmd := Command[struct{}]{
		Name:           "Test service",
		TelemetryName:  "test-service",
		DatabaseURLEnv: "AGENTPLANE_TEST_SERVICE_DATABASE_URL",
		Up: func(context.Context, *sql.DB) error {
			t.Error("migrated without a database URL")
			return nil
		},
		Load: func() (struct{}, error) { return struct{}{}, errors.New("no test settings file") },
		Run: func(context.Context, struct{}) error {
			t.Error("served without settings")
			return nil
		},
	}
	t.Setenv(cmd.DatabaseURLEnv, "")
	// Only the database URL is checked: the failing Load is never reached.
	if code := cmd.Execute(t.Context(), []string{"--migrate-only"}); code != 1 {
		t.Errorf("--migrate-only without a database URL exited %d, want 1", code)
	}
	if code := cmd.Execute(t.Context(), nil); code != 2 {
		t.Errorf("serving without settings exited %d, want 2", code)
	}
}
