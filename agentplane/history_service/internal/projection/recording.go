package projection

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/history_service/internal/sqlcdb"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/settledcursors"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/threadfold"
	"github.com/google/uuid"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// ErrInconsistentFold means the stored fold rows disagree with each other or with the history, so the
// fold cannot advance until they are repaired or rebuilt.
var ErrInconsistentFold = errors.New("inconsistent thread fold")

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

func lockCheckpoint(ctx context.Context, tx *sql.Tx, threadID uuid.UUID) (*checkpoint, error) {
	var found checkpoint
	lockCheckpointRow, err := sqlcdb.New(tx).LockCheckpoint(ctx, threadID)
	found.sourceID = lockCheckpointRow.SourceID
	found.projectionEpoch = lockCheckpointRow.ProjectionEpoch
	found.throughCursor = uint64(lockCheckpointRow.ThroughCursor)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &found, err
}

func insertEntity(ctx context.Context, tx *sql.Tx, entity *historypb.ThreadEntity, index uint64) (uint64, error) {
	kind, err := threadfold.EntityKindOf(entity)
	if err != nil {
		return 0, err
	}
	pending := entity.GetCommand() != nil && entity.GetCommand().GetOutcome() == historypb.ThreadCommandOutcome_THREAD_COMMAND_OUTCOME_PENDING
	if err := threadfold.ValidateEntity(entity, pending); err != nil {
		return 0, err
	}
	variant, err := threadfold.EntityState(entity)
	if err != nil {
		return 0, err
	}
	state, err := protojson.Marshal(variant)
	if err != nil {
		return 0, err
	}
	var stored uint64
	insertEntityRow, err := sqlcdb.New(tx).InsertEntity(ctx, sqlcdb.InsertEntityParams{
		ThreadID:        uuid.MustParse(entity.SessionId),
		ProjectionEpoch: entity.ProjectionEpoch,
		EntityKind:      string(kind),
		EntityID:        entity.EntityId,
		Cursor:          int64(entity.Cursor),
		RevisionCursor:  int64(entity.RevisionCursor),
		Pending:         pending,
		State:           state,
		EntityIndex:     int64(index),
	})
	stored = uint64(insertEntityRow)
	return stored, err
}

// RecordEmptyThreadFold materializes an authenticated writer's empty prefix, without inventing an Event or its
// source. It reports whether it did: a Thread that already has a fold is left alone.
func RecordEmptyThreadFold(ctx context.Context, tx *sql.Tx, threadID uuid.UUID, projectionEpoch string) (bool, error) {
	var exists bool
	hasCheckpointRow, err := sqlcdb.New(tx).HasCheckpoint(ctx, threadID)
	exists = hasCheckpointRow
	if err != nil {
		return false, err
	}
	if exists {
		return false, nil
	}
	entity := &historypb.ThreadEntity{
		SessionId: threadID.String(), ProjectionEpoch: projectionEpoch, EntityId: "current",
		Entity: &historypb.ThreadEntity_ViewState{ViewState: &historypb.ThreadViewState{
			Controls: &historypb.ThreadControls{}, Operational: &historypb.ThreadOperational{Status: historypb.ThreadFeedStatus_THREAD_FEED_STATUS_ACTIVE},
		}},
	}
	if _, err := insertEntity(ctx, tx, entity, 0); err != nil {
		return false, err
	}
	err = sqlcdb.New(tx).InsertCheckpoint(ctx, sqlcdb.InsertCheckpointParams{
		ThreadID:        threadID,
		ProjectionEpoch: projectionEpoch,
	})
	return true, err
}

