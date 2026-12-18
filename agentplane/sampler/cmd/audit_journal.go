package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/url"
	"os"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
)

const historyAuditDatabaseURLEnv = "AGENTPLANE_HISTORY_DATABASE_URL"

func runAuditJournal(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("audit-journal", flag.ContinueOnError)
	session := flags.String("session", "", "audit one sampler Session ID")
	all := flags.Bool("all", false, "audit retained sampler Sessions, up to --max-sessions")
	config := flags.String("config", os.Getenv(samplerConfigEnv), "sampler JSON settings path")
	recentTail := flags.Uint64("recent-tail", 256, "number of newest local entries to retain")
	maxSessions := flags.Int("max-sessions", 100, "maximum Sessions to inspect in --all mode (1..10000)")
	maxEntries := flags.Int("max-entries-per-session", 10000, "maximum exact comparisons per Session")
	maxBytes := flags.Int64("max-encoded-bytes-per-session", 256<<20, "maximum Sampler and History encoded bytes inspected per Session")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *all == (*session != "") {
		return errors.New("select exactly one of --session ID or --all")
	}
	settings, err := samplersettings.LoadSettings(*config)
	if err != nil {
		return fmt.Errorf("load sampler settings: %w", err)
	}
	if settings.HistoryTarget == nil {
		return errors.New("sampler settings must name history_target")
	}
	databaseURL, err := samplersettings.DatabaseURL()
	if err != nil {
		return err
	}
	samplerURL, err := auditDatabaseURL(databaseURL, "sampler-journal-audit")
	if err != nil {
		return fmt.Errorf("%s is not a URL", samplersettings.DatabaseURLEnv)
	}
	connectCtx, cancel := context.WithTimeout(ctx, settings.DatabaseOperationTimeout())
	defer cancel()
	historyDB, err := openAuditHistoryDB(connectCtx)
	if err != nil {
		return err
	}
	defer historyDB.Close()
	samplerDB, err := postgres.Open(connectCtx, samplerURL, 1, 1)
	if err != nil {
		return fmt.Errorf("open sampler database: %s", safeErrorType(err))
	}
	defer samplerDB.Close()
	options := sessionstore.JournalAuditOptions{
		SessionID: *session, Destination: settings.GetHistoryTarget(), RecentTail: *recentTail,
		MaxSessions: *maxSessions, MaxEntriesPerSession: *maxEntries,
		MaxEncodedBytesPerSession: *maxBytes,
	}
	result, err := sessionstore.New(samplerDB, settings.DatabaseOperationTimeout(), &settings).AuditJournalHistory(ctx, historyDB, options)
	if err != nil {
		return fmt.Errorf("compare sampler journal with History: %w", err)
	}
	for _, entry := range result.Sessions {
		level := slog.InfoContext
		if entry.Blocker != "" && entry.Blocker != "prefix_matched_unprotected" {
			level = slog.WarnContext
		}
		level(ctx, "sampler journal eligibility audit", "session_id", entry.SessionID,
			"cursor", entry.Cursor, "reclaimed_through", entry.ReclaimedThrough, "checkpoint", entry.Checkpoint, "checkpoint_found", entry.CheckpointFound,
			"history_cursor", entry.HistoryCursor, "history_found", entry.HistoryFound,
			"history_protection", entry.HistoryProtection, "quiescent", entry.Quiescent,
			"quiescence_reasons", entry.QuiescenceReasons,
			"recent_tail_entries", entry.RecentTailEntries, "export_lag_entries", entry.ExportLagEntries,
			"exact_matched_through", entry.ExactMatchedThrough, "exact_matched_entries", entry.ExactMatchedEntries,
			"exact_matched_rows", entry.ExactMatchedRows, "exact_matched_blocks", entry.ExactMatchedBlocks,
			"exact_matched_encoded_bytes", entry.ExactMatchedEncodedBytes,
			"history_rows_read", entry.HistoryRowsRead, "history_encoded_bytes_read", entry.HistoryEncodedBytesRead,
			"history_missing_entries", entry.HistoryMissingEntries, "history_settled_entries", entry.HistorySettledEntries,
			"history_removed_entries", entry.HistoryRemovedEntries, "history_mismatched_entries", entry.HistoryMismatchedEntries,
			"blocker", entry.Blocker, "blocked_at", entry.BlockedAt, "inspection_truncated", entry.InspectionTruncated,
			"reclaimable_entries", entry.ReclaimableEntries, "reclaimable_rows", entry.ReclaimableRows,
			"reclaimable_blocks", entry.ReclaimableBlocks, "reclaimable_encoded_bytes", entry.ReclaimableEncodedBytes)
	}
	t := result.Totals
	slog.InfoContext(ctx, "sampler journal eligibility audit complete", "destination", result.Destination,
		"recent_tail", result.RecentTail, "protection", result.Protection,
		"session_list_truncated", result.SessionListTruncated,
		"sessions_scanned", t.SessionsScanned, "sessions_truncated", t.SessionsTruncated,
		"quiescent_sessions", t.QuiescentSessions, "sessions_with_exact_prefix", t.SessionsWithExactPrefix,
		"recent_tail_entries", t.RecentTailEntries, "export_lag_entries", t.ExportLagEntries,
		"exact_matched_entries", t.ExactMatchedEntries, "exact_matched_rows", t.ExactMatchedRows,
		"exact_matched_blocks", t.ExactMatchedBlocks, "exact_matched_encoded_bytes", t.ExactMatchedEncodedBytes,
		"history_rows_read", t.HistoryRowsRead, "history_encoded_bytes_read", t.HistoryEncodedBytesRead,
		"history_missing_entries", t.HistoryMissingEntries, "history_settled_entries", t.HistorySettledEntries,
		"history_removed_entries", t.HistoryRemovedEntries, "history_mismatched_entries", t.HistoryMismatchedEntries,
		"reclaimable_entries", t.ReclaimableEntries, "reclaimable_rows", t.ReclaimableRows,
		"reclaimable_blocks", t.ReclaimableBlocks, "reclaimable_encoded_bytes", t.ReclaimableEncodedBytes)
	return nil
}

func auditDatabaseURL(raw, applicationName string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", errors.New("invalid database URL")
	}
	query := parsed.Query()
	query.Set("application_name", applicationName)
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

func openAuditHistoryDB(ctx context.Context) (*sql.DB, error) {
	raw := os.Getenv(historyAuditDatabaseURLEnv)
	if raw == "" {
		return nil, fmt.Errorf("%s is required for direct read-only comparison", historyAuditDatabaseURLEnv)
	}
	historyURL, err := auditDatabaseURL(raw, "history-journal-audit")
	if err != nil {
		return nil, fmt.Errorf("%s is not a URL", historyAuditDatabaseURLEnv)
	}
	historyDB, err := postgres.Open(ctx, historyURL, 1, 1)
	if err != nil {
		return nil, fmt.Errorf("open History database: %s", safeErrorType(err))
	}
	return historyDB, nil
}
