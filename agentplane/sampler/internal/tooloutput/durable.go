package tooloutput

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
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
	kind := output.GetKind()
	var family string
	switch kind {
	case codemodepb.Output_KIND_TEXT:
		return []protocol.ContentPart{{Type: "input_text", Text: string(output.GetData())}}
	case codemodepb.Output_KIND_IMAGE, codemodepb.Output_KIND_GENERATED_IMAGE:
		family = "image"
	case codemodepb.Output_KIND_AUDIO:
		family = "audio"
	default:
		slog.Warn("omitting unsupported Code Mode output", "kind", kind.String())
		return []protocol.ContentPart{{Type: "input_text", Text: "[Unsupported Code Mode output omitted.]"}}
	}
	media := output.GetMedia()
	if part, ok := durableMediaPart(media, family); ok {
		items := []protocol.ContentPart{part}
		if kind == codemodepb.Output_KIND_GENERATED_IMAGE && media.GetOutputHint() != "" {
			items = append(items, protocol.ContentPart{Type: "input_text", Text: media.GetOutputHint()})
		}
		return items
	}
	// Malformed retained events must not stall the conversation or expose their contents in logs.
	slog.Warn("omitting invalid Code Mode media output", "kind", kind.String())
	return []protocol.ContentPart{{Type: "input_text", Text: "[Invalid Code Mode " + family + " output omitted.]"}}
}

func durableMediaPart(media *codemodepb.Media, family string) (protocol.ContentPart, bool) {
	url := media.GetDataUrl()
	head, body, ok := strings.Cut(url, ",")
	prefix := "data:" + family + "/"
	if !ok || body == "" || !strings.HasPrefix(head, prefix) || !strings.HasSuffix(head, ";base64") ||
		len(head) <= len(prefix)+len(";base64") || strings.ContainsAny(head, " \r\n\t") || strings.ContainsAny(body, " \r\n\t") {
		return protocol.ContentPart{}, false
	}
	encoding := base64.RawStdEncoding
	if strings.ContainsRune(body, '=') {
		encoding = base64.StdEncoding
	}
	if _, err := encoding.DecodeString(body); err != nil {
		return protocol.ContentPart{}, false
	}
	kind := "input_" + family
	fields := map[string]string{"type": kind, family + "_url": url}
	if family == "image" {
		switch media.GetDetail() {
		case codemodepb.Media_DETAIL_UNSPECIFIED:
		case codemodepb.Media_DETAIL_AUTO:
			fields["detail"] = "auto"
		case codemodepb.Media_DETAIL_LOW:
			fields["detail"] = "low"
		case codemodepb.Media_DETAIL_HIGH:
			fields["detail"] = "high"
		case codemodepb.Media_DETAIL_ORIGINAL:
			fields["detail"] = "original"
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
