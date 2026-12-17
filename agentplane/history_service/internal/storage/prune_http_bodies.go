package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/eventblock"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/httpbody/maintenance/progress"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	httpBodyPruneKind         = historypb.EventKind_EVENT_KIND_BOUNDARY_RECORD
	httpBodyPruneOrdinaryPage = 64
)

// HTTPBodyPruneResult counts proposed changes on dry-run and committed changes on apply.
// Dry-run's replacement byte total is the encoded bytea size before TOAST. Apply reports
// the PostgreSQL column sizes of the new tuples, excluding table/index overhead and dead tuples.
type HTTPBodyPruneResult struct {
	Sessions                int64 `json:"sessions"`
	SkippedWriterSessions   int64 `json:"skipped_writer_sessions"`
	SkippedMissingSessions  int64 `json:"skipped_missing_sessions"`
	OrdinaryRows            int64 `json:"ordinary_rows"`
	Blocks                  int64 `json:"blocks"`
	Bodies                  int64 `json:"bodies"`
	InlineBodyBytes         int64 `json:"inline_body_bytes"`
	BeforeStoredBytes       int64 `json:"before_stored_payload_bytes"`
	AfterStoredBytes        int64 `json:"after_stored_payload_bytes"`
	SkippedRetainedBodies   int64 `json:"skipped_retained_bodies"`
	SkippedMalformedEntries int64 `json:"skipped_malformed_entries"`
	SkippedMalformedBlocks  int64 `json:"skipped_malformed_blocks"`
	SkippedOversizedRows    int64 `json:"skipped_oversized_rows"`
	SkippedBlockLimitBodies int64 `json:"skipped_block_limit_bodies"`
	SkippedChangedBodies    int64 `json:"skipped_changed_bodies"`
	SkippedBusyBodies       int64 `json:"skipped_busy_bodies"`
}

type httpBodyPruneRun struct {
	store                     *Store
	policy                    HTTPBodyRetentionPolicy
	cutoff                    time.Time
	apply, all                bool
	legacySamplerWriter       *ServiceAccountWriter
	before                    func(context.Context, int64) error
	result                    HTTPBodyPruneResult
	firstSkipped, lastSkipped uint64
	progress                  *progress.Scan
	batchScannedBytes         int64
}

// ParseLegacySamplerWriter parses the explicit namespace/name/uid pin accepted by the
// prune-http-bodies command. The UID must be a canonical, nonzero Kubernetes UUID.
func ParseLegacySamplerWriter(value string) (ServiceAccountWriter, error) {
	parts := strings.Split(value, "/")
	if len(parts) != 3 || len(validation.IsDNS1123Label(parts[0])) != 0 || len(validation.IsDNS1123Subdomain(parts[1])) != 0 {
		return ServiceAccountWriter{}, errors.New("legacy sampler writer must be namespace/name/canonical-uid")
	}
	if !canonicaluuid.Valid(parts[2]) {
		return ServiceAccountWriter{}, errors.New("legacy sampler writer UID must be a nonzero canonical Kubernetes UUID")
	}
	return ServiceAccountWriter{Namespace: parts[0], Name: parts[1], UID: parts[2]}, nil
}

