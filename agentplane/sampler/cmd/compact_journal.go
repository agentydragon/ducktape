package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/history_service/historyconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"google.golang.org/protobuf/proto"
)

func runCompactJournal(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("compact-journal", flag.ContinueOnError)
	session := flags.String("session", "", "compact one sampler Session ID")
	all := flags.Bool("all", false, "compact every retained sampler Session")
	apply := flags.Bool("apply", false, "commit journal replacements")
	dryRun := flags.Bool("dry-run", false, "preview journal replacements without writing")
	options := sessionstore.DefaultJournalCompactionOptions()
	flags.IntVar(&options.MaxBlocksPerTxn, "max-blocks-per-txn", options.MaxBlocksPerTxn, "maximum output blocks per journal replacement transaction")
	flags.DurationVar(&options.BatchDelay, "batch-delay", options.BatchDelay, "minimum delay between completed batches")
	flags.DurationVar(&options.LockBudget.Wait, "lock-wait", options.LockBudget.Wait, "PostgreSQL lock acquisition timeout per batch")
	flags.DurationVar(&options.LockBudget.Hold, "lock-hold", options.LockBudget.Hold, "maximum time to hold the Session lock per batch")
	flags.StringVar(&options.PauseFile, "pause-file", options.PauseFile, "pause at batch boundaries while this file exists")
	flags.IntVar(&options.ContentionRetries, "busy-retries", options.ContentionRetries, "retries for Session lock contention or changed inputs")
	flags.DurationVar(&options.RetryDelay, "retry-delay", options.RetryDelay, "delay between contention retries")
	profile := samplersettings.Settings{}.PackingProfile()
	flags.IntVar(&profile.TargetBytes, "event-block-target-bytes", profile.TargetBytes, "event block target frame bytes; match the live sampler profile")
	flags.IntVar(&profile.TargetEntries, "event-block-target-entries", profile.TargetEntries, "event block target entry count; match the live sampler profile")
	flags.IntVar(&profile.Level, "event-block-level", profile.Level, "stock zstd compression level (1-4); match the live sampler profile")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *all == (*session != "") || *apply == *dryRun {
		return errors.New("select exactly one of --session ID / --all and --dry-run / --apply")
	}
	options.WaitForIdle = !*all
	if err := options.Validate(); err != nil {
		return err
	}
	if err := profile.Validate(); err != nil {
		return err
	}
	db, err := openJournalDatabase(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	store := sessionstore.New(db, 30*time.Second, &samplersettings.Settings{Settings: &samplerconfig.Settings{
		EventBlockProfile: &historyconfig.EventBlockProfile{
			TargetBytes: proto.Int32(int32(profile.TargetBytes)), TargetEntries: proto.Int32(int32(profile.TargetEntries)),
			Compression: historyconfig.EventBlockCompression_EVENT_BLOCK_COMPRESSION_ZSTD.Enum(), Level: proto.Int32(int32(profile.Level)),
		},
	}})
	run := func(id string) error {
		result, err := store.CompactJournalWithOptions(ctx, id, *apply, options)
		level := slog.InfoContext
		if err != nil {
			level = slog.WarnContext
		}
		level(ctx, "sampler journal repack", "session_id", id, "apply", *apply,
			"profile_target_bytes", profile.TargetBytes, "profile_target_entries", profile.TargetEntries, "profile_level", profile.Level,
			"lock_wait", options.LockBudget.Wait, "lock_hold", options.LockBudget.Hold, "opening_cursor", result.OpeningCursor, "reclaimed_through", result.ReclaimedThrough, "completed", result.Completed, "batches", result.Batches, "max_blocks_per_txn", options.MaxBlocksPerTxn,
			"events", result.Events, "blocks", result.Blocks, "stored_bytes", result.StoredBytes,
			"output_bytes", result.OutputBytes,
			"packed_bytes", result.PackedBytes, "lock_hold_total_ms", result.LockHoldTotal.Milliseconds(),
			"lock_hold_max_ms", result.LockHoldMax.Milliseconds(), "error_type", safeErrorType(err))
		return err
	}
	if !*all {
		if err := run(*session); err != nil {
			return fmt.Errorf("repack Session %q: %w", *session, err)
		}
		return nil
	}
	var deferred []string
	var failures []error
	seenSession := false
	for after := ""; ; {
		ids, err := store.ListJournalSessions(ctx, after, 100)
		if err != nil || len(ids) == 0 {
			if err != nil {
				return err
			}
			break
		}
		for _, id := range ids {
			if seenSession && options.BatchDelay > 0 {
				if err := waitCLIContext(ctx, options.BatchDelay); err != nil {
					return err
				}
			}
			seenSession = true
			if err := run(id); err != nil {
				if errors.Is(err, sessionstore.ErrJournalBusy) {
					deferred = append(deferred, id)
					slog.WarnContext(ctx, "sampler journal Session deferred after bounded contention retries", "session_id", id, "error", err)
					continue
				}
				failures = append(failures, fmt.Errorf("Session %q: %w", id, err))
				slog.ErrorContext(ctx, "sampler journal Session repack failed", "session_id", id, "error", err)
			}
		}
		after = ids[len(ids)-1]
	}
	// Revisit only busy Sessions, after every other Session had its first turn.
	if err := retryBusyJournals(ctx, deferred, run); err != nil {
		failures = append(failures, err)
	}
	return errors.Join(failures...)
}

func retryBusyJournals(ctx context.Context, pending []string, run func(string) error) error {
	var failures []error
	for round := 0; len(pending) > 0; round++ {
		delay := sessionstore.JournalBusyBackoff(round)
		slog.InfoContext(ctx, "waiting to retry busy sampler journals", "sessions", len(pending), "delay", delay)
		if err := waitCLIContext(ctx, delay); err != nil {
			return errors.Join(append(failures, err)...)
		}
		next := pending[:0]
		for _, id := range pending {
			if err := ctx.Err(); err != nil {
				return errors.Join(append(failures, err)...)
			}
			err := run(id)
			if errors.Is(err, sessionstore.ErrJournalBusy) {
				next = append(next, id)
			} else if err != nil {
				failures = append(failures, fmt.Errorf("Session %q: %w", id, err))
			}
		}
		pending = next
	}
	return errors.Join(failures...)
}

func waitCLIContext(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
