package sessionstore

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"sort"

	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/eventcodec"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
)

type JournalOwnerInventory struct {
	Owner             string
	Sessions          int64
	OrdinaryRows      int64
	CurrentBlocks     int64
	UnsupportedRows   int64
	InvalidRows       int64
	UnsupportedBlocks int64
	InvalidBlocks     int64
	ReclaimedEntries  int64
	CoverageGaps      int64
	MissingSequences  int64
	InvalidRanges     int64
}

type JournalClassification string

const (
	journalOrdinary    JournalClassification = "ordinary"
	journalCurrent     JournalClassification = "current"
	journalUnsupported JournalClassification = "unsupported"
	journalInvalid     JournalClassification = "invalid"
	journalGap         JournalClassification = "gap"
)

type JournalInventoryIssue struct {
	Owner, SessionID, Storage string
	Classification            JournalClassification
	First, Last               uint64
	Reason                    string
}

type JournalInventoryResult struct {
	Owners []JournalOwnerInventory
	Issues []JournalInventoryIssue
}

type journalCoverage struct {
	stat         *JournalOwnerInventory
	sessionID    string
	cursor, next uint64
}

// VerifyJournalInventory scans one repeatable-read snapshot of every retained
// Session and journal row. It does not skip based on repack state or skip busy Sessions.
func (s *Store) VerifyJournalInventory(ctx context.Context) (JournalInventoryResult, error) {
	var result JournalInventoryResult
	err := postgres.Transaction(ctx, s.db, postgres.SnapshotOptions(), func(tx *sql.Tx) error {
		owners := make(map[string]*JournalOwnerInventory)
		var coverage *journalCoverage
		if err := sqlcdb.New(tx).EachJournalInventory(ctx, func(row sqlcdb.JournalInventoryRow) error {
			if row.FirstSequence < 0 || row.LastSequence < 0 || row.Floor < 0 {
				return fmt.Errorf("negative journal sequence for %s", row.SessionID)
			}
			owner, sessionID, kind, payload := row.Owner, row.SessionID, row.Kind, row.Payload
			first, last, floor := uint64(row.FirstSequence), uint64(row.LastSequence), uint64(row.Floor)
			if kind == "session" {
				result.finishCoverage(coverage)
				stat := owners[owner]
				if stat == nil {
					stat = &JournalOwnerInventory{Owner: owner}
					owners[owner] = stat
				}
				if floor > last {
					return fmt.Errorf("journal floor %d exceeds tail %d for %s", floor, last, sessionID)
				}
				stat.Sessions++
				stat.ReclaimedEntries += int64(floor)
				coverage = &journalCoverage{stat: stat, sessionID: sessionID, cursor: last, next: floor + 1}
				return nil
			}
			if coverage == nil || coverage.stat.Owner != owner || coverage.sessionID != sessionID {
				return fmt.Errorf("journal inventory lost Session ordering at %q", sessionID)
			}
			result.inspectCoverage(coverage, first, last)
			stat := coverage.stat
			var classification JournalClassification
			var reason, storage string
			switch kind {
			case "row":
				storage = "sampler_event"
				classification, reason = classifyJournalRow(payload, first)
				switch classification {
				case journalOrdinary:
					stat.OrdinaryRows++
				case journalUnsupported:
					stat.UnsupportedRows++
				case journalInvalid:
					stat.InvalidRows++
				}
			case "block":
				storage = "sampler_event_block"
				classification, reason = classifyJournalBlock(s.eventBlockProfile.ReadLimits, payload, first, last)
				switch classification {
				case journalCurrent:
					stat.CurrentBlocks++
				case journalUnsupported:
					stat.UnsupportedBlocks++
				case journalInvalid:
					stat.InvalidBlocks++
				}
			default:
				return fmt.Errorf("unknown journal inventory record kind %q", kind)
			}
			if classification == journalUnsupported || classification == journalInvalid {
				result.Issues = append(result.Issues, JournalInventoryIssue{
					Owner: owner, SessionID: sessionID, Storage: storage,
					Classification: classification, First: first, Last: last, Reason: reason,
				})
			}
			return nil
		}); err != nil {
			return err
		}
		result.finishCoverage(coverage)
		for _, owner := range owners {
			result.Owners = append(result.Owners, *owner)
		}
		sort.Slice(result.Owners, func(i, j int) bool { return result.Owners[i].Owner < result.Owners[j].Owner })
		return nil
	})
	if err != nil {
		return JournalInventoryResult{}, err
	}
	return result, nil
}

