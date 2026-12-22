package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"

	"github.com/agentydragon/ducktape/agentplane/history_service/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	"github.com/agentydragon/ducktape/agentplane/journalmaintenance"
	"github.com/agentydragon/ducktape/agentplane/journalmaintenance/progress"
)

type pruneCodeModeFrameOptions struct {
	maintenanceOptions
	guard journalmaintenance.Guard
}

func parsePruneCodeModeFrameOptions(args []string) (pruneCodeModeFrameOptions, error) {
	var options pruneCodeModeFrameOptions
	flags := flag.NewFlagSet("prune-code-mode-frames", flag.ContinueOnError)
	options.guard.Flags(flags)
	if err := options.parse(flags, args, storage.DefaultRepackLockWait); err != nil {
		return pruneCodeModeFrameOptions{}, err
	}
	return options, options.guard.Validate(options.apply)
}

func runPruneCodeModeFrames(ctx context.Context, args []string) error {
	options, err := parsePruneCodeModeFrameOptions(args)
	if err != nil {
		return err
	}
	config, err := loadConfig()
	if err != nil {
		return err
	}
	packers, err := eventPackers(config.settings.GetIngress())
	if err != nil {
		return fmt.Errorf("configure History boundary block packer: %w", err)
	}
	db, err := openDatabaseWithApplicationName(ctx, config.databaseURL, 2, "history-prune-code-mode-frames")
	if err != nil {
		return err
	}
	defer db.Close()
	history := storage.NewStore(db, storage.Options{EventPackers: packers, RepackLockWait: options.lockWait})
	run := func(session storage.RecordedSession) (storage.CodeModeFramePruneResult, error) {
		result, err := history.PruneCodeModeFrames(ctx, session.SessionID, options.apply, options.guard.BeforeBatch)
		level := slog.InfoContext
		if err != nil || result.SkippedMalformedEntries+result.SkippedMalformedBlocks+result.SkippedOversizedRows+
			result.SkippedChangedFrames+result.SkippedBusyFrames > 0 {
			level = slog.WarnContext
		}
		level(ctx, "History Code Mode frame scan", "session_id", session.SessionID, "apply", options.apply,
			"after_size_estimated", !options.apply, "result", result, "error", err)
		return result, err
	}
	if !options.all {
		_, err := run(storage.RecordedSession{SessionID: options.session})
		return err
	}
	var total uint64
	sessionCountRow, err := sqlcdb.New(db).SessionCount(ctx)
	total = uint64(sessionCountRow)
	if err != nil {
		return err
	}
	scan := progress.Start(ctx, "history-service", options.apply, total)
	defer scan.Close(ctx)
	var failures int
	for position := uint64(0); ; {
		sessions, err := history.RecordedSessions(ctx, position, 100)
		if err != nil {
			return err
		}
		if len(sessions) == 0 {
			break
		}
		for _, session := range sessions {
			if err := ctx.Err(); err != nil {
				return err
			}
			position = session.Position
			result, err := run(session)
			scan.Advance(0, result.ScannedBytes, result.BeforeStoredBytes-result.AfterStoredBytes)
			switch {
			case errors.Is(err, storage.ErrNotFound) || (err == nil && result.Frames == 0):
				scan.FinishSession(progress.SessionSkipped)
			case err != nil:
				failures++
				scan.FinishSession(progress.SessionFailed)
			default:
				scan.FinishSession(progress.SessionScanned)
			}
		}
	}
	if failures != 0 {
		return fmt.Errorf("%d History Sessions had scan errors, see the affected Session IDs in the scan log", failures)
	}
	return nil
}
