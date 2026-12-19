package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/agentydragon/ducktape/agentplane/journalmaintenance"
	"github.com/agentydragon/ducktape/agentplane/journalmaintenance/progress"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
)

func runPruneCodeModeFrames(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("prune-code-mode-frames", flag.ContinueOnError)
	config := flags.String("config", os.Getenv(samplerConfigEnv), "Sampler JSON settings path")
	session := flags.String("session", "", "scan one Sampler Session by ID")
	all := flags.Bool("all", false, "scan every retained Sampler Session")
	apply := flags.Bool("apply", false, "empty the payloads of Code Mode host frames")
	dryRun := flags.Bool("dry-run", false, "count the frames without writing")
	var guard journalmaintenance.Guard
	guard.Flags(flags)
	options := sessionstore.CodeModeFramePruneOptions{BeforeBatch: guard.BeforeBatch}
	flags.DurationVar(&options.LockBudget.Wait, "lock-wait", sessionstore.DefaultJournalLockWait, "PostgreSQL lock acquisition timeout per batch")
	flags.DurationVar(&options.LockBudget.Hold, "lock-hold", sessionstore.DefaultJournalLockHold, "maximum time to hold the Session lock per batch")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *all == (*session != "") || *apply == *dryRun {
		return errors.New("select exactly one of --session ID / --all and --dry-run / --apply")
	}
	if err := guard.Validate(*apply); err != nil {
		return err
	}
	for _, d := range []time.Duration{options.LockBudget.Wait, options.LockBudget.Hold} {
		if err := postgres.ValidateMaintenanceLockDuration(d); err != nil {
			return err
		}
	}
	settings, err := samplersettings.LoadSettings(*config)
	if err != nil {
		return fmt.Errorf("load sampler settings: %w", err)
	}
	databaseURL, err := samplersettings.DatabaseURL()
	if err != nil {
		return err
	}
	url, err := auditDatabaseURL(databaseURL, "sampler-prune-code-mode-frames")
	if err != nil {
		return err
	}
	connectCtx, cancel := context.WithTimeout(ctx, settings.DatabaseOperationTimeout())
	db, err := postgres.Open(connectCtx, url, 1, 1)
	cancel()
	if err != nil {
		return fmt.Errorf("open sampler database: %s", safeErrorType(err))
	}
	defer db.Close()
	store := sessionstore.New(db, settings.DatabaseOperationTimeout(), &settings)
	options.Apply = *apply
	run := func(id string) (sessionstore.CodeModeFramePruneResult, error) {
		result, err := store.PruneCodeModeFrames(ctx, id, options)
		level := slog.InfoContext
		if err != nil || result.OversizedSources > 0 {
			level = slog.WarnContext
		}
		level(ctx, "sampler Code Mode frame scan", "session_id", id, "apply", *apply,
			"opening_cursor", result.OpeningCursor, "reclaimed_through", result.ReclaimedThrough, "scanned_events", result.ScannedEvents,
			"frames", result.PrunedFrames, "frame_bytes", result.FrameBytes, "oversized_sources", result.OversizedSources,
			"changed_blocks", result.ChangedBlocks, "changed_ordinary_rows", result.ChangedOrdinaryRows,
			"source_bytes", result.SourceBytes, "replacement_bytes", result.ReplacementBytes,
			"payload_bytes_saved", result.SourceBytes-result.ReplacementBytes, "error", err)
		return result, err
	}
	if !*all {
		_, err := run(*session)
		return err
	}
	total, err := store.JournalSessionCount(ctx)
	if err != nil {
		return err
	}
	scan := progress.Start(ctx, "central-sampler", *apply, total)
	defer scan.Close(ctx)
	options.OnProgress = func(_ uint64, scannedBytes, savedBytes int64) { scan.Advance(0, scannedBytes, savedBytes) }
	var failures int
	for after := ""; ; {
		ids, err := store.ListJournalSessions(ctx, after, 100)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			break
		}
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				return err
			}
			switch result, err := run(id); {
			case err != nil:
				failures++
				scan.FinishSession(progress.SessionFailed)
			case result.PrunedFrames == 0:
				scan.FinishSession(progress.SessionSkipped)
			default:
				scan.FinishSession(progress.SessionScanned)
			}
		}
		after = ids[len(ids)-1]
	}
	if failures != 0 {
		return fmt.Errorf("%d Sampler Sessions had scan errors, see the affected Session IDs in the scan log", failures)
	}
	return nil
}
