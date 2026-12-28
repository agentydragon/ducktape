package storage

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"slices"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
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
			starts, err := kindEntries(ctx, s.options.BlockReadLimits, tx, sessionID, 0, upper, historypb.EventKind_EVENT_KIND_TURN_STARTED, turnScanPage, true)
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
		if err := completeTurns(ctx, s.options.BlockReadLimits, tx, sessionID, turns, end); err != nil {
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
func completeTurns(ctx context.Context, readLimits blockReadLimits, tx *sql.Tx, sessionID uuid.UUID, turns []*historypb.SessionTurn, end uint64) error {
	pending := make(map[string][]*historypb.SessionTurn, len(turns))
	for _, turn := range turns {
		pending[turn.GetTurnId()] = append(pending[turn.GetTurnId()], turn)
	}
	after := turns[len(turns)-1].GetFirstCursor()
	for after < end {
		completions, err := kindEntries(ctx, readLimits, tx, sessionID, after, end, historypb.EventKind_EVENT_KIND_TURN_COMPLETED, turnScanPage, false)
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
func kindEntries(ctx context.Context, readLimits blockReadLimits, tx *sql.Tx, sessionID uuid.UUID, after, through uint64, kind historypb.EventKind, limit int, reverse bool) ([]*eventlogpb.EventEntry, error) {
	references, err := eventReferences(ctx, tx, sessionID, after, through, []historypb.EventKind{kind}, limit, reverse)
	if err != nil {
		return nil, err
	}
	return loadEntries(ctx, readLimits, tx, sessionID, references)
}

// scanBack visits a kind's entries at or below upper, newest first, while visit returns true.
func scanBack(ctx context.Context, readLimits blockReadLimits, tx *sql.Tx, sessionID uuid.UUID, kind historypb.EventKind, upper uint64, visit func(*eventlogpb.EventEntry) bool) error {
	for upper > 0 {
		page, err := kindEntries(ctx, readLimits, tx, sessionID, 0, upper, kind, turnScanPage, true)
		if err != nil {
			return err
		}
		for _, entry := range page {
			if !visit(entry) {
				return nil
			}
		}
		if len(page) < turnScanPage {
			return nil
		}
		upper = page[len(page)-1].GetCursor() - 1
	}
	return nil
}

// SelectedTurnsLimit bounds the turns one ReadSessionEvents page selects.
const SelectedTurnsLimit = 20

// confirmedInputScan bounds the confirmed inputs looked at before a selected turn's TurnStarted.
const confirmedInputScan = 32

// turnWindows resolves turn IDs into ascending, disjoint cursor windows: each turn's range as ListTurns reports it,
// widened to the earliest confirmed input naming the turn after the previous TurnStarted.
func turnWindows(ctx context.Context, readLimits blockReadLimits, tx *sql.Tx, sessionID uuid.UUID, last uint64, turnIDs []string) ([]cursorWindow, error) {
	if len(turnIDs) == 0 || len(turnIDs) > SelectedTurnsLimit {
		return nil, invalid("turn selection")
	}
	wanted := make(map[string]*historypb.SessionTurn, len(turnIDs))
	for _, id := range turnIDs {
		wanted[id] = nil
	}
	// Every TurnStarted from the tail back to the oldest selected turn, newest first.
	var starts []*eventlogpb.EventEntry
	missing := len(wanted)
	err := scanBack(ctx, readLimits, tx, sessionID, historypb.EventKind_EVENT_KIND_TURN_STARTED, last, func(entry *eventlogpb.EventEntry) bool {
		starts = append(starts, entry)
		id := entry.GetEvent().GetTurnStarted().GetTurnId()
		if turn, selected := wanted[id]; selected && turn == nil {
			wanted[id] = &historypb.SessionTurn{TurnId: id, FirstCursor: entry.GetCursor()}
			missing--
		}
		return missing > 0
	})
	if err != nil {
		return nil, err
	}
	if missing > 0 {
		return nil, fmt.Errorf("%w: turn", ErrNotFound)
	}
	turns := make([]*historypb.SessionTurn, 0, len(wanted))
	for _, turn := range wanted {
		turns = append(turns, turn)
	}
	slices.SortFunc(turns, func(a, b *historypb.SessionTurn) int { return cmp.Compare(b.GetFirstCursor(), a.GetFirstCursor()) })
	if err := completeTurns(ctx, readLimits, tx, sessionID, turns, last); err != nil {
		return nil, err
	}
	windows := make([]cursorWindow, 0, len(turns))
	for _, turn := range turns {
		window := cursorWindow{first: turn.GetFirstCursor(), last: last}
		// starts is newest first: the next newer TurnStarted ends a turn without a completion, and the next older
		// one bounds its confirmed inputs.
		var previous uint64
		for _, start := range starts {
			switch cursor := start.GetCursor(); {
			case cursor > turn.GetFirstCursor() && turn.CompletedCursor == nil:
				window.last = cursor - 1
			case cursor < turn.GetFirstCursor() && previous == 0:
				previous = cursor
			}
		}
		if turn.CompletedCursor != nil {
			window.last = turn.GetCompletedCursor()
		}
		if previous == 0 {
			older, err := kindEntries(ctx, readLimits, tx, sessionID, 0, turn.GetFirstCursor()-1, historypb.EventKind_EVENT_KIND_TURN_STARTED, 1, true)
			if err != nil {
				return nil, err
			}
			if len(older) > 0 {
				previous = older[0].GetCursor()
			}
		}
		inputs, err := kindEntries(ctx, readLimits, tx, sessionID, previous, turn.GetFirstCursor()-1, historypb.EventKind_EVENT_KIND_HARNESS_USER_MESSAGE_CONFIRMED, confirmedInputScan, true)
		if err != nil {
			return nil, err
		}
		for _, input := range inputs {
			if input.GetEvent().GetHarnessUserMessageConfirmed().GetTurnId() == turn.GetTurnId() {
				window.first = input.GetCursor()
			}
		}
		windows = append(windows, window)
	}
	slices.SortFunc(windows, func(a, b cursorWindow) int { return cmp.Compare(a.first, b.first) })
	merged := windows[:1]
	for _, window := range windows[1:] {
		if top := &merged[len(merged)-1]; window.first <= top.last+1 {
			top.last = max(top.last, window.last)
			continue
		}
		merged = append(merged, window)
	}
	return merged, nil
}
