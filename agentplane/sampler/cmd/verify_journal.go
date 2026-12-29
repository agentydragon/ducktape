package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
)

func runVerifyJournal(ctx context.Context, args []string) error {
	if len(args) != 0 {
		return errors.New("verify-journal does not accept arguments")
	}
	db, err := openJournalDatabase(ctx)
	if err != nil {
		return err
	}
	defer db.Close()

	result, err := sessionstore.NewReader(db, 30*time.Second).VerifyJournalInventory(ctx)
	if err != nil {
		return fmt.Errorf("scan sampler journal inventory: %w", err)
	}
	for _, owner := range result.Owners {
		slog.InfoContext(ctx, "sampler journal owner inventory", "owner", owner.Owner,
			"sessions", owner.Sessions, "ordinary_rows", owner.OrdinaryRows, "current_blocks", owner.CurrentBlocks, "unsupported_rows", owner.UnsupportedRows,
			"unsupported_blocks", owner.UnsupportedBlocks, "invalid_rows", owner.InvalidRows,
			"invalid_blocks", owner.InvalidBlocks, "reclaimed_entries", owner.ReclaimedEntries, "coverage_gaps", owner.CoverageGaps,
			"missing_sequences", owner.MissingSequences, "invalid_ranges", owner.InvalidRanges)
	}
	for _, issue := range result.Issues {
		slog.WarnContext(ctx, "sampler journal inventory issue", "owner", issue.Owner,
			"session_id", issue.SessionID, "storage", issue.Storage, "classification", issue.Classification,
			"first_sequence", issue.First, "last_sequence", issue.Last, "reason", issue.Reason)
	}
	totals := result.Totals()
	verifyErr := totals.VerificationError()
	slog.InfoContext(ctx, "sampler journal inventory complete", "snapshot", "repeatable_read",
		"sessions", totals.Sessions, "owners", len(result.Owners), "ordinary_rows", totals.OrdinaryRows,
		"current_blocks", totals.CurrentBlocks, "unsupported_records", totals.UnsupportedRecords,
		"invalid_records", totals.InvalidRecords, "reclaimed_entries", totals.ReclaimedEntries, "coverage_gaps", totals.CoverageGaps,
		"missing_sequences", totals.MissingSequences, "invalid_ranges", totals.InvalidRanges,
		"verification_passed", verifyErr == nil)
	return verifyErr
}
