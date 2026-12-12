package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/agentydragon/ducktape/agentplane/history_service/backfill"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
)

type maintenanceOptions struct {
	lockWait   time.Duration
	session    uuid.UUID
	all, apply bool
}

func (options *maintenanceOptions) parse(flags *flag.FlagSet, args []string, defaultLockWait time.Duration) error {
	session := flags.String("session", "", "one retained Session UUID")
	flags.BoolVar(&options.all, "all", false, "scan every retained Session")
	flags.BoolVar(&options.apply, "apply", false, "commit changes")
	dryRun := flags.Bool("dry-run", false, "preview without writes")
	flags.DurationVar(&options.lockWait, "lock-wait", defaultLockWait, "PostgreSQL lock acquisition timeout per transaction")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || options.apply == *dryRun || options.all == (*session != "") {
		return errors.New("use exactly one of --session UUID / --all and --dry-run / --apply")
	}
	if err := postgres.ValidateMaintenanceLockDuration(options.lockWait); err != nil {
		return fmt.Errorf("lock-wait: %w", err)
	}
	if !options.all {
		id, err := uuid.Parse(*session)
		if err != nil || id == uuid.Nil {
			return errors.New("session must be a nonzero UUID")
		}
		options.session = id
	}
	return nil
}

func parseSettleOptions(args []string) (maintenanceOptions, error) {
	var options maintenanceOptions
	err := options.parse(flag.NewFlagSet("settle-history", flag.ContinueOnError), args, backfill.DefaultLockWait)
	return options, err
}

func runSettleHistory(ctx context.Context, args []string) error {
	options, err := parseSettleOptions(args)
	if err != nil {
		return err
	}
	databaseURL := os.Getenv(settingPrefix + "DATABASE_URL")
	if databaseURL == "" {
		return errors.New("database_url is required")
	}
	db, err := openDatabase(ctx, databaseURL, 2)
	if err != nil {
		return err
	}
	defer db.Close()
	run := func(id uuid.UUID) error {
		result, err := backfill.RunSession(ctx, db, id, options.apply, options.lockWait)
		slog.InfoContext(ctx, "historical settlement Session", "session_id", id, "apply", options.apply,
			"items", result.Items, "rows", result.Rows, "logical_payload_bytes", result.PayloadBytes)
		return err
	}
	if !options.all {
		return run(options.session)
	}
	history := storage.NewStore(db, storage.Options{})
	var retry error
	for position := uint64(0); ; {
		sessions, err := history.RecordedSessions(ctx, position, 100)
		if err != nil {
			return err
		}
		if len(sessions) == 0 {
			return retry
		}
		for _, session := range sessions {
			position = session.Position
			if err := run(session.SessionID); err != nil {
				if errors.Is(err, backfill.ErrProjectionBusy) || errors.Is(err, backfill.ErrSessionAdvanced) {
					slog.WarnContext(ctx, "Session needs a later settlement pass", "session_id", session.SessionID, "error", err)
					retry = errors.Join(retry, err)
					continue
				}
				return fmt.Errorf("settling Session %s: %w", session.SessionID, err)
			}
		}
	}
}
