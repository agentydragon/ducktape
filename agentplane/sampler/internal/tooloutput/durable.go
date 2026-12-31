package tooloutput

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

// RenderDurableCellOutput renders one unread event window. A terminal state is
// reported only if this window includes the Finished event. The caller owns
// the durable cursor and decides when to commit this window to the transcript.
func RenderDurableCellOutput(events []*codemodepb.CellEvent, cellHandle string, maxTokens int, elapsed time.Duration) ([]protocol.ContentPart, error) {
	items := make([]protocol.ContentPart, 0, len(events))
	status, outputLabel := "Script running with cell ID "+cellHandle, "Output:"
	for index, event := range events {
		switch payload := event.GetPayload().(type) {
		case *codemodepb.CellEvent_Output:
			items = append(items, durableOutput(payload.Output)...)
		case *codemodepb.CellEvent_Call, *codemodepb.CellEvent_YieldSignal:
			// Calls are settled independently; yield only releases the observer.
		case *codemodepb.CellEvent_Finished:
			if index != len(events)-1 {
				return nil, fmt.Errorf("Code Mode cell has events after Finished")
			}
			finished := payload.Finished
			switch finished.GetStatus() {
			case codemodepb.Finished_STATUS_SUCCEEDED:
				status = "Script completed"
			case codemodepb.Finished_STATUS_FAILED:
				status = "Script failed"
				items = append(items, protocol.ContentPart{Type: "input_text", Text: "Script error:\n" + finished.GetError()})
			case codemodepb.Finished_STATUS_CANCELLED:
				status = "Script terminated"
			case codemodepb.Finished_STATUS_INTERRUPTED:
				outputLabel = "Partial output:"
				switch finished.GetInterruptionReason() {
				case codemodepb.Finished_INTERRUPTION_REASON_DRAIN_DEADLINE:
					status = "Script interrupted: supervisor drain deadline reached"
				case codemodepb.Finished_INTERRUPTION_REASON_WORKER_LOST:
					status = "Script interrupted: worker lost"
				default:
					return nil, fmt.Errorf("unsupported Code Mode interruption reason %s", finished.GetInterruptionReason())
				}
			default:
				return nil, fmt.Errorf("unsupported Code Mode terminal status %s", finished.GetStatus())
			}
		default:
			return nil, fmt.Errorf("unsupported Code Mode cell event %T", payload)
		}
	}
	return renderCellItems(status, outputLabel, items, maxTokens, elapsed)
}

func durableOutput(output *codemodepb.Output) []protocol.ContentPart {
	data := output.GetData()
	kind := output.GetMediaType()
	if kind == "text/plain" {
		return []protocol.ContentPart{{Type: "input_text", Text: string(data)}}
	}
	var media durableMediaInput
	var family string
	switch kind {
	case "application/vnd.agentplane.image+json", "application/vnd.agentplane.generated-image+json":
		family = "image"
	case "application/vnd.agentplane.audio+json":
		family = "audio"
	default:
		return []protocol.ContentPart{{Type: "input_text", Text: "[Unsupported Code Mode output omitted.]"}}
	}
	if part, ok := media.part(data, family); ok {
		items := []protocol.ContentPart{part}
		if kind == "application/vnd.agentplane.generated-image+json" && media.OutputHint != "" {
			items = append(items, protocol.ContentPart{Type: "input_text", Text: media.OutputHint})
		}
		return items
	}
	return []protocol.ContentPart{{Type: "input_text", Text: "[Invalid Code Mode " + family + " output omitted.]"}}
}

// The JS output helpers accept URLs, provider objects, or individual MCP
// media blocks. Normalize them into the same content parts as legacy cells.
type durableMediaInput struct {
	ImageURL   string `json:"image_url"`
	AudioURL   string `json:"audio_url"`
	Data       string `json:"data"`
	MimeType   string `json:"mimeType"`
	Detail     string `json:"detail"`
	OutputHint string `json:"output_hint"`
	Meta       struct {
		ImageDetail string `json:"codex/imageDetail"`
	} `json:"_meta"`
}

func (m *durableMediaInput) part(data []byte, family string) (protocol.ContentPart, bool) {
	var url string
	if err := json.Unmarshal(data, &url); err != nil {
		if err := json.Unmarshal(data, m); err != nil {
			return protocol.ContentPart{}, false
		}
		if family == "image" {
			url = m.ImageURL
		} else {
			url = m.AudioURL
		}
		if url == "" && strings.HasPrefix(m.MimeType, family+"/") && m.Data != "" {
			url = "data:" + m.MimeType + ";base64," + m.Data
		}
	}
	head, body, ok := strings.Cut(url, ",")
	if !ok || body == "" || !strings.HasPrefix(head, "data:"+family+"/") || !strings.HasSuffix(head, ";base64") ||
		strings.ContainsAny(head, " \r\n\t") {
		return protocol.ContentPart{}, false
	}
	kind := "input_" + family
	fields := map[string]string{"type": kind, family + "_url": url}
	if family == "image" {
		detail := m.Detail
		if detail == "" {
			detail = m.Meta.ImageDetail
		}
		switch detail {
		case "":
		case "auto", "low", "high", "original":
			fields["detail"] = detail
		default:
			return protocol.ContentPart{}, false
		}
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		return protocol.ContentPart{}, false
	}
	return protocol.ContentPart{Type: kind, Raw: raw}, true
}
