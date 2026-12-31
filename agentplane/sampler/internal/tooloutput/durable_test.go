package tooloutput

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
)

func fixtureDurableOutput(kind codemodepb.Output_Kind, data string) *codemodepb.CellEvent {
	return &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Output{Output: &codemodepb.Output{
		Kind: kind, Content: &codemodepb.Output_Data{Data: []byte(data)},
	}}}
}

func fixtureDurableMedia(kind codemodepb.Output_Kind, media *codemodepb.Media) *codemodepb.CellEvent {
	return &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Output{Output: &codemodepb.Output{
		Kind: kind, Content: &codemodepb.Output_Media{Media: media},
	}}}
}

func TestDurableOutputReportsInterruptionOnlyWhenItsEventIsRead(t *testing.T) {
	const cell = "fixture-pool-cell"
	firstWindow := []*codemodepb.CellEvent{
		fixtureDurableOutput(codemodepb.Output_KIND_TEXT, "fixture prior output"),
		{Payload: &codemodepb.CellEvent_YieldSignal{YieldSignal: &codemodepb.Yield{}}},
	}
	laterWindow := []*codemodepb.CellEvent{
		fixtureDurableOutput(codemodepb.Output_KIND_TEXT, "fixture unread output"),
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
		fixtureDurableMedia(codemodepb.Output_KIND_IMAGE,
			&codemodepb.Media{DataUrl: "data:image/png;base64,AQID", Detail: codemodepb.Media_DETAIL_ORIGINAL}),
		fixtureDurableMedia(codemodepb.Output_KIND_AUDIO,
			&codemodepb.Media{DataUrl: "data:audio/wav;base64,BAUG"}),
		fixtureDurableMedia(codemodepb.Output_KIND_GENERATED_IMAGE,
			&codemodepb.Media{DataUrl: "data:image/png;base64,AQID", OutputHint: "fixture hint"}),
		fixtureDurableMedia(codemodepb.Output_KIND_IMAGE, &codemodepb.Media{DataUrl: "data:image/png;base64,!"}),
		fixtureDurableOutput(codemodepb.Output_Kind(999), "fixture unknown kind"),
		fixtureDurableOutput(codemodepb.Output_KIND_TEXT, "fixture later text"),
	}, "fixture-cell", 1024, 0)
	if err != nil || len(got) != 8 {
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
	if got[4].Text != "fixture hint" || !strings.Contains(got[5].Text, "Invalid Code Mode image") || !strings.Contains(got[6].Text, "Unsupported Code Mode output") || got[7].Text != "fixture later text" {
		t.Fatalf("remaining output = %+v", got[4:])
	}
}
