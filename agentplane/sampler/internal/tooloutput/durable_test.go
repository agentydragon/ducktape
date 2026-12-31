package tooloutput

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
)

func fixtureDurableOutput(media, data string) *codemodepb.CellEvent {
	return &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Output{Output: &codemodepb.Output{
		MediaType: media, Data: []byte(data),
	}}}
}

func TestDurableOutputReportsInterruptionOnlyWhenItsEventIsRead(t *testing.T) {
	const cell = "fixture-pool-cell"
	firstWindow := []*codemodepb.CellEvent{
		fixtureDurableOutput("text/plain", "fixture prior output"),
		{Payload: &codemodepb.CellEvent_YieldSignal{YieldSignal: &codemodepb.Yield{}}},
	}
	laterWindow := []*codemodepb.CellEvent{
		fixtureDurableOutput("text/plain", "fixture unread output"),
		{Payload: &codemodepb.CellEvent_Finished{Finished: &codemodepb.Finished{
			Status:             codemodepb.Finished_STATUS_INTERRUPTED,
			InterruptionReason: codemodepb.Finished_INTERRUPTION_REASON_DRAIN_DEADLINE,
		}}},
	}
	got, err := RenderDurableCellOutput(firstWindow, cell, 1024, time.Second)
	if err != nil || len(got) != 2 || !strings.Contains(got[0].Text, cell) || got[1].Text != "fixture prior output" {
		t.Fatalf("first output window = %+v, %v", got, err)
	}
	got, err = RenderDurableCellOutput(laterWindow, cell, 1024, time.Second)
	if err != nil || len(got) != 2 || !strings.Contains(got[0].Text, "supervisor drain deadline reached") ||
		!strings.Contains(got[0].Text, "Partial output:") || got[1].Text != "fixture unread output" {
		t.Fatalf("interrupted output window = %+v, %v", got, err)
	}
}

func TestDurableOutputNormalizesMediaAndCanAdvancePastInvalidMedia(t *testing.T) {
	got, err := RenderDurableCellOutput([]*codemodepb.CellEvent{
		fixtureDurableOutput("application/vnd.agentplane.image+json",
			`{"type":"image","mimeType":"image/png","data":"AQID","_meta":{"codex/imageDetail":"original"}}`),
		fixtureDurableOutput("application/vnd.agentplane.audio+json", `"data:audio/wav;base64,BAUG"`),
		fixtureDurableOutput("application/vnd.agentplane.generated-image+json",
			`{"image_url":"data:image/png;base64,AQID","output_hint":"fixture hint"}`),
		fixtureDurableOutput("application/vnd.agentplane.image+json", `"https://fixture.invalid/image.png"`),
		fixtureDurableOutput("text/plain", "fixture later text"),
	}, "fixture-cell", 1024, 0)
	if err != nil || len(got) != 7 {
		t.Fatalf("rendered output = %+v, %v", got, err)
	}
	for _, media := range []struct {
		index     int
		kind, key string
		url       string
		detail    string
	}{
		{1, "input_image", "image_url", "data:image/png;base64,AQID", "original"},
		{2, "input_audio", "audio_url", "data:audio/wav;base64,BAUG", ""},
		{3, "input_image", "image_url", "data:image/png;base64,AQID", ""},
	} {
		var fields map[string]string
		if err := json.Unmarshal(got[media.index].Raw, &fields); err != nil || got[media.index].Type != media.kind ||
			fields[media.key] != media.url || fields["detail"] != media.detail {
			t.Fatalf("media item %d = %v, %v", media.index, fields, err)
		}
	}
	if got[4].Text != "fixture hint" || !strings.Contains(got[5].Text, "Invalid Code Mode image") || got[6].Text != "fixture later text" {
		t.Fatalf("remaining output = %+v", got[4:])
	}
}
