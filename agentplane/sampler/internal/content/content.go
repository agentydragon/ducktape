package content

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/jsonwire"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

type (
	ContentID   string
	ContentKind string
)

// ContentText holds reusable request instructions/system prompts, not scalar
// fields extracted from native items or blocks.
const ContentText ContentKind = "text"

// Kinds are defined and validated by the codecs that own their payloads.
func (kind ContentKind) Valid() bool { return kind != "" }

type StoredContent struct {
	ID      ContentID       `json:"id"`
	Kind    ContentKind     `json:"kind"`
	Payload json.RawMessage `json:"payload"`
}

type ContentWriter interface {
	PutContent(ContentKind, json.RawMessage) (ContentID, error)
}

// PutJSON marshals a Go value and stores it under the given content kind.
func PutJSON(writer ContentWriter, kind ContentKind, value any) (ContentID, error) {
	payload, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return writer.PutContent(kind, payload)
}

// ContentReader returns immutable rows whose kind and payload hash to the
// requested ID. Readers can verify once when populating a trusted cache.
type ContentReader interface {
	GetContent(ContentID) (StoredContent, error)
}

// GetPayload resolves a reference whose kind is fixed by the referring field.
func GetPayload(reader ContentReader, id ContentID, kind ContentKind) (json.RawMessage, error) {
	if reader == nil {
		return nil, errors.New("nil content reader")
	}
	row, err := reader.GetContent(id)
	if err != nil {
		return nil, fmt.Errorf("load %s content %s: %w", kind, id, err)
	}
	if row.ID != id || row.Kind != kind {
		return nil, fmt.Errorf("expected %s content %s, got %s %s: %w", kind, id, row.Kind, row.ID, protocol.ErrInvalid)
	}
	return row.Payload, nil
}

// GetJSON decodes a value stored by PutJSON.
func GetJSON[T any](reader ContentReader, id ContentID, kind ContentKind) (T, error) {
	var value T
	payload, err := GetPayload(reader, id, kind)
	if err != nil {
		return value, err
	}
	if err := json.Unmarshal(payload, &value); err != nil {
		return value, fmt.Errorf("decode %s content %s: %w", kind, id, err)
	}
	return value, nil
}

// ReadWriter gives request preparation access to content in the current transaction.
type ReadWriter interface {
	ContentReader
	ContentWriter
}

// CanonicalContent uses the standard JSON codec; numeric tokens retain their precision.
func CanonicalContent(kind ContentKind, payload json.RawMessage) (StoredContent, error) {
	if !kind.Valid() {
		return StoredContent{}, fmt.Errorf("unknown content kind %q", kind)
	}
	canonical, err := jsonwire.Canonical(payload)
	if err != nil {
		return StoredContent{}, err
	}
	digest := sha256.New()
	digest.Write([]byte("agentplane/provider-content/v1\x00"))
	digest.Write([]byte(kind))
	digest.Write([]byte{0})
	digest.Write(canonical)
	return StoredContent{ID: ContentID(hex.EncodeToString(digest.Sum(nil))), Kind: kind, Payload: canonical}, nil
}

func VerifyContent(content StoredContent) error {
	expected, err := CanonicalContent(content.Kind, content.Payload)
	if err != nil {
		return err
	}
	if expected.ID != content.ID {
		return fmt.Errorf("content hash mismatch for %s", content.ID)
	}
	return nil
}
