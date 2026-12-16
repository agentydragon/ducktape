package sessionstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/eventblock"
	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
)

// JournalBulkOptions is shared across a sequential scan. BeforeBatch waits
// outside transactions and charges the supplied bytes to the next batch.
type JournalBulkOptions struct {
	JournalProtectionOptions
	Destination string
	RecentTail  uint64
	BeforeBatch func(context.Context, int64) error
	OnProgress  func(entries uint64, sourceBytes, matchedOrRemovedBytes int64)
}

func (o JournalBulkOptions) validate(id string) error {
	if !canonicaluuid.Valid(id) || o.Destination == "" || o.RecentTail == 0 || o.BeforeBatch == nil {
		return errors.New("journal scan requires a canonical Session UUID, destination, positive tail and guard")
	}
	return o.Validate()
}

// PreviewJournalPrefix compares successive bounded read-only snapshots. Stop
// at the first unmatched record. Never carry a candidate across a moving floor,
// a change of opening watermark, or a Session that became busy during the scan.
func (s *Store) PreviewJournalPrefix(ctx context.Context, historyDB *sql.DB, id string, o JournalBulkOptions) (JournalAuditSession, error) {
	var result JournalAuditSession
	if err := o.validate(id); err != nil {
		return result, err
	}
	if historyDB == nil {
		return result, errors.New("journal preview requires a read-only History connection")
	}
	audit := JournalAuditOptions{
		Destination: o.Destination, RecentTail: o.RecentTail, quiescentOnly: true,
		MaxEntriesPerSession: o.MaxEntries, MaxEncodedBytesPerSession: eventblock.MaxStoredBytes,
	}
	for {
		if err := o.BeforeBatch(ctx, 0); err != nil {
			return result, err
		}
		page, err := s.auditJournalSession(ctx, historyDB, id, audit, nil)
		if err != nil {
			return result, err
		}
		sourceBytes := page.localEncodedBytesRead + page.HistoryEncodedBytesRead
		if err := o.BeforeBatch(ctx, sourceBytes); err != nil {
			return result, err
		}
		if audit.after != 0 {
			if !page.Quiescent || page.ReclaimedThrough != result.ReclaimedThrough ||
				page.Cursor != result.Cursor || page.Checkpoint != result.Checkpoint {
				return JournalAuditSession{SessionID: id, Blocker: "session_changed"}, nil
			}
			// A new binding problem, seal or dependency can invalidate
			// the prefix that matched in the previous snapshots.
			if page.BlockedAt != 0 && page.BlockedAt <= audit.after {
				return page, nil
			}
			if page.ExactMatchedEntries == 0 {
				page.ExactMatchedThrough = audit.after
			}
			page.ExactMatchedEntries += result.ExactMatchedEntries
			page.ExactMatchedRows += result.ExactMatchedRows
			page.ExactMatchedBlocks += result.ExactMatchedBlocks
			page.ExactMatchedEncodedBytes += result.ExactMatchedEncodedBytes
			page.localEncodedBytesRead += result.localEncodedBytesRead
			page.HistoryEncodedBytesRead += result.HistoryEncodedBytesRead
			page.HistoryRowsRead += result.HistoryRowsRead
		}
		if o.OnProgress != nil {
			o.OnProgress(uint64(page.ExactMatchedEntries-result.ExactMatchedEntries), sourceBytes, page.ExactMatchedEncodedBytes-result.ExactMatchedEncodedBytes)
		}
		result = page
		if !page.InspectionTruncated || page.ExactMatchedThrough <= audit.after ||
			(page.Blocker != "inspection_budget" && page.Blocker != "history_inspection_budget") {
			return result, nil
		}
		audit.after = page.ExactMatchedThrough
	}
}