// RecordThreadFold folds an archived page into the Thread's rows, in the transaction the caller fences with
// its lease. The page must carry entries, all from sourceID.
func RecordThreadFold(
	ctx context.Context, tx *sql.Tx, threadID uuid.UUID, sourceID string,
	page *historypb.ReadSessionEventsResponse, projectionEpoch string,
) error {
	if len(page.GetEntries()) == 0 {
		return errors.New("a fold records a page with entries")
	}
	firstCursor := page.GetEntries()[0].GetCursor()
	stored, err := lockCheckpoint(ctx, tx, threadID)
	if err != nil {
		return err
	}
	var state threadfold.ViewState
	var operational *historypb.ThreadOperational
	if stored == nil {
		if state, err = threadfold.Initial(sourceID, projectionEpoch); err != nil {
			return err
		}
	} else {
		switch {
		case stored.sourceID == nil && stored.throughCursor != 0:
			return replication(nil, "nonempty fold has no Event source")
		case stored.sourceID != nil && *stored.sourceID != sourceID:
			return replication(&firstCursor, "thread fold source changed at cursor %d", firstCursor)
		case stored.projectionEpoch != projectionEpoch:
			return replication(&firstCursor, "thread fold epoch %q must be reset for %q", stored.projectionEpoch, projectionEpoch)
		}
		if state, operational, err = foldState(ctx, tx, threadID, sourceID, stored); err != nil {
			return err
		}
	}
	batch := threadfold.EventBatch{
		SourceID: sourceID, AfterCursor: state.Position.ThroughCursor, Entries: page.GetEntries(),
		Settled: settledcursors.Unstored(page),
	}
	prior, err := priorEntities(ctx, tx, threadID, stored, batch)
	if err != nil {
		return err
	}
	result, err := threadfold.Advance(state, batch, prior)
	if err != nil {
		return err
	}
	if err := writePayloads(ctx, tx, threadID, result.PayloadWrites); err != nil {
		return err
	}
	extents, err := payloadExtents(ctx, tx, threadID, threadfold.PayloadReferences(result))
	if err != nil {
		return err
	}
	rows, err := threadfold.OrderedEntityRows(threadID, result, extents, operational)
	if err != nil {
		return err
	}
	// Numbered here rather than in the fold, which reports upserts without saying which are new.
	next, err := nextEntityIndex(ctx, tx, threadID, result.State.Position.ProjectionEpoch)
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
			ThreadID:          threadID,
			ProjectionEpoch:   evidence.ProjectionEpoch,
			EntityCursor:      int64(evidence.EntityCursor),
			ObservationCursor: int64(evidence.ObservationCursor),
		}); err != nil {
			return err
		}
		for _, sequence := range evidence.SourceSequences {
			if err := sqlcdb.New(tx).InsertNativeLink(ctx, sqlcdb.InsertNativeLinkParams{
				ThreadID:          threadID,
				ProjectionEpoch:   evidence.ProjectionEpoch,
				EntityCursor:      int64(evidence.EntityCursor),
				ObservationCursor: int64(evidence.ObservationCursor),
				SourceSequence:    int64(sequence),
			}); err != nil {
				return err
			}
		}
	}
	if err := ForgetSettled(ctx, tx, threadID, result.State.Position.ProjectionEpoch, page.GetSettlements()); err != nil {
		return err
	}
	position := result.State.Position
	err = sqlcdb.New(tx).UpsertCheckpoint(ctx, sqlcdb.UpsertCheckpointParams{
		ThreadID:        threadID,
		SourceID:        &position.SourceID,
		ProjectionEpoch: position.ProjectionEpoch,
		ThroughCursor:   int64(position.ThroughCursor),
	})
	return err
}

// SkipRemovedSuffix advances the fold over trailing cursors a cleanup deleted from stored history. They hold
// no entry to fold, but the fold is behind until its checkpoint and current view reach the end of the
// committed prefix.
func SkipRemovedSuffix(ctx context.Context, tx *sql.Tx, threadID uuid.UUID, throughCursor uint64) error {
	stored, err := lockCheckpoint(ctx, tx, threadID)
	if err != nil {
		return err
	}
	if stored == nil || stored.sourceID == nil {
		return replication(nil, "an Event source is required to advance the fold")
	}
	if err := sqlcdb.New(tx).SkipRemovedSuffix(ctx, sqlcdb.SkipRemovedSuffixParams{
		ThreadID:      threadID,
		ThroughCursor: int64(throughCursor),
	}); err != nil {
		return err
	}
	err = sqlcdb.New(tx).MoveEntityCursor(ctx, sqlcdb.MoveEntityCursorParams{
		ThreadID:        threadID,
		ProjectionEpoch: stored.projectionEpoch,
		Cursor:          int64(throughCursor),
		EntityKind:      string(threadfold.KindViewState),
	})
	return err
}

// ForgetSettled drops evidence of deltas folded before their item settled. The normal fold calls it
// with the completion's page; historical settlement calls it under the Session's projection lease.
func ForgetSettled(ctx context.Context, tx *sql.Tx, threadID uuid.UUID, projectionEpoch string, settlements []*historypb.SettledDeltas) error {
	for _, settlement := range settlements {
		var entityCursor uint64
		settledEntityRow, err := sqlcdb.New(tx).SettledEntity(ctx, sqlcdb.SettledEntityParams{
			ThreadID:        threadID,
			ProjectionEpoch: projectionEpoch,
			EntityKind:      string(threadfold.KindItem),
			EntityID:        settlement.GetItemId(),
		})
		entityCursor = uint64(settledEntityRow)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		var firsts, lasts []int64
		for _, cursorRange := range settlement.GetRanges() {
			firsts = append(firsts, int64(cursorRange.GetFirst()))
			lasts = append(lasts, int64(cursorRange.GetLast()))
		}
		if err := sqlcdb.New(tx).DeleteSettledLinks(ctx, sqlcdb.DeleteSettledLinksParams{ThreadID: threadID, ProjectionEpoch: projectionEpoch, EntityCursor: int64(entityCursor), Column4: firsts, Column5: lasts}); err != nil {
			return err
		}
		if err := sqlcdb.New(tx).DeleteSettledEvidence(ctx, sqlcdb.DeleteSettledEvidenceParams{ThreadID: threadID, ProjectionEpoch: projectionEpoch, EntityCursor: int64(entityCursor), Column4: firsts, Column5: lasts}); err != nil {
			return err
		}

	}
	return nil
}

