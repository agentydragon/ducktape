package sessionstore

import (
	"context"
	"database/sql"
	"fmt"
	"iter"
	"time"

	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/eventcodec"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
)

const (
	livePartialTargetDivisor = 4
	// Leave larger frames in the ordinary cut stream so related payloads
	// have a wider compression window.
	livePartialMaxFrame = eventcodec.GzipThreshold / 2
)

func readLiveTail(ctx context.Context, db sqlcdb.DBTX, sessionID string, through uint64, remainingBytes, remainingEntries int) ([]packingEntry, error) {
	if through == 0 {
		return nil, nil
	}
	rows, err := sqlcdb.New(db).LiveJournalTail(ctx, sqlcdb.LiveJournalTailParams{
		SessionID: sessionID, Earliest: int64(earliestJournalBlockStart(through)), Through: int64(through),
		MaxEntries: eventblock.MaxEntries, RemainingBytes: int64(remainingBytes), RemainingEntries: int64(remainingEntries),
		MaxBytes: eventblock.MaxStoredBytes, GzipThreshold: eventcodec.GzipThreshold, GzipHeader: []byte(eventcodec.GzipHeader),
	})
	if err != nil {
		return nil, err
	}
	var entries []packingEntry
	for _, row := range rows {
		entries = append(entries, packingEntry{sequence: uint64(row.Sequence), standaloneWire: row.Entry})
	}
	return entries, nil
}

// A zero byte budget disables the small-tail guard when pending rows can
// already seal a full or early block, or their stored lengths do not tell us
// their framed size.
func liveTailByteBudget(profile eventblock.Profile, pending [][]byte) int {
	if len(pending) >= profile.TargetEntries {
		return 0
	}
	remaining := profile.TargetBytes
	canSealPartial := len(pending) >= livePartialEntryTarget(profile)
	for _, wire := range pending {
		if len(wire)+4 >= remaining || eventcodec.IsGzip(wire) {
			return 0
		}
		remaining -= len(wire) + 4
		canSealPartial = canSealPartial && len(wire) <= livePartialMaxFrame
	}
	if canSealPartial {
		return 0
	}
	return remaining
}

func livePartialEntryTarget(profile eventblock.Profile) int {
	return max(8, (profile.TargetEntries+livePartialTargetDivisor-1)/livePartialTargetDivisor)
}

// writeLiveJournalBlocks advances through the last installed block, inserting
// any skipped pending rows before it.
func (s *Store) writeLiveJournalBlocks(ctx context.Context, tx *sql.Tx, session *Session, through uint64, pending [][]byte) (uint64, error) {
	start := time.Now()
	defer func() { samplermetrics.Phase(ctx, "journal_seal", start) }()
	profile := s.eventBlockProfile
	if err := profile.Validate(); err != nil {
		return through, err
	}
	remainingBytes := liveTailByteBudget(profile, pending)
	tail, err := readLiveTail(ctx, tx, session.ID, through, remainingBytes, profile.TargetEntries-len(pending))
	if err != nil || (len(tail) == 0 && remainingBytes > 0) {
		return through, err
	}

	entries := func(yield func(packingEntry) bool) {
		for _, entry := range tail {
			if !yield(entry) {
				return
			}
		}
		for i, wire := range pending {
			if !yield(packingEntry{sequence: through + uint64(i) + 1, standaloneWire: wire}) {
				return
			}
		}
	}
	written := through
	err = s.packLiveJournal(entries, through, session.Cursor, func(source []packingEntry, payload []byte) error {
		stored, comparable := standaloneBytes(source)
		if payload == nil || !comparable || len(payload) >= stored {
			return nil
		}
		first, last := source[0].sequence, source[len(source)-1].sequence
		if first > written+1 {
			if err := insertJournalRows(ctx, tx, session, written, pending[written-through:first-through-1]); err != nil {
				return err
			}
		}
		if err := insertLiveJournalBlock(ctx, s.eventBlockProfile.ReadLimits, tx, session.ID, through, source, payload); err != nil {
			return err
		}
		written = max(written, last)
		return nil
	})
	return written, err
}

