package projection

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/history_service/internal/sqlcdb"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/sessionfold"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/settledcursors"
	"github.com/google/uuid"

	"google.golang.org/protobuf/proto"
)

// ErrInconsistentFold means the stored fold rows disagree with each other or with the history, so the
// fold cannot advance until they are repaired or rebuilt.
var ErrInconsistentFold = errors.New("inconsistent Session view fold")

// ReplicationError means the journal writer stream conflicts with the archived prefix or skips an entry, or the
// fold's epoch must be reset.
type ReplicationError struct {
	// Cursor is the entry the conflict was found at, when it names one.
	Cursor  *uint64
	Message string
}

func (e *ReplicationError) Error() string { return e.Message }

func replication(cursor *uint64, format string, args ...any) *ReplicationError {
	return &ReplicationError{Cursor: cursor, Message: fmt.Sprintf(format, args...)}
}

type checkpoint struct {
	sourceID        *string
	projectionEpoch string
	throughCursor   uint64
}

func lockCheckpoint(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID) (*checkpoint, error) {
	var found checkpoint
	lockCheckpointRow, err := sqlcdb.New(tx).LockCheckpoint(ctx, sessionID)
	found.sourceID = lockCheckpointRow.SourceID
	found.projectionEpoch = lockCheckpointRow.ProjectionEpoch
	found.throughCursor = uint64(lockCheckpointRow.ThroughCursor)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &found, err
}

func insertEntity(ctx context.Context, tx *sql.Tx, entity *historypb.SessionViewEntity, index uint64) (uint64, error) {
	kind, err := sessionfold.EntityKindOf(entity)
	if err != nil {
		return 0, err
	}
	pending := entity.GetCommand() != nil && entity.GetCommand().GetOutcome() == historypb.SessionViewCommandOutcome_SESSION_VIEW_COMMAND_OUTCOME_PENDING
	if err := sessionfold.ValidateEntity(entity, pending); err != nil {
		return 0, err
	}
	variant, err := sessionfold.EntityState(entity)
	if err != nil {
		return 0, err
	}
	state, err := proto.Marshal(variant)
	if err != nil {
		return 0, err
	}
	insertEntityRow, err := sqlcdb.New(tx).InsertEntity(ctx, sqlcdb.InsertEntityParams{
		SessionID:       uuid.MustParse(entity.SessionId),
		ProjectionEpoch: entity.ProjectionEpoch,
		EntityKind:      string(kind),
		EntityID:        entity.EntityId,
		Cursor:          int64(entity.Cursor),
		RevisionCursor:  int64(entity.RevisionCursor),
		Pending:         pending,
		State:           state,
		EntityIndex:     int64(index),
	})
	stored := uint64(insertEntityRow)
	return stored, err
}

// RecordEmptySessionFold materializes an authenticated writer's empty prefix, without inventing an Event or its
// source. It reports whether it did: a Session view that already has a fold is left alone.
func RecordEmptySessionFold(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, projectionEpoch string) (bool, error) {
	q := sqlcdb.New(tx)
	exists, err := q.HasCheckpoint(ctx, sessionID)
	if err != nil {
		return false, err
	}
	if exists {
		return false, nil
	}
	entity := &historypb.SessionViewEntity{
		SessionId: sessionID.String(), ProjectionEpoch: projectionEpoch, EntityId: "current",
		Entity: &historypb.SessionViewEntity_ViewState{ViewState: &historypb.SessionViewState{
			Controls: &historypb.SessionViewControls{}, Operational: &historypb.SessionViewOperational{Status: historypb.SessionViewFeedStatus_SESSION_VIEW_FEED_STATUS_ACTIVE},
		}},
	}
	if _, err := insertEntity(ctx, tx, entity, 0); err != nil {
		return false, err
	}
	err = q.InsertCheckpoint(ctx, sessionID, projectionEpoch)
	return true, err
}

