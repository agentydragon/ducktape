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
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/sampler/historyexport"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/google/uuid"
)

func runJournalMaintenance(ctx context.Context, command string, args []string) error {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	session := flags.String("session", "", "one Sampler Session UUID")
	config := flags.String("config", os.Getenv(samplerConfigEnv), "sampler JSON settings path")
	apply := flags.Bool("apply", false, "apply one bounded journal page")
	var options sessionstore.JournalReclaimOptions
	const recentTail = 4096
	floor := int64(-1)
	if command == "reclaim-journal" {
		flags.Int64Var(&floor, "expected-floor", -1, "current reclaimed_through cursor (required)")
		flags.Uint64Var(&options.RecentTail, "recent-tail", recentTail, "minimum local tail (at least 4096 entries)")
	}
	flags.IntVar(&options.MaxEntries, "max-entries", sessionstore.MaxJournalProtectionEntries, "maximum events to verify for this invocation")
	flags.DurationVar(&options.LockBudget.Wait, "lock-wait", sessionstore.DefaultJournalLockWait, "PostgreSQL lock acquisition timeout")
	flags.DurationVar(&options.LockBudget.Hold, "lock-hold", sessionstore.DefaultJournalLockHold, "maximum time to hold the Session lock")
	if err := flags.Parse(args); err != nil {
		return err
	}
	id, err := uuid.Parse(*session)
	if flags.NArg() != 0 || !*apply || err != nil || id == uuid.Nil || id.String() != *session {
		return fmt.Errorf("%s requires --session with a canonical Session UUID and --apply", command)
	}
	if command == "reclaim-journal" && (floor < 0 || options.RecentTail < recentTail) {
		return errors.New("reclaim-journal requires --expected-floor >= 0 and --recent-tail >= 4096")
	}
	if err := options.Validate(); err != nil {
		return err
	}
	settings, err := samplersettings.LoadSettings(*config)
	if err != nil {
		return fmt.Errorf("load sampler settings: %w", err)
	}
	destination := settings.GetHistoryTarget()
	conn, err := historyexport.OpenJournalMaintenanceConn(destination, peertls.ClientTLSFromConfig(settings.GetHistoryTls()), settings.HistoryExportTimeout())
	if err != nil {
		return err
	}
	defer conn.Close()

	rawDatabaseURL, err := samplersettings.DatabaseURL()
	if err != nil {
		return err
	}
	databaseURL, err := url.Parse(rawDatabaseURL)
	if err != nil {
		return fmt.Errorf("%s is not a URL", samplersettings.DatabaseURLEnv)
	}
	query := databaseURL.Query()
	query.Set("application_name", "sampler-"+command)
	databaseURL.RawQuery = query.Encode()
	connectCtx, cancel := context.WithTimeout(ctx, settings.DatabaseOperationTimeout())
	db, err := postgres.Open(connectCtx, databaseURL.String(), 1, 1)
	cancel()
	if err != nil {
		return fmt.Errorf("open sampler database: %s", safeErrorType(err))
	}
	defer db.Close()

	store := sessionstore.New(db, settings.DatabaseOperationTimeout(), &settings)
	client := ingresspb.NewSamplerJournalRetentionClient(conn)
	if command == "reclaim-journal" {
		options.ExpectedFloor = uint64(floor)
		result, err := store.ReclaimJournalPrefix(ctx, client, *session, destination, options)
		if err != nil {
			return err
		}
		slog.InfoContext(ctx, "sampler journal reclamation page",
			"session_id", *session, "destination", destination, "after", floor, "through", result.Through,
			"rows", result.Rows, "blocks", result.Blocks, "encoded_bytes", result.EncodedBytes, "stopped", result.Stopped)
		return nil
	}
	result, err := store.ProtectJournalPrefix(ctx, client, *session, destination, options.JournalProtectionOptions)
	slog.InfoContext(ctx, "sampler journal protection page",
		"session_id", *session, "destination", destination, "store_id", result.StoreID,
		"after", result.After, "requested", result.Requested, "verified_through", result.VerifiedThrough,
		"completed_checkpoint", result.Checkpoint, "stopped", result.Stopped)
	return err
}
