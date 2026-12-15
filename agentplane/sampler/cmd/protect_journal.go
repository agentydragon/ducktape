package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/url"
	"os"

	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/sampler/historyexport"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/google/uuid"
)

func runProtectJournal(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("protect-journal", flag.ContinueOnError)
	session := flags.String("session", "", "one Sampler Session UUID")
	config := flags.String("config", os.Getenv(samplerConfigEnv), "sampler JSON settings path")
	apply := flags.Bool("apply", false, "protect one journal page in the configured History database")
	var options sessionstore.JournalProtectionOptions
	flags.IntVar(&options.MaxEntries, "max-entries", sessionstore.MaxJournalProtectionEntries, "maximum events to verify for this invocation")
	flags.DurationVar(&options.LockBudget.Wait, "lock-wait", sessionstore.DefaultJournalLockWait, "PostgreSQL lock acquisition timeout")
	flags.DurationVar(&options.LockBudget.Hold, "lock-hold", sessionstore.DefaultJournalLockHold, "maximum time to hold the Session lock")
	if err := flags.Parse(args); err != nil {
		return err
	}
	id, err := uuid.Parse(*session)
	if flags.NArg() != 0 || !*apply || err != nil || id == uuid.Nil || id.String() != *session {
		return errors.New("protect-journal requires --session with a canonical Session UUID and --apply")
	}
	if err := options.Validate(); err != nil {
		return err
	}
	settings, err := samplersettings.LoadSettings(*config)
	if err != nil {
		return fmt.Errorf("load sampler settings: %w", err)
	}
	destination := settings.HistoryTarget
	conn, err := historyexport.OpenJournalMaintenanceConn(destination, settings.HistoryTokenFile, settings.HistoryTLS, settings.HistoryExportTimeout())
	if err != nil {
		return err
	}
	defer conn.Close()

	databaseURL, err := url.Parse(settings.DatabaseURL)
	if err != nil {
		return errors.New("database_url is not a URL")
	}
	query := databaseURL.Query()
	query.Set("application_name", "sampler-journal-protect")
	databaseURL.RawQuery = query.Encode()
	connectCtx, cancel := context.WithTimeout(ctx, settings.DatabaseOperationTimeout())
	db, err := postgres.Open(connectCtx, databaseURL.String(), 1, 1)
	cancel()
	if err != nil {
		return fmt.Errorf("open sampler database: %s", safeErrorType(err))
	}
	defer db.Close()

	store := sessionstore.New(db, settings.DatabaseOperationTimeout(), &settings)
	result, err := store.ProtectJournalPrefix(ctx, ingresspb.NewSamplerJournalRetentionClient(conn), *session, destination, options)
	slog.InfoContext(ctx, "sampler journal protection page",
		"session_id", *session, "destination", destination, "store_id", result.StoreID,
		"after", result.After, "requested", result.Requested, "verified_through", result.VerifiedThrough,
		"completed_checkpoint", result.Checkpoint, "stopped", result.Stopped)
	return err
}