// RecordSessionFold folds an archived page into the Session view's rows, in the transaction the caller fences with
// its lease. The page must carry entries, all from sourceID.
func RecordSessionFold(
	ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, sourceID string,
	page *historypb.ReadSessionEventsResponse, projectionEpoch string,
) error {
	if len(page.GetEntries()) == 0 {
		return errors.New("a fold records a page with entries")
	}
	firstCursor := page.GetEntries()[0].GetCursor()
	stored, err := lockCheckpoint(ctx, tx, sessionID)
	if err != nil {
		return err
	}
	var state sessionfold.ViewState
	var operational *historypb.SessionViewOperational
	if stored == nil {
		if state, err = sessionfold.Initial(sourceID, projectionEpoch); err != nil {
			return err
		}
	} else {
		switch {
		case stored.sourceID == nil && stored.throughCursor != 0:
			return replication(nil, "nonempty fold has no Event source")
		case stored.sourceID != nil && *stored.sourceID != sourceID:
			return replication(&firstCursor, "Session view fold source changed at cursor %d", firstCursor)
		case stored.projectionEpoch != projectionEpoch:
			return replication(&firstCursor, "Session view fold epoch %q must be reset for %q", stored.projectionEpoch, projectionEpoch)
		}
		if state, operational, err = foldState(ctx, tx, sessionID, sourceID, stored); err != nil {
			return err
		}
	}
	batch := sessionfold.EventBatch{
		SourceID: sourceID, AfterCursor: state.Position.ThroughCursor, Entries: page.GetEntries(),
		Settled: settledcursors.Unstored(page),
	}
	prior, err := priorEntities(ctx, tx, sessionID, stored, batch)
	if err != nil {
		return err
	}
	result, err := sessionfold.Advance(state, batch, prior)
	if err != nil {
		return err
	}
	if err := writePayloads(ctx, tx, sessionID, result.PayloadWrites); err != nil {
		return err
	}
	extents, err := payloadExtents(ctx, tx, sessionID, sessionfold.PayloadReferences(result))
	if err != nil {
		return err
	}
	rows, err := sessionfold.OrderedEntityRows(sessionID, result, extents, operational)
	if err != nil {
		return err
	}
	// Numbered here rather than in the fold, which reports upserts without saying which are new.
	next, err := nextEntityIndex(ctx, tx, sessionID, result.State.Position.ProjectionEpoch)
	if err != nil {
		return err
	}
	for _, row := range rows {
		index, err := insertEntity(ctx, tx, row, next)
		if err != nil {
			return err
		}
		next = max(next, index+1)
	}
	for _, evidence := range result.EvidenceUpserts {
		if err := sqlcdb.New(tx).InsertEvidence(ctx, sqlcdb.InsertEvidenceParams{
			SessionID:         sessionID,
			ProjectionEpoch:   evidence.ProjectionEpoch,
			EntityCursor:      int64(evidence.EntityCursor),
			ObservationCursor: int64(evidence.ObservationCursor),
		}); err != nil {
			return err
		}
		for _, sequence := range evidence.SourceSequences {
			if err := sqlcdb.New(tx).InsertNativeLink(ctx, sqlcdb.InsertNativeLinkParams{
				SessionID:         sessionID,
				ProjectionEpoch:   evidence.ProjectionEpoch,
				EntityCursor:      int64(evidence.EntityCursor),
				ObservationCursor: int64(evidence.ObservationCursor),
				SourceSequence:    int64(sequence),
			}); err != nil {
				return err
			}
		}
	}
	if err := ForgetSettled(ctx, tx, sessionID, result.State.Position.ProjectionEpoch, page.GetSettlements()); err != nil {
		return err
	}
	position := result.State.Position
	return sqlcdb.New(tx).UpsertCheckpoint(ctx, sqlcdb.UpsertCheckpointParams{
		SessionID:       sessionID,
		SourceID:        &position.SourceID,
		ProjectionEpoch: position.ProjectionEpoch,
		ThroughCursor:   int64(position.ThroughCursor),
	})
}

