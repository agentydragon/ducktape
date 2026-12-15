package main

import (
	"strings"
	"testing"
)

func TestProtectJournalRequiresExplicitScopeAndBounds(t *testing.T) {
	const session = "8757a27d-7c27-4375-9d16-6cfbf5459c8b"
	for _, args := range [][]string{
		{},
		{"--apply"},
		{"--session", session},
		{"--session", "invalid", "--apply"},
		{"--session", session, "--apply", "extra"},
	} {
		if err := runProtectJournal(t.Context(), args); err == nil || !strings.Contains(err.Error(), "requires --session") {
			t.Errorf("protect-journal %v returned %v", args, err)
		}
	}
	args := []string{"--session", session, "--apply", "--max-entries", "257"}
	if err := runProtectJournal(t.Context(), args); err == nil || !strings.Contains(err.Error(), "max-entries must be") {
		t.Errorf("protect-journal %v returned %v", args, err)
	}
}
