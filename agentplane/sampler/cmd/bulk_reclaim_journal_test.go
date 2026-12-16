package main

import (
	"strings"
	"testing"
)

func TestBulkReclaimJournalValidatesBeforeConnecting(t *testing.T) {
	const id = "8757a27d-7c27-4375-9d16-6cfbf5459c8b"
	const interval = "--range=" + id + ":123:456"
	t.Setenv(samplerConfigEnv, "/no/such/settings")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--all"}, "exactly one"},
		{[]string{"--all", "--dry-run", "--apply"}, "exactly one"},
		{[]string{"--all", "--apply"}, "--range"},
		{[]string{"--apply", "--session=" + id}, "--range"},
		{[]string{"--dry-run", interval}, "--range"},
		{[]string{"--apply", interval}, "--guard-file"},
		{[]string{"--apply", interval, "--guard-file=/health/sample", "--recent-tail=4095"}, "--recent-tail"},
		{[]string{"--apply", interval, "--guard-file=/health/sample", "--bytes-per-second=0"}, "rate"},
		{[]string{"--dry-run", "--all"}, "load sampler settings"},
		{[]string{"--apply", interval, "--guard-file=/health/sample"}, "load sampler settings"},
	} {
		err := runBulkReclaimJournal(t.Context(), tc.args)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("bulk-reclaim-journal %v: got %v, want %q", tc.args, err, tc.want)
		}
	}
}