// SkipRemovedSuffix advances the fold over trailing cursors a cleanup deleted from stored history. They hold
// no entry to fold, but the fold is behind until its checkpoint and current view reach the end of the
// committed prefix.
func SkipRemovedSuffix(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, throughCursor uint64) error {
	q := sqlcdb.New(tx)
	stored, err := lockCheckpoint(ctx, tx, sessionID)
	if err != nil {
		return err
	}
	if stored == nil || stored.sourceID == nil {
		return replication(nil, "an Event source is required to advance the fold")
	}
	if err := q.SkipRemovedSuffix(ctx, sessionID, int64(throughCursor)); err != nil {
		return err
	}
	return q.MoveEntityCursor(ctx, sqlcdb.MoveEntityCursorParams{
		SessionID:       sessionID,
		ProjectionEpoch: stored.projectionEpoch,
		Cursor:          int64(throughCursor),
		EntityKind:      string(sessionfold.KindViewState),
	})
}

// ForgetSettled drops evidence of deltas folded before their item settled. The normal fold calls it
// with the completion's page; historical settlement calls it under the Session's projection lease.
func ForgetSettled(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, projectionEpoch string, settlements []*historypb.SettledDeltas) error {
	q := sqlcdb.New(tx)
	for _, settlement := range settlements {
		entityCursor, err := q.FindEntity(ctx, sqlcdb.FindEntityParams{
			SessionID:       sessionID,
			ProjectionEpoch: projectionEpoch,
			EntityKind:      string(sessionfold.KindItem),
			EntityID:        settlement.GetItemId(),
		})
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		params := sqlcdb.DeleteSettledLinksParams{SessionID: sessionID, ProjectionEpoch: projectionEpoch, EntityCursor: entityCursor}
		for _, span := range settlement.GetRanges() {
			params.Firsts = append(params.Firsts, int64(span.GetFirst()))
			params.Lasts = append(params.Lasts, int64(span.GetLast()))
		}
		if err := q.DeleteSettledLinks(ctx, params); err != nil {
			return err
		}
		if err := q.DeleteSettledEvidence(ctx, sqlcdb.DeleteSettledEvidenceParams(params)); err != nil {
			return err
		}
	}
	return nil
}

// foldState reads the fold state the stored checkpoint, whose source is sourceID, and current view row hold.
func foldState(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, sourceID string, stored *checkpoint) (sessionfold.ViewState, *historypb.SessionViewOperational, error) {
	view, err := readViewState(ctx, tx, sessionID, stored.projectionEpoch)
	if err != nil {
		return sessionfold.ViewState{}, nil, err
	}
	return sessionfold.ViewState{
		Position: sessionfold.Position{SourceID: sourceID, ProjectionEpoch: stored.projectionEpoch, ThroughCursor: stored.throughCursor},
		Controls: sessionfold.Controls{
			AppliedModel: view.Controls.AppliedModel, AppliedReasoningEffort: view.Controls.AppliedReasoningEffort,
			ActiveTurnID: view.Controls.ActiveTurnId, HarnessState: view.Controls.HarnessState,
		},
	}, view.Operational, nil
}

func readViewState(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, projectionEpoch string) (*historypb.SessionViewState, error) {
	state, err := sqlcdb.New(tx).ViewState(ctx, sessionID, projectionEpoch, string(sessionfold.KindViewState))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: Session view checkpoint has no current controls", ErrInconsistentFold)
	}
	if err != nil {
		return nil, err
	}
	return sessionfold.ReadViewState(state)
}

