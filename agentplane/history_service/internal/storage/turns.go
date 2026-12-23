package storage

import (
	"context"
	"database/sql"
	"fmt"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

// SessionTurnsLimit bounds one ListSessionTurns page.
const SessionTurnsLimit = 100

// turnScanPage bounds the TurnStarted and TurnCompleted entries decoded per query.
const turnScanPage = 256

// ListTurns lists the Session's turns newest first from one snapshot. With beforeTurnID it lists the turns that
// started before that turn's TurnStarted.
func (s *Store) ListTurns(ctx context.Context, sessionID uuid.UUID, limit int, beforeTurnID string) (*historypb.ListSessionTurnsResponse, error) {
	if limit < 1 || limit > SessionTurnsLimit {
		return nil, invalid("turn limit")
	}
	response := &historypb.ListSessionTurnsResponse{}
	err := postgres.Transaction(ctx, s.db, postgres.SnapshotOptions(), func(tx *sql.Tx) error {
		last, err := s.visibleLastCursor(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		response.ThroughCursor = last
		// end bounds the newest listed turn when it has no TurnCompleted: the next turn's start, or the tail.
		end := last
		var turns []*historypb.SessionTurn
		found := beforeTurnID == ""
		upper := last
		for len(turns) < limit && upper > 0 {
			starts, err := kindEntries(ctx, tx, sessionID, 0, upper, historypb.EventKind_EVENT_KIND_TURN_STARTED, turnScanPage, true)
			if err != nil {
				return err
			}
			for _, entry := range starts {
				if len(turns) == limit {
					break
				}
				if !found {
					if entry.GetEvent().GetTurnStarted().GetTurnId() == beforeTurnID {
						found = true
						end = entry.GetCursor() - 1
					}
					continue
				}
				turns = append(turns, &historypb.SessionTurn{TurnId: entry.GetEvent().GetTurnStarted().GetTurnId(), FirstCursor: entry.GetCursor()})
			}
			if len(starts) < turnScanPage {
				break
			}
			upper = starts[len(starts)-1].GetCursor() - 1
		}
		if !found {
			return fmt.Errorf("%w: turn %q", ErrNotFound, beforeTurnID)
		}
		if len(turns) == 0 {
			return nil
		}
		if err := completeTurns(ctx, tx, sessionID, turns, end); err != nil {
			return err
		}
		response.Turns = turns
		return countTurnKinds(ctx, tx, sessionID, turns, end)
	})
	if err != nil {
		return nil, err
	}
	return response, nil
}

// completeTurns sets each turn's completion from the first TurnCompleted naming it after its start, searching
// through end.
func completeTurns(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, turns []*historypb.SessionTurn, end uint64) error {
	pending := make(map[string][]*historypb.SessionTurn, len(turns))
	for _, turn := range turns {
		pending[turn.GetTurnId()] = append(pending[turn.GetTurnId()], turn)
	}
	after := turns[len(turns)-1].GetFirstCursor()
	for after < end {
		completions, err := kindEntries(ctx, tx, sessionID, after, end, historypb.EventKind_EVENT_KIND_TURN_COMPLETED, turnScanPage, false)
		if err != nil {
			return err
		}
		for _, entry := range completions {
			completed := entry.GetEvent().GetTurnCompleted()
			waiting := pending[completed.GetTurnId()]
			for i, turn := range waiting {
				if turn.GetFirstCursor() < entry.GetCursor() {
					turn.CompletedCursor = proto.Uint64(entry.GetCursor())
					turn.Status = completed.GetStatus()
					pending[completed.GetTurnId()] = append(waiting[:i:i], waiting[i+1:]...)
					break
				}
			}
		}
		if len(completions) < turnScanPage {
			return nil
		}
		after = completions[len(completions)-1].GetCursor()
	}
	return nil
}

// countTurnKinds counts each turn's entries by kind over its cursor range: through its TurnCompleted, else up to
// the next newer turn's start, else through end.
func countTurnKinds(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, turns []*historypb.SessionTurn, end uint64) error {
	firsts := make([]int64, len(turns))
	lasts := make([]int64, len(turns))
	for i, turn := range turns {
		firsts[i] = int64(turn.GetFirstCursor())
		switch {
		case turn.CompletedCursor != nil:
			lasts[i] = int64(turn.GetCompletedCursor())
		case i > 0:
			lasts[i] = int64(turns[i-1].GetFirstCursor() - 1)
		default:
			lasts[i] = int64(end)
		}
	}
	rows, err := sqlcdb.New(tx).CountKindsInRanges(ctx, sqlcdb.CountKindsInRangesParams{SessionID: sessionID, Firsts: firsts, Lasts: lasts, Kinds: readableKinds})
	if err != nil {
		return err
	}
	// Turns start at distinct cursors.
	counts := make(map[uint64]map[historypb.EventKind]uint64, len(turns))
	for _, row := range rows {
		if row.Kind == 0 {
			// An entry without a known observation.
			continue
		}
		first := uint64(row.FirstCursor)
		if counts[first] == nil {
			counts[first] = map[historypb.EventKind]uint64{}
		}
		counts[first][historypb.EventKind(row.Kind)] += uint64(row.Entries)
	}
	for _, turn := range turns {
		for _, kind := range readableKinds {
			if count := counts[turn.GetFirstCursor()][historypb.EventKind(kind)]; count > 0 {
				turn.Counts = append(turn.Counts, &historypb.KindCount{Kind: historypb.EventKind(kind), Count: count})
			}
		}
	}
	return nil
}

// kindEntries loads up to limit retained entries of one kind in (after, through], newest first when reverse.
func kindEntries(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, after, through uint64, kind historypb.EventKind, limit int, reverse bool) ([]*eventlogpb.EventEntry, error) {
	references, err := eventReferences(ctx, tx, sessionID, after, through, []historypb.EventKind{kind}, limit, reverse)
	if err != nil {
		return nil, err
	}
	return loadEntries(ctx, tx, sessionID, references)
}