// Keep one idle encoder per store. An overlapping flush can allocate its own
// instead of waiting for another transaction's block writes.
func (s *Store) packLiveJournal(entries iter.Seq[packingEntry], persistedThrough, through uint64, emit func([]packingEntry, []byte) error) error {
	packer := s.idleJournalPacker.Swap(nil)
	if packer == nil || packer.Profile() != s.eventBlockProfile {
		var err error
		packer, err = eventblock.NewPacker(s.eventBlockProfile)
		if err != nil {
			return err
		}
	}
	defer s.idleJournalPacker.CompareAndSwap(nil, packer)

	// Hold one bounded page of decoded frames plus the entry crossing the
	// byte limit. Retain the unsealed suffix across pages.
	var page []packingEntry
	framedBytes := 0
	packPage := func() error {
		consumed := 0
		if err := packJournal(page, packer, through, false, func(source []packingEntry, payload []byte) error {
			consumed += len(source)
			return emit(source, payload)
		}); err != nil {
			return err
		}
		n := copy(page, page[consumed:])
		clear(page[n:])
		page = page[:n]
		framedBytes = 0
		for _, entry := range page {
			framedBytes += len(entry.frame) + 4
		}
		return nil
	}
	for entry := range entries {
		var err error
		entry.frame, err = eventcodec.UnpackPackableEntry(entry.standaloneWire)
		if err != nil {
			return fmt.Errorf("unpack live event at cursor %d: %w", entry.sequence, err)
		}
		page = append(page, entry)
		framedBytes += len(entry.frame) + 4
		if len(page) == eventblock.MaxEntries || framedBytes >= eventblock.MaxBytes {
			if err := packPage(); err != nil {
				return err
			}
		}
	}
	if err := packPage(); err != nil || len(page) == 0 {
		return err
	}

	// The remaining page is the contiguous suffix left by the normal cuts.
	// Prior rows can join it, but only new input qualifies it for an early seal.
	firstPending := len(page)
	for firstPending > 0 && page[firstPending-1].sequence > persistedThrough {
		firstPending--
	}
	if len(page)-firstPending < livePartialEntryTarget(packer.Profile()) {
		return nil
	}
	frames := make([][]byte, len(page))
	for i, entry := range page {
		if len(entry.frame) > livePartialMaxFrame {
			return nil
		}
		frames[i] = entry.frame
	}
	payload, err := packer.Encode(frames)
	if err != nil {
		return err
	}
	// The block must pay for itself from the ordinary writes it avoids now.
	pendingStoredBytes, _ := standaloneBytes(page[firstPending:])
	if len(payload)*2 >= pendingStoredBytes {
		return nil
	}
	return emit(page, payload)
}

func insertLiveJournalBlock(ctx context.Context, readLimits blockReadLimits, tx *sql.Tx, sessionID string, through uint64, source []packingEntry, payload []byte) error {
	first, last := source[0].sequence, source[len(source)-1].sequence
	if err := verifyJournalBlock(readLimits, payload, first, last, source); err != nil {
		return err
	}
	q := sqlcdb.New(tx)
	if first > through {
		return q.InsertJournalBlock(ctx, sqlcdb.InsertJournalBlockParams{
			SessionID: sessionID, FirstSequence: int32(first), LastSequence: int32(last), Payload: payload,
		})
	}
	priorLast := min(last, through)
	count, err := q.SealJournalBlock(ctx, sqlcdb.SealJournalBlockParams{
		PriorLast: int64(priorLast), SessionID: sessionID, FirstSequence: int32(first), LastSequence: int32(last), Payload: payload,
	})
	if err != nil {
		return err
	}
	if want := int64(priorLast - first + 1); count != want {
		return fmt.Errorf("deleted %d live journal rows while sealing %d–%d, want %d", count, first, last, want)
	}
	return nil
}