// SetOperational records the feed's operational state at the fold's checkpoint, and reports whether the
// stored state changed. A Session without a fold is left alone.
func SetOperational(
	ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, status historypb.SessionViewFeedStatus, message *string, errorCursor *uint64,
) (bool, error) {
	q := sqlcdb.New(tx)
	checkpoint, err := q.ReadOperationalCheckpoint(ctx, sessionID)
	throughCursor := uint64(checkpoint.ThroughCursor)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	view, err := readViewState(ctx, tx, sessionID, checkpoint.ProjectionEpoch)
	if err != nil {
		return false, err
	}
	operational := &historypb.SessionViewOperational{Status: status, LastVerifiedCursor: throughCursor}
	if message != nil {
		operational.FeedError = &historypb.SessionViewFeedError{Cursor: errorCursor, Message: *message}
	}
	if err := sessionfold.ValidateOperational(operational); err != nil {
		return false, err
	}
	if proto.Equal(view.Operational, operational) {
		return false, nil
	}
	view.Operational = operational
	state, err := proto.Marshal(view)
	if err != nil {
		return false, err
	}
	result, err := q.SetOperational(ctx, sqlcdb.SetOperationalParams{
		SessionID:       sessionID,
		ProjectionEpoch: checkpoint.ProjectionEpoch,
		EntityKind:      string(sessionfold.KindViewState),
		State:           state,
	})
	if err != nil {
		return false, err
	}
	return result == 1, nil
}

// priorEntities loads the rows folding batch reads back as prior state: only those it touches.
func priorEntities(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, stored *checkpoint, batch sessionfold.EventBatch) (sessionfold.PriorEntities, error) {
	required := sessionfold.Touched(batch)
	prior := sessionfold.PriorEntities{
		Items:    map[string]*sessionfold.Item{},
		Commands: map[string]*sessionfold.CommandSummary{},
		Bodies:   map[sessionfold.PayloadRef]string{},
	}
	for _, itemID := range required.ItemIDs {
		prior.Items[itemID] = nil
	}
	for _, commandID := range required.CommandIDs {
		prior.Commands[commandID] = nil
	}
	if stored == nil {
		return prior, nil
	}
	rows, err := sqlcdb.New(tx).PriorEntities(ctx, sqlcdb.PriorEntitiesParams{
		SessionID:       sessionID,
		ProjectionEpoch: stored.projectionEpoch,
		ItemKind:        string(sessionfold.KindItem),
		CommandKind:     string(sessionfold.KindCommand),
		ItemIds:         required.ItemIDs,
		CommandIds:      required.CommandIDs,
	})
	if err != nil {
		return prior, err
	}

	for _, priorEntitiesRow := range rows {
		entity := &historypb.SessionViewEntity{SessionId: sessionID.String(), ProjectionEpoch: stored.projectionEpoch}
		kind := sessionfold.EntityKind(priorEntitiesRow.EntityKind)
		entity.EntityId = priorEntitiesRow.EntityID
		entity.Cursor = uint64(priorEntitiesRow.Cursor)
		entity.RevisionCursor = uint64(priorEntitiesRow.RevisionCursor)
		if err := sessionfold.ParseEntity(entity, kind, priorEntitiesRow.Pending, priorEntitiesRow.State); err != nil {
			return prior, err
		}
		switch kind {
		case sessionfold.KindItem:
			item, err := sessionfold.ItemFromEntity(entity)
			if err != nil {
				return prior, err
			}
			prior.Items[entity.EntityId] = &item
		case sessionfold.KindCommand:
			command, err := sessionfold.CommandFromEntity(entity)
			if err != nil {
				return prior, err
			}
			prior.Commands[entity.EntityId] = &command
		}
	}

	var completed []sessionfold.PayloadRef
	for _, completion := range required.Completed {
		item := prior.Items[completion.ItemID]
		if item == nil {
			continue
		}
		reference, err := item.Payload(completion.Field)
		if err != nil {
			return prior, err
		}
		if reference != nil && !slices.Contains(completed, *reference) {
			completed = append(completed, *reference)
		}
	}
	prior.Bodies, err = payloadBodies(ctx, tx, sessionID, completed)
	return prior, err
}

