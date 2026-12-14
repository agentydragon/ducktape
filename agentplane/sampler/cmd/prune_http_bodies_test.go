package main

import (
	"strings"
	"testing"
)

func TestPruneHTTPBodiesRequiresExplicitScopeAndMode(t *testing.T) {
	for _, arguments := range [][]string{
		{},
		{"--dry-run"},
		{"--all"},
		{"--all", "--session", "id", "--dry-run"},
		{"--session", "id", "--apply", "--dry-run"},
	} {
		if err := runPruneHTTPBodies(t.Context(), arguments); err == nil || !strings.Contains(err.Error(), "select exactly one") {
			t.Errorf("run with %v returned %v", arguments, err)
		}
	}
	if err := runPruneHTTPBodies(t.Context(), []string{"--all", "--apply"}); err == nil || !strings.Contains(err.Error(), "requires --guard-file") {
		t.Fatalf("apply without health guard returned %v", err)
	}
}
