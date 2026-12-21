package reads

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/history_service/internal/sqlcdb"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/threadfold"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

const maxEvidencePage = 200

// ReadEntityEvidence pages through the observations an entity was folded from.
func (r *Reader) ReadEntityEvidence(ctx context.Context, request *historypb.ReadEntityEvidenceRequest) (*historypb.ReadEntityEvidenceResponse, error) {
	if request.GetLimit() < 1 || request.GetLimit() > maxEvidencePage {
		return nil, invalid("evidence page size")
	}
	sessionID, err := parseSessionID(request.GetSessionId())
	if err != nil {
		return nil, err
	}
	var response *historypb.ReadEntityEvidenceResponse
	err = postgres.ReadTransaction(ctx, r.DB, postgres.SnapshotOptions(), func(tx *sql.Tx) error {
		if err := r.requireSession(ctx, tx, sessionID); err != nil {
			return err
		}
		entityCursor, _, err := findEntity(ctx, tx, sessionID, request.GetProjectionEpoch(), request.GetEntity())
		if err != nil {
			return err
		}
		rows, err := sqlcdb.New(tx).EntityEvidence(ctx, sqlcdb.EntityEvidenceParams{
			ThreadID:          sessionID,
			ProjectionEpoch:   request.GetProjectionEpoch(),
			EntityCursor:      int64(entityCursor),
			ObservationCursor: int64(request.GetAfterCursor()),
			Limit:             int32(request.GetLimit() + 1),
		})
		if err != nil {
			return err
		}

		response = &historypb.ReadEntityEvidenceResponse{}
		for _, entityEvidenceRow := range rows {
			observation := &historypb.EvidenceObservation{}
			observation.ObservationCursor = uint64(entityEvidenceRow.ObservationCursor)
			observation.HasNative = entityEvidenceRow.Exists
			response.Observations = append(response.Observations, observation)
		}

		if uint32(len(response.Observations)) > request.GetLimit() {
			response.Observations = response.Observations[:request.GetLimit()]
			response.NextAfterCursor = proto.Uint64(response.Observations[request.GetLimit()-1].ObservationCursor)
		}
		return nil
	})
	return response, err
}

// ReadNativeFrames pages through the native harness frames behind one observation of an entity. A frame whose
// entry is not retained comes back without it.
func (r *Reader) ReadNativeFrames(ctx context.Context, request *historypb.ReadNativeFramesRequest) (*historypb.ReadNativeFramesResponse, error) {
	if request.GetLimit() < 1 || request.GetLimit() > maxEvidencePage {
		return nil, invalid("native frame page size")
	}
	sessionID, err := parseSessionID(request.GetSessionId())
	if err != nil {
		return nil, err
	}
	var sequences []uint64
	var sourceID string
	err = postgres.ReadTransaction(ctx, r.DB, postgres.SnapshotOptions(), func(tx *sql.Tx) error {
		if err := r.requireSession(ctx, tx, sessionID); err != nil {
			return err
		}
		var entityCursor uint64
		var err error
		if entityCursor, sourceID, err = findEntity(ctx, tx, sessionID, request.GetProjectionEpoch(), request.GetEntity()); err != nil {
			return err
		}

		_, err = sqlcdb.New(tx).HasNativeFrames(ctx, sqlcdb.HasNativeFramesParams{
			ThreadID:          sessionID,
			ProjectionEpoch:   request.GetProjectionEpoch(),
			EntityCursor:      int64(entityCursor),
			ObservationCursor: int64(request.GetObservationCursor()),
		})

		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: %s", ErrEvidenceNotFound, sessionID)
		} else if err != nil {
			return err
		}
		values, err := sqlcdb.New(tx).NativeFrames(ctx, sqlcdb.NativeFramesParams{
			ThreadID:          sessionID,
			ProjectionEpoch:   request.GetProjectionEpoch(),
			EntityCursor:      int64(entityCursor),
			ObservationCursor: int64(request.GetObservationCursor()),
			SourceSequence:    int64(request.GetAfterSequence()),
			Limit:             int32(request.GetLimit() + 1),
		})
		for _, v := range values {
			sequences = append(sequences, uint64(v))
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	response := &historypb.ReadNativeFramesResponse{}
	if uint32(len(sequences)) > request.GetLimit() {
		sequences = sequences[:request.GetLimit()]
		response.NextAfterSequence = proto.Uint64(sequences[request.GetLimit()-1])
	}
	if len(sequences) == 0 {
		return response, nil
	}
	retained, err := r.History.ReadSequences(ctx, sessionID, sequences, r.NativeFrameReadBatchSize)
	if err != nil {
		return nil, err
	}
	for _, read := range retained.Reads {
		sequence := read.Sequence
		frame := &historypb.NativeFrame{SourceSequence: sequence}
		response.Frames = append(response.Frames, frame)
		// A link can name a sequence beyond the retained prefix; that frame is unavailable.
		if sequence > retained.LastCursor || read.Unstored {
			continue
		}
		if read.NextEntry == nil {
			continue
		}
		entry := read.NextEntry
		if entry.GetCursor() != sequence || entry.GetOrigin().GetSourceId() != sourceID {
			return nil, fmt.Errorf("retained history of Session %s does not match the folded native link at %d", sessionID, sequence)
		}
		if entry.GetEvent().GetNative() != nil {
			frame.Entry = entry
		}
	}
	return response, nil
}

// findEntity returns the entity's cursor and the Session's journal writer source, in the caller's still-current epoch.
func findEntity(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, projectionEpoch string, key *historypb.EntityKey) (uint64, string, error) {
	kind, err := threadfold.StoredEntityKind(key.GetEntityKind())
	if err != nil {
		return 0, "", invalid("entity kind")
	}
	current, err := readCheckpoint(ctx, tx, sessionID)
	if err != nil {
		return 0, "", err
	}
	if current == nil {
		return 0, "", fmt.Errorf("%w: %s", ErrEvidenceNotFound, sessionID)
	}
	if current.projectionEpoch != projectionEpoch {
		return 0, "", fmt.Errorf("%w: %s", ErrScopeReset, sessionID)
	}
	var cursor uint64
	findEntityRow, err := sqlcdb.New(tx).FindEntity(ctx, sqlcdb.FindEntityParams{
		ThreadID:        sessionID,
		ProjectionEpoch: projectionEpoch,
		EntityKind:      string(kind),
		EntityID:        key.GetEntityId(),
	})
	cursor = uint64(findEntityRow)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !current.sourceID.Valid {
		return 0, "", fmt.Errorf("%w: %s", ErrEvidenceNotFound, sessionID)
	}
	return cursor, current.sourceID.V, err
}