// PruneLegacyHTTPBodies applies the explicit retention policy to legacy inline bodies, using the
// database clock at the start of the run. The nil UUID scans every recorded Session. When a legacy
// ServiceAccount writer pin is supplied, only that exact writer is selected. before runs outside
// the Session writer transaction.
func (s *Store) PruneLegacyHTTPBodies(ctx context.Context, sessionID uuid.UUID, legacySamplerWriter *ServiceAccountWriter, apply bool, before func(context.Context, int64) error) (HTTPBodyPruneResult, error) {
	if apply && before == nil {
		return HTTPBodyPruneResult{}, errors.New("legacy HTTP body pruning requires an apply guard")
	}
	if legacySamplerWriter != nil {
		parsed, err := ParseLegacySamplerWriter(legacySamplerWriter.Namespace + "/" + legacySamplerWriter.Name + "/" + legacySamplerWriter.UID)
		if err != nil || parsed != *legacySamplerWriter {
			return HTTPBodyPruneResult{}, errors.New("legacy HTTP body pruning requires a valid pinned ServiceAccount writer")
		}
	}
	policy := s.options.HTTPBodyRetention
	if policy == nil || s.options.SamplerServiceActor == "" {
		return HTTPBodyPruneResult{}, errors.New("legacy HTTP body pruning requires explicit retention and a configured Sampler writer")
	}
	if s.options.EventPackers[httpBodyPruneKind] == nil {
		return HTTPBodyPruneResult{}, errors.New("legacy HTTP body pruning requires the boundary record block packer")
	}
	var now time.Time
	if err := s.db.QueryRowContext(ctx, `SELECT statement_timestamp()`).Scan(&now); err != nil {
		return HTTPBodyPruneResult{}, err
	}
	run := httpBodyPruneRun{
		store: s, policy: *policy, cutoff: now.Add(-policy.ExpiresAfter), apply: apply,
		all: sessionID == uuid.Nil, legacySamplerWriter: legacySamplerWriter, before: before,
	}
	if sessionID != uuid.Nil {
		err := run.session(ctx, sessionID)
		return run.result, err
	}
	// Use Session metadata only. Each pass covers the same cursor range, but its
	// throughput depends on the number and sizes of its rows or blocks.
	var openingPosition, sessionsAtOpen, cursorUnits uint64
	var sessionsAfter func(uint64, uint64) ([]RecordedSession, error)
	if legacySamplerWriter == nil {
		err := s.db.QueryRowContext(ctx, `SELECT COALESCE(max(recorded_position),0), count(*),
			COALESCE(sum(last_cursor) FILTER (WHERE writer_service_uri=$1),0)
			FROM session_history`, s.options.SamplerServiceActor).Scan(&openingPosition, &sessionsAtOpen, &cursorUnits)
		if err != nil {
			return run.result, fmt.Errorf("estimate History HTTP body scan work: %w", err)
		}
		sessionsAfter = func(after, _ uint64) ([]RecordedSession, error) {
			return s.RecordedSessions(ctx, after, repackSessionPage)
		}
	} else {
		const writerPredicate = `writer_namespace=$1 AND writer_name=$2 AND writer_uid=$3
			AND writer_identity_uid IS NULL AND writer_service_uri IS NULL`
		err := s.db.QueryRowContext(ctx, `SELECT COALESCE(max(recorded_position),0), count(*), COALESCE(sum(last_cursor),0)
			FROM session_history WHERE `+writerPredicate,
			legacySamplerWriter.Namespace, legacySamplerWriter.Name, legacySamplerWriter.UID).
			Scan(&openingPosition, &sessionsAtOpen, &cursorUnits)
		if err != nil {
			return run.result, fmt.Errorf("estimate History HTTP body scan work for pinned ServiceAccount writer: %w", err)
		}
		sessionsAfter = func(after, through uint64) ([]RecordedSession, error) {
			rows, err := s.db.QueryContext(ctx, `SELECT id,recorded_position FROM session_history WHERE `+writerPredicate+`
				AND recorded_position>$4 AND recorded_position<=$5 ORDER BY recorded_position LIMIT $6`,
				legacySamplerWriter.Namespace, legacySamplerWriter.Name, legacySamplerWriter.UID,
				after, through, repackSessionPage)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			var sessions []RecordedSession
			for rows.Next() {
				var session RecordedSession
				if err := rows.Scan(&session.SessionID, &session.Position); err != nil {
					return nil, err
				}
				sessions = append(sessions, session)
			}
			if err := rows.Err(); err != nil {
				return nil, err
			}
			return sessions, nil
		}
		slog.InfoContext(ctx, "History inline HTTP body scan estimate", "writer_scope", "pinned_legacy_sampler_service_account",
			"sessions", sessionsAtOpen, "cursor_units", cursorUnits)
	}
	run.progress = progress.Start(ctx, "history-service", apply, sessionsAtOpen+cursorUnits, cursorUnits)
	defer run.progress.Close(ctx)
	for position := uint64(0); position < openingPosition; {
		sessions, err := sessionsAfter(position, openingPosition)
		if err != nil {
			return run.result, err
		}
		if len(sessions) == 0 {
			break
		}
		for _, session := range sessions {
			if session.Position > openingPosition {
				return run.result, nil
			}
			position = session.Position
			previousScans := run.result.Sessions
			switch err := run.session(ctx, session.SessionID); {
			case errors.Is(err, ErrNotFound):
				run.result.SkippedMissingSessions++
				run.progress.FinishSession(progress.SessionSkipped)
			case err != nil:
				run.progress.FinishSession(progress.SessionFailed)
				return run.result, err
			case run.result.Sessions == previousScans:
				run.progress.FinishSession(progress.SessionSkipped)
			default:
				run.progress.FinishSession(progress.SessionScanned)
			}
		}
	}
	return run.result, nil
}

