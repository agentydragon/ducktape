package anthropic

import (
	"encoding/json"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/continuation"
)

// ThreadShape continues a response on a message thread (beta `message-threads-2026-08-12`): a later request names
// the previous response and leaves out `system`, `tools` and the history the thread holds. Cache diagnostics name
// the previous response on every request, so they may change.
var ThreadShape = continuation.Shape{
	History:  "messages",
	Volatile: []string{"diagnostics"},
	Open:     openThread,
	Item:     wireRecord,
	Continue: continueThread,
}

type threadRequest struct {
	Type              string `json:"type"`
	PreviousMessageID string `json:"previous_message_id,omitempty"`
}

// openThread makes a full request create a thread, unless its history holds a compaction block: Anthropic refuses a
// threaded request that carries a signed compaction block, so a Session stops threading after its first compaction.
func openThread(wire []byte) ([]byte, bool, error) {
	var request map[string]json.RawMessage
	if err := json.Unmarshal(wire, &request); err != nil {
		return nil, false, fmt.Errorf("decode Anthropic request: %w", err)
	}
	var messages []json.RawMessage
	if err := json.Unmarshal(request["messages"], &messages); err != nil {
		return nil, false, fmt.Errorf("decode Anthropic request messages: %w", err)
	}
	for index, message := range messages {
		blocks, err := anthropicContentBlocks(messageFields(message)["content"])
		if err != nil {
			return nil, false, fmt.Errorf("decode Anthropic request message %d content: %w", index, err)
		}
		for _, block := range blocks {
			if blockTypeOf(messageFields(block)) == BlockCompaction {
				return wire, false, nil
			}
		}
	}
	thread, err := json.Marshal(threadRequest{Type: "create"})
	if err != nil {
		return nil, false, err
	}
	request["thread"] = thread
	body, err := json.Marshal(request)
	return body, err == nil, err
}

func continueThread(request map[string]json.RawMessage, previousID string) (err error) {
	delete(request, "system")
	delete(request, "tools")
	request["thread"], err = json.Marshal(threadRequest{Type: "continue", PreviousMessageID: previousID})
	return err
}
