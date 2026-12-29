package reads

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"

	"github.com/agentydragon/ducktape/agentplane/history_service/internal/sqlcdb"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/sessionfold"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
)

const maxEntities = 200

// ReadSessionViewEntities reads a window of the Session's current Session view entities, as the views browsers sync.
func (r *Reader) ReadSessionViewEntities(ctx context.Context, request *historypb.ReadSessionViewEntitiesRequest) (*historypb.ReadSessionViewEntitiesResponse, error) {
	sessionID, err := parseSessionID(request.GetSessionId())
	if err != nil {
		return nil, err
	}
	var start, end int64
	var kinds, ids []string
	switch selected := request.GetWindow().(type) {
	case *historypb.ReadSessionViewEntitiesRequest_Range:
		first, limit := selected.Range.GetStartEntityIndex(), uint64(selected.Range.GetLimit())
		if limit < 1 || limit > maxEntities || first > math.MaxInt64-limit {
			return nil, invalid("entity window")
		}
		start, end = int64(first), int64(first+limit-1)
	case *historypb.ReadSessionViewEntitiesRequest_Keys:
		keys := selected.Keys.GetKeys()
		if len(keys) < 1 || len(keys) > maxEntities {
			return nil, invalid("entity window")
		}
		kinds, ids = make([]string, len(keys)), make([]string, len(keys))
		for index, key := range keys {
			kind, err := sessionfold.StoredEntityKind(key.GetEntityKind())
			if err != nil {
				return nil, invalid("entity kind")
			}
			kinds[index], ids[index] = string(kind), key.GetEntityId()
		}
	default:
		return nil, invalid("entity window")
	}
	// The fold commits the checkpoint and the rows it covers together. Read both from one snapshot.
	var response *historypb.ReadSessionViewEntitiesResponse
	err = postgres.ReadTransaction(ctx, r.DB, postgres.SnapshotOptions(), func(tx *sql.Tx) error {
		if err := r.requireSession(ctx, tx, sessionID); err != nil {
			return err
		}
		checkpoint, err := readCheckpoint(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		if request.GetProjectionEpoch() != "" && (checkpoint == nil || checkpoint.projectionEpoch != request.GetProjectionEpoch()) {
			return fmt.Errorf("%w: %s", ErrScopeReset, sessionID)
		}
		response = &historypb.ReadSessionViewEntitiesResponse{}
		if checkpoint == nil {
			return nil
		}
		response.ProjectionEpoch, response.ThroughCursor = checkpoint.projectionEpoch, checkpoint.throughCursor
		rows, err := sqlcdb.New(tx).EntityWindow(ctx, sqlcdb.EntityWindowParams{SessionID: sessionID, ProjectionEpoch: checkpoint.projectionEpoch, ByIndex: kinds == nil, FirstIndex: start, LastIndex: end, Kinds: kinds, Ids: ids})
		if err != nil {
			return err
		}

		for _, row := range rows {
			entity, err := decodeEntity(row, sessionID, checkpoint.projectionEpoch)
			if err != nil {
				return err
			}
			response.Entities = append(response.Entities, entity)
		}
		return nil
	})
	return response, err
}

type checkpoint struct {
	projectionEpoch string
	sourceID        sql.Null[string]
	throughCursor   uint64
}

// readCheckpoint is nil before anything is folded.
func readCheckpoint(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID) (*checkpoint, error) {
	var found checkpoint
	readCheckpointRow, err := sqlcdb.New(tx).ReadCheckpoint(ctx, sessionID)
	found.projectionEpoch = readCheckpointRow.ProjectionEpoch
	found.sourceID = sql.Null[string]{}
	if v := readCheckpointRow.SourceID; v != nil {
		found.sourceID = sql.Null[string]{V: *v, Valid: true}
	}
	found.throughCursor = uint64(readCheckpointRow.ThroughCursor)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &found, err
}

func decodeEntity(row sqlcdb.EntityWindowRow, sessionID uuid.UUID, projectionEpoch string) (*historypb.SessionViewEntity, error) {
	entity := &historypb.SessionViewEntity{SessionId: sessionID.String(), ProjectionEpoch: projectionEpoch}
	entity.EntityIndex = uint64(row.EntityIndex)
	entity.EntityId = row.EntityID
	entity.Cursor = uint64(row.Cursor)
	entity.RevisionCursor = uint64(row.RevisionCursor)
	if err := sessionfold.ParseEntity(entity, sessionfold.EntityKind(row.EntityKind), row.Pending, row.State); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidStoredEntity, err)
	}
	return entity, nil
}