func (r *httpBodyPruneRun) session(ctx context.Context, sessionID uuid.UUID) error {
	var through uint64
	var writerNamespace, writerName, writerUID, writerIdentityUID, writerServiceURI sql.NullString
	err := r.store.db.QueryRowContext(ctx, `SELECT last_cursor,writer_namespace,writer_name,writer_uid,writer_identity_uid,writer_service_uri
		FROM session_history WHERE id=$1`, sessionID).
		Scan(&through, &writerNamespace, &writerName, &writerUID, &writerIdentityUID, &writerServiceURI)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %s", ErrNotFound, sessionID)
	}
	if err != nil {
		return err
	}
	eligible := writerServiceURI.Valid && writerServiceURI.String == r.store.options.SamplerServiceActor
	if r.legacySamplerWriter != nil {
		eligible = writerNamespace.Valid && writerNamespace.String == r.legacySamplerWriter.Namespace &&
			writerName.Valid && writerName.String == r.legacySamplerWriter.Name &&
			writerUID.Valid && writerUID.String == r.legacySamplerWriter.UID &&
			!writerIdentityUID.Valid && !writerServiceURI.Valid
	}
	if !eligible {
		r.result.SkippedWriterSessions++
		if r.legacySamplerWriter != nil && !r.all {
			slog.WarnContext(ctx, "History inline HTTP body Session does not match the pinned legacy ServiceAccount writer and was skipped",
				"session_id", sessionID, "writer_scope", "pinned_legacy_sampler_service_account")
		}
		return nil
	}
	r.result.Sessions++
	before := r.result
	r.firstSkipped, r.lastSkipped = 0, 0
	defer func() {
		if r.firstSkipped != 0 {
			slog.WarnContext(ctx, "History inline HTTP body skips require review", "session_id", sessionID,
				"apply", r.apply, "first_skipped_cursor", r.firstSkipped, "last_skipped_cursor", r.lastSkipped,
				"malformed_entries", r.result.SkippedMalformedEntries-before.SkippedMalformedEntries,
				"malformed_blocks", r.result.SkippedMalformedBlocks-before.SkippedMalformedBlocks,
				"oversized_rows", r.result.SkippedOversizedRows-before.SkippedOversizedRows,
				"block_limit_bodies", r.result.SkippedBlockLimitBodies-before.SkippedBlockLimitBodies,
				"changed_bodies", r.result.SkippedChangedBodies-before.SkippedChangedBodies,
				"busy_bodies", r.result.SkippedBusyBodies-before.SkippedBusyBodies)
		}
	}()

	// Scan rows before blocks so a row sealed by ingress during this pass can still be found
	// in the block. The cursor watermark prevents chasing a continuously growing journal.
	for phase, pass := range []struct {
		label string
		batch func(context.Context, uuid.UUID, uint64, uint64) (uint64, error)
	}{
		{"ordinary rows", r.ordinaryBatch},
		{"block", r.blockBatch},
	} {
		for after := uint64(0); after < through; {
			r.batchScannedBytes = 0
			previousSavings := r.result.BeforeStoredBytes - r.result.AfterStoredBytes
			next, err := pass.batch(ctx, sessionID, after, through)
			if err != nil {
				return fmt.Errorf("prune History %s for %s after cursor %d: %w", pass.label, sessionID, after, err)
			}
			if next == 0 {
				next = through // The index probe exhausted this pass.
			}
			r.progress.Advance(phase, next-after, r.batchScannedBytes,
				r.result.BeforeStoredBytes-r.result.AfterStoredBytes-previousSavings)
			after = next
		}
	}
	if r.all {
		slog.InfoContext(ctx, "History inline HTTP body Session scanned", "session_id", sessionID, "through_cursor", through,
			"apply", r.apply, "bodies", r.result.Bodies-before.Bodies)
	}
	return nil
}

