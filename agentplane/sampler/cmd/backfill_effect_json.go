package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
)

func runBackfillEffectJSON(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("backfill-effect-json", flag.ContinueOnError)
	apply := flags.Bool("apply", false, "copy missing legacy payloads; by default only count them")
	batchRows := flags.Int("batch-rows", 100, "maximum rows updated per transaction (1–2000)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *batchRows < 1 || *batchRows > 2000 {
		return errors.New("expected only flags and batch-rows between 1 and 2000")
	}
	databaseURL := os.Getenv(samplerDatabaseURLEnv)
	if databaseURL == "" {
		return fmt.Errorf("%s is required", samplerDatabaseURLEnv)
	}
	connectCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	db, err := postgres.Open(connectCtx, databaseURL, 1, 1)
	cancel()
	if err != nil {
		return fmt.Errorf("open sampler database: %v", safeErrorType(err))
	}
	defer db.Close()
	store := sessionstore.New(db, 30*time.Second, nil)
	var remaining sessionstore.EffectJSONInventory
	if *apply {
		remaining, err = store.BackfillEffectJSON(ctx, *batchRows)
	} else {
		remaining, err = store.InventoryEffectJSON(ctx)
	}
	if err != nil {
		return err
	}
	slog.InfoContext(ctx, "sampler effect JSON inventory", "apply", *apply,
		"missing_intent_control", remaining.MissingIntentControl, "missing_intent_requests", remaining.IntentRequests, "missing_intent_results", remaining.IntentResults,
		"missing_interrupt_results", remaining.InterruptResults, "missing_raw_evidence_markers", remaining.MissingEvidence)
	if *apply && !remaining.Empty() {
		return errors.New("effect JSON backfill incomplete; check for missing evidence, old writers or locked rows before retry")
	}
	return nil
}
