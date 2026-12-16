package sessionstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"

	"github.com/agentydragon/ducktape/agentplane/eventblock"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/eventcodec"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"
)

const (
	journalAuditPageRecords = 32
	journalAuditPageEntries = 256
	journalAuditWriter      = peertls.CentralSamplerURI
)

// JournalAuditOptions bounds an operator-run comparison of local Sampler
// records with a direct, read-only view of the configured History destination.
type JournalAuditOptions struct {
	SessionID                 string
	Destination               string
	RecentTail                uint64
	MaxSessions               int
	MaxEntriesPerSession      int
	MaxEncodedBytesPerSession int64

	// Bulk previews resume at a whole-record boundary in a new snapshot.
	after         uint64
	quiescentOnly bool
}

// JournalAuditSession reports a byte-exactly matched local prefix. Matches are
// unprotected; this structure is never authorization to remove a row.
type JournalAuditSession struct {
	SessionID                string
	Cursor                   uint64
	ReclaimedThrough         uint64
	Checkpoint               uint64
	CheckpointFound          bool
	HistoryCursor            uint64
	HistoryFound             bool
	HistoryProtection        string
	Quiescent                bool
	QuiescenceReasons        []string
	RecentTailEntries        uint64
	ExportLagEntries         uint64
	ExactMatchedThrough      uint64
	ExactMatchedEntries      int64
	ExactMatchedRows         int64
	ExactMatchedBlocks       int64
	ExactMatchedEncodedBytes int64
	localEncodedBytesRead    int64
	HistoryRowsRead          int64
	HistoryEncodedBytesRead  int64
	HistoryMissingEntries    int64
	HistorySettledEntries    int64
	HistoryRemovedEntries    int64
	HistoryMismatchedEntries int64
	Blocker                  string
	BlockedAt                uint64
	InspectionTruncated      bool
	ReclaimableEntries       int64
	ReclaimableRows          int64
	ReclaimableBlocks        int64
	ReclaimableEncodedBytes  int64
}

type JournalAuditTotals struct {
	SessionsScanned          int64
	SessionsTruncated        int64
	QuiescentSessions        int64
	SessionsWithExactPrefix  int64
	RecentTailEntries        int64
	ExportLagEntries         int64
	ExactMatchedEntries      int64
	ExactMatchedRows         int64
	ExactMatchedBlocks       int64
	ExactMatchedEncodedBytes int64
	HistoryRowsRead          int64
	HistoryEncodedBytesRead  int64
	HistoryMissingEntries    int64
	HistorySettledEntries    int64
	HistoryRemovedEntries    int64
	HistoryMismatchedEntries int64
	ReclaimableEntries       int64
	ReclaimableRows          int64
	ReclaimableBlocks        int64
	ReclaimableEncodedBytes  int64
}

type JournalAuditResult struct {
	Destination          string
	RecentTail           uint64
	Protection           string
	SessionListTruncated bool
	Sessions             []JournalAuditSession
	Totals               JournalAuditTotals
}

// AuditJournalHistory uses independent repeatable-read, read-only snapshots of
// Sampler and History. It checks writer/source/executor bindings, complete local
// physical rows, retained History rows or blocks, and protobuf equality. No
// Sampler service identity, write transaction, or History protection is used.
func (s *Store) AuditJournalHistory(ctx context.Context, historyDB *sql.DB, options JournalAuditOptions) (JournalAuditResult, error) {
	if err := validateJournalAuditOptions(options); err != nil {
		return JournalAuditResult{}, err
	}
	if historyDB == nil {
		return JournalAuditResult{}, errors.New("History database is required")
	}
	ids, truncated, err := s.auditJournalSessionIDs(ctx, options)
	if err != nil {
		return JournalAuditResult{}, err
	}
	result := JournalAuditResult{
		Destination: options.Destination, RecentTail: options.RecentTail,
		Protection:           "absent; exact replay is not durable protection",
		SessionListTruncated: truncated,
	}
	for _, id := range ids {
		session, err := s.auditJournalSession(ctx, historyDB, id, options, nil)
		if err != nil {
			return JournalAuditResult{}, fmt.Errorf("audit sampler Session %q: %w", id, err)
		}
		result.Sessions = append(result.Sessions, session)
		result.Totals.add(session)
	}
	return result, nil
}

func validateJournalAuditOptions(o JournalAuditOptions) error {
	if o.Destination == "" || o.RecentTail == 0 || o.RecentTail > math.MaxInt32 {
		return errors.New("History destination and recent tail (1..sampler cursor limit) are required")
	}
	if o.MaxSessions < 1 || o.MaxSessions > 10000 || o.MaxEntriesPerSession < 1 || o.MaxEntriesPerSession > 1_000_000 {
		return errors.New("audit session and event limits are outside their supported bounds")
	}
	if o.MaxEncodedBytesPerSession < 1 || o.MaxEncodedBytesPerSession > 8<<30 {
		return errors.New("max encoded bytes per Session must be between 1 and 8 GiB")
	}
	return nil
}