func (r *httpBodyPruneRun) noteSkip(first, last uint64) {
	if r.firstSkipped == 0 || first < r.firstSkipped {
		r.firstSkipped = first
	}
	r.lastSkipped = max(r.lastSkipped, last)
}

// replacement preserves the event's origin, capture timestamp, linkage and unknown protobuf fields.
func (r *httpBodyPruneRun) replacement(entry *eventlogpb.EventEntry) (wire []byte, removedBodyBytes int) {
	boundary := httpBodyBoundary(entry)
	if len(boundary.GetPayload()) == 0 {
		return nil, 0
	}
	at := entry.GetEvent().GetAt()
	if at == nil || at.CheckValid() != nil || entry.GetOrigin().GetSourceId() == "" || entry.GetOrigin().GetSequence() != entry.Cursor {
		r.result.SkippedMalformedEntries++
		r.noteSkip(entry.Cursor, entry.Cursor)
		return nil, 0
	}
	retained := r.policy.Retain && (r.policy.ExpiresAfter == 0 || at.AsTime().After(r.cutoff))
	if retained && len(boundary.GetHttpBodySha256()) == 0 {
		r.result.SkippedRetainedBodies++
		return nil, 0
	}
	canonical, err := canonicalHTTPBodyEntry(entry)
	if err != nil {
		r.result.SkippedMalformedEntries++
		r.noteSkip(entry.Cursor, entry.Cursor)
		return nil, 0
	}
	if retained {
		r.result.SkippedRetainedBodies++
		return nil, 0
	}
	wire, err = marshal(canonical)
	if err != nil {
		r.result.SkippedMalformedEntries++
		r.noteSkip(entry.Cursor, entry.Cursor)
		return nil, 0
	}
	return wire, len(boundary.GetPayload())
}

type httpBodyPruneBatch struct {
	first, last                     uint64
	rows, blocks, bodies, bodyBytes int64
	beforeBytes, afterBytes         int64
}

// applyBatch checks the run guard before each transaction attempt. Candidate preparation and guard
// waits hold neither a database snapshot nor the Session append lock.
func (r *httpBodyPruneRun) applyBatch(ctx context.Context, sessionID uuid.UUID, sourceBytes int64, batch httpBodyPruneBatch, update func(context.Context, *sql.Tx) (int64, error)) error {
	pace := func() error {
		if r.before != nil {
			return r.before(ctx, sourceBytes)
		}
		return ctx.Err()
	}
	if !r.apply || batch.bodies == 0 {
		if err := pace(); err != nil {
			return err
		}
	} else {
		run := func() error {
			if err := pace(); err != nil {
				return err
			}
			return r.store.runLockedHistoryBatch(ctx, sessionID, "prune_http_bodies", func(fields ...any) {
				slog.DebugContext(ctx, "History inline HTTP body batch transaction", fields...)
			}, func(txCtx context.Context, tx *sql.Tx, row *historyRow) error {
				if !r.matchesWriter(row.writer) || row.lastCursor < batch.last || batch.first <= row.protectedThrough {
					return errStaleRepackCandidate
				}
				var err error
				batch.afterBytes, err = update(txCtx, tx)
				return err
			})
		}
		err := r.store.retryRepackBatch(ctx, sessionID, "prune_http_bodies", run)
		switch {
		case errors.Is(err, errStaleRepackCandidate), errors.Is(err, ErrNotFound):
			r.result.SkippedChangedBodies += batch.bodies
			r.noteSkip(batch.first, batch.last)
			return nil
		case errors.Is(err, ErrCompactionSessionBusy), errors.Is(err, ErrCompactionBatchBudget):
			r.result.SkippedBusyBodies += batch.bodies
			r.noteSkip(batch.first, batch.last)
			return nil
		case err != nil:
			return err
		}
	}
	r.result.OrdinaryRows += batch.rows
	r.result.Blocks += batch.blocks
	r.result.Bodies += batch.bodies
	r.result.InlineBodyBytes += batch.bodyBytes
	r.result.BeforeStoredBytes += batch.beforeBytes
	r.result.AfterStoredBytes += batch.afterBytes
	return nil
}

