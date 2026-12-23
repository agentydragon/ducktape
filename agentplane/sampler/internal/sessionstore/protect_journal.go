package sessionstore

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/journalproof"
	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/eventcodec"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

const MaxJournalProtectionEntries = 256

type JournalProtectionOptions struct {
	MaxEntries int
	LockBudget JournalLockBudget
}

func (o JournalProtectionOptions) Validate() error {
	if o.MaxEntries < 1 || o.MaxEntries > MaxJournalProtectionEntries {
		return fmt.Errorf("max-entries must be in [1,%d]", MaxJournalProtectionEntries)
	}
	for _, d := range []time.Duration{o.LockBudget.Wait, o.LockBudget.Hold} {
		if err := postgres.ValidateMaintenanceLockDuration(d); err != nil {
			return err
		}
	}
	return nil
}

type JournalProtectionResult struct {
	StoreID         uuid.UUID
	After           uint64
	Requested       uint64
	VerifiedThrough uint64
	Checkpoint      uint64
	Stopped         string
}

type journalProtectionState struct {
	binding       *ingresspb.SamplerJournalBinding
	pinnedBinding []byte
	storeID       uuid.NullUUID
	destination   sql.NullString
	writer        sql.NullString
	tail          uint64
	checkpoint    uint64
	verified      uint64
	reclaimed     uint64
}

type journalProofPage struct {
	sources []repackStorage
	digests [][]byte
	stopped string
}

// ProtectJournalPrefix attempts one bounded page after the last locally verified
// cursor. No database lock is held across an RPC. A lost reply leaves the pin
// in place so the same destination must re-verify the page on retry.
func (s *Store) ProtectJournalPrefix(ctx context.Context, client ingresspb.SamplerJournalRetentionClient, sessionID, destination string, options JournalProtectionOptions) (JournalProtectionResult, error) {
	var result JournalProtectionResult
	id, err := uuid.Parse(sessionID)
	if err != nil || id == uuid.Nil || id.String() != sessionID || destination == "" || client == nil {
		return result, errors.New("journal protection requires a canonical Session UUID and a configured History destination")
	}
	if err := options.Validate(); err != nil {
		return result, err
	}
	readCtx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	state, err := readJournalProtectionState(readCtx, s.db, sessionID, destination)
	cancel()
	if err != nil {
		return result, err
	}
	return s.protectJournalPage(ctx, client, state, destination, options)
}

// The bulk runner supplies the exact state from its eligibility check. A
// concurrent advance cannot shift a bounded request past the reviewed end.
func (s *Store) protectJournalPage(ctx context.Context, client ingresspb.SamplerJournalRetentionClient, state journalProtectionState, destination string, options JournalProtectionOptions) (JournalProtectionResult, error) {
	var result JournalProtectionResult
	result.After, result.VerifiedThrough, result.Checkpoint = state.verified, state.verified, state.checkpoint
	result.StoreID = state.storeID.UUID
	if err := state.validate(destination); err != nil {
		return result, err
	}
	if state.checkpoint == 0 {
		result.Stopped = "no completed export"
		return result, nil
	}

	protection, err := client.GetProtection(ctx, state.binding)
	if err != nil {
		return result, fmt.Errorf("read History journal protection: %w", err)
	}
	storeID, err := validateHistoryProtection(protection, state, state.storeID.UUID)
	if err != nil {
		return result, err
	}
	last := min(state.checkpoint, protection.GetLastCursor(), state.verified+uint64(options.MaxEntries))
	if last == state.verified {
		result.Stopped = "completed export or History cursor"
		return result, nil
	}
	readCtx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	page, err := prepareJournalProofPage(readCtx, s.db, state.binding, state.verified+1, last)
	cancel()
	if err != nil {
		return result, err
	}
	result.Requested, result.Stopped = uint64(len(page.digests)), page.stopped
	if result.Requested == 0 {
		return result, nil
	}
	if !state.storeID.Valid {
		if err := s.pinJournalProtection(ctx, state, destination, storeID, options.LockBudget); err != nil {
			return result, err
		}
		state.storeID = uuid.NullUUID{UUID: storeID, Valid: true}
		result.StoreID = storeID
	}
	reply, err := client.ProtectPrefix(ctx, &ingresspb.ProtectPrefixRequest{
		Binding: state.binding, StoreId: storeID.String(), After: state.verified, EntrySha256V1: page.digests,
	})
	if err != nil {
		return result, fmt.Errorf("protect History journal page after %d: %w", state.verified, err)
	}
	if _, err := validateHistoryProtection(reply.GetProtection(), state, storeID); err != nil {
		return result, err
	}
	verified := reply.GetVerifiedThrough()
	if reply.GetAfter() != state.verified || verified < state.verified || verified > state.verified+result.Requested ||
		verified > reply.GetProtection().GetProtectedThrough() {
		return result, errors.New("History returned an invalid per-page verification cursor")
	}
	if verified < state.verified+result.Requested {
		result.Stopped = "History verified only part of the page"
	}
	if verified == state.verified {
		return result, nil
	}
	if err := s.recordJournalProtection(ctx, state, destination, last, verified, page.sources, options.LockBudget); err != nil {
		return result, err
	}
	result.VerifiedThrough = verified
	return result, nil
}

type protectionQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readJournalProtectionState(ctx context.Context, q protectionQueryer, sessionID, destination string) (journalProtectionState, error) {
	var state journalProtectionState
	session := Session{ID: sessionID}
	err := q.QueryRowContext(ctx, `
		SELECT ss.configuration, ss.source_id, ss.cursor, COALESCE(cp.cursor, 0),
			p.destination, p.store_id, p.writer_service_uri, p.binding,
			COALESCE(p.verified_through, 0), COALESCE(p.reclaimed_through, 0)
		FROM sampler_session ss
		LEFT JOIN sampler_journal_protection p ON p.session_id=ss.id
		LEFT JOIN sampler_export_checkpoint cp ON cp.session_id=ss.id AND cp.destination=$2
		WHERE ss.id=$1`, sessionID, destination).Scan(&session.Configuration, &session.SourceID, &state.tail, &state.checkpoint,
		&state.destination, &state.storeID, &state.writer, &state.pinnedBinding, &state.verified, &state.reclaimed)
	if errors.Is(err, sql.ErrNoRows) {
		return state, protocol.ErrMissing
	}
	if err != nil {
		return state, err
	}
	config, err := session.configurationWithIdentity()
	if err != nil {
		return state, err
	}
	executor := config.GetExecutor().GetTarget()
	if session.SourceID == "" || executor.GetNamespace() == "" || executor.GetName() == "" || executor.GetUid() == "" {
		return state, errors.New("incomplete Sampler journal binding")
	}
	state.binding = &ingresspb.SamplerJournalBinding{
		SessionId: sessionID, SourceId: session.SourceID, ExecutionIdentity: config.GetExecutionIdentity(), Executor: executor,
	}
	return state, nil
}

func (s journalProtectionState) validate(destination string) error {
	if s.verified > s.checkpoint || s.checkpoint > s.tail || s.reclaimed > s.verified {
		return errors.New("Sampler journal protection and completed export cursors are inconsistent")
	}
	if s.storeID.Valid {
		var binding ingresspb.SamplerJournalBinding
		if s.storeID.UUID == uuid.Nil || s.destination.String != destination || s.writer.String != peertls.CentralSamplerURI ||
			proto.Unmarshal(s.pinnedBinding, &binding) != nil || !proto.Equal(s.binding, &binding) {
			return errors.New("Sampler journal differs from its pinned History destination, writer or binding")
		}
	}
	return nil
}

func validateHistoryProtection(reply *ingresspb.SamplerJournalProtection, state journalProtectionState, expected uuid.UUID) (uuid.UUID, error) {
	id, err := uuid.Parse(reply.GetStoreId())
	if err != nil || id == uuid.Nil || id.String() != reply.GetStoreId() || (expected != uuid.Nil && id != expected) ||
		reply.GetWriterServiceUri() != peertls.CentralSamplerURI || !proto.Equal(reply.GetBinding(), state.binding) {
		return uuid.Nil, errors.New("History journal protection identifies a different destination, writer or binding")
	}
	if reply.GetSealed() || reply.GetProtectedThrough() < state.verified ||
		reply.GetProtectedThrough() > reply.GetLastCursor() {
		return uuid.Nil, fmt.Errorf("History journal protection is sealed or lacks required coverage: last=%d protected=%d required=%d",
			reply.GetLastCursor(), reply.GetProtectedThrough(), state.verified)
	}
	return id, nil
}

// Both Sampler journal append/packing and maintenance use the Session lock.
// Hold the completed checkpoint row too, since its exporter writes independently.
func lockJournalProtectionState(ctx context.Context, tx *sql.Tx, initial journalProtectionState, destination string, through uint64) error {
	current, err := readJournalProtectionState(ctx, tx, initial.binding.GetSessionId(), destination)
	if err != nil {
		return err
	}
	if err := current.validate(destination); err != nil {
		return err
	}
	if !proto.Equal(initial.binding, current.binding) || initial.storeID != current.storeID ||
		initial.verified != current.verified || initial.reclaimed != current.reclaimed {
		return ErrJournalBatchChanged
	}
	var checkpoint uint64
	err = tx.QueryRowContext(ctx, `SELECT cursor FROM sampler_export_checkpoint WHERE session_id=$1 AND destination=$2 FOR SHARE`,
		initial.binding.GetSessionId(), destination).Scan(&checkpoint)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (checkpoint < through || checkpoint > current.tail)) {
		return ErrJournalBatchChanged
	}
	return err
}