func (t *JournalAuditTotals) add(s JournalAuditSession) {
	t.SessionsScanned++
	if s.InspectionTruncated {
		t.SessionsTruncated++
	}
	if s.Quiescent {
		t.QuiescentSessions++
	}
	if s.ExactMatchedEntries > 0 {
		t.SessionsWithExactPrefix++
	}
	t.RecentTailEntries += int64(s.RecentTailEntries)
	t.ExportLagEntries += int64(s.ExportLagEntries)
	t.ExactMatchedEntries += s.ExactMatchedEntries
	t.ExactMatchedRows += s.ExactMatchedRows
	t.ExactMatchedBlocks += s.ExactMatchedBlocks
	t.ExactMatchedEncodedBytes += s.ExactMatchedEncodedBytes
	t.HistoryRowsRead += s.HistoryRowsRead
	t.HistoryEncodedBytesRead += s.HistoryEncodedBytesRead
	t.HistoryMissingEntries += s.HistoryMissingEntries
	t.HistorySettledEntries += s.HistorySettledEntries
	t.HistoryRemovedEntries += s.HistoryRemovedEntries
	t.HistoryMismatchedEntries += s.HistoryMismatchedEntries
	// These counters intentionally stay zero until durable History protection exists.
	t.ReclaimableEntries += s.ReclaimableEntries
	t.ReclaimableRows += s.ReclaimableRows
	t.ReclaimableBlocks += s.ReclaimableBlocks
	t.ReclaimableEncodedBytes += s.ReclaimableEncodedBytes
}

