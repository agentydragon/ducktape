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
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemetrics"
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
	InputKey  string
	// InvalidStart is set when the payload could not be decoded. The claim
	// still commits so a bad input cannot block later cells from running.
	InvalidStart bool
	lease        lease.Lease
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
	var waitSeconds float64
	err := s.transaction(ctx, "code_mode.claim", func(tx *sql.Tx) error {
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
		waitSeconds, err = q.MarkCodeModeCellClaimed(ctx, session, row.CellID, incarnation.String())
		if err != nil {
			return err
		}
		claim, err := cellLeases.Acquire(ctx, tx, []any{session, row.CellID}, duration)
		if err != nil {
			return err
		}
		start := new(codemodepb.CellStart)
		decodeErr := proto.Unmarshal(row.StartProto, start)
		cell = &Cell{
			SessionID: session, ID: row.CellID, Start: start, Tools: row.Tools,
			InputKey: row.InputKey, InvalidStart: decodeErr != nil, lease: claim,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if cell != nil {
		codemetrics.ObserveClaimWait(ctx, waitSeconds)
	}
	return cell, nil
}

// Renew keeps the cell lease live. It fails if the lease already expired.
func (s *Store) Renew(ctx context.Context, cell *Cell, duration time.Duration) error {
	return s.transaction(ctx, "code_mode.renew", func(tx *sql.Tx) error {
		_, err := cellLeases.Renew(ctx, tx, cell.lease, duration)
		return err
	})
}

// CancelRequested reads control state only for a cell whose claim is still live.
func (s *Store) CancelRequested(ctx context.Context, cell *Cell) (bool, error) {
	var requested bool
	err := s.transaction(ctx, "code_mode.cancel_requested", func(tx *sql.Tx) error {
		return cellLeases.FenceRow(ctx, tx, cell.lease, "cancel_requested").Scan(&requested)
	})
	return requested, err
}

// ReadCallResult returns nil while the Sampler has not answered the call.
func (s *Store) ReadCallResult(ctx context.Context, cell *Cell, seq int64) (*codemodepb.CallResult, error) {
	var result *codemodepb.CallResult
	err := s.transaction(ctx, "code_mode.read_call_result", func(tx *sql.Tx) error {
		if err := cellLeases.Fence(ctx, tx, cell.lease); err != nil {
			return err
		}
		payload, err := s.q.WithTx(tx).ReadCodeModeCallResult(ctx, cell.SessionID, cell.ID, seq)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		result = new(codemodepb.CallResult)
		if err := proto.Unmarshal(payload, result); err != nil {
			return fmt.Errorf("decode Code Mode call result: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Store) transaction(ctx context.Context, operation string, f func(*sql.Tx) error) error {
	start := time.Now()
	err := postgres.NamedTransaction(ctx, s.db, sql.TxOptions{}, operation, f)
	codemetrics.Transaction(ctx, operation, start, err)
	return err
}
