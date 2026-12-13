package providerio

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

// ErrComplete tells ReadSSE to commit the terminal frame before returning success.
var ErrComplete = errors.New("provider response complete")

type Batch struct {
	records  []protocol.EvidenceRecord
	metrics  *samplermetrics.Stream
	terminal bool
}

func (b *Batch) Add(r protocol.EvidenceRecord, terminal json.RawMessage) {
	if b.metrics != nil {
		b.metrics.Parsed(terminal)
	}
	b.records = append(b.records, r)
}

func (b *Batch) flush(ctx context.Context, sink protocol.EvidenceSink, hooks protocol.ProviderHooks) error {
	if err := protocol.RecordProviderBatch(ctx, sink, b.records); err != nil {
		return err
	}
	if b.metrics != nil {
		if b.terminal {
			b.metrics.TerminalCommitted()
		}
		for _, r := range b.records {
			b.metrics.Persisted(len(r.Observations) > 0)
		}
	}
	for _, r := range b.records {
		if r.SemanticProgress && hooks.Progress != nil {
			if err := hooks.Progress(); err != nil {
				return err
			}
		}
	}
	clear(b.records)
	b.records = b.records[:0]
	return nil
}

// ReadSSE drains complete buffered events without waiting for a fuller batch.
// A split event may exceed the read buffer. Only the stream limit bounds it.
func ReadSSE(ctx context.Context, reader io.Reader, sink protocol.EvidenceSink, hooks protocol.ProviderHooks, api protocol.APIStyle, dispatch func(string, *Batch) error) error {
	var batch Batch
	// HTTP samples capture raw reads before parsing. Direct transcript readers
	// already have their bytes and must not create extra wire evidence.
	if captured, ok := reader.(capturedBody); ok && sink != nil {
		batch.metrics = samplermetrics.NewStream(ctx, captured.Reader)
		defer batch.metrics.Close()
		captured.Reader = batch.metrics
		reader = captured
	}
	maxEvents, bufferBytes := hooks.BatchLimits()
	lines := bufio.NewReaderSize(io.LimitReader(reader, protocol.MaxProviderStreamBytes), bufferBytes)
	var data []string
	for {
		// ReadString may refill even when Buffered is nonzero.
		if len(batch.records) > 0 {
			buffered, _ := lines.Peek(lines.Buffered())
			if len(batch.records) >= maxEvents || bytes.IndexByte(buffered, '\n') < 0 {
				if err := batch.flush(ctx, sink, hooks); err != nil {
					return err
				}
			}
		}
		line, err := lines.ReadString('\n')
		if len(line) > 0 {
			line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
			if value, ok := strings.CutPrefix(line, "data:"); ok {
				if api == protocol.APIStyleChatCompletions {
					value = strings.TrimPrefix(value, " ")
				} else {
					value = strings.TrimLeft(value, " \t")
				}
				data = append(data, value)
			} else if line == "" && len(data) > 0 {
				eventErr := dispatch(strings.Join(data, "\n"), &batch)
				data = nil
				if eventErr != nil {
					batch.terminal = api == protocol.APIStyleResponses && errors.Is(eventErr, ErrComplete)
					// Preserve the valid prefix on parse failure. A failed write takes precedence.
					if err := batch.flush(ctx, sink, hooks); err != nil {
						return err
					}
					if errors.Is(eventErr, ErrComplete) {
						return nil
					}
					return eventErr
				}
			}
			if line == "" && batch.metrics != nil {
				batch.metrics.BeginBlock(lines.Buffered() > 0)
			}
		}
		if err != nil {
			if flushErr := batch.flush(ctx, sink, hooks); flushErr != nil {
				return flushErr
			}
			if errors.Is(err, io.EOF) {
				return io.EOF
			}
			return ProviderTransportError(ctx, err)
		}
	}
}
