package tooloutput

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
)

func fixtureDurableOutput(output *codemodepb.Output) *codemodepb.CellEvent {
	return &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Output{Output: output}}
}

func fixtureDurableText(text string) *codemodepb.CellEvent {
	return fixtureDurableOutput(&codemodepb.Output{Content: &codemodepb.Output_Text{Text: text}})
}

func TestDurableCellOutputPutsStatusHeaderFirst(t *testing.T) {
	for _, tc := range []struct {
		finished *codemodepb.Finished
		status   string
		last     string
	}{
		{nil, "Script running with cell ID session:7", "partial"},
		{&codemodepb.Finished{Status: codemodepb.Finished_STATUS_CANCELLED}, "Script terminated", "partial"},
		{&codemodepb.Finished{Status: codemodepb.Finished_STATUS_SUCCEEDED}, "Script completed", "partial"},
		{&codemodepb.Finished{Status: codemodepb.Finished_STATUS_FAILED, Error: "boom"}, "Script failed", "Script error:\nboom"},
	} {
		events := []*codemodepb.CellEvent{fixtureDurableText("partial")}
		if tc.finished != nil {
			events = append(events, &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Finished{Finished: tc.finished}})
		}
		items, err := RenderDurableCellOutput(events, "session:7", 10_000, 1250*time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) < 2 || items[0].Text != tc.status+"\nWall time 1.3 seconds\nOutput:\n" || items[len(items)-1].Text != tc.last {
			t.Fatalf("%s output = %+v", tc.status, items)
		}
	}
}

func TestDurableOutputShowsWorkerLossCause(t *testing.T) {
	got, err := RenderDurableCellOutput([]*codemodepb.CellEvent{
		{Payload: &codemodepb.CellEvent_Finished{Finished: &codemodepb.Finished{
			Status:             codemodepb.Finished_STATUS_INTERRUPTED,
			InterruptionReason: codemodepb.Finished_INTERRUPTION_REASON_WORKER_LOST,
			Error:              "code = Unavailable desc = fixture callback deadline exceeded",
		}}},
	}, "fixture-cell", 1, time.Second)
	if err != nil || len(got) != 1 ||
		!strings.Contains(got[0].Text, "Script interrupted: worker lost") ||
		!strings.Contains(got[0].Text, "code = Unavailable desc = fixture callback deadline exceeded") {
		t.Fatalf("interrupted output = %+v, %v", got, err)
	}
}

func TestDurableOutputReportsInterruptionOnlyWhenItsEventIsRead(t *testing.T) {
	const cell = "fixture-pool-cell"
	firstWindow := []*codemodepb.CellEvent{
		fixtureDurableText("fixture prior output"),
		{Payload: &codemodepb.CellEvent_YieldSignal{YieldSignal: &codemodepb.Yield{}}},
	}
	laterWindow := []*codemodepb.CellEvent{
		fixtureDurableText("fixture unread output"),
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
		fixtureDurableOutput(&codemodepb.Output{Content: &codemodepb.Output_Image{
			Image: &codemodepb.Image{DataUrl: "data:image/png;base64,AQID", Detail: codemodepb.Image_DETAIL_ORIGINAL},
		}}),
		fixtureDurableOutput(&codemodepb.Output{Content: &codemodepb.Output_Audio{
			Audio: &codemodepb.Audio{DataUrl: "data:audio/wav;base64,BAUG"},
		}}),
		fixtureDurableOutput(&codemodepb.Output{Content: &codemodepb.Output_GeneratedImage{
			GeneratedImage: &codemodepb.GeneratedImage{
				Image: &codemodepb.Image{DataUrl: "data:image/png;base64,AQID"}, OutputHint: "fixture hint",
			},
		}}),
		fixtureDurableOutput(&codemodepb.Output{Content: &codemodepb.Output_Image{
			Image: &codemodepb.Image{DataUrl: "data:image/png;base64,!"},
		}}),
		fixtureDurableOutput(&codemodepb.Output{}),
		fixtureDurableText("fixture later text"),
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
