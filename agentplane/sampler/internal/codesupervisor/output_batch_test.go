package codesupervisor

import (
	"errors"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codestore"
)

func TestOutputBatchBuffersAndOrdersCall(t *testing.T) {
	var writes int
	b := OutputBatch{maxRaw: 4, maxWire: 128, maxEventBytes: 64}
	b.append = func(events []*codemodepb.CellEvent) ([]int64, error) {
		writes++
		if writes == 1 {
			return nil, codestore.ErrOutputBackpressure
		}
		if len(events) != 3 || events[0].GetOutput().GetText() != "hi" ||
			events[1].GetOutput().GetText() != "ya" || events[2].GetCall().GetNotify().GetText() != "fixture" {
			t.Fatalf("unexpected barrier events: %v", events)
		}
		return []int64{7, 8, 9}, nil
	}
	first := &codemodepb.Output{Content: &codemodepb.Output_Text{Text: "hi"}}
	if err := b.QueueOutput(first); err != nil {
		t.Fatal(err)
	}
	first.Content.(*codemodepb.Output_Text).Text = "xi"
	if err := b.QueueOutput(&codemodepb.Output{Content: &codemodepb.Output_Text{Text: "ya"}}); err != nil {
		t.Fatal(err)
	}
	if err := b.QueueOutput(&codemodepb.Output{Content: &codemodepb.Output_Text{Text: "!"}}); !errors.Is(err, ErrBatchFull) {
		t.Fatalf("full batch accepted a third output: %v", err)
	}
	if writes != 0 {
		t.Fatal("output was published before a flush or control event")
	}

	call := &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Call{Call: &codemodepb.Call{
		Request: &codemodepb.Call_Notify{Notify: &codemodepb.Notify{Text: "fixture"}},
	}}}
	if _, err := b.BeforeControl(call); !errors.Is(err, codestore.ErrOutputBackpressure) {
		t.Fatalf("backpressured call = %v", err)
	}
	if seq, err := b.BeforeControl(call); err != nil || seq != 9 {
		t.Fatalf("call seq = %d, %v; want 9", seq, err)
	}
	if err := b.Flush(); err != nil || writes != 2 {
		t.Fatalf("successful barrier left output to replay: %d writes, %v", writes, err)
	}
}

func TestOutputBatchDoesNotReplayAmbiguousWrites(t *testing.T) {
	ambiguous := errors.New("fixture commit result lost")
	var writes int
	b := OutputBatch{maxRaw: 4, maxWire: 128, maxEventBytes: 64}
	b.append = func([]*codemodepb.CellEvent) ([]int64, error) {
		writes++
		return nil, ambiguous
	}
	if err := b.QueueOutput(&codemodepb.Output{Content: &codemodepb.Output_Text{Text: "hi"}}); err != nil {
		t.Fatal(err)
	}
	if err := b.Flush(); !errors.Is(err, ambiguous) {
		t.Fatalf("first flush = %v", err)
	}
	if err := b.Flush(); !errors.Is(err, ambiguous) || writes != 1 {
		t.Fatalf("ambiguous batch was retried: %d writes, %v", writes, err)
	}
}