func (r *httpBodyPruneRun) matchesWriter(writer Writer) bool {
	if r.legacySamplerWriter != nil {
		account, ok := writer.(ServiceAccountWriter)
		return ok && account == *r.legacySamplerWriter
	}
	return r.store.isSamplerWriter(writer)
}

func (r *httpBodyPruneRun) ordinaryBatch(ctx context.Context, sessionID uuid.UUID, after, through uint64) (uint64, error) {
	// The kind/cursor index limits the length probe to a small page. Read at most one block's
	// worth of ordinary payload from that page. An over-limit row advances the keyset alone.
	rows, err := r.store.db.QueryContext(ctx, `WITH candidates AS MATERIALIZED (
		SELECT cursor,octet_length(payload) AS bytes FROM session_event
		WHERE session_id=$1 AND kind=$2 AND cursor>$3 AND cursor<=$4 ORDER BY cursor LIMIT $5
	), prefix AS (
		SELECT cursor,bytes,sum(bytes) OVER (ORDER BY cursor) AS total,row_number() OVER (ORDER BY cursor) AS ordinal FROM candidates
	)
	SELECT e.cursor,e.compactable,prefix.bytes>$6,CASE WHEN prefix.bytes<=$6 THEN e.payload END,pg_column_size(e.payload)
	FROM prefix JOIN session_event e ON e.session_id=$1 AND e.cursor=prefix.cursor
	WHERE prefix.total<=$6 OR prefix.ordinal=1 ORDER BY e.cursor`, sessionID, httpBodyPruneKind, after, through, httpBodyPruneOrdinaryPage, eventblock.MaxBytes)
	if err != nil {
		return 0, err
	}
	var next uint64
	var sourceBytes int64
	var batch httpBodyPruneBatch
	var cursors []int64
	var originals, replacements [][]byte
	var compactable []bool
	for rows.Next() {
		var cursor uint64
		var canPack, oversized bool
		var payload []byte
		var storedBytes int64
		if err := rows.Scan(&cursor, &canPack, &oversized, &payload, &storedBytes); err != nil {
			rows.Close()
			return 0, err
		}
		next = cursor
		sourceBytes += storedBytes
		r.batchScannedBytes += int64(len(payload))
		if oversized {
			r.result.SkippedOversizedRows++
			r.noteSkip(cursor, cursor)
			continue
		}
		entry, err := unmarshalRawEntry(payload)
		if err != nil || entry.Cursor != cursor || observationNumber(entry) != int32(httpBodyPruneKind) {
			r.result.SkippedMalformedEntries++
			r.noteSkip(cursor, cursor)
			continue
		}
		wire, removed := r.replacement(entry)
		if wire == nil {
			continue
		}
		if batch.first == 0 {
			batch.first = cursor
		}
		batch.last = cursor
		cursors = append(cursors, int64(cursor))
		originals = append(originals, payload)
		replacements = append(replacements, wire)
		compactable = append(compactable, canPack)
		batch.rows++
		batch.bodies++
		batch.bodyBytes += int64(removed)
		batch.beforeBytes += storedBytes
		batch.afterBytes += int64(len(wire) + 4)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if next == 0 {
		return 0, nil
	}
	err = r.applyBatch(ctx, sessionID, sourceBytes, batch, func(ctx context.Context, tx *sql.Tx) (int64, error) {
		result, err := tx.ExecContext(ctx, `UPDATE session_event e SET payload=p.replacement
			FROM unnest($3::bigint[],$4::bytea[],$5::bytea[],$6::boolean[]) p(cursor,original,replacement,compactable)
			WHERE e.session_id=$1 AND e.kind=$2 AND e.cursor=p.cursor AND e.payload=p.original AND e.compactable=p.compactable`,
			sessionID, httpBodyPruneKind, pq.Array(cursors), pq.Array(originals), pq.Array(replacements), pq.Array(compactable))
		if err := expectHTTPBodyPruneUpdates(result, err, batch.rows); err != nil {
			return 0, err
		}
		var stored int64
		err = tx.QueryRowContext(ctx, `SELECT COALESCE(sum(pg_column_size(payload)),0) FROM session_event
			WHERE session_id=$1 AND cursor=ANY($2)`, sessionID, pq.Array(cursors)).Scan(&stored)
		return stored, err
	})
	return next, err
}

func (r *httpBodyPruneRun) blockBatch(ctx context.Context, sessionID uuid.UUID, after, through uint64) (uint64, error) {
	var source storedBlock
	var cursors, indexedSizes []byte
	err := r.store.db.QueryRowContext(ctx, `SELECT first_cursor,last_cursor,kind,cursors,sizes,
		CASE WHEN octet_length(payload)<=$5 THEN payload END,pg_column_size(payload)
		FROM session_event_block WHERE session_id=$1 AND kind=$2 AND first_cursor>$3 AND first_cursor<=$4 ORDER BY first_cursor LIMIT 1`,
		sessionID, httpBodyPruneKind, after, through, eventblock.MaxStoredBytes).
		Scan(&source.first, &source.last, &source.kind, &cursors, &indexedSizes, &source.payload, &source.storedBytes)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	r.batchScannedBytes = int64(len(source.payload))
	entries, frames, err := decodeBlock(source.payload)
	if err != nil || source.cursors.Scan(cursors) != nil || source.sizes.Scan(indexedSizes) != nil ||
		!validStoredBlockIndex(source, storedBlockFrames(entries, frames)) {
		r.result.SkippedMalformedBlocks++
		r.noteSkip(source.first, source.last)
		return source.first, r.applyBatch(ctx, sessionID, int64(len(source.payload)), httpBodyPruneBatch{}, nil)
	}
	sourceBytes := int64(len(source.payload))
	var updatedBytes int64
	var batch httpBodyPruneBatch
	sizes := slices.Clone(source.sizes)
	for index, entry := range entries {
		if entry.Cursor <= through {
			wire, removed := r.replacement(entry)
			if wire != nil {
				batch.bodies++
				batch.bodyBytes += int64(removed)
				if batch.first == 0 {
					batch.first = entry.Cursor
				}
				batch.last = entry.Cursor
				frames[index], sizes[index] = wire, int64(len(wire))
			}
		}
		updatedBytes += int64(len(frames[index]) + 4)
	}
	if batch.bodies == 0 || updatedBytes > eventblock.MaxBytes {
		r.result.SkippedBlockLimitBodies += batch.bodies
		if batch.bodies != 0 {
			r.noteSkip(source.first, source.last)
		}
		return source.first, r.applyBatch(ctx, sessionID, sourceBytes, httpBodyPruneBatch{}, nil)
	}
	payload, err := r.store.options.EventPackers[httpBodyPruneKind].Encode(frames)
	if err != nil {
		return 0, err
	}
	batch.blocks = 1
	batch.beforeBytes = source.storedBytes
	batch.afterBytes = int64(len(payload) + 4)
	err = r.applyBatch(ctx, sessionID, sourceBytes, batch, func(ctx context.Context, tx *sql.Tx) (int64, error) {
		result, err := tx.ExecContext(ctx, `UPDATE session_event_block SET sizes=$8,payload=$9
			WHERE session_id=$1 AND first_cursor=$2 AND last_cursor=$3 AND kind=$4 AND cursors=$5 AND sizes=$6 AND payload=$7`,
			sessionID, source.first, source.last, source.kind, source.cursors, source.sizes, source.payload, sizes, payload)
		if err := expectHTTPBodyPruneUpdates(result, err, 1); err != nil {
			return 0, err
		}
		var stored int64
		err = tx.QueryRowContext(ctx, `SELECT pg_column_size(payload) FROM session_event_block WHERE session_id=$1 AND first_cursor=$2`,
			sessionID, source.first).Scan(&stored)
		return stored, err
	})
	return source.first, err
}

func expectHTTPBodyPruneUpdates(result sql.Result, err error, count int64) error {
	if err != nil {
		return err
	}
	updated, err := result.RowsAffected()
	if err == nil && updated != count {
		return errStaleRepackCandidate
	}
	return err
}
