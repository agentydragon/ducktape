package codesupervisor

import (
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codestore"
	"google.golang.org/protobuf/proto"
)

// ErrBatchFull means the adapter must stop accepting output until the
// next successful flush. The output was not accepted.
var ErrBatchFull = errors.New("Code Mode output batch is full")

// OutputBatch buffers one worker's output until a flush tick or a control
// event. The adapter serializes calls on a batch in publication order. An ambiguous
// write seals the batch so no output can be published twice.
type OutputBatch struct {
	append        func([]*codemodepb.CellEvent) ([]int64, error)
	pending       []*codemodepb.CellEvent
	raw, wire     uint64
	maxRaw        uint64
	maxWire       uint64
	maxEventBytes uint64
	failed        error
}

func (h *Host) NewOutputBatch() *OutputBatch {
	return &OutputBatch{
		append: h.Append, maxRaw: h.cell.Start.GetLimits().GetUnreadOutputBytes(),
		maxWire: h.limits.GetMaxOutputBatchBytes(), maxEventBytes: h.limits.GetMaxEventBytes(),
	}
}

// QueueOutput records one output item without persisting it. The caller
// retains and retries a refused item only after flushing the existing batch.
func (b *OutputBatch) QueueOutput(output *codemodepb.Output) error {
	if b.failed != nil {
		return b.failed
	}
	if output == nil {
		return errors.New("Code Mode output is absent")
	}
	event := &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Output{Output: output}}
	wire := uint64(proto.Size(event))
	raw := codestore.UnreadOutputBytes(output)
	if wire > b.maxEventBytes {
		return errors.New("Code Mode output exceeds the event byte limit")
	}
	if wire > b.maxWire || raw > b.maxRaw {
		return errors.New("Code Mode output exceeds the cell's buffer limits")
	}
	if wire > b.maxWire-b.wire || raw > b.maxRaw-b.raw {
		return ErrBatchFull
	}
	b.pending = append(b.pending, proto.CloneOf(event))
	b.raw += raw
	b.wire += wire
	return nil
}

// Flush publishes output in order. A known backpressure error keeps the batch
// intact. On an ambiguous database outcome the adapter must stop the cell.
func (b *OutputBatch) Flush() error {
	if b.failed != nil {
		return b.failed
	}
	if len(b.pending) == 0 {
		return nil
	}
	if _, err := b.commit(b.pending); err != nil {
		return err
	}
	b.clear()
	return nil
}

// BeforeControl publishes output and a subsequent call or yield together,
// so the control event's observer can also read earlier output. The returned
// sequence is the one a call result must use.
func (b *OutputBatch) BeforeControl(event *codemodepb.CellEvent) (int64, error) {
	if b.failed != nil {
		return 0, b.failed
	}
	if event.GetCall() == nil && event.GetYieldSignal() == nil {
		return 0, errors.New("Code Mode output barrier requires a call or a yield")
	}
	if uint64(proto.Size(event)) > b.maxEventBytes {
		return 0, errors.New("Code Mode control event exceeds the event byte limit")
	}
	rows := append(b.pending, event)
	defer func() { rows[len(rows)-1] = nil }()
	seq, err := b.commit(rows)
	if err != nil {
		return 0, err
	}
	b.clear()
	return seq[len(seq)-1], nil
}

func (b *OutputBatch) commit(events []*codemodepb.CellEvent) ([]int64, error) {
	seq, err := b.append(events)
	if err == nil && len(seq) != len(events) {
		err = fmt.Errorf("published %d Code Mode events but received %d sequences", len(events), len(seq))
	}
	if err != nil && !errors.Is(err, codestore.ErrOutputBackpressure) {
		b.failed = err
		b.clear()
	}
	return seq, err
}

func (b *OutputBatch) clear() {
	clear(b.pending)
	b.pending = b.pending[:0]
	b.raw = 0
	b.wire = 0
}
