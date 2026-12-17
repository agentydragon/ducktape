package sessionstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/eventblock"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/protobuf/proto"
)

// Only the one-time repair for a small, retired ServiceAccount journal collects
// the original physical rows. A normal audit never authorizes any mutation.
type legacyWriterComparison struct {
	writer  *identitypb.ServiceAccountIdentity
	header  auditHeader
	sources []repackStorage
}

// PruneLegacyWriterHTTPBodies verifies a whole quiescent Session against History
// before replacing inline HTTP bodies in a single guarded Sampler transaction.
// Never fall back to this path when a live handoff fails.
func (s *Store) PruneLegacyWriterHTTPBodies(ctx context.Context, historyDB *sql.DB, sessionID string, writer *identitypb.ServiceAccountIdentity, options HTTPBodyPruneOptions) (HTTPBodyPruneResult, error) {
	var result HTTPBodyPruneResult
	if historyDB == nil || sessionID == "" || s.httpBodyReleaseTarget == "" ||
		writer.GetAccount().GetNamespace() == "" || writer.GetAccount().GetName() == "" || writer.GetUid() == "" {
		return result, errors.New("legacy comparison requires a Session, a pinned writer, configured release and a History database")
	}
	if options.Apply && options.BeforeBatch == nil {
		return result, errors.New("applying legacy HTTP body pruning requires a maintenance guard")
	}
	if options.BeforeBatch != nil {
		if err := options.BeforeBatch(ctx, 0); err != nil {
			return result, err
		}
	}
	comparison := legacyWriterComparison{writer: writer}
	audit, err := s.auditJournalSession(ctx, historyDB, sessionID, JournalAuditOptions{
		Destination: s.httpBodyReleaseTarget, MaxEntriesPerSession: 1024, MaxEncodedBytesPerSession: 8 << 20,
	}, &comparison)
	if err != nil {
		return result, err
	}
	result.OpeningCursor, result.ReclaimedThrough = audit.Cursor, audit.ReclaimedThrough
	result.ScannedEvents = uint64(audit.ExactMatchedEntries)
	if audit.ReclaimedThrough != 0 {
		return result, fmt.Errorf("legacy writer repair requires the complete local journal; reclaimed through %d", audit.ReclaimedThrough)
	}
	if !audit.Quiescent || audit.Cursor == 0 || !audit.CheckpointFound || audit.Checkpoint != audit.Cursor ||
		audit.HistoryCursor != audit.Cursor || audit.ExactMatchedThrough != audit.Cursor || audit.InspectionTruncated ||
		audit.Blocker != "prefix_matched_unprotected" {
		return result, fmt.Errorf("incomplete legacy comparison: checkpoint=%d history=%d matched=%d/%d blocker=%s at=%d activity=%v",
			audit.Checkpoint, audit.HistoryCursor, audit.ExactMatchedThrough, audit.Cursor, audit.Blocker, audit.BlockedAt, audit.QuiescenceReasons)
	}
	result.Through = audit.Cursor
	packer, err := eventblock.NewPacker(s.eventBlockProfile)
	if err != nil {
		return result, err
	}
	outputs := make([]repackStorage, len(comparison.sources))
	for i, batch := range comparison.sources {
		frames, candidates, err := inspectHTTPBodyPruneSource(batch, batch.first, audit.Cursor)
		if err != nil {
			return result, err
		}
		change, replacement, err := prepareHTTPBodyPrune(batch, frames, candidates, audit.Cursor, packer)
		if err != nil {
			return result, err
		}
		if change.OversizedSources != 0 || change.UnfitBlocks != 0 || change.PendingFragments != 0 {
			return result, fmt.Errorf("cannot replace complete legacy journal at cursor %d", batch.first)
		}
		result.addChange(change)
		outputs[i] = batch
		if replacement != nil {
			outputs[i].payload = replacement
		}
	}
	if options.BeforeBatch != nil {
		if err := options.BeforeBatch(ctx, audit.ExactMatchedEncodedBytes); err != nil {
			return HTTPBodyPruneResult{}, err
		}
	}
	if !options.Apply || result.PrunedFragments == 0 {
		return result, nil
	}
	_, err = s.withJournalSessionLock(ctx, sessionID, options.LockBudget, func(ctx context.Context, tx *sql.Tx, current uint64) error {
		if current != audit.Cursor {
			return ErrJournalBatchChanged
		}
		// Claims update the conversation independently. Session writers normally
		// lock it first, so never wait for it while holding the Session lock.
		if _, err := tx.ExecContext(ctx, `SELECT 1 FROM sampler_conversation
			WHERE id=(SELECT conversation_id FROM sampler_session WHERE id=$1) FOR UPDATE NOWAIT`, sessionID); err != nil {
			return err
		}
		header, err := readAuditHeader(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		if len(auditQuiescenceReasons(header)) != 0 || header.sourceID != comparison.header.sourceID || header.setupState != comparison.header.setupState ||
			!proto.Equal(header.configuration, comparison.header.configuration) {
			return ErrJournalBatchChanged
		}
		var eligible bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sampler_export_checkpoint
			WHERE session_id=$1 AND destination=$2 AND cursor=$3) AND NOT EXISTS(
			SELECT 1 FROM sampler_http_body WHERE session_id=$1)`, sessionID, s.httpBodyReleaseTarget, current).Scan(&eligible); err != nil {
			return err
		}
		if !eligible {
			return ErrJournalBatchChanged
		}
		if err := compareJournalSources(ctx, tx, sessionID, journalRepackState{opening: current}, comparison.sources); err != nil {
			return err
		}
		return replaceJournalStorage(ctx, tx, sessionID, comparison.sources, outputs)
	})
	if err != nil {
		return HTTPBodyPruneResult{}, err
	}
	return result, nil
}

// A rerun may see a released local fragment before History expires its copy.
// Never accept the reverse as proof that History received a local payload.
func matchesReleasedHTTPBody(local, remote *eventlogpb.EventEntry) bool {
	if !isLegacyInlineProviderHTTPBody(remote) {
		return false
	}
	released := proto.CloneOf(remote)
	record := released.GetEvent().GetBoundaryRecord()
	digest := sha256.Sum256(record.GetPayload())
	record.Payload, record.HttpBodySha256 = nil, digest[:]
	return sameAuditEntry(local, released)
}