func (s *Store) pinJournalProtection(ctx context.Context, initial journalProtectionState, destination string, id uuid.UUID, budget JournalLockBudget) error {
	_, err := s.withJournalSessionLock(ctx, initial.binding.GetSessionId(), budget, func(ctx context.Context, tx *sql.Tx, _ uint64) error {
		if err := lockJournalProtectionState(ctx, tx, initial, destination, initial.verified+1); err != nil {
			return err
		}
		binding, err := proto.MarshalOptions{Deterministic: true}.Marshal(initial.binding)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO sampler_journal_protection
			(session_id, destination, store_id, verified_through, writer_service_uri, binding)
			VALUES ($1, $2, $3, 0, $4, $5)`, initial.binding.GetSessionId(), destination, id, peertls.CentralSamplerURI, binding)
		return err
	})
	return err
}

func (s *Store) recordJournalProtection(ctx context.Context, initial journalProtectionState, destination string, last, verified uint64, previous []repackStorage, budget JournalLockBudget) error {
	sessionID := initial.binding.GetSessionId()
	_, err := s.withJournalSessionLock(ctx, sessionID, budget, func(ctx context.Context, tx *sql.Tx, _ uint64) error {
		if err := lockJournalProtectionState(ctx, tx, initial, destination, verified); err != nil {
			return err
		}
		current, err := journalProofSources(ctx, tx, sessionID, initial.verified+1, last)
		if err != nil {
			return err
		}
		if !slices.EqualFunc(previous, current, func(a, b repackStorage) bool {
			return a.first == b.first && a.last == b.last && a.block == b.block && bytes.Equal(a.payload, b.payload)
		}) {
			return ErrJournalBatchChanged
		}
		_, err = tx.ExecContext(ctx, `UPDATE sampler_journal_protection SET verified_through=$2 WHERE session_id=$1`, sessionID, verified)
		return err
	})
	return err
}

func journalProofSources(ctx context.Context, q journalQueryer, id string, first, last uint64) ([]repackStorage, error) {
	// Bound transfer even when an ordinary row predates the current size limits.
	// Read block and standalone metadata together so overlaps cannot pass.
	rows, err := q.QueryContext(ctx, `
		WITH storage AS (
			SELECT sequence AS first_sequence, sequence AS last_sequence, entry AS payload, FALSE AS is_block
			FROM sampler_event WHERE session_id=$1 AND sequence BETWEEN $2 AND $3
			UNION ALL
			SELECT first_sequence, last_sequence, payload, TRUE
			FROM sampler_event_block WHERE `+overlappingJournalBlocks+`
		), sized AS (
			SELECT *, sum(octet_length(payload)) OVER (ORDER BY first_sequence, last_sequence, is_block ROWS UNBOUNDED PRECEDING) AS bytes
			FROM storage
		)
		SELECT first_sequence, last_sequence, CASE WHEN bytes<=$5 THEN payload END, is_block
		FROM sized ORDER BY first_sequence, last_sequence, is_block`, id, first, last, earliestJournalBlockStart(first), eventblock.MaxStoredBytes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sources []repackStorage
	next := first
	for rows.Next() {
		var source repackStorage
		if err := rows.Scan(&source.first, &source.last, &source.payload, &source.block); err != nil {
			return nil, err
		}
		if max(first, source.first) != next || source.last < source.first {
			return nil, fmt.Errorf("gap or overlap in local journal at cursor %d", next)
		}
		next = source.last + 1
		sources = append(sources, source)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if next <= last {
		return nil, fmt.Errorf("missing local journal at cursor %d", next)
	}
	return sources, nil
}

func prepareJournalProofPage(ctx context.Context, q journalQueryer, binding *ingresspb.SamplerJournalBinding, first, last uint64) (journalProofPage, error) {
	var page journalProofPage
	var err error
	page.sources, err = journalProofSources(ctx, q, binding.GetSessionId(), first, last)
	if err != nil {
		return page, err
	}
	var decodedBytes int
	for _, source := range page.sources {
		if source.payload == nil {
			page.stopped = "local stored byte limit"
			break
		}
		var frames [][]byte
		if source.block {
			frames, _, err = decodeJournalBlock(source.payload, source.first, source.last)
		} else {
			var frame []byte
			frame, err = eventcodec.UnpackPackableEntry(source.payload)
			if err == nil && frame == nil {
				page.stopped = "local decoded byte limit"
				break
			}
			frames = [][]byte{frame}
		}
		if err != nil {
			return page, err
		}
		for cursor := max(first, source.first); cursor <= min(last, source.last); cursor++ {
			frame := frames[cursor-source.first]
			if len(frame) > eventblock.MaxBytes-decodedBytes {
				page.stopped = "local decoded byte limit"
				return page, nil
			}
			decodedBytes += len(frame)
			entry, err := decodeJournalEvent(frame, cursor)
			if err != nil {
				return page, err
			}
			if entry.GetEvent() == nil || entry.GetOrigin().GetSourceId() != binding.GetSourceId() || entry.GetOrigin().GetSequence() != cursor {
				return page, fmt.Errorf("local journal evidence differs from the Session source at cursor %d", cursor)
			}
			body := entry.GetEvent().GetBoundaryRecord()
			if body.GetBoundary() == "provider_wire" && body.GetDirection() == "received" && len(body.GetPayload()) != 0 {
				page.stopped = "inline provider diagnostic"
				return page, nil
			}
			digest, err := journalproof.DigestV1(entry)
			if err != nil {
				return page, err
			}
			page.digests = append(page.digests, digest)
		}
	}
	return page, nil
}