// payloadBodies returns each reference's whole text: its generation's chunks, as far as the reference spans them.
func payloadBodies(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, references []sessionfold.PayloadRef) (map[sessionfold.PayloadRef]string, error) {
	q := sqlcdb.New(tx)
	bodies := map[sessionfold.PayloadRef]string{}
	extents, err := payloadExtents(ctx, tx, sessionID, references)
	if err != nil {
		return nil, err
	}
	for _, reference := range references {
		extent, ok := extents[reference]
		if !ok {
			return nil, fmt.Errorf("%w: payload %s of %s has no manifest", ErrInconsistentFold, reference.Field, reference.OwnerID)
		}
		field, err := payloadFieldSQLName(reference.Field)
		if err != nil {
			return nil, err
		}
		rows, err := q.PayloadBodies(ctx, sqlcdb.PayloadBodiesParams{
			SessionID:       sessionID,
			ProjectionEpoch: reference.ProjectionEpoch,
			OwnerCursor:     int64(reference.OwnerCursor),
			OwnerID:         reference.OwnerID,
			Field:           field,
			Generation:      int64(reference.Generation),
			ChunkIndex:      int64(extent),
		})
		if err != nil {
			return nil, err
		}
		var body string
		for _, row := range rows {
			chunk := string(row.Content)
			// A row stored before `content` existed, until the `payload_chunk_content` background migration fills it.
			// CLEANUP(added 2026-12-30): Remove with the `text` write (see jsonString).
			if row.Content == nil {
				if err := json.Unmarshal(row.Text, &chunk); err != nil {
					return nil, err
				}
			}
			body += chunk
		}

		bodies[reference] = body
	}
	return bodies, nil
}

// payloadExtents returns how many chunks each stored reference spans, from the manifest of the revision it names.
func payloadExtents(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, references []sessionfold.PayloadRef) (map[sessionfold.PayloadRef]uint64, error) {
	extents := map[sessionfold.PayloadRef]uint64{}
	if len(references) == 0 {
		return extents, nil
	}
	params := sqlcdb.PayloadExtentsParams{SessionID: sessionID}
	for _, reference := range references {
		field, err := payloadFieldSQLName(reference.Field)
		if err != nil {
			return nil, err
		}
		params.Epochs = append(params.Epochs, reference.ProjectionEpoch)
		params.OwnerCursors = append(params.OwnerCursors, int64(reference.OwnerCursor))
		params.Owners = append(params.Owners, reference.OwnerID)
		params.Fields = append(params.Fields, field)
		params.RevisionCursors = append(params.RevisionCursors, int64(reference.RevisionCursor))
		params.Generations = append(params.Generations, int64(reference.Generation))
	}
	rows, err := sqlcdb.New(tx).PayloadExtents(ctx, params)
	if err != nil {
		return nil, err
	}

	for _, payloadExtentsRow := range rows {
		var reference sessionfold.PayloadRef
		reference.ProjectionEpoch = payloadExtentsRow.ProjectionEpoch
		reference.OwnerCursor = uint64(payloadExtentsRow.OwnerCursor)
		reference.OwnerID = payloadExtentsRow.OwnerID
		reference.RevisionCursor = uint64(payloadExtentsRow.RevisionCursor)
		reference.Generation = uint64(payloadExtentsRow.Generation)
		count := uint64(payloadExtentsRow.ChunkCount)
		if reference.Field, err = payloadFieldFromSQLName(payloadExtentsRow.Field); err != nil {
			return nil, err
		}
		extents[reference] = count
	}
	return extents, nil
}

func nextEntityIndex(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, projectionEpoch string) (uint64, error) {
	lastEntityIndexRow, err := sqlcdb.New(tx).LastEntityIndex(ctx, sessionID, projectionEpoch)
	if err != nil {
		return 0, err
	}
	return uint64(lastEntityIndexRow + 1), nil
}
