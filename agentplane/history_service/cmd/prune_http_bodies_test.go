package main

import "testing"

func TestPruneHTTPBodyOptions(t *testing.T) {
	const session = "00000000-0000-4000-8000-000000000001"
	for _, args := range [][]string{
		nil,
		{"--all"},
		{"--dry-run"},
		{"--all", "--dry-run", "--apply", "--guard-file", "/test/health.json"},
		{"--all", "--session", session, "--dry-run"},
		{"--session", "bad", "--dry-run"},
		{"--all", "--apply"},
		{"--all", "--dry-run", "--bytes-per-second=0"},
	} {
		if _, err := parsePruneHTTPBodyOptions(args); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
	preview, err := parsePruneHTTPBodyOptions([]string{"--session", session, "--dry-run"})
	if err != nil || preview.all || preview.apply || preview.session.String() != session {
		t.Fatalf("preview = %+v, err = %v", preview, err)
	}
	apply, err := parsePruneHTTPBodyOptions([]string{"--all", "--apply", "--guard-file", "/test/health.json", "--pause-file", "/test/pause"})
	if err != nil || !apply.all || !apply.apply {
		t.Fatalf("apply = %+v, err = %v", apply, err)
	}
}
