package projection

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/history_service/internal/sqlcdb"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/sessionfold"
	"github.com/google/uuid"
)

// payloadPlan is the manifest and chunk one payload revision gets: prefixChunks and prefixBytes are what the
// base revision spans, body is the text added on top of them (the whole text when replaced).
type payloadPlan struct {
	reference    sessionfold.PayloadRef
	prefixChunks uint64
	prefixBytes  uint64
	// body is shared by the plans of one batch's chain of writes to the same body.
	body     *strings.Builder
	replaced bool
}

type payloadOwnerField struct {
	ownerCursor uint64
	ownerID     string
	field       historypb.SessionViewPayloadField
}

var payloadFieldSQLNames = [...]struct {
	field historypb.SessionViewPayloadField
	name  string
}{
	{historypb.SessionViewPayloadField_SESSION_VIEW_PAYLOAD_FIELD_TEXT, "text"},
	{historypb.SessionViewPayloadField_SESSION_VIEW_PAYLOAD_FIELD_ARGUMENTS, "arguments"},
	{historypb.SessionViewPayloadField_SESSION_VIEW_PAYLOAD_FIELD_OUTPUT, "output"},
	{historypb.SessionViewPayloadField_SESSION_VIEW_PAYLOAD_FIELD_CONFIRMED_INPUT, "confirmed_input"},
	{historypb.SessionViewPayloadField_SESSION_VIEW_PAYLOAD_FIELD_COMMAND_INPUT, "command_input"},
}

// payloadFieldSQLName translates the canonical protobuf value at the physical schema boundary. The
// payload tables retain their existing text field names.
func payloadFieldSQLName(field historypb.SessionViewPayloadField) (string, error) {
	for _, entry := range payloadFieldSQLNames {
		if entry.field == field {
			return entry.name, nil
		}
	}
	return "", fmt.Errorf("unknown payload field %d", field)
}

func payloadFieldFromSQLName(name string) (historypb.SessionViewPayloadField, error) {
	for _, entry := range payloadFieldSQLNames {
		if entry.name == name {
			return entry.field, nil
		}
	}
	return 0, fmt.Errorf("unknown SQL payload field %q", name)
}

// writePayloads stores a batch's payload bodies insert-only: a manifest row per revision and a chunk row per
// generation, so a body once written never changes. Of the writes to one body in a batch only the last
// revision is stored, holding everything the earlier ones added.
func writePayloads(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, writes []sessionfold.PayloadWrite) error {
	plansByReference := map[sessionfold.PayloadRef]*payloadPlan{}
	var finalOrder []payloadOwnerField
	finalPlans := map[payloadOwnerField]*payloadPlan{}
	for _, write := range writes {
		var plan *payloadPlan
		switch write := write.(type) {
		case sessionfold.ReplacePayload:
			plan = &payloadPlan{reference: write.Reference, body: &strings.Builder{}, replaced: true}
			plan.body.WriteString(write.Text)
		case sessionfold.AppendPayload:
			var prior *payloadPlan
			if write.Base != nil {
				prior = plansByReference[*write.Base]
			}
			if prior != nil {
				prior.body.WriteString(write.Text)
				plan = &payloadPlan{write.Reference, prior.prefixChunks, prior.prefixBytes, prior.body, prior.replaced}
				break
			}
			plan = &payloadPlan{reference: write.Reference, body: &strings.Builder{}}
			if write.Base != nil {
				chunks, bytes, err := manifestExtent(ctx, tx, sessionID, *write.Base)
				if err != nil {
					return err
				}
				plan.prefixChunks, plan.prefixBytes = chunks, bytes
			}
			plan.body.WriteString(write.Text)
		default:
			return fmt.Errorf("unknown payload write %T", write)
		}
		plansByReference[plan.reference] = plan
		key := payloadOwnerField{plan.reference.OwnerCursor, plan.reference.OwnerID, plan.reference.Field}
		if _, seen := finalPlans[key]; !seen {
			finalOrder = append(finalOrder, key)
		}
		finalPlans[key] = plan
	}
	for _, key := range finalOrder {
		if err := storePayload(ctx, tx, sessionID, finalPlans[key]); err != nil {
			return err
		}
	}
	return nil
}

func manifestExtent(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, reference sessionfold.PayloadRef) (chunks, bytes uint64, err error) {
	field, err := payloadFieldSQLName(reference.Field)
	if err != nil {
		return 0, 0, err
	}
	payloadExtentRow, err := sqlcdb.New(tx).PayloadExtent(ctx, sqlcdb.PayloadExtentParams{
		SessionID:       sessionID,
		ProjectionEpoch: reference.ProjectionEpoch,
		OwnerCursor:     int64(reference.OwnerCursor),
		OwnerID:         reference.OwnerID,
		Field:           field,
		Generation:      int64(reference.Generation),
		RevisionCursor:  int64(reference.RevisionCursor),
	})
	chunks = uint64(payloadExtentRow.ChunkCount)
	bytes = uint64(payloadExtentRow.ContentBytes)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, fmt.Errorf("%w: append references a missing payload manifest", ErrInconsistentFold)
	}
	return chunks, bytes, err
}

func storePayload(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, plan *payloadPlan) error {
	text := plan.body.String()
	chunkCount := plan.prefixChunks
	if text != "" {
		chunkCount++
	}
	contentBytes := plan.prefixBytes + uint64(len(text))
	if plan.replaced {
		contentBytes = uint64(len(text))
	}
	reference := plan.reference
	field, err := payloadFieldSQLName(reference.Field)
	if err != nil {
		return err
	}
	if err := sqlcdb.New(tx).InsertManifest(ctx, sqlcdb.InsertManifestParams{
		SessionID:       sessionID,
		ProjectionEpoch: reference.ProjectionEpoch,
		OwnerCursor:     int64(reference.OwnerCursor),
		OwnerID:         reference.OwnerID,
		Field:           field,
		Generation:      int64(reference.Generation),
		RevisionCursor:  int64(reference.RevisionCursor),
		ChunkCount:      int64(chunkCount),
		ContentBytes:    int64(contentBytes),
	}); err != nil {
		return err
	}
	if chunkCount == plan.prefixChunks {
		return nil
	}
	encoded, err := jsonString(text)
	if err != nil {
		return err
	}
	return sqlcdb.New(tx).InsertChunk(ctx, sqlcdb.InsertChunkParams{
		SessionID:       sessionID,
		ProjectionEpoch: reference.ProjectionEpoch,
		OwnerCursor:     int64(reference.OwnerCursor),
		OwnerID:         reference.OwnerID,
		Field:           field,
		Generation:      int64(reference.Generation),
		ChunkIndex:      int64(plan.prefixChunks),
		Encoded:         []byte(encoded),
		Content:         []byte(text),
	})
}

// jsonString encodes text as the JSON string scalar the previous release reads, which keeps U+0000 where a text
// column cannot. HTML characters stay literal: a body full of `<` and `&` would otherwise grow sixfold.
//
// CLEANUP(added 2026-12-30): Stop writing `text` once staging shows `payload_chunk_content` finished. That release's
// Goose step runs Background.RequireFinished, drops the trigger and makes `content` NOT NULL; a data PR after it is
// live drops `text`.
func jsonString(text string) (string, error) {
	var encoded strings.Builder
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(text); err != nil {
		return "", err
	}
	return strings.TrimSuffix(encoded.String(), "\n"), nil
}
