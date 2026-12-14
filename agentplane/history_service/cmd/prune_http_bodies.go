package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"

	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	"github.com/agentydragon/ducktape/agentplane/httpbody/maintenance"
)

type pruneHTTPBodyOptions struct {
	maintenanceOptions
	guard maintenance.Guard
}

func parsePruneHTTPBodyOptions(args []string) (pruneHTTPBodyOptions, error) {
	var options pruneHTTPBodyOptions
	flags := flag.NewFlagSet("prune-http-bodies", flag.ContinueOnError)
	options.guard.Flags(flags)
	if err := options.parse(flags, args, storage.DefaultRepackLockWait); err != nil {
		return pruneHTTPBodyOptions{}, err
	}
	return options, options.guard.Validate(options.apply)
}

func runPruneHTTPBodies(ctx context.Context, args []string) error {
	options, err := parsePruneHTTPBodyOptions(args)
	if err != nil {
		return err
	}
	config, err := loadConfig()
	if err != nil {
		return err
	}
	if config.Ingress.HTTPBodyRetention == nil || config.Ingress.SamplerServiceActor == "" {
		return errors.New("prune-http-bodies requires ingress.http_body_retention and ingress.sampler_service_actor")
	}
	policy, err := storage.ParseHTTPBodyRetention(*config.Ingress.HTTPBodyRetention)
	if err != nil {
		return err
	}
	packers, err := config.Ingress.packers()
	if err != nil {
		return fmt.Errorf("configure History boundary block packer: %w", err)
	}
	db, err := openDatabaseWithApplicationName(ctx, config.DatabaseURL, 2, "history-http-body-prune")
	if err != nil {
		return err
	}
	defer db.Close()
	history := storage.NewStore(db, storage.Options{
		EventPackers: packers, RepackLockWait: options.lockWait,
		HTTPBodyRetention: &policy, HTTPBodySamplerActor: config.Ingress.SamplerServiceActor,
	})
	result, err := history.PruneLegacyHTTPBodies(ctx, options.session, options.apply, options.guard.BeforeBatch)
	slog.InfoContext(ctx, "History inline HTTP body scan ended", "session_id", options.session, "all_sessions", options.all,
		"apply", options.apply, "after_size_estimated", !options.apply, "result", result)
	return err
}
