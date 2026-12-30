package sessioninstructions

import (
	"strings"
	"testing"
)

// The Session part's wording is for the model; these tests check only what each part holds and its position.

func TestComposeOrdersPlatformGuideSessionAndBrief(t *testing.T) {
	parts := strings.Split(Compose("\nTest platform guide.\n", "test-session-id", "  Test standing order.\n"), "\n\n")
	if len(parts) != 3 || parts[0] != "Test platform guide." || !strings.Contains(parts[1], "test-session-id") || parts[2] != "Test standing order." {
		t.Fatalf("Compose parts = %q, want the trimmed platform guide, the Session ID, then the trimmed brief", parts)
	}
}

func TestComposeDropsBlankParts(t *testing.T) {
	parts := strings.Split(Compose(" \n", "test-session-id", "\t"), "\n\n")
	if len(parts) != 1 || !strings.Contains(parts[0], "test-session-id") {
		t.Fatalf("Compose parts = %q, want only the Session ID", parts)
	}
}