// foldState reads the fold state the stored checkpoint, whose source is sourceID, and current view row hold.
func foldState(ctx context.Context, tx *sql.Tx, threadID uuid.UUID, sourceID string, stored *checkpoint) (threadfold.ViewState, *historypb.ThreadOperational, error) {
	view, err := readViewState(ctx, tx, threadID, stored.projectionEpoch)
	if err != nil {
		return threadfold.ViewState{}, nil, err
	}
	return threadfold.ViewState{
		Position: threadfold.Position{SourceID: sourceID, ProjectionEpoch: stored.projectionEpoch, ThroughCursor: stored.throughCursor},
		Controls: threadfold.Controls{
			AppliedModel: view.Controls.AppliedModel, AppliedReasoningEffort: view.Controls.AppliedReasoningEffort,
			ActiveTurnID: view.Controls.ActiveTurnId, HarnessState: view.Controls.HarnessState,
		},
	}, view.Operational, nil
}

func readViewState(ctx context.Context, tx *sql.Tx, threadID uuid.UUID, projectionEpoch string) (*historypb.ThreadViewState, error) {
	var state []byte
	viewStateRow, err := sqlcdb.New(tx).ViewState(ctx, sqlcdb.ViewStateParams{
		ThreadID:        threadID,
		ProjectionEpoch: projectionEpoch,
		EntityKind:      string(threadfold.KindViewState),
	})
	state = viewStateRow
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: thread checkpoint has no current controls", ErrInconsistentFold)
	}
	if err != nil {
		return nil, err
	}
	return threadfold.ReadViewState(state)
}

// SetOperational records the feed's operational state at the fold's checkpoint, and reports whether the
// stored state changed. A Thread without a fold is left alone.
func SetOperational(
	ctx context.Context, tx *sql.Tx, threadID uuid.UUID, status historypb.ThreadFeedStatus, message *string, errorCursor *uint64,
) (bool, error) {
	var projectionEpoch string
	var throughCursor uint64
	lockOperationalRow, err := sqlcdb.New(tx).LockOperational(ctx, threadID)
	projectionEpoch = lockOperationalRow.ProjectionEpoch
	throughCursor = uint64(lockOperationalRow.ThroughCursor)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	view, err := readViewState(ctx, tx, threadID, projectionEpoch)
	if err != nil {
		return false, err
	}
	operational := &historypb.ThreadOperational{Status: status, LastVerifiedCursor: throughCursor}
	if message != nil {
		operational.FeedError = &historypb.ThreadFeedError{Cursor: errorCursor, Message: *message}
	}
	if err := threadfold.ValidateOperational(operational); err != nil {
		return false, err
	}
	if proto.Equal(view.Operational, operational) {
		return false, nil
	}
	view.Operational = operational
	state, err := protojson.Marshal(view)
	if err != nil {
		return false, err
	}
	result, err := sqlcdb.New(tx).SetOperational(ctx, sqlcdb.SetOperationalParams{
		ThreadID:        threadID,
		ProjectionEpoch: projectionEpoch,
		EntityKind:      string(threadfold.KindViewState),
		State:           state,
	})
	if err != nil {
		return false, err
	}
	return result == 1, nil
}

