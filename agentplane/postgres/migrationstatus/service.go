// Package migrationstatus serves MigrationService for one database: its Goose schema version and its background
// migrations.
package migrationstatus

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/postgres/background/backgroundconfig"
	pb "github.com/agentydragon/ducktape/agentplane/postgres/migrationstatus/migrationspb"
	"github.com/pressly/goose/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type Service struct {
	pb.UnimplementedMigrationServiceServer
	db             *sql.DB
	schema         *goose.Provider
	set            background.Set
	maxRetainedWAL int64
	interval       time.Duration
	stop           <-chan struct{}
}

// New serves the status of schema and set on db, with the pause limit and reread interval of the service's
// background migration settings. Watches end when stop closes, so they do not hold up a drain.
func New(db *sql.DB, schema *goose.Provider, set background.Set, settings *backgroundconfig.Runner, stop <-chan struct{}) *Service {
	return &Service{
		db: db, schema: schema, set: set,
		maxRetainedWAL: settings.GetMaxRetainedWalBytes(), interval: settings.GetStatusInterval().AsDuration(),
		stop: stop,
	}
}

func (s *Service) WatchMigrations(_ *pb.WatchMigrationsRequest, stream grpc.ServerStreamingServer[pb.WatchMigrationsResponse]) error {
	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()
	// A read may be waiting for a connection or a table lock when drain starts.
	go func() {
		select {
		case <-s.stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	endError := func() error {
		if err := stream.Context().Err(); err != nil {
			return err
		}
		return status.Error(codes.Unavailable, "the service is shutting down")
	}
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	var sent *pb.WatchMigrationsResponse
	for {
		next, err := s.read(ctx)
		if ctx.Err() != nil {
			return endError()
		}
		if err != nil {
			slog.WarnContext(ctx, "Read migration status", "err", err)
			return status.Error(codes.Unavailable, "migration status unavailable")
		}
		if !proto.Equal(sent, next) {
			if err := stream.Send(next); err != nil {
				return err
			}
			sent = next
		}
		select {
		case <-ctx.Done():
			return endError()
		case <-ticker.C:
		}
	}
}

func (s *Service) read(ctx context.Context) (*pb.WatchMigrationsResponse, error) {
	applied, known, err := s.schema.GetVersions(ctx)
	if err != nil {
		return nil, fmt.Errorf("read schema versions: %w", err)
	}
	current, err := s.set.Status(ctx, s.db, s.maxRetainedWAL)
	if err != nil {
		return nil, fmt.Errorf("read background migrations: %w", err)
	}
	out := &pb.WatchMigrationsResponse{SchemaVersion: applied, KnownSchemaVersion: known}
	switch p := current.Pause; {
	case p == nil:
	case len(p.LosingSlots) > 0:
		out.Pause = &pb.BackgroundPause{Reason: &pb.BackgroundPause_LosingSlots_{
			LosingSlots: &pb.BackgroundPause_LosingSlots{SlotNames: p.LosingSlots},
		}}
	default:
		out.Pause = &pb.BackgroundPause{Reason: &pb.BackgroundPause_RetainedWal_{
			RetainedWal: &pb.BackgroundPause_RetainedWal{RetainedBytes: p.RetainedWAL, LimitBytes: s.maxRetainedWAL},
		}}
	}
	for _, m := range current.Migrations {
		migration := &pb.BackgroundMigration{
			Name: m.Name, Pass: m.Pass, RowsDone: m.RowsDone, UnknownToReplica: m.UnknownToReplica,
		}
		if m.Cursor != nil {
			migration.Cursor = proto.String(string(m.Cursor))
		}
		switch state := m.State.(type) {
		case background.Waiting:
			migration.State = &pb.BackgroundMigration_Waiting_{Waiting: &pb.BackgroundMigration_Waiting{}}
		case background.Running:
			migration.State = &pb.BackgroundMigration_Running_{Running: &pb.BackgroundMigration_Running{}}
		case background.Failing:
			migration.State = &pb.BackgroundMigration_Failing_{Failing: &pb.BackgroundMigration_Failing{Error: state.Error}}
		case background.Finished:
			migration.State = &pb.BackgroundMigration_Finished_{
				Finished: &pb.BackgroundMigration_Finished{FinishedAt: timestamppb.New(state.At)},
			}
		default:
			return nil, fmt.Errorf("background migration %q has an unknown state %T", m.Name, state)
		}
		out.BackgroundMigrations = append(out.BackgroundMigrations, migration)
	}
	return out, nil
}
