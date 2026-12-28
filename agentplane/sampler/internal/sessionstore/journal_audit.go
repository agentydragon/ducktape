package sessionstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/eventcodec"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	historyaudit "github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore/historyaudit"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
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
		session, err := s.auditJournalSession(ctx, historyDB, id, options)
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
		var err error
		ids, err = sqlcdb.New(tx).ListJournalSessions(ctx, "", int32(o.MaxSessions+1))
		return err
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

func (s *Store) auditJournalSession(ctx context.Context, historyDB *sql.DB, id string, o JournalAuditOptions) (JournalAuditSession, error) {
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
	if checkpoint, err := sqlcdb.New(samplerTx).ExportCheckpoint(ctx, id, o.Destination); err == nil {
		result.Checkpoint, result.CheckpointFound = uint64(checkpoint), true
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

	meta, reason, err := auditHistoryBinding(ctx, historyTx, header, through)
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
			entries, blocker, err := decodeAuditLocalRecord(s.eventBlockProfile.ReadLimits, selected[i], payload)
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
			if cursor := auditInlineBodyCursor(entries); cursor != 0 {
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
		historyEntries, statuses, rowsRead, bytesRead, overLimit, err := readAuditHistoryEntries(ctx, s.eventBlockProfile.ReadLimits, historyTx, id, cursors, o.MaxEncodedBytesPerSession-result.HistoryEncodedBytesRead)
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
				if !sameAuditEntry(local, remote) {
					matched = false
					result.HistoryMismatchedEntries++
					result.Blocker, result.BlockedAt = "history_entry_mismatch", cursor
					break
				}
			}
			if !matched {
				break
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
	row, err := sqlcdb.New(tx).AuditHeader(ctx, acceptedOutcome, id)
	if err != nil {
		return auditHeader{}, err
	}
	if row.Cursor < 0 {
		return auditHeader{}, errors.New("negative sampler cursor")
	}
	h := auditHeader{
		id: row.ID, sourceID: row.SourceID, cursor: uint64(row.Cursor), configuration: new(sessionconfig.Configuration),
		setupState: sessionpb.SetupState(row.SetupState), blocked: row.Blocked, activeTurn: row.ActiveTurn,
		activeCommand: row.ActiveCommand, liveOwner: row.LiveOwner, queued: row.Queued, intent: row.Intent, cell: row.Cell,
		process: row.Process, interrupt: row.Interrupt,
	}
	if err := proto.Unmarshal(row.Configuration, h.configuration); err != nil {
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

func auditHistoryBinding(ctx context.Context, tx *sql.Tx, h auditHeader, through uint64) (auditHistoryMetadata, string, error) {
	identity, executor := h.configuration.GetExecutionIdentity(), h.configuration.GetExecutor().GetTarget()
	if h.sourceID == "" || identity == nil || identity.GetName() == "" || identity.GetUid() == "" ||
		!sessionplacement.ValidExecutorLegacy(h.configuration.GetExecutor()) {
		return auditHistoryMetadata{}, "history_sampler_identity_incomplete", nil
	}
	binding, err := historyaudit.New(tx).SessionBinding(ctx, h.id)
	if errors.Is(err, sql.ErrNoRows) {
		return auditHistoryMetadata{}, "history_session_missing", nil
	}
	if err != nil {
		return auditHistoryMetadata{}, "", err
	}
	if binding.LastCursor < 0 {
		return auditHistoryMetadata{}, "history_cursor_invalid", nil
	}
	meta := auditHistoryMetadata{found: true, cursor: uint64(binding.LastCursor)}
	matches := func(value sql.NullString, want string) bool { return value.Valid && value.String == want }
	if !matches(binding.SourceID, h.sourceID) || !matches(binding.WriterServiceURI, journalAuditWriter) ||
		!matches(binding.ExecutionIdentityName, identity.GetName()) || !matches(binding.ExecutionIdentityUID, identity.GetUid()) ||
		(binding.EnvironmentName.Valid && executor.GetName() != "" && binding.EnvironmentName.String != executor.GetName()) || !matches(binding.EnvironmentUID, executor.GetUid()) {
		return meta, "history_binding_mismatch", nil
	}
	if meta.cursor < through {
		return meta, "history_tail_behind", nil
	}
	if meta.cursor > h.cursor {
		return meta, "history_cursor_ahead", nil
	}
	if len(binding.FeedState) != 0 {
		feed := new(historypb.SessionFeedState)
		if err := proto.Unmarshal(binding.FeedState, feed); err != nil {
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
	rows, err := sqlcdb.New(tx).AuditLocalMetadata(ctx, sqlcdb.AuditLocalMetadataParams{
		RowLimit: int32(limit), SessionID: id, After: int32(after), Through: int32(through),
	})
	if err != nil {
		return nil, err
	}
	result := make([]auditLocalMetadata, 0, len(rows))
	for _, row := range rows {
		if row.FirstSequence < 0 || row.LastSequence < 0 {
			return nil, errors.New("negative local journal range")
		}
		result = append(result, auditLocalMetadata{
			kind: row.Storage, first: uint64(row.FirstSequence), last: uint64(row.LastSequence), storedBytes: row.StoredBytes,
		})
	}
	return result, nil
}

func readAuditLocalPayloads(ctx context.Context, tx *sql.Tx, id string, records []auditLocalMetadata) (map[uint64][]byte, error) {
	var rowsIDs, blockIDs []int32
	for _, r := range records {
		if r.kind == "row" {
			rowsIDs = append(rowsIDs, int32(r.first))
		} else {
			blockIDs = append(blockIDs, int32(r.first))
		}
	}
	rows, err := sqlcdb.New(tx).AuditLocalPayloads(ctx, id, rowsIDs, blockIDs)
	if err != nil {
		return nil, err
	}
	result := make(map[uint64][]byte, len(records))
	for _, row := range rows {
		result[uint64(row.FirstSequence)] = row.Payload
	}
	return result, nil
}

func decodeAuditLocalRecord(readLimits blockReadLimits, meta auditLocalMetadata, payload []byte) ([]*eventlogpb.EventEntry, string, error) {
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
	frames, classification, err := decodeJournalBlock(readLimits, payload, meta.first, meta.last)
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
		boundary := entry.GetEvent().GetBoundaryRecord()
		if boundary.GetBoundary() == "provider_wire" && boundary.GetDirection() == "received" &&
			len(boundary.GetPayload()) != 0 {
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

func readAuditHistoryEntries(ctx context.Context, readLimits blockReadLimits, tx *sql.Tx, sessionID string, cursors []int64, byteLimit int64) (map[uint64]*eventlogpb.EventEntry, map[uint64]string, int64, int64, bool, error) {
	entries := make(map[uint64]*eventlogpb.EventEntry, len(cursors))
	statuses := make(map[uint64]string)
	if len(cursors) == 0 || len(cursors) > journalAuditPageEntries {
		return nil, nil, 0, 0, false, errors.New("History audit page is outside its bounds")
	}
	first, last := uint64(cursors[0]), uint64(cursors[len(cursors)-1])
	q := historyaudit.New(tx)
	// A page holds at most two records per cursor; read one more to detect excess.
	limit := int32(len(cursors)*2 + 1)
	rowSizes, err := q.EventRowSizes(ctx, sessionID, cursors, limit)
	if err != nil {
		return nil, nil, 0, 0, false, err
	}
	blockSizes, err := q.EventBlockSizes(ctx, historyaudit.EventBlockSizesParams{
		SessionID: sessionID, Last: int64(last), First: int64(first), Cursors: cursors, RowLimit: limit,
	})
	if err != nil {
		return nil, nil, 0, 0, false, err
	}
	var totalBytes int64
	rowCursors := make([]int64, 0, len(rowSizes))
	for _, row := range rowSizes {
		totalBytes += row.StoredBytes
		rowCursors = append(rowCursors, row.Cursor)
	}
	blockFirsts := make([]int64, 0, len(blockSizes))
	for _, block := range blockSizes {
		totalBytes += block.StoredBytes
		blockFirsts = append(blockFirsts, block.FirstCursor)
	}
	if len(rowSizes)+len(blockSizes) > len(cursors)*2 || totalBytes > byteLimit {
		return nil, nil, 0, totalBytes, true, nil
	}
	blocks, err := q.EventBlocks(ctx, sessionID, blockFirsts)
	if err != nil {
		return nil, nil, 0, 0, false, err
	}
	rows, err := q.EventRows(ctx, sessionID, rowCursors)
	if err != nil {
		return nil, nil, 0, 0, false, err
	}
	for _, block := range blocks {
		frames, err := readLimits.Decode(block.Payload)
		if err != nil {
			return nil, nil, 0, 0, false, fmt.Errorf("decode History block at %d: %w", block.FirstCursor, err)
		}
		if len(frames) != len(block.Cursors) || len(frames) != len(block.Sizes) || len(frames) == 0 ||
			block.Cursors[0] != block.FirstCursor || block.Cursors[len(block.Cursors)-1] != block.LastCursor {
			return nil, nil, 0, 0, false, fmt.Errorf("History block index disagrees at %d", block.FirstCursor)
		}
		var previous uint64
		for i, frame := range frames {
			entry := new(eventlogpb.EventEntry)
			if err := proto.Unmarshal(frame, entry); err != nil || entry.GetEvent() == nil || entry.GetCursor() != uint64(block.Cursors[i]) ||
				entry.GetCursor() < uint64(block.FirstCursor) || entry.GetCursor() > uint64(block.LastCursor) || (i > 0 && entry.GetCursor() <= previous) ||
				len(frame) != int(block.Sizes[i]) || eventKind(entry) != block.Kind {
				return nil, nil, 0, 0, false, fmt.Errorf("invalid History block entry at %d", block.FirstCursor)
			}
			previous = entry.GetCursor()
			if entries[entry.GetCursor()] != nil {
				return nil, nil, 0, 0, false, fmt.Errorf("overlapping History storage at cursor %d", entry.GetCursor())
			}
			entries[entry.GetCursor()] = entry
		}
	}
	for _, row := range rows {
		cursor := uint64(row.Cursor)
		entry := new(eventlogpb.EventEntry)
		if err := proto.Unmarshal(row.Payload, entry); err != nil || entry.GetCursor() != cursor || entry.GetEvent() == nil || eventKind(entry) != row.Kind {
			return nil, nil, 0, 0, false, fmt.Errorf("invalid History event row at cursor %d", cursor)
		}
		if entries[cursor] != nil {
			return nil, nil, 0, 0, false, fmt.Errorf("overlapping History storage at cursor %d", cursor)
		}
		entries[cursor] = entry
	}
	mark := func(status string, lo, hi int64) error {
		for cursor := max(first, uint64(lo)); cursor <= min(last, uint64(hi)); cursor++ {
			if entries[cursor] != nil {
				return fmt.Errorf("History cursor %d is retained and %s", cursor, status)
			}
			statuses[cursor] = status
		}
		return nil
	}
	settled, err := q.SettledRanges(ctx, sessionID, int64(last), int64(first))
	if err != nil {
		return nil, nil, 0, 0, false, err
	}
	for _, r := range settled {
		if err := mark("settled", r.FirstCursor, r.LastCursor); err != nil {
			return nil, nil, 0, 0, false, err
		}
	}
	removed, err := q.RemovedRanges(ctx, sessionID, int64(last), int64(first))
	if err != nil {
		return nil, nil, 0, 0, false, err
	}
	for _, r := range removed {
		if err := mark("removed", r.FirstCursor, r.LastCursor); err != nil {
			return nil, nil, 0, 0, false, err
		}
	}
	for cursor := range entries {
		if statuses[cursor] != "" {
			return nil, nil, 0, 0, false, fmt.Errorf("History cursor %d has conflicting storage status", cursor)
		}
	}
	return entries, statuses, int64(len(rows) + len(blocks)), totalBytes, false, nil
}

func eventKind(entry *eventlogpb.EventEntry) int32 {
	message := entry.GetEvent().ProtoReflect()
	field := message.WhichOneof(message.Descriptor().Oneofs().ByName("observation"))
	if field == nil {
		return 0
	}
	return int32(field.Number())
}