func (s *Store) auditJournalSessionIDs(ctx context.Context, o JournalAuditOptions) ([]string, bool, error) {
	if o.SessionID != "" {
		return []string{o.SessionID}, false, nil
	}
	var ids []string
	err := postgres.ReadTransaction(ctx, s.db, postgres.SnapshotOptions(), func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id FROM sampler_session ORDER BY id LIMIT $1`, o.MaxSessions+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		ids = make([]string, 0, min(o.MaxSessions+1, 256))
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, false, err
	}
	truncated := len(ids) > o.MaxSessions
	if truncated {
		ids = ids[:o.MaxSessions]
	}
	return ids, truncated, nil
}

type auditHeader struct {
	id, sourceID  string
	cursor        uint64
	configuration *sessionconfig.Configuration
	setupState    sessionpb.SetupState
	blocked       bool
	activeTurn    sql.NullString
	activeCommand sql.NullString
	liveOwner     bool
	queued        bool
	intent        bool
	cell          bool
	process       bool
	interrupt     bool
}

func (s *Store) auditJournalSession(ctx context.Context, historyDB *sql.DB, id string, o JournalAuditOptions, legacy *legacyWriterComparison) (JournalAuditSession, error) {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	options := postgres.SnapshotOptions()
	samplerTx, err := s.db.BeginTx(ctx, &options)
	if err != nil {
		return JournalAuditSession{}, err
	}
	defer samplerTx.Rollback()
	historyTx, err := historyDB.BeginTx(ctx, &options)
	if err != nil {
		return JournalAuditSession{}, err
	}
	defer historyTx.Rollback()

	header, err := readAuditHeader(ctx, samplerTx, id)
	if err != nil {
		return JournalAuditSession{}, err
	}
	if legacy != nil {
		legacy.header = header
		var replica bool
		if err := historyTx.QueryRowContext(ctx, "SELECT pg_is_in_recovery()").Scan(&replica); err != nil {
			return JournalAuditSession{}, err
		}
		if replica {
			return JournalAuditSession{}, errors.New("legacy HTTP comparison requires the History primary")
		}
	}
	result := JournalAuditSession{
		SessionID: id, HistoryProtection: "absent",
		QuiescenceReasons: auditQuiescenceReasons(header),
	}
	bounds, err := readJournalBounds(ctx, samplerTx, id)
	if err != nil {
		return JournalAuditSession{}, err
	}
	result.ReclaimedThrough = bounds.floor
	result.Cursor = header.cursor
	result.Quiescent = len(result.QuiescenceReasons) == 0
	result.RecentTailEntries = min(header.cursor-bounds.floor, o.RecentTail)
	if err := samplerTx.QueryRowContext(ctx, `SELECT cursor FROM sampler_export_checkpoint WHERE session_id=$1 AND destination=$2`, id, o.Destination).Scan(&result.Checkpoint); err == nil {
		result.CheckpointFound = true
	} else if !errors.Is(err, sql.ErrNoRows) {
		return JournalAuditSession{}, err
	}
	if o.quiescentOnly && !result.Quiescent {
		result.Blocker = "session_busy"
		return result, nil
	}
	tailThrough := header.cursor - result.RecentTailEntries
	if result.CheckpointFound && result.Checkpoint < tailThrough {
		result.ExportLagEntries = tailThrough - result.Checkpoint
	} else if !result.CheckpointFound {
		result.ExportLagEntries = tailThrough
	}
	through := tailThrough
	if !result.CheckpointFound {
		through = 0
	} else {
		through = min(through, result.Checkpoint)
	}
	if through <= bounds.floor {
		result.Blocker = auditZeroPrefixBlocker(result)
		return result, nil
	}

	var pendingBody sql.NullInt64
	if err := samplerTx.QueryRowContext(ctx, `SELECT min(sequence) FROM sampler_http_body
		WHERE session_id=$1 AND sequence<=$2`, id, through).Scan(&pendingBody); err != nil {
		return JournalAuditSession{}, err
	}
	if o.quiescentOnly && pendingBody.Valid && uint64(pendingBody.Int64) <= max(bounds.floor, o.after) {
		result.Blocker, result.BlockedAt = "pending_http_body", uint64(pendingBody.Int64)
		return result, nil
	}
	meta, reason, err := auditHistoryBinding(ctx, historyTx, header, through, legacy)
	if err != nil {
		return JournalAuditSession{}, err
	}
	result.HistoryFound, result.HistoryCursor = meta.found, meta.cursor
	if reason != "" {
		result.Blocker, result.BlockedAt = reason, bounds.floor+1
		return result, nil
	}

	pageStart := max(bounds.floor, o.after) + 1
	for pageStart <= through {
		if result.ExactMatchedEntries >= int64(o.MaxEntriesPerSession) || result.ExactMatchedEncodedBytes >= o.MaxEncodedBytesPerSession {
			result.InspectionTruncated, result.Blocker, result.BlockedAt = true, "inspection_budget", pageStart
			break
		}
		limit := min(journalAuditPageRecords, o.MaxEntriesPerSession-int(result.ExactMatchedEntries))
		metas, err := readAuditLocalMetadata(ctx, samplerTx, id, pageStart-1, through, limit)
		if err != nil {
			return JournalAuditSession{}, err
		}
		if len(metas) == 0 {
			result.Blocker, result.BlockedAt = "local_journal_gap", pageStart
			break
		}
		selected := make([]auditLocalMetadata, 0, len(metas))
		var pageEntries int
		var pageBytes int64
		want := pageStart
		for _, record := range metas {
			if record.first != want {
				result.Blocker, result.BlockedAt = "local_journal_gap", want
				break
			}
			if record.last < record.first || record.last > header.cursor {
				result.Blocker, result.BlockedAt = "local_journal_invalid_range", record.first
				break
			}
			if record.last > through {
				result.Blocker, result.BlockedAt = auditBoundaryBlocker(tailThrough, result.Checkpoint, record.first)
				break
			}
			count := int(record.last - record.first + 1)
			if count > journalAuditPageEntries-pageEntries {
				break
			}
			if count > o.MaxEntriesPerSession-int(result.ExactMatchedEntries)-pageEntries ||
				record.storedBytes > o.MaxEncodedBytesPerSession-result.ExactMatchedEncodedBytes-pageBytes {
				result.InspectionTruncated, result.Blocker, result.BlockedAt = true, "inspection_budget", record.first
				break
			}
			if pendingBody.Valid && uint64(pendingBody.Int64) >= record.first && uint64(pendingBody.Int64) <= record.last {
				result.Blocker, result.BlockedAt = "pending_http_body", uint64(pendingBody.Int64)
				break
			}
			selected = append(selected, record)
			pageEntries += count
			pageBytes += record.storedBytes
			want = record.last + 1
		}
		if result.Blocker != "" {
			if len(selected) == 0 {
				break
			}
		}
		if len(selected) == 0 {
			result.InspectionTruncated, result.Blocker, result.BlockedAt = true, "inspection_budget", pageStart
			break
		}
		localPayloads, err := readAuditLocalPayloads(ctx, samplerTx, id, selected)
		if err != nil {
			return JournalAuditSession{}, err
		}
		result.localEncodedBytesRead += pageBytes
		for i := range selected {
			payload, ok := localPayloads[selected[i].first]
			if !ok {
				return JournalAuditSession{}, fmt.Errorf("local journal row %d disappeared inside snapshot", selected[i].first)
			}
			entries, blocker, err := decodeAuditLocalRecord(selected[i], payload)
			if blocker != "" || err != nil {
				if blocker == "" {
					blocker = "journal_invalid_record"
				}
				result.Blocker, result.BlockedAt = blocker, selected[i].first
				selected = selected[:i]
				break
			}
			originMismatch := false
			for _, entry := range entries {
				if entry.GetOrigin().GetSourceId() != header.sourceID || entry.GetOrigin().GetSequence() != entry.GetCursor() {
					result.Blocker, result.BlockedAt = "journal_origin_mismatch", entry.GetCursor()
					selected = selected[:i]
					originMismatch = true
					break
				}
			}
			if originMismatch {
				break
			}
			if cursor := auditInlineBodyCursor(entries); legacy == nil && cursor != 0 {
				result.Blocker, result.BlockedAt = "inline_diagnostic_payload", cursor
				selected = selected[:i]
				break
			}
			selected[i].entries = entries
		}
		if len(selected) == 0 {
			break
		}
		cursors := make([]int64, 0, pageEntries)
		for _, record := range selected {
			for cursor := record.first; cursor <= record.last; cursor++ {
				cursors = append(cursors, int64(cursor))
			}
		}
		historyEntries, statuses, rowsRead, bytesRead, overLimit, err := readAuditHistoryEntries(ctx, historyTx, id, cursors, o.MaxEncodedBytesPerSession-result.HistoryEncodedBytesRead)
		if err != nil {
			return JournalAuditSession{}, err
		}
		if overLimit {
			result.InspectionTruncated, result.Blocker, result.BlockedAt = true, "history_inspection_budget", selected[0].first
			break
		}
		result.HistoryRowsRead += rowsRead
		result.HistoryEncodedBytesRead += bytesRead
		for _, record := range selected {
			matched := true
			for i, local := range record.entries {
				cursor := record.first + uint64(i)
				remote := historyEntries[cursor]
				if remote == nil {
					matched = false
					switch statuses[cursor] {
					case "settled":
						result.HistorySettledEntries++
						result.Blocker = "history_settled"
					case "removed":
						result.HistoryRemovedEntries++
						result.Blocker = "history_removed"
					default:
						result.HistoryMissingEntries++
						result.Blocker = "history_missing"
					}
					result.BlockedAt = cursor
					break
				}
				if !sameAuditEntry(local, remote) && (legacy == nil || !matchesReleasedHTTPBody(local, remote)) {
					matched = false
					result.HistoryMismatchedEntries++
					result.Blocker, result.BlockedAt = "history_entry_mismatch", cursor
					break
				}
			}
			if !matched {
				break
			}
			if legacy != nil {
				legacy.sources = append(legacy.sources, repackStorage{
					first: record.first, last: record.last, block: record.kind == "block", payload: localPayloads[record.first],
				})
			}
			result.ExactMatchedEntries += int64(record.last - record.first + 1)
			result.ExactMatchedEncodedBytes += record.storedBytes
			result.ExactMatchedThrough = record.last
			result.ExactMatchedRows++
			if record.kind == "block" {
				result.ExactMatchedBlocks++
			}
		}
		if result.Blocker != "" {
			break
		}
		pageStart = selected[len(selected)-1].last + 1
	}
	if result.Blocker == "" {
		result.Blocker = auditZeroPrefixBlocker(result)
	}
	return result, nil
}

func readAuditHeader(ctx context.Context, tx *sql.Tx, id string) (auditHeader, error) {
	var h auditHeader
	var cursor int64
	var configuration []byte
	var setup int32
	err := tx.QueryRowContext(ctx, `SELECT ss.id,ss.source_id,ss.cursor,ss.configuration,ss.setup_state,ss.blocked,
		ss.active_turn,ss.active_command,(c.owner IS NOT NULL AND c.lease_until>statement_timestamp()),
		EXISTS(SELECT 1 FROM sampler_command x WHERE x.session_id=ss.id AND x.outcome=$2),
		EXISTS(SELECT 1 FROM sampler_intent x WHERE x.conversation_id=c.id AND x.result_json IS NULL),
		EXISTS(SELECT 1 FROM sampler_cell x WHERE x.conversation_id=c.id AND x.status='live'),
		EXISTS(SELECT 1 FROM sampler_process x WHERE x.conversation_id=c.id AND x.status NOT IN ('exited','exited_unread','abandoned')),
		EXISTS(SELECT 1 FROM sampler_interrupt x WHERE x.conversation_id=c.id AND x.result_json IS NULL)
		FROM sampler_session ss JOIN sampler_conversation c ON c.id=ss.conversation_id WHERE ss.id=$1`,
		id, int32(samplerpb.CommandOutcome_COMMAND_OUTCOME_ACCEPTED)).Scan(&h.id, &h.sourceID, &cursor, &configuration, &setup, &h.blocked,
		&h.activeTurn, &h.activeCommand, &h.liveOwner, &h.queued, &h.intent, &h.cell, &h.process, &h.interrupt)
	if err != nil {
		return auditHeader{}, err
	}
	if cursor < 0 {
		return auditHeader{}, errors.New("negative sampler cursor")
	}
	h.cursor, h.setupState = uint64(cursor), sessionpb.SetupState(setup)
	h.configuration = new(sessionconfig.Configuration)
	if err := proto.Unmarshal(configuration, h.configuration); err != nil {
		return auditHeader{}, fmt.Errorf("decode Session configuration: %w", err)
	}
	return h, nil
}

func auditQuiescenceReasons(h auditHeader) []string {
	var reasons []string
	if h.setupState == sessionpb.SetupState_SETUP_STATE_RUNNING || h.setupState == sessionpb.SetupState_SETUP_STATE_UNSPECIFIED {
		reasons = append(reasons, "setup_not_settled")
	}
	if h.activeTurn.Valid {
		reasons = append(reasons, "active_turn")
	}
	if h.activeCommand.Valid {
		reasons = append(reasons, "active_command")
	}
	if h.blocked {
		reasons = append(reasons, "recovery_block")
	}
	if h.liveOwner {
		reasons = append(reasons, "live_sampler_owner")
	}
	if h.queued {
		reasons = append(reasons, "queued_command")
	}
	if h.intent {
		reasons = append(reasons, "unresolved_intent")
	}
	if h.cell {
		reasons = append(reasons, "live_cell")
	}
	if h.process {
		reasons = append(reasons, "live_process")
	}
	if h.interrupt {
		reasons = append(reasons, "pending_interrupt")
	}
	return reasons
}

type auditHistoryMetadata struct {
	found  bool
	cursor uint64
}

func auditHistoryBinding(ctx context.Context, tx *sql.Tx, h auditHeader, through uint64, legacy *legacyWriterComparison) (auditHistoryMetadata, string, error) {
	identity, executor := h.configuration.GetExecutionIdentity(), h.configuration.GetExecutor().GetTarget()
	if h.sourceID == "" || identity == nil || identity.GetName() == "" || identity.GetUid() == "" ||
		executor == nil || executor.GetNamespace() == "" || executor.GetName() == "" || executor.GetUid() == "" {
		return auditHistoryMetadata{}, "history_sampler_identity_incomplete", nil
	}
	var writerNamespace, writerName, writerUID, writerIdentityUID sql.NullString
	var source, writer, ownerName, ownerUID, environmentName, environmentUID sql.NullString
	var cursor int64
	var feedState []byte
	err := tx.QueryRowContext(ctx, `SELECT source_id,last_cursor,feed_state,writer_service_uri,execution_identity_name,execution_identity_uid,
		environment_name,environment_uid,writer_namespace,writer_name,writer_uid,writer_identity_uid
		FROM session_history WHERE id=$1::uuid`, h.id).
		Scan(&source, &cursor, &feedState, &writer, &ownerName, &ownerUID, &environmentName, &environmentUID,
			&writerNamespace, &writerName, &writerUID, &writerIdentityUID)
	if errors.Is(err, sql.ErrNoRows) {
		return auditHistoryMetadata{}, "history_session_missing", nil
	}
	if err != nil {
		return auditHistoryMetadata{}, "", err
	}
	if cursor < 0 {
		return auditHistoryMetadata{}, "history_cursor_invalid", nil
	}
	meta := auditHistoryMetadata{found: true, cursor: uint64(cursor)}
	writerMatches := writer.Valid && writer.String == journalAuditWriter
	if legacy != nil {
		account := legacy.writer.GetAccount()
		writerMatches = !writer.Valid && !writerIdentityUID.Valid && writerNamespace.String == account.GetNamespace() &&
			writerName.String == account.GetName() && writerUID.String == legacy.writer.GetUid()
	}
	if !source.Valid || source.String != h.sourceID || !writerMatches ||
		!ownerName.Valid || ownerName.String != identity.GetName() || !ownerUID.Valid || ownerUID.String != identity.GetUid() ||
		!environmentName.Valid || environmentName.String != executor.GetName() ||
		!environmentUID.Valid || environmentUID.String != executor.GetUid() {
		return meta, "history_binding_mismatch", nil
	}
	if meta.cursor < through {
		return meta, "history_tail_behind", nil
	}
	if meta.cursor > h.cursor {
		return meta, "history_cursor_ahead", nil
	}
	if len(feedState) != 0 {
		feed := new(historypb.SessionFeedState)
		if err := proto.Unmarshal(feedState, feed); err != nil {
			return meta, "history_feed_state_invalid", nil
		}
		if feed.GetSealed() != nil {
			return meta, "history_session_sealed", nil
		}
	}
	return meta, "", nil
}

type (
	auditLocalMetadata struct {
		kind        string
		first, last uint64
		storedBytes int64
		entries     []*eventlogpb.EventEntry
	}
)

func readAuditLocalMetadata(ctx context.Context, tx *sql.Tx, id string, after, through uint64, limit int) ([]auditLocalMetadata, error) {
	rows, err := tx.QueryContext(ctx, `SELECT storage,first_sequence,last_sequence,stored_bytes FROM (
		SELECT 'row'::text storage,sequence first_sequence,sequence last_sequence,octet_length(entry)::bigint stored_bytes
		FROM sampler_event WHERE session_id=$1 AND sequence>$2 AND sequence<=$3
		UNION ALL SELECT 'block'::text,first_sequence,last_sequence,octet_length(payload)::bigint
		FROM sampler_event_block WHERE session_id=$1 AND first_sequence>$2 AND first_sequence<=$3
	) records ORDER BY first_sequence LIMIT $4`, id, after, through, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []auditLocalMetadata
	for rows.Next() {
		var r auditLocalMetadata
		var first, last int64
		if err := rows.Scan(&r.kind, &first, &last, &r.storedBytes); err != nil {
			return nil, err
		}
		if first < 0 || last < 0 {
			return nil, errors.New("negative local journal range")
		}
		r.first, r.last = uint64(first), uint64(last)
		result = append(result, r)
	}
	return result, rows.Err()
}

func readAuditLocalPayloads(ctx context.Context, tx *sql.Tx, id string, records []auditLocalMetadata) (map[uint64][]byte, error) {
	var rowsIDs, blockIDs []int64
	for _, r := range records {
		if r.kind == "row" {
			rowsIDs = append(rowsIDs, int64(r.first))
		} else {
			blockIDs = append(blockIDs, int64(r.first))
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT storage,first_sequence,payload FROM (
		SELECT 'row'::text storage,sequence first_sequence,entry payload FROM sampler_event WHERE session_id=$1 AND sequence=ANY($2::integer[])
		UNION ALL SELECT 'block'::text,first_sequence,payload FROM sampler_event_block WHERE session_id=$1 AND first_sequence=ANY($3::integer[])
	) records ORDER BY first_sequence`, id, pq.Array(rowsIDs), pq.Array(blockIDs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[uint64][]byte, len(records))
	for rows.Next() {
		var kind string
		var first int64
		var payload []byte
		if err := rows.Scan(&kind, &first, &payload); err != nil {
			return nil, err
		}
		result[uint64(first)] = payload
	}
	return result, rows.Err()
}

func decodeAuditLocalRecord(meta auditLocalMetadata, payload []byte) ([]*eventlogpb.EventEntry, string, error) {
	if meta.kind == "row" {
		if blockPayloadInEventRow(payload) {
			return nil, "journal_unsupported_row", nil
		}
		entry := new(eventlogpb.EventEntry)
		if err := eventcodec.Decode(payload, entry); err != nil {
			return nil, "journal_invalid_row", err
		}
		if entry.GetCursor() != meta.first || entry.GetEvent() == nil {
			return nil, "journal_invalid_row", fmt.Errorf("invalid EventEntry at %d", meta.first)
		}
		return []*eventlogpb.EventEntry{entry}, "", nil
	}
	frames, classification, err := decodeJournalBlock(payload, meta.first, meta.last)
	if err != nil {
		return nil, "journal_" + string(classification) + "_block", err
	}
	entries := make([]*eventlogpb.EventEntry, len(frames))
	for i, frame := range frames {
		entry, err := decodeJournalEvent(frame, meta.first+uint64(i))
		if err != nil {
			return nil, "journal_invalid_block", err
		}
		entries[i] = entry
	}
	return entries, "", nil
}

func auditInlineBodyCursor(entries []*eventlogpb.EventEntry) uint64 {
	for _, entry := range entries {
		if isLegacyInlineProviderHTTPBody(entry) {
			return entry.GetCursor()
		}
	}
	return 0
}

func auditBoundaryBlocker(tailThrough, checkpoint, first uint64) (string, uint64) {
	if checkpoint < tailThrough {
		return "export_lag_block_boundary", first
	}
	return "recent_tail_block_boundary", first
}

func auditZeroPrefixBlocker(s JournalAuditSession) string {
	switch {
	case s.ExactMatchedEntries > 0:
		return "prefix_matched_unprotected"
	case !s.CheckpointFound:
		return "export_checkpoint_missing"
	case s.ExportLagEntries > 0:
		return "export_lag"
	case s.RecentTailEntries > 0:
		return "recent_tail"
	default:
		return "no_candidate_prefix"
	}
}

func sameAuditEntry(a, b *eventlogpb.EventEntry) bool {
	if !proto.Equal(a, b) {
		return false
	}
	left, err := proto.MarshalOptions{Deterministic: true}.Marshal(a)
	if err != nil {
		return false
	}
	right, err := proto.MarshalOptions{Deterministic: true}.Marshal(b)
	return err == nil && string(left) == string(right)
}

type auditHistoryRecord struct {
	kind                string
	cursor, first, last uint64
	eventKind           int32
	cursors, sizes      pq.Int64Array
	payload             []byte
	storedBytes         int64
}

func readAuditHistoryEntries(ctx context.Context, tx *sql.Tx, sessionID string, cursors []int64, byteLimit int64) (map[uint64]*eventlogpb.EventEntry, map[uint64]string, int64, int64, bool, error) {
	entries := make(map[uint64]*eventlogpb.EventEntry, len(cursors))
	statuses := make(map[uint64]string)
	if len(cursors) == 0 || len(cursors) > journalAuditPageEntries {
		return nil, nil, 0, 0, false, errors.New("History audit page is outside its bounds")
	}
	first, last := uint64(cursors[0]), uint64(cursors[len(cursors)-1])
	// Select blocks by actual cursor membership, with interval bounds to keep the
	// page seek bounded. Membership includes sparse blocks of every kind that
	// cross the page boundary.
	metaRows, err := tx.QueryContext(ctx, `SELECT storage,cursor,first_cursor,last_cursor,stored_bytes FROM (
		SELECT 'row'::text storage,cursor,0::bigint first_cursor,0::bigint last_cursor,octet_length(payload)::bigint stored_bytes
		FROM session_event WHERE session_id=$1 AND cursor=ANY($2::bigint[])
		UNION ALL SELECT 'block'::text,NULL::bigint,first_cursor,last_cursor,octet_length(payload)::bigint
		FROM session_event_block WHERE session_id=$1 AND first_cursor<=$3 AND last_cursor>=$4
			AND cursors && $2::bigint[]
	) records LIMIT $5`, sessionID, pq.Array(cursors), last, first, len(cursors)*2+1)
	if err != nil {
		return nil, nil, 0, 0, false, err
	}
	var keys []auditHistoryRecord
	var totalBytes int64
	for metaRows.Next() {
		var record auditHistoryRecord
		var cursor, blockFirst, blockLast sql.NullInt64
		if err := metaRows.Scan(&record.kind, &cursor, &blockFirst, &blockLast, &record.storedBytes); err != nil {
			metaRows.Close()
			return nil, nil, 0, 0, false, err
		}
		if cursor.Valid {
			record.cursor = uint64(cursor.Int64)
		}
		if blockFirst.Valid {
			record.first = uint64(blockFirst.Int64)
		}
		if blockLast.Valid {
			record.last = uint64(blockLast.Int64)
		}
		totalBytes += record.storedBytes
		keys = append(keys, record)
	}
	if err := metaRows.Err(); err != nil {
		metaRows.Close()
		return nil, nil, 0, 0, false, err
	}
	metaRows.Close()
	if len(keys) > len(cursors)*2 || totalBytes > byteLimit {
		return nil, nil, 0, totalBytes, true, nil
	}
	var rowCursors, blockFirsts []int64
	for _, record := range keys {
		if record.kind == "row" {
			rowCursors = append(rowCursors, int64(record.cursor))
		} else {
			blockFirsts = append(blockFirsts, int64(record.first))
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT storage,cursor,first_cursor,last_cursor,kind,cursors,sizes,payload FROM (
		SELECT 'row'::text storage,cursor,0::bigint first_cursor,0::bigint last_cursor,kind,NULL::bigint[] cursors,NULL::integer[] sizes,payload
		FROM session_event WHERE session_id=$1 AND cursor=ANY($2::bigint[])
		UNION ALL SELECT 'block'::text,NULL::bigint,first_cursor,last_cursor,kind,cursors,sizes,payload
		FROM session_event_block WHERE session_id=$1 AND first_cursor=ANY($3::bigint[])
	) records ORDER BY storage,first_cursor,cursor`, sessionID, pq.Array(rowCursors), pq.Array(blockFirsts))
	if err != nil {
		return nil, nil, 0, 0, false, err
	}
	var records []auditHistoryRecord
	for rows.Next() {
		var record auditHistoryRecord
		var cursor, blockFirst, blockLast sql.NullInt64
		var kind sql.NullInt64
		if err := rows.Scan(&record.kind, &cursor, &blockFirst, &blockLast, &kind, &record.cursors, &record.sizes, &record.payload); err != nil {
			rows.Close()
			return nil, nil, 0, 0, false, err
		}
		if cursor.Valid {
			record.cursor = uint64(cursor.Int64)
		}
		if blockFirst.Valid {
			record.first = uint64(blockFirst.Int64)
		}
		if blockLast.Valid {
			record.last = uint64(blockLast.Int64)
		}
		if kind.Valid {
			record.eventKind = int32(kind.Int64)
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, nil, 0, 0, false, err
	}
	rows.Close()
	for _, record := range records {
		if record.kind == "row" {
			entry := new(eventlogpb.EventEntry)
			if err := proto.Unmarshal(record.payload, entry); err != nil || entry.GetCursor() != record.cursor || entry.GetEvent() == nil || eventKind(entry) != record.eventKind {
				return nil, nil, 0, 0, false, fmt.Errorf("invalid History event row at cursor %d", record.cursor)
			}
			if entries[record.cursor] != nil {
				return nil, nil, 0, 0, false, fmt.Errorf("overlapping History storage at cursor %d", record.cursor)
			}
			entries[record.cursor] = entry
			continue
		}
		frames, err := eventblock.Decode(record.payload)
		if err != nil {
			return nil, nil, 0, 0, false, fmt.Errorf("decode History block at %d: %w", record.first, err)
		}
		if len(frames) != len(record.cursors) || len(frames) != len(record.sizes) || len(frames) == 0 ||
			record.cursors[0] != int64(record.first) || record.cursors[len(record.cursors)-1] != int64(record.last) {
			return nil, nil, 0, 0, false, fmt.Errorf("History block index disagrees at %d", record.first)
		}
		var previous uint64
		for i, frame := range frames {
			entry := new(eventlogpb.EventEntry)
			if err := proto.Unmarshal(frame, entry); err != nil || entry.GetEvent() == nil || entry.GetCursor() != uint64(record.cursors[i]) ||
				entry.GetCursor() < record.first || entry.GetCursor() > record.last || (i > 0 && entry.GetCursor() <= previous) ||
				int64(len(frame)) != record.sizes[i] || eventKind(entry) != record.eventKind {
				return nil, nil, 0, 0, false, fmt.Errorf("invalid History block entry at %d", record.first)
			}
			previous = entry.GetCursor()
			if entries[entry.GetCursor()] != nil {
				return nil, nil, 0, 0, false, fmt.Errorf("overlapping History storage at cursor %d", entry.GetCursor())
			}
			entries[entry.GetCursor()] = entry
		}
	}
	for _, tableAndKind := range []struct{ table, kind string }{{"session_event_settled_range", "settled"}, {"session_event_removed_range", "removed"}} {
		ranges, err := tx.QueryContext(ctx, `SELECT first_cursor,last_cursor FROM `+tableAndKind.table+` WHERE session_id=$1 AND first_cursor<=$3 AND last_cursor>=$2 ORDER BY first_cursor`, sessionID, first, last)
		if err != nil {
			return nil, nil, 0, 0, false, err
		}
		for ranges.Next() {
			var lo, hi uint64
			if err := ranges.Scan(&lo, &hi); err != nil {
				ranges.Close()
				return nil, nil, 0, 0, false, err
			}
			for cursor := max(first, lo); cursor <= min(last, hi); cursor++ {
				if entries[cursor] != nil {
					ranges.Close()
					return nil, nil, 0, 0, false, fmt.Errorf("History cursor %d is retained and %s", cursor, tableAndKind.kind)
				}
				statuses[cursor] = tableAndKind.kind
			}
		}
		if err := ranges.Err(); err != nil {
			ranges.Close()
			return nil, nil, 0, 0, false, err
		}
		ranges.Close()
	}
	for cursor := range entries {
		if statuses[cursor] != "" {
			return nil, nil, 0, 0, false, fmt.Errorf("History cursor %d has conflicting storage status", cursor)
		}
	}
	return entries, statuses, int64(len(records)), totalBytes, false, nil
}

func eventKind(entry *eventlogpb.EventEntry) int32 {
	message := entry.GetEvent().ProtoReflect()
	field := message.WhichOneof(message.Descriptor().Oneofs().ByName("observation"))
	if field == nil {
		return 0
	}
	return int32(field.Number())
}
