package providerio

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

// ErrComplete tells ReadSSE to commit the terminal frame before returning success.
var ErrComplete = errors.New("provider response complete")

type Batch struct {
	records   []protocol.EvidenceRecord
	metrics   *samplermetrics.Stream
	terminal  bool
	projected bool
}

func (b *Batch) Add(r protocol.EvidenceRecord, terminal json.RawMessage) {
	if b.metrics != nil {
		b.metrics.Parsed(terminal)
	}
	b.records = append(b.records, r)
}

func (b *Batch) flush(ctx context.Context, sink protocol.EvidenceSink, hooks protocol.ProviderHooks, next protocol.ReadyWire) error {
	if err := protocol.RecordProviderBatch(ctx, sink, b.records, next); err != nil {
		return err
	}
	if b.metrics != nil {
		if b.terminal {
			b.metrics.TerminalCommitted()
		}
		for _, r := range b.records {
			b.metrics.Persisted(len(r.Observations) > 0)
			b.projected = b.projected || len(r.Observations) > 0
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

// SSEOptions are the framing rules a provider's stream follows.
type SSEOptions struct {
	// SingleSpaceData removes only the one optional space after "data:", as the SSE standard does,
	// keeping leading whitespace in the value. Otherwise all leading spaces and tabs are removed.
	SingleSpaceData bool
	// TerminalMetrics records terminal-commit metrics when dispatch returns ErrComplete.
	TerminalMetrics bool
}

// ReadSSE drains complete buffered events without waiting for a fuller batch.
// A split event may exceed the read buffer. Only the stream limit bounds it.
func ReadSSE(ctx context.Context, reader io.Reader, sink protocol.EvidenceSink, hooks protocol.ProviderHooks, options SSEOptions, dispatch func(string, *Batch) error) error {
	var batch Batch
	var stream *streamBody
	maxEvents, bufferBytes := hooks.BatchLimits()
	// HTTP samples capture raw reads before parsing. Direct transcript readers
	// already have their bytes and must not create extra wire evidence.
	if captured, ok := reader.(capturedBody); ok && sink != nil {
		captured.omitWireCapture = captured.omitWireCapture || hooks.OmitHTTPBodyCapture
		batch.metrics = samplermetrics.NewStream(ctx, newStreamLimitReader(captured.Reader, protocol.MaxProviderStreamBytes))
		defer batch.metrics.Close()
		captured.Reader = batch.metrics
		stream = &streamBody{capturedBody: captured}
		defer stream.stop()
		reader = stream
	} else {
		reader = newStreamLimitReader(reader, protocol.MaxProviderStreamBytes)
	}
	lines := bufio.NewReaderSize(reader, bufferBytes)
	var data []string
	for {
		// ReadString may refill even when Buffered is nonzero.
		if len(batch.records) > 0 {
			buffered, _ := lines.Peek(lines.Buffered())
			if len(batch.records) >= maxEvents || bytes.IndexByte(buffered, '\n') < 0 {
				// Only overlap after first projection and a fully drained read.
				// A partial line may leave less space on refill. Never read past
				// an unparsed terminal, or past a read that already returned EOF.
				var next protocol.ReadyWire
				if stream != nil && batch.projected && len(buffered) == 0 && stream.err == nil {
					ready := stream.start(lines.Size())
					if !hooks.OmitHTTPBodyCapture {
						next = ready
					}
				}
				if err := batch.flush(ctx, sink, hooks, next); err != nil {
					return err
				}
			}
		}
		line, err := lines.ReadString('\n')
		if len(line) > 0 {
			line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
			if value, ok := strings.CutPrefix(line, "data:"); ok {
				if options.SingleSpaceData {
					value = strings.TrimPrefix(value, " ")
				} else {
					value = strings.TrimLeft(value, " \t")
				}
				data = append(data, value)
			} else if line == "" && len(data) > 0 {
				eventErr := dispatch(strings.Join(data, "\n"), &batch)
				data = nil
				if eventErr != nil {
					batch.terminal = options.TerminalMetrics && errors.Is(eventErr, ErrComplete)
					// Preserve the valid prefix on parse failure. A failed write takes precedence.
					if err := batch.flush(ctx, sink, hooks, nil); err != nil {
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
			if flushErr := batch.flush(ctx, sink, hooks, nil); flushErr != nil {
				return flushErr
			}
			if errors.Is(err, io.EOF) {
				return io.EOF
			}
			return ProviderTransportError(ctx, err)
		}
	}
}

// streamLimitReader fails a stream that exceeds its limit as malformed provider output.
// io.LimitReader would end it with plain io.EOF, which providers classify as a transient early end,
// so a deterministic runaway output would be resampled. It reads one byte past the limit so a
// stream ending exactly at the limit still succeeds.
type streamLimitReader struct {
	reader    io.Reader
	limit     int64
	remaining int64
}

func newStreamLimitReader(reader io.Reader, limit int64) *streamLimitReader {
	return &streamLimitReader{reader: reader, limit: limit, remaining: limit}
}

func (l *streamLimitReader) Read(p []byte) (int, error) {
	if int64(len(p)) > l.remaining+1 {
		p = p[:l.remaining+1]
	}
	n, err := l.reader.Read(p)
	if int64(n) > l.remaining {
		n, l.remaining = int(l.remaining), 0
		return n, &protocol.ProviderFailure{
			Kind:    protocol.ProviderFailureMalformedOutput,
			Message: fmt.Sprintf("provider stream exceeded the %d MiB limit", l.limit>>20),
		}
	}
	l.remaining -= int64(n)
	return n, err
}

// streamBody overlaps one HTTP read with the previous parsed batch's write.
// Only the reader goroutine touches the transport until ready closes. The
// parser cannot consume the buffer until the owning transaction succeeds.
type streamBody struct {
	capturedBody
	buffer []byte
	ready  protocol.ReadyWire
	n      int
	err    error
}

func (s *streamBody) start(size int) protocol.ReadyWire {
	if s.buffer == nil {
		s.buffer = make([]byte, size)
	}
	ready := make(chan []byte, 1)
	s.ready = ready
	go func() {
		s.n, s.err = s.Reader.Read(s.buffer)
		ready <- s.buffer[:s.n]
		close(ready)
	}()
	return ready
}

func (s *streamBody) Read(p []byte) (int, error) {
	if s.ready == nil {
		n, err := s.capturedBody.Read(p)
		s.err = err
		return n, err
	}
	// If the transaction took the sole message, the closed channel
	// confirms that the read finished and the buffer is already durable.
	wire, pending := <-s.ready
	s.ready = nil
	if pending && len(wire) > 0 && !s.omitWireCapture {
		if err := protocol.RecordProviderEvidence(s.ctx, s.sink, protocol.WireBytes{Bytes: wire}, false); err != nil {
			return 0, err
		}
	}
	// start is only called at an empty bufio buffer, so the entire read fits.
	return copy(p, s.buffer[:s.n]), s.err
}

func (s *streamBody) stop() {
	if s.ready != nil {
		// A write or progress hook failed. Cancel the transport and join the
		// reader before releasing its metrics or returning to the caller.
		_ = s.Close()
		for range s.ready {
		}
	}
}
