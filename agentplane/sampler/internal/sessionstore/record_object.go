package sessionstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/content"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/conversationstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

const (
	environmentUpdateContentKind content.ContentKind = "sampler_environment_update"
	executionSnapshotContentKind content.ContentKind = "sampler_execution_snapshot"
)

// RecordObject is an immutable sampler value represented in one or more native
// records. Command and intent origins refer to their existing durable objects.
type RecordObject interface{ contentKind() content.ContentKind }

type EnvironmentUpdateObject struct {
	SessionID string             `json:"session_id"`
	Before    *environmentRecord `json:"before,omitempty"`
	After     environmentRecord  `json:"after"`
}

// environmentRecord is an EnvironmentContext in the content store's JSON.
type environmentRecord struct {
	Cwd         string  `json:"cwd"`
	Shell       *string `json:"shell,omitempty"`
	CurrentDate string  `json:"current_date"`
}

func environmentRecordOf(environment *conversationstate.EnvironmentContext) *environmentRecord {
	if environment == nil {
		return nil
	}
	return &environmentRecord{Cwd: environment.GetCwd(), Shell: environment.Shell, CurrentDate: environment.GetCurrentDate()}
}

func (EnvironmentUpdateObject) contentKind() content.ContentKind { return environmentUpdateContentKind }

type ExecutionSnapshotObject struct {
	ConversationID string `json:"conversation_id"`
	modelExecutionSnapshot
}

func (ExecutionSnapshotObject) contentKind() content.ContentKind { return executionSnapshotContentKind }

func putRecordObject(store content.ContentWriter, object RecordObject) (string, error) {
	id, err := content.PutJSON(store, object.contentKind(), object)
	return string(id), err
}

// ReadRecordObject resolves a generated environment or execution object via
// an owned native context. transcript selects the original transcript view.
func (s *Store) ReadRecordObject(ctx context.Context, owner Owner, transcript bool, index int) (RecordObject, error) {
	var object RecordObject
	err := s.transaction(ctx, "sampler.read_record_object", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwnerWithContextRefs(ctx, tx, owner)
		if err != nil {
			return err
		}
		if index < 0 {
			return protocol.ErrMissing
		}
		store := newContentDB(ctx, tx)
		var id content.ContentID
		if transcript || conversation.activeControl == nil {
			id, err = store.TranscriptRecord(conversation.ID, conversation.API, index+1)
			if err != nil {
				return err
			}
		} else {
			ids, err := store.LoadContext(conversation.activeContextID)
			if err != nil {
				return err
			}
			if index >= len(ids) {
				return protocol.ErrMissing
			}
			id = ids[index]
		}
		refs, err := nativeContextReferences(store, []content.ContentID{id})
		if err != nil {
			return err
		}
		origin := refs[0].Origin
		if origin.ObjectID == "" {
			return protocol.ErrMissing
		}
		var wantKind content.ContentKind
		switch origin.Kind {
		case protocol.RecordOriginEnvironment:
			wantKind = environmentUpdateContentKind
		case protocol.RecordOriginExecutionSnapshot:
			wantKind = executionSnapshotContentKind
		default:
			return protocol.ErrMissing
		}
		payload, err := content.GetPayload(store, content.ContentID(origin.ObjectID), wantKind)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("missing semantic object %q: %w", origin.ObjectID, protocol.ErrInvalid)
		}
		if err != nil {
			return err
		}
		switch origin.Kind {
		case protocol.RecordOriginEnvironment:
			session, err := sessionForConversation(ctx, tx, conversation.ID)
			if err != nil {
				return err
			}
			var value EnvironmentUpdateObject
			if json.Unmarshal(payload, &value) != nil || value.SessionID != session.ID || value.After.CurrentDate == "" ||
				(origin.Projection == protocol.RecordProjectionEnvironmentDiff && value.Before == nil) {
				return fmt.Errorf("invalid environment object %q: %w", origin.ObjectID, protocol.ErrInvalid)
			}
			object = value
		case protocol.RecordOriginExecutionSnapshot:
			var value ExecutionSnapshotObject
			if json.Unmarshal(payload, &value) != nil || value.ConversationID != conversation.ID ||
				value.Cells == nil || value.Processes == nil {
				return fmt.Errorf("invalid execution snapshot object %q: %w", origin.ObjectID, protocol.ErrInvalid)
			}
			for _, cell := range value.Cells {
				if cell.CellID == "" || !cell.Status.Valid() {
					return fmt.Errorf("invalid cell in execution snapshot object %q: %w", origin.ObjectID, protocol.ErrInvalid)
				}
			}
			for _, process := range value.Processes {
				if !process.Status.Valid() {
					return fmt.Errorf("invalid process in execution snapshot object %q: %w", origin.ObjectID, protocol.ErrInvalid)
				}
			}
			object = value
		}
		return nil
	})
	return object, err
}
