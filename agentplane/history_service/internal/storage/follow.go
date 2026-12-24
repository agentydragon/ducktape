package storage

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/history_service/internal/sqlcdb"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

const (
	FollowEntriesLimit     = 128
	FollowSettlementsLimit = 128
	FollowBytesLimit       = 1 << 20
)

// ErrOutOfRange means a resume cursor is beyond the Session's committed prefix.
var ErrOutOfRange = errors.New("cursor beyond committed history")

// FollowPage covers every cursor after the requested cursor through ThroughCursor, including kinds
// filtered out and entries accounted for by settlement/removal metadata. LastCursor is the committed
// tail in the same snapshot, so equality with ThroughCursor means this page caught up.
type FollowPage struct {
	Entries []*eventlogpb.EventEntry
	// The bodies of Entries the view's budgets cut.
	Cuts          []*historypb.BodyCut
	Settlements   []*historypb.SettledDeltas
	ThroughCursor uint64
	LastCursor    uint64
}

func validEventKind(kind historypb.EventKind) bool {
	_, exists := historypb.EventKind_name[int32(kind)]
	return kind != historypb.EventKind_EVENT_KIND_UNSPECIFIED && exists
}

// ResolveFollowStart resolves the start into an exclusive resume cursor. Tail is resolved against one
// committed snapshot, so subsequent reads include every later commit.
func (s *Store) ResolveFollowStart(ctx context.Context, sessionID uuid.UUID, request *historypb.FollowSessionRequest) (uint64, error) {
	for _, kind := range request.GetKinds() {
		if !validEventKind(kind) {
			return 0, invalid("event kind")
		}
	}
	if err := validView(request.GetView()); err != nil {
		return 0, err
	}
	switch request.GetStart().(type) {
	case *historypb.FollowSessionRequest_AfterCursor, *historypb.FollowSessionRequest_Tail:
	default:
		return 0, invalid("missing follow start")
	}
	var after uint64
	err := postgres.Transaction(ctx, s.db, postgres.SnapshotOptions(), func(tx *sql.Tx) error {
		last, err := s.visibleLastCursor(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		switch start := request.GetStart().(type) {
		case *historypb.FollowSessionRequest_AfterCursor:
			if start.AfterCursor > last {
				return ErrOutOfRange
			}
			after = start.AfterCursor
		case *historypb.FollowSessionRequest_Tail:
			after = last
		}
		return nil
	})
	return after, err
}

// ReadFollowEntries reads a bounded page and its settlements from one snapshot. Size accounting
// reserves room for the response envelope and each repeated entry's wire header; an oversized
// entry is returned alone. No database transaction is held while the caller sends the page.
//
// The view's skip_superseded_deltas drops deltas whose completion follows them at or before the snapshot's
// committed tail; through cursors still cover them. Its budgets cut the page's bodies and leave out deltas past
// them, so each page must continue from the last one's ThroughCursor. A nil view filters nothing.
func (s *Store) ReadFollowEntries(ctx context.Context, sessionID uuid.UUID, after uint64, kinds []historypb.EventKind, includeSettlements bool, view *FollowView) (FollowPage, error) {
	var page FollowPage
	err := postgres.Transaction(ctx, s.db, postgres.SnapshotOptions(), func(tx *sql.Tx) error {
		var err error
		if page.LastCursor, err = s.visibleLastCursor(ctx, tx, sessionID); err != nil {
			return err
		}
		if after > page.LastCursor {
			return ErrOutOfRange
		}
		for _, kind := range kinds {
			if !validEventKind(kind) {
				return invalid("event kind")
			}
		}
		references, err := eventReferences(ctx, tx, sessionID, after, page.LastCursor, kinds, FollowEntriesLimit+1, false)
		if err != nil {
			return err
		}
		count, size := 0, 32
		for _, reference := range references {
			indexedSize := reference.size
			if count == FollowEntriesLimit || (count > 0 && size+indexedSize+6 > FollowBytesLimit) {
				break
			}
			count++
			size += indexedSize + 6
		}
		if page.Entries, err = loadEntries(ctx, tx, sessionID, references[:count]); err != nil {
			return err
		}
		if err := canonicalizeHTTPBodyEntries(page.Entries); err != nil {
			return err
		}
		if view.skipsSuperseded() {
			if page.Entries, err = newSupersession(tx, sessionID, page.LastCursor).drop(ctx, page.Entries); err != nil {
				return err
			}
		}
		page.ThroughCursor = page.LastCursor
		if count < len(references) {
			page.ThroughCursor = references[count-1].cursor
		}
		if includeSettlements {
			settlements, err := sqlcdb.New(tx).FollowEntries(ctx, sqlcdb.FollowEntriesParams{
				SessionID:     sessionID,
				AfterCursor:   int64(after),
				ThroughCursor: int64(page.ThroughCursor),
				PageSize:      int32(FollowSettlementsLimit + 1),
			})
			if err != nil {
				return err
			}
			var overflowCursor uint64
			for _, followEntriesRow := range settlements {
				completionCursor := uint64(followEntriesRow.CompletionCursor)
				if len(page.Settlements) == FollowSettlementsLimit {
					overflowCursor = completionCursor
					break
				}
				settled := &historypb.SettledDeltas{}
				if err := proto.Unmarshal(followEntriesRow.Payload, settled); err != nil {
					return err
				}
				page.Settlements = append(page.Settlements, settled)
			}

			if overflowCursor != 0 {
				page.ThroughCursor = overflowCursor - 1
				entries := page.Entries[:0]
				for _, entry := range page.Entries {
					if entry.GetCursor() <= page.ThroughCursor {
						entries = append(entries, entry)
					}
				}
				page.Entries = entries
			}
		}
		budget := view.bodyBudget()
		if page.Entries, _, err = budget.apply(ctx, tx, sessionID, page.Entries, len(page.Entries)); err != nil {
			return err
		}
		page.Cuts = budget.takeCuts()
		return nil
	})
	return page, err
}

// FollowView is a view filter applied across one follow stream's consecutive pages.
type FollowView struct {
	filter *historypb.ViewFilter
	budget *viewBudget
}

// NewFollowView applies the view to a stream that starts after the cursor.
func NewFollowView(filter *historypb.ViewFilter, after uint64) *FollowView {
	budget := newBudget(filter)
	budget.startRun(after + 1)
	return &FollowView{filter: filter, budget: budget}
}

// ReadFollowContext reads, from one snapshot, a page of what the stream's view needs from at or before start, its
// first cursor, after after: the followed items' entries after their held cursors, whole, and with window_context
// the window's state and continued items, under the view's budgets. ThroughCursor is start once none remain.
func (s *Store) ReadFollowContext(ctx context.Context, sessionID uuid.UUID, kinds []historypb.EventKind, view *FollowView, after, start uint64) (FollowPage, error) {
	page := FollowPage{ThroughCursor: start}
	if after >= start || (len(view.followed()) == 0 && !view.windowContext()) {
		return page, nil
	}
	request := pageRequest{limit: FollowEntriesLimit, kinds: kinds, view: view.filter}
	err := postgres.Transaction(ctx, s.db, postgres.SnapshotOptions(), func(tx *sql.Tx) error {
		var err error
		if page.LastCursor, err = s.visibleLastCursor(ctx, tx, sessionID); err != nil {
			return err
		}
		if start > page.LastCursor {
			return ErrOutOfRange
		}
		items := itemSelection{}
		for _, item := range view.followed() {
			if cursor := item.GetHeldThroughCursor(); cursor != 0 && cursor < start {
				items[item.GetItemId()] = itemSpan{first: cursor + 1, last: start}
			}
		}
		var state []*eventlogpb.EventEntry
		if view.windowContext() {
			var continued map[string]uint64
			if state, continued, err = windowState(ctx, tx, sessionID, start); err != nil {
				return err
			}
			for itemID, first := range continued {
				if _, held := items[itemID]; !held {
					items[itemID] = itemSpan{first: first, last: start}
				}
			}
		}
		budget := newBudget(view.filter)
		window := cursorWindow{first: start + 1, last: start, kinds: itemKinds, items: items}
		for _, span := range items {
			window.first = min(window.first, span.first)
		}
		window.first = max(window.first, after+1)
		if len(kinds) > 0 {
			window.kinds = slices.DeleteFunc(slices.Clone(itemKinds), func(kind historypb.EventKind) bool { return !slices.Contains(kinds, kind) })
		}
		var entries []*eventlogpb.EventEntry
		more := false
		if window.first <= window.last && len(window.kinds) > 0 {
			budget.startRun(window.first)
			if entries, more, err = windowEntries(ctx, tx, sessionID, window, request, FollowEntriesLimit, budget); err != nil {
				return err
			}
		}
		through := start
		if more {
			through = entries[len(entries)-1].GetCursor()
		}
		// The state entries this page covers join the items' entries in cursor order.
		state = slices.DeleteFunc(state, func(entry *eventlogpb.EventEntry) bool {
			return entry.GetCursor() <= after || entry.GetCursor() > through || !request.requests(entry) ||
				slices.ContainsFunc(entries, func(held *eventlogpb.EventEntry) bool { return held.GetCursor() == entry.GetCursor() })
		})
		if state, _, err = budget.apply(ctx, tx, sessionID, state, len(state)); err != nil {
			return err
		}
		entries = append(entries, state...)
		slices.SortFunc(entries, func(a, b *eventlogpb.EventEntry) int { return compareCursors(a.GetCursor(), b.GetCursor()) })
		size := 32
		for count, entry := range entries {
			if size += proto.Size(entry) + 6; count > 0 && size > FollowBytesLimit {
				entries, through = entries[:count], entries[count-1].GetCursor()
				break
			}
		}
		page.Entries, page.ThroughCursor = entries, through
		page.Cuts = slices.DeleteFunc(budget.takeCuts(), func(cut *historypb.BodyCut) bool { return cut.GetCursor() > through })
		slices.SortFunc(page.Cuts, func(a, b *historypb.BodyCut) int { return compareCursors(a.GetCursor(), b.GetCursor()) })
		return nil
	})
	return page, err
}

func (v *FollowView) followed() []*historypb.FollowedItem {
	if v == nil {
		return nil
	}
	return v.filter.GetFollowItems()
}

func (v *FollowView) windowContext() bool { return v != nil && v.filter.GetWindowContext() }

func (v *FollowView) skipsSuperseded() bool { return v != nil && v.filter.GetSkipSupersededDeltas() }

func (v *FollowView) bodyBudget() *viewBudget {
	if v == nil {
		return nil
	}
	return v.budget
}

// FollowRemovals are the removals a follower has not yet reported. Position is the last one's, or the
// requested position when there are none.
type FollowRemovals struct {
	Ranges   []*historypb.CursorRange
	Position uint64
}

// ReadFollowRemoved returns the removals after position, in position order, up to the first that starts past
// through. Cleanup can remove a range behind the stream's cursor at any time; it gets the next position, so
// a follower finds it without re-reading earlier removals. A removal past through waits, with every later
// one, until the follower has covered its cursors.
func (s *Store) ReadFollowRemoved(ctx context.Context, sessionID uuid.UUID, position, through uint64) (FollowRemovals, error) {
	all, names, uids := s.readScope.Bind()
	rows, err := sqlcdb.New(s.db).FollowRemoved(ctx, sqlcdb.FollowRemovedParams{SessionID: sessionID, Position: int64(position), Unrestricted: all, Names: names, Uids: uids})
	if err != nil {
		return FollowRemovals{}, err
	}

	removals := FollowRemovals{Position: position}
	for _, r := range rows {
		next := uint64(r.Position)
		cursorRange := &historypb.CursorRange{First: uint64(r.FirstCursor), Last: uint64(r.LastCursor)}
		if cursorRange.GetFirst() > through {
			break
		}
		removals.Ranges = append(removals.Ranges, cursorRange)
		removals.Position = next
	}
	return removals, nil
}
