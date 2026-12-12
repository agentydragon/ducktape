package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/agentydragon/ducktape/agentplane/app/internal/migrations"
	"github.com/agentydragon/ducktape/agentplane/app/internal/server"
	"github.com/agentydragon/ducktape/agentplane/app/internal/settings"
	dbmigrate "github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/go-logr/logr"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

func main() {
	configureLogLevels(nil)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if handled, err := dbmigrate.RunOnly(ctx, os.Args[1:], "AGENTPLANE_DATABASE_URL", migrations.Up); handled {
		if err != nil {
			slog.Error("migrate Agentplane app database", "error", err)
			os.Exit(1)
		}
		return
	}
	archiveMigration := len(os.Args) >= 2 && (os.Args[1] == "--plan-archive-migration" || os.Args[1] == "--apply-archive-migration" || os.Args[1] == "--close-legacy-archived-sessions")
	var reviewedAbsentCentral string
	if archiveMigration && len(os.Args) == 3 && os.Args[1] != "--close-legacy-archived-sessions" {
		const prefix = "--reviewed-absent-central-session="
		if strings.HasPrefix(os.Args[2], prefix) {
			reviewedAbsentCentral = strings.TrimPrefix(os.Args[2], prefix)
			archiveMigration = reviewedAbsentCentral != ""
		} else {
			archiveMigration = false
		}
	} else if len(os.Args) != 2 {
		archiveMigration = false
	}
	if len(os.Args) != 1 && !archiveMigration {
		slog.Error("invalid Agentplane app command line", "error", "expected --migrate-only, --plan-archive-migration or --apply-archive-migration with optional --reviewed-absent-central-session=UUID, or --close-legacy-archived-sessions")
		os.Exit(1)
	}
	config, err := settings.Load()
	if err != nil {
		slog.Error("invalid Agentplane app configuration", "error", err)
		os.Exit(1)
	}
	configureLogLevels(config.LogLevels)
	if archiveMigration && os.Args[1] == "--close-legacy-archived-sessions" {
		if err := server.RunCloseLegacyArchivedSessions(ctx, config, os.Stdout); err != nil {
			slog.Error("close legacy archived Sessions", "error", err)
			os.Exit(1)
		}
		return
	}
	if archiveMigration {
		if err := server.RunArchiveMigration(ctx, config, os.Args[1] == "--apply-archive-migration", reviewedAbsentCentral, os.Stdout); err != nil {
			slog.Error("archive migration failed", "error", err)
			os.Exit(1)
		}
		return
	}
	if err := server.Run(ctx, config); err != nil && ctx.Err() == nil {
		slog.Error("Agentplane app stopped", "error", err)
		os.Exit(1)
	}
}

func configureLogLevels(levels map[string]string) {
	level := slog.LevelInfo
	if configured, ok := levels["root"]; ok {
		switch strings.ToUpper(configured) {
		case "DEBUG":
			level = slog.LevelDebug
		case "INFO":
			level = slog.LevelInfo
		case "WARNING", "WARN":
			level = slog.LevelWarn
		case "ERROR", "CRITICAL":
			level = slog.LevelError
		default:
		}
	}
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level})))
	log.SetLogger(logr.FromSlogHandler(slog.Default().Handler()))
}
