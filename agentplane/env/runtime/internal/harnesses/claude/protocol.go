package claude

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/png"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/schlunsen/claude-agent-sdk-go/types"
)

type claudeWireFrame struct {
	Type            string                            `json:"type"`
	ParentToolUseID *string                           `json:"parent_tool_use_id"`
	CommandUUID     string                            `json:"command_uuid"`
	State           string                            `json:"state"`
	UUID            string                            `json:"uuid"`
	IsReplay        bool                              `json:"isReplay"`
	UserMessageUUID string                            `json:"user_message_uuid"`
	Subtype         string                            `json:"subtype"`
	IsError         bool                              `json:"is_error"`
	Result          string                            `json:"result"`
	TerminalReason  string                            `json:"terminal_reason"`
	SessionID       string                            `json:"session_id"`
	Event           anthropic.MessageStreamEventUnion `json:"event"`
	Message         claudeWireMessage                 `json:"message"`
}

type claudeWireMessage struct {
	ID      string          `json:"id"`
	Content json.RawMessage `json:"content"`
}

// These extensions cover CLI fields absent from the SDK's subtype structs.
type claudeInitializeRequest struct {
	types.SDKControlInitializeRequest
	AppendSystemPrompt string `json:"appendSystemPrompt,omitempty"`
}

type claudeInterruptRequest struct {
	types.SDKControlInterruptRequest
	Reason       string `json:"reason"`
	CancelQueued bool   `json:"cancel_queued"`
}

type claudeSetModelRequest struct {
	Subtype string `json:"subtype"`
	Model   string `json:"model"`
}

type claudeApplyFlagSettingsRequest struct {
	Subtype  string `json:"subtype"`
	Settings struct {
		EffortLevel string `json:"effortLevel"`
	} `json:"settings"`
}

// Override the SDK's map input so decoding never converts native numbers to float64.
type claudePermissionRequest struct {
	types.SDKControlPermissionRequest
	Input json.RawMessage `json:"input"`
}

// The CLI needs explicit null response/error fields, which the SDK body types omit.
type claudeControlResponseBody struct {
	Subtype   string          `json:"subtype"`
	RequestID string          `json:"request_id"`
	Response  json.RawMessage `json:"response"`
	Error     *string         `json:"error"`
}

type claudePermissionAllow struct {
	Behavior     types.PermissionBehavior `json:"behavior"`
	UpdatedInput json.RawMessage          `json:"updatedInput"`
}

func marshalClaudeControlRequest(requestID string, body any) ([]byte, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return json.Marshal(types.SDKControlRequest{Type: "control_request", RequestID: requestID, Request: raw})
}

func decodeClaudeControlResponse(raw json.RawMessage) (claudeControlResponseBody, error) {
	var packet types.SDKControlResponse
	var body claudeControlResponseBody
	if err := json.Unmarshal(raw, &packet); err != nil {
		return body, err
	}
	if packet.Type != "control_response" {
		return body, fmt.Errorf("expected Claude control_response, got %q", packet.Type)
	}
	if err := json.Unmarshal(packet.Response, &body); err != nil {
		return body, err
	}
	if body.Subtype == "error" && body.Error == nil {
		return body, fmt.Errorf("Claude error response is missing error")
	}
	return body, nil
}

