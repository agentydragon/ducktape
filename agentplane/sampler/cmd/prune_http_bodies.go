package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"time"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/httpbody/maintenance"
	"github.com/agentydragon/ducktape/agentplane/httpbody/maintenance/progress"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/sampler/historyexport"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
)

func runPruneHTTPBodies(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("prune-http-bodies", flag.ContinueOnError)
	session := flags.String("session", "", "scan a sampler Session by ID")
	all := flags.Bool("all", false, "scan all retained sampler Sessions")
	config := flags.String("config", os.Getenv(samplerConfigEnv), "sampler JSON settings path")
	apply := flags.Bool("apply", false, "prune inline bodies verified in History")
	dryRun := flags.Bool("dry-run", false, "preview without writing (local checkpoint unless a legacy writer is pinned)")
	var writer *identitypb.ServiceAccountIdentity
	flags.Func("legacy-sampler-writer", "compare one Session with the History primary for a former ServiceAccount namespace/name/uid", func(value string) error {
		var err error
		writer, err = maintenance.ParseLegacySamplerWriter(value)
		return err
	})
	var guard maintenance.Guard
	guard.Flags(flags)
	options := sessionstore.HTTPBodyPruneOptions{BeforeBatch: guard.BeforeBatch}
	flags.DurationVar(&options.LockBudget.Wait, "lock-wait", sessionstore.DefaultJournalLockWait, "PostgreSQL lock acquisition timeout per batch")
	flags.DurationVar(&options.LockBudget.Hold, "lock-hold", sessionstore.DefaultJournalLockHold, "maximum time to hold the Session lock per batch")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *all == (*session != "") || *apply == *dryRun {
		return errors.New("select exactly one of --session ID / --all and --dry-run / --apply")
	}
	if writer != nil && (*all || !canonicaluuid.Valid(*session)) {
		return errors.New("--legacy-sampler-writer requires --session with one canonical nonzero UUID")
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
	destination := settings.HTTPBodyReleaseTarget()
	if (*apply || writer != nil) && destination == "" {
		return errors.New("--apply and legacy writer comparison require a History target and an http_body_capture that releases bodies (or keep_http_bodies_after_export: false)")
	}
	databaseURL, err := url.Parse(settings.GetDatabaseUrl())
	if err != nil {
		return errors.New("database_url is not a URL")
	}
	query := databaseURL.Query()
	query.Set("application_name", "sampler-http-body-prune")
	databaseURL.RawQuery = query.Encode()
	connectCtx, cancel := context.WithTimeout(ctx, settings.DatabaseOperationTimeout())
	db, err := postgres.Open(connectCtx, databaseURL.String(), 1, 1)
	cancel()
	if err != nil {
		return fmt.Errorf("open sampler database: %s", safeErrorType(err))
	}
	defer db.Close()
	store := sessionstore.New(db, settings.DatabaseOperationTimeout(), &settings)
	options.Apply = *apply
	prune := store.PruneLegacyHTTPBodies
	basis := "checkpoint_estimate"
	if writer != nil {
		basis = "legacy_writer_comparison"
		connectCtx, cancel := context.WithTimeout(ctx, settings.DatabaseOperationTimeout())
		historyDB, err := openAuditHistoryDB(connectCtx)
		cancel()
		if err != nil {
			return err
		}
		defer historyDB.Close()
		prune = func(ctx context.Context, id string, options sessionstore.HTTPBodyPruneOptions) (sessionstore.HTTPBodyPruneResult, error) {
			return store.PruneLegacyWriterHTTPBodies(ctx, historyDB, id, writer, options)
		}
	} else if *apply {
		basis = "live_handoff"
		probe, err := historyexport.OpenHTTPBodyHandoffProbe(destination, peertls.ClientTLSFromConfig(settings.GetHistoryTls()), settings.HistoryExportTimeout())
		if err != nil {
			return err
		}
		defer probe.Close()
		options.ConfirmHandoff = func(ctx context.Context, id string) (uint64, error) {
			return probe.Cursor(ctx, store, id)
		}
	}
	run := func(id string) error {
		result, err := prune(ctx, id, options)
		level := slog.InfoContext
		if err != nil || result.PendingFragments > 0 || result.OversizedSources > 0 || result.UnfitBlocks > 0 {
			level = slog.WarnContext
		}
		level(ctx, "sampler legacy HTTP body scan", "session_id", id, "basis", basis, "destination", destination,
			"opening_cursor", result.OpeningCursor, "reclaimed_through", result.ReclaimedThrough, "through", result.Through, "scanned_events", result.ScannedEvents,
			"eligible_fragments", result.PrunedFragments, "pending_fragments", result.PendingFragments, "oversized_sources", result.OversizedSources, "unfit_blocks", result.UnfitBlocks,
			"eligible_body_bytes", result.OriginalBodyBytes, "pending_body_bytes", result.PendingBodyBytes,
			"changed_blocks", result.ChangedBlocks, "changed_ordinary_rows", result.ChangedOrdinaryRows,
			"source_bytes", result.SourceBytes, "replacement_bytes", result.ReplacementBytes,
			"payload_bytes_saved", result.SourceBytes-result.ReplacementBytes, "error", err)
		return err
	}
	if !*all {
		return run(*session)
	}
	units, err := store.HTTPBodyPruneWorkEstimate(ctx)
	if err != nil {
		slog.WarnContext(ctx, "could not estimate sampler HTTP body scan work", "error", err)
	}
	scan := progress.Start(ctx, "central-sampler", *apply, units)
	defer scan.Close(ctx)
	options.OnProgress = func(events uint64, scannedBytes, savedBytes int64) {
		scan.Advance(0, events, scannedBytes, savedBytes)
	}
	var scanned, failures int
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
			scanned++
			if err := run(id); err != nil {
				failures++
				scan.FinishSession(progress.SessionFailed)
			} else {
				scan.FinishSession(progress.SessionScanned)
			}
		}
		after = ids[len(ids)-1]
	}
	slog.InfoContext(ctx, "sampler legacy HTTP body scan complete", "basis", basis, "sessions", scanned, "failed_sessions", failures)
	if failures != 0 {
		return fmt.Errorf("%d sampler Sessions had scan errors, see the affected Session IDs in the scan log", failures)
	}
	return nil
}
