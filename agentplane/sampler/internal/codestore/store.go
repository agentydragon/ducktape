// Package codestore gives the Code Mode supervisor access to its shared PostgreSQL rows.
package codestore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

// Store only reads and writes Code Mode tables.
type Store struct {
	db *sql.DB
	q  *sqlcdb.Queries
}

func New(db *sql.DB) *Store {
	return &Store{db: db, q: sqlcdb.New(db)}
}

var cellLeases = lease.Table{
	Name: "code_mode_cell", Key: []string{"session_id", "cell_id"}, Holder: "lease_holder", Until: "lease_until",
}

// Cell is a claim on one cell. Only its holder can write supervisor events or saved values on its behalf.
type Cell struct {
	SessionID string
	ID        string
	Start     *codemodepb.CellStart
	Tools     json.RawMessage
	lease     lease.Lease
}

// Claim scans up to scanLimit Sessions with pending cells, preferring the oldest
// starts. It returns nil when no cell is available. The caller holds a local
// supervisor slot before calling Claim.
func (s *Store) Claim(ctx context.Context, incarnation uuid.UUID, maxLive int64, scanLimit int32, duration time.Duration) (*Cell, error) {
	if incarnation == uuid.Nil || maxLive <= 0 || scanLimit <= 0 || duration <= 0 {
		return nil, errors.New("Code Mode claim requires an incarnation and positive limits")
	}
	sessions, err := s.q.CodeModePendingSessions(ctx, maxLive, scanLimit)
	if err != nil {
		return nil, err
	}
	for _, session := range sessions {
		cell, err := s.claimSession(ctx, session, incarnation, maxLive, duration)
		if cell != nil || err != nil {
			return cell, err
		}
	}
	return nil, nil
}

func (s *Store) claimSession(ctx context.Context, session string, incarnation uuid.UUID, maxLive int64, duration time.Duration) (*Cell, error) {
	var cell *Cell
	err := postgres.NamedTransaction(ctx, s.db, sql.TxOptions{}, "code_mode.claim", func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		locked, err := q.TryLockCodeModeSession(ctx, session)
		if err != nil || !locked {
			return err
		}
		active, err := q.CodeModeLiveCells(ctx, session)
		if err != nil || active >= maxLive {
			return err
		}
		row, err := q.NextPendingCodeModeCell(ctx, session)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := q.MarkCodeModeCellClaimed(ctx, session, row.CellID, incarnation.String()); err != nil {
			return err
		}
		claim, err := cellLeases.Acquire(ctx, tx, []any{session, row.CellID}, duration)
		if err != nil {
			return err
		}
		start := new(codemodepb.CellStart)
		if err := proto.Unmarshal(row.StartProto, start); err != nil {
			return fmt.Errorf("decode Code Mode cell start: %w", err)
		}
		cell = &Cell{SessionID: session, ID: row.CellID, Start: start, Tools: row.Tools, lease: claim}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return cell, nil
}

// Renew keeps the cell lease live. It fails if the lease already expired.
func (s *Store) Renew(ctx context.Context, cell *Cell, duration time.Duration) error {
	return postgres.NamedTransaction(ctx, s.db, sql.TxOptions{}, "code_mode.renew", func(tx *sql.Tx) error {
		_, err := cellLeases.Renew(ctx, tx, cell.lease, duration)
		return err
	})
}
