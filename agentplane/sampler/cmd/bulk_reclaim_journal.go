package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"

	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/httpbody/maintenance"
	"github.com/agentydragon/ducktape/agentplane/httpbody/maintenance/progress"
	"github.com/agentydragon/ducktape/agentplane/journalmaintenance"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/sampler/historyexport"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
)

func runBulkReclaimJournal(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("bulk-reclaim-journal", flag.ContinueOnError)
	config := flags.String("config", os.Getenv(samplerConfigEnv), "Sampler JSON settings path")
	apply := flags.Bool("apply", false, "protect and reclaim only the reviewed ranges")
	dryRun := flags.Bool("dry-run", false, "compare Sampler with History without writing")
	var scope journalmaintenance.Scope
	scope.Flags(flags)
	var guard maintenance.Guard
	guard.Flags(flags)
	o := sessionstore.JournalBulkOptions{BeforeBatch: guard.BeforeBatch}
	o.MaxEntries = sessionstore.MaxJournalProtectionEntries
	flags.Uint64Var(&o.RecentTail, "recent-tail", journalmaintenance.MinRecentTail, "minimum number of newest entries to retain per Session")
	flags.DurationVar(&o.LockBudget.Wait, "lock-wait", sessionstore.DefaultJournalLockWait, "PostgreSQL lock acquisition timeout")
	flags.DurationVar(&o.LockBudget.Hold, "lock-hold", sessionstore.DefaultJournalLockHold, "maximum time to hold the Session lock")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *apply == *dryRun {
		return errors.New("select exactly one of --dry-run and --apply without positional arguments")
	}
	if err := scope.Validate(*apply, o.RecentTail); err != nil {
		return err
	}
	if err := guard.Validate(*apply); err != nil {
		return err
	}
	if err := o.Validate(); err != nil {
		return err
	}
	settings, err := samplersettings.LoadSettings(*config)
	if err != nil {
		return fmt.Errorf("load sampler settings: %w", err)
	}
	o.Destination = settings.GetHistoryTarget()
	if o.Destination == "" {
		return errors.New("sampler settings must name history_target")
	}
	url, err := auditDatabaseURL(settings.GetDatabaseUrl(), "sampler-bulk-reclaim-journal")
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
	slog.InfoContext(ctx, "sampler journal scan started", "apply", *apply, "destination", o.Destination, "recent_tail", o.RecentTail)
	if *dryRun {
		connectCtx, cancel := context.WithTimeout(ctx, settings.DatabaseOperationTimeout())
		historyDB, err := openAuditHistoryDB(connectCtx)
		cancel()
		if err != nil {
			return err
		}
		defer historyDB.Close()
		return previewJournals(ctx, store, historyDB, scope, o)
	}
	conn, err := historyexport.OpenJournalMaintenanceConn(o.Destination, settings.GetHistoryTokenFile(), peertls.ClientTLSFromConfig(settings.GetHistoryTls()), settings.HistoryExportTimeout())
	if err != nil {
		return err
	}
	defer conn.Close()
	return reclaimJournals(ctx, store, ingresspb.NewSamplerJournalRetentionClient(conn), scope.Ranges, o)
}

func previewJournals(ctx context.Context, store *sessionstore.Store, historyDB *sql.DB, scope journalmaintenance.Scope, o sessionstore.JournalBulkOptions) error {
	total := uint64(len(scope.Sessions))
	if scope.All {
		var err error
		total, err = store.JournalSessionCount(ctx)
		if err != nil {
			return err
		}
	}
	scan := progress.StartJournal(ctx, false, total)
	defer scan.Close(ctx)
	o.OnProgress = func(_ uint64, sourceBytes, _ int64) { scan.Advance(0, 0, sourceBytes, 0) }
	ids := scope.Sessions
	var after string
	for {
		if scope.All {
			var err error
			ids, err = store.ListJournalSessions(ctx, after, 100)
			if err != nil {
				return err
			}
		}
		for _, id := range ids {
			result, err := store.PreviewJournalPrefix(ctx, historyDB, id, o)
			if err != nil {
				scan.FinishSession(progress.SessionFailed)
				return fmt.Errorf("preview Session %s: %w", id, err)
			}
			var candidate string
			if result.ExactMatchedEntries > 0 {
				candidate = fmt.Sprintf("%s:%d:%d", id, result.ReclaimedThrough, result.ExactMatchedThrough)
				scan.Advance(0, 0, 0, result.ExactMatchedEncodedBytes)
				scan.FinishSession(progress.SessionScanned)
			} else {
				scan.FinishSession(progress.SessionSkipped)
			}
			slog.InfoContext(ctx, "sampler journal preview", "session_id", id, "range", candidate,
				"cursor", result.Cursor, "reclaimed_through", result.ReclaimedThrough, "checkpoint", result.Checkpoint,
				"recent_tail_entries", result.RecentTailEntries, "export_lag_entries", result.ExportLagEntries,
				"quiescence_reasons", result.QuiescenceReasons, "blocker", result.Blocker, "blocked_at", result.BlockedAt,
				"candidate_entries", result.ExactMatchedEntries, "candidate_rows", result.ExactMatchedRows-result.ExactMatchedBlocks,
				"candidate_blocks", result.ExactMatchedBlocks, "candidate_encoded_bytes", result.ExactMatchedEncodedBytes)
		}
		if !scope.All || len(ids) == 0 {
			return nil
		}
		after = ids[len(ids)-1]
	}
}

func reclaimJournals(ctx context.Context, store *sessionstore.Store, client ingresspb.SamplerJournalRetentionClient, ranges []journalmaintenance.Range, o sessionstore.JournalBulkOptions) error {
	total := uint64(len(ranges))
	for _, r := range ranges {
		total += r.Through - r.After
	}
	scan := progress.StartJournal(ctx, true, total)
	defer scan.Close(ctx)
	o.OnProgress = func(entries uint64, sourceBytes, removed int64) { scan.Advance(0, entries, sourceBytes, removed) }
	for _, r := range ranges {
		got, err := store.ReclaimJournalRange(ctx, client, r.SessionID, r.After, r.Through, o)
		slog.InfoContext(ctx, "sampler journal range", "session_id", r.SessionID,
			"after", r.After, "requested_through", r.Through, "confirmed_through", got.Through,
			"removed_entries", got.Through-r.After, "removed_rows", got.Rows, "removed_blocks", got.Blocks,
			"removed_encoded_bytes", got.EncodedBytes, "error", err)
		if err != nil {
			scan.FinishSession(progress.SessionFailed)
			return fmt.Errorf("reclaim Session %s, preview again before retrying: %w", r.SessionID, err)
		}
		scan.FinishSession(progress.SessionScanned)
	}
	return nil
}
