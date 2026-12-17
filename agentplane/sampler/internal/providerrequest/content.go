package providerrequest

import (
	"encoding/json"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/content"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/anthropic"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
)

func StoreRecord(s content.ContentWriter, api protocol.APIStyle, record json.RawMessage) (content.ContentID, error) {
	native, err := For(api)
	if err != nil {
		return "", err
	}
	return native.StoreRecord(s, record)
}

// ContentReferences returns the stored content IDs directly referenced by one row.
// Provider codecs own the stored formats; persistence callers only need the shared
// graph traversal contract.
func ContentReferences(kind content.ContentKind, payload json.RawMessage) ([]content.ContentID, error) {
	switch kind {
	case responses.ContentOpenAIRequest:
		return responses.ContentReferences(kind, payload)
	case anthropic.ContentAnthropicMessage, anthropic.ContentAnthropicRequest:
		return anthropic.ContentReferences(kind, payload)
	default:
		return nil, nil
	}
}

func RestoreRecords(s content.ContentReader, api protocol.APIStyle, ids []content.ContentID) ([]json.RawMessage, error) {
	native, err := For(api)
	if err != nil {
		return nil, err
	}
	records := make([]json.RawMessage, 0, len(ids))
	for _, id := range ids {
		record, err := native.RestoreRecord(s, id)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, nil
}

func Render(store content.ContentReader, api protocol.APIStyle, profile content.ContentID, ids []content.ContentID) ([]byte, error) {
	native, err := For(api)
	if err != nil {
		return nil, err
	}
	records, err := RestoreRecords(store, api, ids)
	if err != nil {
		return nil, err
	}
	return native.RestoreRequest(store, profile, records)
}