func (r *JournalInventoryResult) recordGap(c *journalCoverage, last uint64) {
	c.stat.CoverageGaps++
	c.stat.MissingSequences += int64(last - c.next + 1)
	r.Issues = append(r.Issues, JournalInventoryIssue{
		Owner: c.stat.Owner, SessionID: c.sessionID, Storage: "coverage", Classification: journalGap,
		First: c.next, Last: last, Reason: "journal cursor range has no stored event",
	})
}

func (r *JournalInventoryResult) finishCoverage(c *journalCoverage) {
	if c != nil && c.next <= c.cursor {
		r.recordGap(c, c.cursor)
	}
}

func (r *JournalInventoryResult) inspectCoverage(c *journalCoverage, first, last uint64) {
	if first > c.next && first <= c.cursor {
		r.recordGap(c, first-1)
	}
	invalid := func(reason string) {
		c.stat.InvalidRanges++
		r.Issues = append(r.Issues, JournalInventoryIssue{
			Owner: c.stat.Owner, SessionID: c.sessionID, Storage: "journal coverage",
			Classification: journalInvalid, First: first, Last: last, Reason: reason,
		})
	}
	if first < c.next {
		invalid("stored cursor range overlaps prior storage")
	}
	if last > c.cursor {
		invalid("stored cursor range extends past the Session cursor")
	}
	c.next = max(c.next, last+1)
}

func blockPayloadInEventRow(payload []byte) bool {
	return eventblock.IsBlock(payload) || bytes.HasPrefix(payload, []byte{0x28, 0xb5, 0x2f, 0xfd})
}

func classifyJournalRow(payload []byte, sequence uint64) (JournalClassification, string) {
	if blockPayloadInEventRow(payload) {
		return journalUnsupported, "block-compressed payload stored in a standalone event row"
	}
	frame, err := eventcodec.UnpackPackableEntry(payload)
	if err != nil {
		return journalInvalid, "standalone event decompression failed: " + err.Error()
	}
	if len(frame) == 0 {
		return journalUnsupported, "standalone event exceeds the bounded inventory decode limit"
	}
	if _, err := decodeJournalEvent(frame, sequence); err != nil {
		return journalInvalid, err.Error()
	}
	return journalOrdinary, ""
}

func classifyJournalBlock(readLimits blockReadLimits, payload []byte, first, last uint64) (JournalClassification, string) {
	frames, class, err := decodeJournalBlock(readLimits, payload, first, last)
	if err != nil {
		return class, err.Error()
	}
	for i, frame := range frames {
		if _, err := decodeJournalEvent(frame, first+uint64(i)); err != nil {
			return journalInvalid, err.Error()
		}
	}
	return class, ""
}

type JournalInventoryTotals struct {
	Sessions, OrdinaryRows, CurrentBlocks                           int64
	UnsupportedRecords, InvalidRecords                              int64
	ReclaimedEntries, CoverageGaps, MissingSequences, InvalidRanges int64
}

// Totals supplies both the operator summary and the verification result.
func (r JournalInventoryResult) Totals() JournalInventoryTotals {
	var t JournalInventoryTotals
	for _, owner := range r.Owners {
		t.Sessions += owner.Sessions
		t.ReclaimedEntries += owner.ReclaimedEntries
		t.OrdinaryRows += owner.OrdinaryRows
		t.CurrentBlocks += owner.CurrentBlocks
		t.UnsupportedRecords += owner.UnsupportedBlocks + owner.UnsupportedRows
		t.InvalidRecords += owner.InvalidBlocks + owner.InvalidRows
		t.CoverageGaps += owner.CoverageGaps
		t.MissingSequences += owner.MissingSequences
		t.InvalidRanges += owner.InvalidRanges
	}
	return t
}

// VerificationError reports invalid storage. Only the reclaimed prefix may be absent.
func (t JournalInventoryTotals) VerificationError() error {
	if t.UnsupportedRecords == 0 && t.InvalidRecords == 0 && t.InvalidRanges == 0 && t.CoverageGaps == 0 {
		return nil
	}
	return fmt.Errorf("journal verification failed: unsupported_records=%d invalid_records=%d invalid_ranges=%d coverage_gaps=%d",
		t.UnsupportedRecords, t.InvalidRecords, t.InvalidRanges, t.CoverageGaps)
}
