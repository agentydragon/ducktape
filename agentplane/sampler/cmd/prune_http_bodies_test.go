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

func TestLegacyWriterRequiresOneExplicitSession(t *testing.T) {
	const (
		id     = "12345678-1234-4321-8000-123456789abc"
		writer = "--legacy-sampler-writer=test/central-sampler/" + id
	)
	for _, args := range [][]string{
		{"--all", writer},
		{"--session=invalid", writer},
		{"--session=" + id, "--legacy-sampler-writer="},
		{"--session=" + id, "--legacy-sampler-writer=test/central-sampler"},
		{"--session=" + id, "--legacy-sampler-writer=test/central-sampler/00000000-0000-0000-0000-000000000000"},
	} {
		if err := runPruneHTTPBodies(t.Context(), append(args, "--dry-run")); err == nil || !strings.Contains(err.Error(), "legacy-sampler-writer") {
			t.Errorf("run with %v returned %v", args, err)
		}
	}
	if err := runPruneHTTPBodies(t.Context(), []string{"--session=" + id, writer, "--apply"}); err == nil || !strings.Contains(err.Error(), "requires --guard-file") {
		t.Fatalf("legacy apply without health guard returned %v", err)
	}
	t.Setenv(historyAuditDatabaseURLEnv, "")
	if _, err := openAuditHistoryDB(t.Context()); err == nil || !strings.Contains(err.Error(), historyAuditDatabaseURLEnv) {
		t.Fatalf("missing History database returned %v", err)
	}
}