// Claude Code's user tool results accept string content; the API's response block
// union describes assistant blocks instead.
type claudeToolResultBlock struct {
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

type outputPart struct {
	Text *string `json:"text,omitempty"`
	PNG  string  `json:"png,omitempty"`
}

// Keep the existing literal encoding for text-only responses. Limit both the
// archived preview bytes and the pixel allocation across one tool result.
func (block claudeToolResultBlock) resultOutput() (string, bool, error) {
	var content string
	if json.Unmarshal(block.Content, &content) == nil {
		return content, false, nil
	}
	blocks, err := claudeBlocks(block.Content)
	if err != nil {
		return "", false, err
	}
	var text strings.Builder
	var parts []outputPart
	remainingBytes, remainingPixels, remainingImages := 1<<20, 4<<20, 8
	for _, b := range blocks {
		switch b.Type {
		case "text":
			value := b.Text
			text.WriteString(value)
			parts = append(parts, outputPart{Text: &value})
		case "image":
			var image struct {
				Source struct {
					Type      string `json:"type"`
					MediaType string `json:"media_type"`
					Data      string `json:"data"`
				} `json:"source"`
			}
			if json.Unmarshal([]byte(b.RawJSON()), &image) == nil && image.Source.Type == "base64" && image.Source.MediaType == "image/png" && remainingImages > 0 && len(image.Source.Data) <= remainingBytes {
				data, err := base64.StdEncoding.DecodeString(image.Source.Data)
				if err == nil {
					config, err := png.DecodeConfig(bytes.NewReader(data))
					if err == nil && config.Width <= remainingPixels/config.Height {
						remainingBytes -= len(image.Source.Data)
						remainingPixels -= config.Width * config.Height
						remainingImages--
						parts = append(parts, outputPart{PNG: image.Source.Data})
						continue
					}
				}
			}
			omitted := "[Image unavailable]"
			text.WriteString(omitted)
			parts = append(parts, outputPart{Text: &omitted})
		}
	}
	if remainingImages == 8 {
		return text.String(), false, nil
	}
	body, err := json.Marshal(parts)
	return string(body), true, err
}

func claudeToolResults(content json.RawMessage) ([]claudeToolResultBlock, error) {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return nil, nil
	}
	var rawBlocks []json.RawMessage
	if err := json.Unmarshal(content, &rawBlocks); err != nil {
		return nil, err
	}
	var results []claudeToolResultBlock
	for _, raw := range rawBlocks {
		var header struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(raw, &header); err != nil {
			return nil, err
		}
		if header.Type != "tool_result" {
			continue
		}
		var result claudeToolResultBlock
		if err := json.Unmarshal(raw, &result); err != nil {
			return nil, err
		}
		results = append(results, result)
	}
	return results, nil
}

func claudeBlocks(content json.RawMessage) ([]anthropic.ContentBlockUnion, error) {
	var text string
	if json.Unmarshal(content, &text) == nil {
		encoded, err := json.Marshal([]anthropic.TextBlock{{Type: "text", Text: text}})
		if err != nil {
			return nil, err
		}
		content = encoded
	}
	var rawBlocks []json.RawMessage
	if err := json.Unmarshal(content, &rawBlocks); err != nil {
		return nil, err
	}
	blocks := make([]anthropic.ContentBlockUnion, 0, len(rawBlocks))
	for _, raw := range rawBlocks {
		block, err := decodeClaudeBlock(raw)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, block)
	}
	return blocks, nil
}

func decodeClaudeBlock(raw json.RawMessage) (anthropic.ContentBlockUnion, error) {
	var header struct {
		Type string `json:"type"`
	}
	var block anthropic.ContentBlockUnion
	if err := json.Unmarshal(raw, &header); err != nil {
		return block, err
	}
	if header.Type == "" {
		return block, fmt.Errorf("Claude content block is missing type")
	}
	if err := json.Unmarshal(raw, &block); err != nil {
		return block, err
	}
	return block, validateClaudeBlock(block)
}

// The SDK decoder tolerates malformed response fields. Decode known variants
// without their UnmarshalJSON methods before using their typed projections.
func validateClaudeBlock(block anthropic.ContentBlockUnion) error {
	raw := []byte(block.RawJSON())
	switch block.Type {
	case "text":
		type fields anthropic.TextBlock
		var value fields
		if err := json.Unmarshal(raw, &value); err != nil {
			return err
		}
		if !block.JSON.Text.Valid() {
			return fmt.Errorf("Claude text block is missing text")
		}
	case "thinking":
		type fields anthropic.ThinkingBlock
		var value fields
		if err := json.Unmarshal(raw, &value); err != nil {
			return err
		}
		if !block.JSON.Thinking.Valid() {
			return fmt.Errorf("Claude thinking block is missing thinking")
		}
	case "tool_use":
		type fields anthropic.ToolUseBlock
		var value fields
		if err := json.Unmarshal(raw, &value); err != nil {
			return err
		}
		if !block.JSON.ID.Valid() || !block.JSON.Name.Valid() || block.JSON.Input.Raw() == "" {
			return fmt.Errorf("Claude tool_use block is missing id, name, or input")
		}
	}
	return nil
}
