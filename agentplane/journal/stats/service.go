// Package stats reports journal storage from PostgreSQL's own statistics, without reading the blocks.
package stats

import (
	"context"
	"database/sql"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	pb "github.com/agentydragon/ducktape/agentplane/journal/stats/journalstatspb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Only service-owned table names can enter the query.
func Sampler(db *sql.DB) *service { return newService(db, "sampler_session", "sampler_event_block") }

func History(db *sql.DB) *service { return newService(db, "session_history", "session_event_block") }

type service struct {
	pb.UnimplementedJournalStatsServiceServer
	db    *sql.DB
	query string
}

func newService(db *sql.DB, sessions, blocks string) *service {
	return &service{db: db, query: `SELECT statement_timestamp(), (SELECT count(*) FROM ` + sessions + `),
 n_live_tup, pg_total_relation_size(relid)
 FROM pg_stat_user_tables WHERE relid = '` + blocks + `'::regclass`}
}

func (s *service) Measure(ctx context.Context, _ *pb.MeasureRequest) (*pb.MeasureResponse, error) {
	rule, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		return nil, err
	}
	ctx, err = rule.AdmitContext(ctx, 0)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var at time.Time
	m := new(pb.JournalStats)
	if err := s.db.QueryRowContext(ctx, s.query).Scan(&at, &m.Sessions, &m.EstimatedBlocks, &m.DiskBytes); err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "measure journal storage", err)
	}
	m.MeasuredAt = timestamppb.New(at)
	return &pb.MeasureResponse{Stats: m}, nil
}
