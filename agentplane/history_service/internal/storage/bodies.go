package storage

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"unicode/utf8"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
)

const (
	// BodyReadsLimit bounds the reads in one ReadEventBodies call.
	BodyReadsLimit = 100
	// BodyBytesLimit bounds a ReadEventBodies call's max_bytes.
	BodyBytesLimit = 4 << 20
)

// streamedFields are the item fields with streamed deltas, by body field, with their delta kind.
var streamedFields = map[historypb.BodyField]struct {
	field field
	kind  historypb.EventKind
}{
	historypb.BodyField_BODY_FIELD_TEXT:           {fieldText, historypb.EventKind_EVENT_KIND_TEXT_DELTA},
	historypb.BodyField_BODY_FIELD_TOOL_ARGUMENTS: {fieldArguments, historypb.EventKind_EVENT_KIND_TOOL_ARGUMENTS_DELTA},
	historypb.BodyField_BODY_FIELD_TOOL_OUTPUT:    {fieldOutput, historypb.EventKind_EVENT_KIND_TOOL_OUTPUT_DELTA},
}

// prefixLength is the length of text's longest prefix of at most n bytes that ends on a character boundary.
func prefixLength(text string, n int) int {
	if n >= len(text) {
		return len(text)
	}
	for n > 0 && !utf8.RuneStart(text[n]) {
		n--
	}
	return n
}

// ReadBodies reads bodies in request order from one snapshot until maxBytes of text: the body those bytes end in
// comes cut, and later reads are left out.
func (s *Store) ReadBodies(ctx context.Context, sessionID uuid.UUID, reads []*historypb.BodyRead, maxBytes int) (*historypb.ReadEventBodiesResponse, error) {
	if len(reads) == 0 || len(reads) > BodyReadsLimit || maxBytes < 1 || maxBytes > BodyBytesLimit {
		return nil, invalid("body reads")
	}
	for _, read := range reads {
		if _, known := historypb.BodyField_name[int32(read.GetField())]; !known || read.GetField() == historypb.BodyField_BODY_FIELD_UNSPECIFIED || read.GetCursor() == 0 {
			return nil, invalid("body read")
		}
	}
	var response *historypb.ReadEventBodiesResponse
	err := postgres.Transaction(ctx, s.db, postgres.SnapshotOptions(), func(tx *sql.Tx) error {
		last, err := s.visibleLastCursor(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		response = &historypb.ReadEventBodiesResponse{}
		remaining := maxBytes
		for _, read := range reads {
			if remaining == 0 {
				return nil
			}
			text, err := bodyText(ctx, s.options.BlockReadLimits, tx, sessionID, last, read)
			if err != nil {
				return err
			}
			start, err := bodyStart(text, read)
			if err != nil {
				return err
			}
			kept := prefixLength(text[start:], remaining)
			response.Bodies = append(response.Bodies, &historypb.EventBody{
				Cursor: read.GetCursor(), Field: read.GetField(), Offset: uint64(start), Text: text[start : start+kept], FullBytes: uint64(len(text)),
			})
			if start+kept < len(text) {
				return nil
			}
			remaining -= kept
		}
		return nil
	})
	return response, err
}

// bodyStart is where a read's text starts in its body.
func bodyStart(text string, read *historypb.BodyRead) (int, error) {
	switch from := read.GetFrom().(type) {
	case nil:
		return 0, nil
	case *historypb.BodyRead_Offset:
		if from.Offset > uint64(len(text)) || prefixLength(text, int(from.Offset)) != int(from.Offset) {
			return 0, invalid("body offset")
		}
		return int(from.Offset), nil
	case *historypb.BodyRead_LastBytes:
		start := max(0, len(text)-int(from.LastBytes))
		for start < len(text) && !utf8.RuneStart(text[start]) {
			start++
		}
		return start, nil
	default:
		return 0, invalid("body read start")
	}
}

// bodyText is the body a read names: a completed body of its field, or a delta's item field from that delta on.
func bodyText(ctx context.Context, readLimits blockReadLimits, tx *sql.Tx, sessionID uuid.UUID, last uint64, read *historypb.BodyRead) (string, error) {
	if read.GetCursor() > last {
		return "", invalid("cursor beyond stored prefix")
	}
	references, err := eventReferences(ctx, tx, sessionID, read.GetCursor()-1, read.GetCursor(), nil, 1, false)
	if err != nil {
		return "", err
	}
	if len(references) == 0 {
		return "", fmt.Errorf("%w: no entry at cursor %d", ErrNotFound, read.GetCursor())
	}
	entries, err := loadEntries(ctx, readLimits, tx, sessionID, references)
	if err != nil {
		return "", err
	}
	entry := entries[0]
	if body, completed := entryBody(entry); completed && body.field == read.GetField() {
		return *body.text, nil
	}
	streamed, known := streamedFields[read.GetField()]
	if delta := deltaTarget(entry); known && delta != nil && delta.field == streamed.field {
		return streamedText(ctx, readLimits, tx, sessionID, last, entry, *delta, streamed.kind)
	}
	return "", invalid("body read names no body of its field")
}

// streamedText concatenates an item field's deltas from the first one on, through the field's completion or last.
func streamedText(ctx context.Context, readLimits blockReadLimits, tx *sql.Tx, sessionID uuid.UUID, last uint64, first *eventlogpb.EventEntry, item target, deltaKind historypb.EventKind) (string, error) {
	kinds := append([]historypb.EventKind{deltaKind}, completionKinds...)
	var text strings.Builder
	for after := first.GetCursor() - 1; ; {
		references, err := eventReferences(ctx, tx, sessionID, after, last, kinds, windowScanPage, false)
		if err != nil {
			return "", err
		}
		entries, err := loadEntries(ctx, readLimits, tx, sessionID, references)
		if err != nil {
			return "", err
		}
		for _, entry := range entries {
			if completed := completionTarget(entry); completed != nil && *completed == item {
				return text.String(), nil
			}
			if content, ok := deltaContent(entry, item); ok {
				text.WriteString(content)
			}
		}
		if len(references) < windowScanPage {
			return text.String(), nil
		}
		after = references[len(references)-1].cursor
	}
}
