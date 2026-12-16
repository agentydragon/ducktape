package sessionstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
)

type JournalReclaimOptions struct {
	JournalProtectionOptions
	RecentTail uint64
	// ExpectedFloor makes a retry after a lost commit reply safe.
	ExpectedFloor uint64
}

type JournalReclaimResult struct {
	Through      uint64
	Rows, Blocks int
	EncodedBytes int64
	Stopped      string
}

// ReclaimJournalPrefix removes at most one already-protected page. The caller
// must re-read the floor after an ambiguous commit before requesting another.
func (s *Store) ReclaimJournalPrefix(ctx context.Context, client ingresspb.SamplerJournalRetentionClient, sessionID, destination string, options JournalReclaimOptions) (JournalReclaimResult, error) {
	var result JournalReclaimResult
	id, err := uuid.Parse(sessionID)
	if err != nil || id == uuid.Nil || id.String() != sessionID || destination == "" || client == nil || options.RecentTail == 0 {
		return result, errors.New("reclamation requires a canonical Session UUID, History destination and positive tail")
	}
	if err := options.Validate(); err != nil {
		return result, err
	}
	var state journalProtectionState
	var page journalProofPage
	readCtx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	err = postgres.ReadTransaction(readCtx, s.db, postgres.SnapshotOptions(), func(tx *sql.Tx) error {
		var err error
		state, err = readJournalProtectionState(readCtx, tx, sessionID, destination)
		if err != nil {
			return err
		}
		if err := state.validate(destination); err != nil {
			return err
		}
		if state.reclaimed != options.ExpectedFloor {
			return ErrJournalBatchChanged
		}
		result.Through = state.reclaimed
		if !state.storeID.Valid || state.verified == state.reclaimed {
			result.Stopped = "no verified prefix"
			return nil
		}
		if state.tail-state.reclaimed <= options.RecentTail {
			result.Stopped = "recent tail"
			return nil
		}
		last := min(state.verified, state.tail-options.RecentTail, state.reclaimed+uint64(options.MaxEntries))
		last, err = reclaimBoundary(readCtx, tx, state, last)
		if err != nil {
			return err
		}
		if last == state.reclaimed {
			result.Stopped = "pending HTTP body"
			return nil
		}
		page, err = prepareJournalProofPage(readCtx, tx, state.binding, state.reclaimed+1, last)
		return err
	})
	cancel()
	if err != nil || result.Stopped != "" {
		return result, err
	}

	result, err = page.wholeRecords(state.reclaimed)
	if err != nil || result.Through == state.reclaimed {
		return result, err
	}
	sources := page.sources[:result.Rows+result.Blocks]
	result.EncodedBytes = journalPayloadBytes(sources)
	// A remote watermark alone says nothing about equality of today's local
	// bytes. Recheck this exact page without extending the requested coverage.
	protection, err := client.GetProtection(ctx, state.binding)
	if err != nil {
		return JournalReclaimResult{}, err
	}
	if _, err := validateHistoryProtection(protection, state, state.storeID.UUID); err != nil {
		return JournalReclaimResult{}, err
	}
	reply, err := client.ProtectPrefix(ctx, &ingresspb.ProtectPrefixRequest{
		Binding: state.binding, StoreId: state.storeID.UUID.String(), After: state.reclaimed, EntrySha256V1: page.digests[:result.Through-state.reclaimed],
	})
	if err != nil {
		return JournalReclaimResult{}, err
	}
	if _, err := validateHistoryProtection(reply.GetProtection(), state, state.storeID.UUID); err != nil {
		return JournalReclaimResult{}, err
	}
	if reply.GetAfter() != state.reclaimed || reply.GetVerifiedThrough() != result.Through {
		return JournalReclaimResult{}, errors.New("History did not verify the complete reclamation page")
	}
	_, err = s.withJournalLocks(ctx, sessionID, options.LockBudget, true, func(ctx context.Context, tx *sql.Tx, tail uint64) error {
		if tail != state.tail {
			return ErrJournalBatchChanged
		}
		if err := lockJournalProtectionState(ctx, tx, state, destination, result.Through); err != nil {
			return err
		}
		bound, err := reclaimBoundary(ctx, tx, state, result.Through)
		if err != nil {
			return err
		}
		if bound != result.Through {
			return ErrJournalBatchChanged
		}
		current, err := journalProofSources(ctx, tx, sessionID, state.reclaimed+1, result.Through)
		if err != nil {
			return err
		}
		if !slices.EqualFunc(current, sources, repackStorage.equal) {
			return ErrJournalBatchChanged
		}
		if err := replaceJournalStorage(ctx, tx, sessionID, current, nil); err != nil {
			return err
		}
		var through uint64
		err = tx.QueryRowContext(ctx, `UPDATE sampler_journal_protection SET reclaimed_through=$2
   WHERE session_id=$1 AND reclaimed_through=$3 AND verified_through=$4
   RETURNING reclaimed_through`, sessionID, result.Through, state.reclaimed, state.verified).Scan(&through)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && through != result.Through) {
			return ErrJournalBatchChanged
		}
		return err
	})
	if err != nil {
		return JournalReclaimResult{}, err
	}
	return result, nil
}

func (page journalProofPage) wholeRecords(after uint64) (JournalReclaimResult, error) {
	// A page or diagnostic boundary may land inside a block. Do not
	// re-encode its suffix or submit a partial block for verification.
	result := JournalReclaimResult{Through: after, Stopped: page.stopped}
	limit := after + uint64(len(page.digests))
	for _, row := range page.sources {
		if row.first != result.Through+1 {
			return JournalReclaimResult{}, ErrJournalBatchChanged
		}
		if row.last > limit {
			if result.Stopped == "" {
				result.Stopped = "block crosses boundary"
			}
			break
		}
		if row.block {
			result.Blocks++
		} else {
			result.Rows++
		}
		result.Through = row.last
	}
	return result, nil
}

func reclaimBoundary(ctx context.Context, tx *sql.Tx, state journalProtectionState, last uint64) (uint64, error) {
	id := state.binding.GetSessionId()
	header, err := readAuditHeader(ctx, tx, id)
	if err != nil {
		return 0, err
	}
	if reasons := auditQuiescenceReasons(header); len(reasons) > 0 {
		return 0, fmt.Errorf("Session is not quiescent: %v", reasons)
	}
	// The old target may still need the original reference after a target change.
	var pending sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT min(sequence) FROM sampler_http_body WHERE session_id=$1 AND sequence<=$2`, id, last).Scan(&pending); err != nil {
		return 0, err
	}
	if pending.Valid {
		if pending.Int64 <= int64(state.reclaimed) {
			return 0, errors.New("pending HTTP body below journal floor")
		}
		return uint64(pending.Int64) - 1, nil
	}
	return last, nil
}
