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

	const writerPin = "agentplane-staging/central-sampler/123e4567-e89b-42d3-a456-426614174000"
	pinned, err := parsePruneHTTPBodyOptions([]string{"--all", "--dry-run", "--legacy-sampler-writer=" + writerPin})
	if err != nil || !pinned.all || pinned.apply || pinned.legacySamplerWriter == nil ||
		pinned.legacySamplerWriter.Namespace != "agentplane-staging" || pinned.legacySamplerWriter.Name != "central-sampler" ||
		pinned.legacySamplerWriter.UID != "123e4567-e89b-42d3-a456-426614174000" {
		t.Fatalf("pinned preview = %+v, err = %v", pinned, err)
	}
	pinnedSession, err := parsePruneHTTPBodyOptions([]string{"--session", session, "--dry-run", "--legacy-sampler-writer=" + writerPin})
	if err != nil || pinnedSession.legacySamplerWriter == nil || pinnedSession.session.String() != session {
		t.Fatalf("pinned Session preview = %+v, err = %v", pinnedSession, err)
	}
	for _, args := range [][]string{
		{"--all", "--dry-run", "--legacy-sampler-writer="},
		{"--all", "--dry-run", "--legacy-sampler-writer=namespace/name"},
		{"--all", "--dry-run", "--legacy-sampler-writer=namespace/name/uid/extra"},
		{"--all", "--dry-run", "--legacy-sampler-writer=Invalid/central-sampler/123e4567-e89b-42d3-a456-426614174000"},
		{"--all", "--dry-run", "--legacy-sampler-writer=agentplane-staging/BadName/123e4567-e89b-42d3-a456-426614174000"},
		{"--all", "--dry-run", "--legacy-sampler-writer=agentplane-staging/central-sampler/00000000-0000-0000-0000-000000000000"},
		{"--all", "--dry-run", "--legacy-sampler-writer=agentplane-staging/central-sampler/123E4567-E89B-42D3-A456-426614174000"},
	} {
		if _, err := parsePruneHTTPBodyOptions(args); err == nil {
			t.Errorf("accepted invalid legacy writer pin in %v", args)
		}
	}
}