// ReclaimJournalRange applies one reviewed interval (after, through]. Each
// page commits separately. On error the result covers confirmed commits only.
// An ambiguous commit requires a new preview, never a blind retry.
func (s *Store) ReclaimJournalRange(ctx context.Context, client ingresspb.SamplerJournalRetentionClient, id string, after, through uint64, o JournalBulkOptions) (JournalReclaimResult, error) {
	result := JournalReclaimResult{Through: after}
	if err := o.validate(id); err != nil {
		return result, err
	}
	if client == nil || through <= after {
		return result, errors.New("journal reclamation requires History and a nonempty reviewed interval")
	}
	for result.Through < through {
		if err := o.BeforeBatch(ctx, 0); err != nil {
			return result, err
		}
		state, plan, err := s.planJournalPage(ctx, id, result.Through, through, result.Through == after, o)
		if err != nil {
			return result, err
		}
		if state.verified < plan.Through {
			if err := o.BeforeBatch(ctx, 0); err != nil {
				return result, err
			}
			proof := o.JournalProtectionOptions
			proof.MaxEntries = int(plan.Through - state.verified)
			verified, err := s.protectJournalPage(ctx, client, state, o.Destination, proof)
			if err != nil {
				return result, err
			}
			if verified.VerifiedThrough != plan.Through {
				return result, fmt.Errorf("History verified through %d, expected %d (%s)", verified.VerifiedThrough, plan.Through, verified.Stopped)
			}
		}
		if err := o.BeforeBatch(ctx, plan.EncodedBytes); err != nil {
			return result, err
		}
		reclaim := JournalReclaimOptions{JournalProtectionOptions: o.JournalProtectionOptions, ExpectedFloor: result.Through, RecentTail: o.RecentTail}
		reclaim.MaxEntries = int(plan.Through - result.Through)
		page, err := s.ReclaimJournalPrefix(ctx, client, id, o.Destination, reclaim)
		if err != nil {
			return result, err
		}
		// Reclamation can round down if packing or eligibility changed after
		// planning. Account for any committed prefix, then require review.
		if o.OnProgress != nil {
			o.OnProgress(page.Through-result.Through, plan.EncodedBytes, page.EncodedBytes)
		}
		result.Through = page.Through
		result.EncodedBytes += page.EncodedBytes
		result.Blocks += page.Blocks
		result.Rows += page.Rows
		if page.Through != plan.Through {
			return result, fmt.Errorf("%w: stopped at %d before %d (%s)", ErrJournalBatchChanged, page.Through, plan.Through, page.Stopped)
		}
	}
	return result, nil
}

// Check the reviewed floor, tail and dependencies before extending protection.
// Plan on complete physical records under the same limits as the delete path.
func (s *Store) planJournalPage(ctx context.Context, id string, after, through uint64, opening bool, o JournalBulkOptions) (journalProtectionState, JournalReclaimResult, error) {
	var state journalProtectionState
	var plan JournalReclaimResult
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	err := postgres.ReadTransaction(ctx, s.db, postgres.SnapshotOptions(), func(tx *sql.Tx) error {
		var err error
		state, err = readJournalProtectionState(ctx, tx, id, o.Destination)
		if err != nil {
			return err
		}
		if err := state.validate(o.Destination); err != nil {
			return err
		}
		if state.reclaimed != after || through > state.checkpoint || state.tail-through < o.RecentTail {
			return ErrJournalBatchChanged
		}
		bound, err := reclaimBoundary(ctx, tx, state, through)
		if err != nil {
			return err
		}
		if bound != through {
			return fmt.Errorf("pending HTTP body at %d", bound+1)
		}
		last := min(through, after+uint64(o.MaxEntries))
		if opening && last < through {
			// Reject a cut through a later block before committing page one.
			var split bool
			err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM sampler_event_block
				WHERE session_id=$1 AND first_sequence BETWEEN $2 AND $3 AND last_sequence>$3)`,
				id, earliestJournalBlockStart(through), through).Scan(&split)
			if err != nil {
				return err
			}
			if split {
				return fmt.Errorf("reviewed end %d splits a journal block", through)
			}
		}
		page, err := prepareJournalProofPage(ctx, tx, state.binding, after+1, last)
		if err != nil {
			return err
		}
		plan, err = page.wholeRecords(after)
		if err != nil {
			return err
		}
		if plan.Through == after || (last == through && len(page.sources) > 0 && page.sources[len(page.sources)-1].last > through) {
			return fmt.Errorf("cannot reclaim whole records after %d through %d (%s)", after, last, plan.Stopped)
		}
		plan.EncodedBytes = journalPayloadBytes(page.sources[:plan.Rows+plan.Blocks])
		return nil
	})
	return state, plan, err
}

// JournalSessionCount estimates the number of Sessions for preview progress.
func (s *Store) JournalSessionCount(ctx context.Context) (uint64, error) {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	var count uint64
	err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM sampler_session").Scan(&count)
	return count, err
}
