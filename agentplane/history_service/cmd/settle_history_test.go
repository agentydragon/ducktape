package main

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/history_service/backfill"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
)

func TestHistoryMaintenanceRequiresAnExplicitScopeAndWritePolicy(t *testing.T) {
	const session = "00000000-0000-4000-8000-000000000001"
	for _, args := range [][]string{
		nil,
		{"--all"},
		{"--dry-run"},
		{"--all", "--apply", "--dry-run"},
		{"--all", "--session", session, "--apply"},
		{"--session", "bad", "--apply"},
		{"--session", "00000000-0000-0000-0000-000000000000", "--apply"},
		{"--all", "--apply", "extra"},
	} {
		if _, err := parseSettleOptions(args); err == nil {
			t.Fatalf("settle-history accepted %v", args)
		}
		if _, err := parseCompactOptions(args); err == nil {
			t.Fatalf("compact-history accepted %v", args)
		}
	}
	for _, apply := range []bool{false, true} {
		mode := "--dry-run"
		if apply {
			mode = "--apply"
		}
		args := []string{"--session", session, mode}
		settle, err := parseSettleOptions(args)
		if err != nil || settle.all || settle.session.String() != session || settle.apply != apply || settle.lockWait != backfill.DefaultLockWait {
			t.Fatalf("settle one Session: %+v %v", settle, err)
		}
		one, err := parseCompactOptions(args)
		if err != nil || one.all || one.session.String() != session || one.apply != apply || one.bytesPerSecond != 1<<20 ||
			one.batchBudget != storage.DefaultRepackBatchBudget || one.lockWait != storage.DefaultRepackLockWait {
			t.Fatalf("one Session: %+v %v", one, err)
		}
		all, err := parseCompactOptions([]string{"--all", mode})
		if err != nil || !all.all || all.apply != apply {
			t.Fatalf("all Sessions: %+v %v", all, err)
		}
	}
	if _, err := parseSettleOptions([]string{"--all", "--apply", "--bytes-per-second", "100"}); err == nil {
		t.Fatal("settle-history accepted an unrelated repack option")
	}
	for _, args := range [][]string{
		{"--all", "--apply", "--lock-wait=0s"},
		{"--all", "--apply", "--lock-wait=100us"},
		{"--all", "--apply", "--lock-wait=61s"},
		{"--all", "--apply", "--max-blocks-per-txn=0"},
		{"--all", "--apply", "--guard-check-interval=0s"},
		{"--all", "--apply", "--bytes-per-second", "0"},
		{"--all", "--apply", "--batch-transaction-budget", "0s"},
		{"--all", "--apply", "--max-replica-lag-bytes", "1"},
		{"--all", "--apply", "--min-free-bytes", "1"},
		{"--all", "--apply", "--guard-file", "/tmp/history-guard.json", "--guard-max-age", "0s"},
	} {
		if _, err := parseCompactOptions(args); err == nil {
			t.Fatalf("accepted unsafe repack controls %v", args)
		}
	}
	guarded, err := parseCompactOptions([]string{
		"--all", "--apply", "--max-blocks-per-txn=2", "--guard-file", "/tmp/history-guard.json", "--max-replica-lag-bytes", "4096",
		"--min-free-bytes", "8192", "--pause-file", "/tmp/pause", "--bytes-per-second", "1024",
		"--batch-transaction-budget", "3s", "--guard-check-interval=2s", "--lock-wait=1500ms",
	})
	if err != nil || guarded.maxBlocksPerTxn != 2 || guarded.maxReplicaLagBytes != 4096 || guarded.minFreeBytes != 8192 ||
		guarded.pauseFile != "/tmp/pause" || guarded.bytesPerSecond != 1024 || guarded.batchBudget != 3*time.Second || guarded.guardInterval != 2*time.Second || guarded.lockWait != 1500*time.Millisecond {
		t.Fatalf("guarded options: %+v %v", guarded, err)
	}
}