// priorEntities loads the rows folding batch reads back as prior state: only those it touches.
func priorEntities(ctx context.Context, tx *sql.Tx, threadID uuid.UUID, stored *checkpoint, batch threadfold.EventBatch) (threadfold.PriorEntities, error) {
	required := threadfold.Touched(batch)
	prior := threadfold.PriorEntities{
		Items:    map[string]*threadfold.Item{},
		Commands: map[string]*threadfold.CommandSummary{},
		Bodies:   map[threadfold.PayloadRef]string{},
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
		ThreadID:        threadID,
		ProjectionEpoch: stored.projectionEpoch,
		EntityKind:      string(threadfold.KindItem),
		EntityKind_2:    string(threadfold.KindCommand),
		Column5:         required.ItemIDs,
		Column6:         required.CommandIDs,
	})
	if err != nil {
		return prior, err
	}

	for _, priorEntitiesRow := range rows {
		entity := &historypb.ThreadEntity{SessionId: threadID.String(), ProjectionEpoch: stored.projectionEpoch}
		var kind threadfold.EntityKind
		var pending bool
		var state []byte
		kind = threadfold.EntityKind(priorEntitiesRow.EntityKind)
		entity.EntityId = priorEntitiesRow.EntityID
		entity.Cursor = uint64(priorEntitiesRow.Cursor)
		entity.RevisionCursor = uint64(priorEntitiesRow.RevisionCursor)
		pending = priorEntitiesRow.Pending
		state = priorEntitiesRow.State
		if err := threadfold.ParseEntity(entity, kind, pending, state); err != nil {
			return prior, err
		}
		switch kind {
		case threadfold.KindItem:
			item, err := threadfold.ItemFromEntity(entity)
			if err != nil {
				return prior, err
			}
			prior.Items[entity.EntityId] = &item
		case threadfold.KindCommand:
			command, err := threadfold.CommandFromEntity(entity)
			if err != nil {
				return prior, err
			}
			prior.Commands[entity.EntityId] = &command
		}
	}

	var completed []threadfold.PayloadRef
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
	prior.Bodies, err = payloadBodies(ctx, tx, threadID, completed)
	return prior, err
}

// payloadBodies returns each reference's whole text: its generation's chunks, as far as the reference spans them.
func payloadBodies(ctx context.Context, tx *sql.Tx, threadID uuid.UUID, references []threadfold.PayloadRef) (map[threadfold.PayloadRef]string, error) {
	bodies := map[threadfold.PayloadRef]string{}
	extents, err := payloadExtents(ctx, tx, threadID, references)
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
		rows, err := sqlcdb.New(tx).PayloadBodies(ctx, sqlcdb.PayloadBodiesParams{
			ThreadID:        threadID,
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
		for _, payloadBodiesRow := range rows {
			var encoded []byte
			var chunk string
			encoded = payloadBodiesRow
			if err := json.Unmarshal(encoded, &chunk); err != nil {
				return nil, err
			}
			body += chunk
		}

		bodies[reference] = body
	}
	return bodies, nil
}

// payloadExtents returns how many chunks each stored reference spans, from the manifest of the revision it names.
func payloadExtents(ctx context.Context, tx *sql.Tx, threadID uuid.UUID, references []threadfold.PayloadRef) (map[threadfold.PayloadRef]uint64, error) {
	extents := map[threadfold.PayloadRef]uint64{}
	if len(references) == 0 {
		return extents, nil
	}
	var epochs, owners, fields []string
	var ownerCursors, revisionCursors, generations []int64
	for _, reference := range references {
		field, err := payloadFieldSQLName(reference.Field)
		if err != nil {
			return nil, err
		}
		epochs = append(epochs, reference.ProjectionEpoch)
		ownerCursors = append(ownerCursors, int64(reference.OwnerCursor))
		owners = append(owners, reference.OwnerID)
		fields = append(fields, field)
		revisionCursors = append(revisionCursors, int64(reference.RevisionCursor))
		generations = append(generations, int64(reference.Generation))
	}
	rows, err := sqlcdb.New(tx).PayloadExtents(ctx, sqlcdb.PayloadExtentsParams{
		ThreadID: threadID,
		Column2:  epochs,
		Column3:  ownerCursors,
		Column4:  owners,
		Column5:  fields,
		Column6:  revisionCursors,
		Column7:  generations,
	})
	if err != nil {
		return nil, err
	}

	for _, payloadExtentsRow := range rows {
		var reference threadfold.PayloadRef
		var field string
		var count uint64
		reference.ProjectionEpoch = payloadExtentsRow.ProjectionEpoch
		reference.OwnerCursor = uint64(payloadExtentsRow.OwnerCursor)
		reference.OwnerID = payloadExtentsRow.OwnerID
		field = payloadExtentsRow.Field
		reference.RevisionCursor = uint64(payloadExtentsRow.RevisionCursor)
		reference.Generation = uint64(payloadExtentsRow.Generation)
		count = uint64(payloadExtentsRow.ChunkCount)
		if reference.Field, err = payloadFieldFromSQLName(field); err != nil {
			return nil, err
		}
		extents[reference] = count
	}
	return extents, nil
}

func nextEntityIndex(ctx context.Context, tx *sql.Tx, threadID uuid.UUID, projectionEpoch string) (uint64, error) {
	lastEntityIndexRow, err := sqlcdb.New(tx).LastEntityIndex(ctx, sqlcdb.LastEntityIndexParams{
		ThreadID:        threadID,
		ProjectionEpoch: projectionEpoch,
	})
	if err != nil {
		return 0, err
	}
	return uint64(lastEntityIndexRow + 1), nil
}
